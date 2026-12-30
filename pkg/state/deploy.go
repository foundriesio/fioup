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
		// reconcileOS finished a deploy that a crash interrupted, or set it
		// back to none if it never ran.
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
		if ctx.Err() != nil {
			// Interrupted, not failed: as after a crash, the next run goes on
			// from what the sysroot shows.
			return fmt.Errorf("OS deploy interrupted: %w", err)
		}
		u.undoDeploy(ctx)
		u.failOSUpdate(ctx, osupdate.PhaseFailed, err)
		return fmt.Errorf("%w: %w", ErrOSDeployFailed, err)
	}
	// Install already sent InstallationApplied.
	return ErrRebootRequired
}

// reconcileOS loads the OS side of the current update, in line with the
// sysroot, and finishes a deploy that a crash interrupted.
func (u *UpdateContext) reconcileOS(ctx context.Context) error {
	r, err := osupdate.Reconcile(ctx, u.Config.GetDBPath(), u.Sysroot)
	if err != nil {
		return fmt.Errorf("failed to reconcile the OS update state: %w", err)
	}
	u.OSUpdate = r
	if r == nil || r.Phase != osupdate.PhaseDeploying {
		return nil
	}
	slog.Info("Finishing the interrupted OS deploy", "commit", r.ToHash)
	if err := u.finishDeploy(ctx); err != nil {
		// The phase is still deploying: Deploy runs again, and ends the update
		// if it fails too.
		slog.Error("failed to finish the interrupted OS deploy", "commit", r.ToHash, "error", err)
	}
	return ctx.Err()
}

// deployOS saves the deploying phase before the deploy, so Reconcile can tell
// how far a crash got.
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
	if err := u.finishDeploy(ctx); err != nil {
		return err
	}
	slog.Info("The OS is deployed; reboot to finish the update", "commit", r.ToHash)
	return nil
}

// finishDeploy runs the steps that follow the deploy of the commit. It saves
// the deployed phase last: after a crash before that, reconcileOS runs all of
// them again. By then the device may have rebooted.
func (u *UpdateContext) finishDeploy(ctx context.Context) error {
	r := u.OSUpdate
	rebooted, err := u.rebooted()
	if err != nil {
		return err
	}
	rolledBack := false
	if rebooted {
		booted, err := u.Sysroot.Booted(ctx)
		if err != nil {
			return fmt.Errorf("failed to get the booted OS: %w", err)
		}
		rolledBack = booted.Hash != r.ToHash
	} else {
		u.setRebootSentinel(true)
	}
	if !rolledBack {
		dir, err := u.Sysroot.DeploymentDir(ctx, r.ToHash)
		if err != nil {
			return err
		}
		// The commit is deployed: as in aklite, a failed boot firmware request
		// does not undo it.
		if err := u.Bootloader.InstallNotify(dir); err != nil {
			slog.Error("bootloader install notification failed", "error", err)
		}
	}
	// The deployment keeps the commit now.
	if err := u.Sysroot.DeleteRef(ctx, ostree.PendingRef); err != nil {
		slog.Warn("failed to delete the pending ref", "error", err)
	}
	r.Phase = osupdate.PhaseDeployed
	return r.Save()
}

// undoDeploy removes the deployment that a failed OS update left to boot next,
// if any, and confirms the current boot. Other deployments of the commit, such
// as the one to roll back to, stay.
func (u *UpdateContext) undoDeploy(ctx context.Context) {
	hash := u.OSUpdate.ToHash
	pending, err := u.Sysroot.Pending(ctx)
	if err == nil && pending != nil && pending.Hash == hash {
		err = u.Sysroot.Undeploy(ctx, hash)
	}
	if err != nil {
		slog.Error("failed to undeploy the OS of the failed update", "commit", hash, "error", err)
	} else if err := u.Bootloader.SetBootOK(); err != nil {
		slog.Error("failed to confirm the boot to the bootloader", "error", err)
	}
	u.setRebootSentinel(false)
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
