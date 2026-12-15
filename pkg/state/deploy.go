// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
)

// Deploy deploys the target's OS commit to boot next, after the apps are
// installed. It is the last step before the reboot: if anything before it
// fails, there is no deployment to undo.
type Deploy struct{}

var (
	ErrRebootRequired = errors.New("reboot required to finish the OS update")
	ErrOSDeployFailed = errors.New("OS deploy failed")
	// ErrBootFwUpdatePending: a boot firmware update waits for a reboot, and
	// OS deploys wait for it (pacman.ostree_update_block).
	ErrBootFwUpdatePending = bootloader.ErrBootFwUpdatePending
)

func (s *Deploy) Name() ActionName { return "Deploying" }
func (s *Deploy) Execute(ctx context.Context, u *UpdateContext) error {
	if !u.IsOSUpdate() {
		return nil
	}
	r := u.OSUpdate
	switch r.Phase {
	case osupdate.PhaseNone, osupdate.PhaseDeploying:
		// Reconcile set deploying back to none if the deploy never ran.
	case osupdate.PhaseDeployed:
		if rebooted, err := u.rebooted(); err != nil || !rebooted {
			return errors.Join(ErrRebootRequired, err)
		}
		return nil
	default:
		// Booted, or ended: Finalize takes it from here.
		return nil
	}
	if state := u.UpdateRunner.Status().State; state != update.StateInstalled {
		return fmt.Errorf("%w: cannot deploy the OS in state %s", ErrInvalidActionForState, state)
	}
	if err := u.verifyBootFw(ctx); err != nil {
		return err
	}
	if err := u.deployOS(ctx); err != nil {
		u.failOSUpdate(ctx, osupdate.PhaseFailed, err)
		return fmt.Errorf("%w: %w", ErrOSDeployFailed, err)
	}
	// Install already sent InstallationApplied.
	return ErrRebootRequired
}

// deployOS writes each phase before the action it stands for, so Reconcile
// can tell how far a crash got.
func (u *UpdateContext) deployOS(ctx context.Context) error {
	r := u.OSUpdate
	if has, err := u.Sysroot.HasCommit(r.ToHash); err != nil {
		return err
	} else if !has {
		return fmt.Errorf("commit %s is not complete in the repo", r.ToHash)
	}
	bootID, err := u.Sysroot.BootID()
	if err != nil {
		return err
	}
	r.Phase, r.BootID = osupdate.PhaseDeploying, bootID
	if err := r.Save(); err != nil {
		return err
	}
	// As in aklite, a failed notification does not stop the deploy: the
	// device can still boot the new OS, only without a boot count.
	if err := u.Bootloader.UpdateNotify(); err != nil {
		slog.Warn("bootloader update notification failed", "error", err)
	}
	slog.Info("Deploying the OS", "commit", r.ToHash)
	if err := u.Sysroot.Deploy(ctx, r.ToHash); err != nil {
		return err
	}
	dir, err := u.Sysroot.DeploymentDir(ctx, r.ToHash)
	if err != nil {
		return err
	}
	// The commit is deployed: as in aklite, a failed boot firmware request
	// does not undo it.
	if err := u.Bootloader.InstallNotify(dir); err != nil {
		slog.Error("bootloader install notification failed", "error", err)
	}
	r.Phase = osupdate.PhaseDeployed
	if err := r.Save(); err != nil {
		return err
	}
	// The deployment keeps the commit now.
	if err := u.Sysroot.DeleteRef(ctx, ostree.PendingRef); err != nil {
		slog.Warn("failed to delete the pending ref", "error", err)
	}
	u.setRebootSentinel(true)
	slog.Info("The OS is deployed; reboot to finish the update", "commit", r.ToHash)
	return nil
}

// verifyBootFw checks the boot firmware before the OS changes: while a boot
// firmware update waits for a reboot, the deploy waits too; a target whose
// boot firmware rollback protection refuses is marked bad and fails.
func (u *UpdateContext) verifyBootFw(ctx context.Context) error {
	r := u.OSUpdate
	err := u.Bootloader.VerifyDeploy(func() ([]byte, error) {
		return u.Sysroot.ReadFile(ctx, r.ToHash, bootloader.VersionFile)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, bootloader.ErrBootFwUpdatePending):
		slog.Warn("A boot firmware update waits for a reboot; reboot before the OS can be updated")
		return err
	case errors.Is(err, bootloader.ErrBootFwRejected):
		slog.Error("The target's boot firmware is rejected; the target is marked bad",
			"target_id", r.TargetID, "error", err)
		r.Bad = true
		err = fmt.Errorf("%w: %w", ErrOSDeployFailed, err)
		u.failOSUpdate(ctx, osupdate.PhaseFailed, err)
		return err
	default:
		return err
	}
}

// rebooted reports whether the device rebooted since the deploy started.
func (u *UpdateContext) rebooted() (bool, error) {
	bootID, err := u.Sysroot.BootID()
	if err != nil {
		return false, err
	}
	return bootID != u.OSUpdate.BootID, nil
}

// failOSUpdate ends an OS update that cannot go on: it saves the phase,
// cancels the apps update and reports the failure.
func (u *UpdateContext) failOSUpdate(ctx context.Context, phase osupdate.Phase, cause error) {
	r := u.OSUpdate
	if r.Phase != phase {
		r.Phase, r.Details = phase, cause.Error()
		if err := r.Save(); err != nil {
			slog.Error("failed to save the OS update phase", "phase", phase, "error", err)
		}
	}
	if err := u.UpdateRunner.Cancel(ctx); err != nil {
		slog.Error("failed to cancel the update", "error", err)
	}
	u.SendEvent(events.InstallationCompleted, cause)
}

// setRebootSentinel creates or removes the file that tells other services,
// as with aklite, that the device must reboot.
func (u *UpdateContext) setRebootSentinel(on bool) {
	setRebootSentinel(u.Config, on)
}

func setRebootSentinel(cfg *config.Config, on bool) {
	path := cfg.GetRebootSentinel()
	var err error
	if on {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = os.WriteFile(path, nil, 0o644)
		}
	} else if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		slog.Warn("failed to update the reboot sentinel", "path", path, "set", on, "error", err)
	}
}
