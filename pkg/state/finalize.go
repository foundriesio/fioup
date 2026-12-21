// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/foundriesio/fioup/internal/osupdate"
)

// Finalize checks, after the reboot, which OS the device booted, before the
// apps start: the target's commit lets the update go on; the previous commit
// means the bootloader rolled back.
type Finalize struct{}

var ErrOSRolledBack = errors.New("the bootloader rolled back to the previous OS")

func (s *Finalize) Name() ActionName { return "Finalizing" }
func (s *Finalize) Execute(ctx context.Context, u *UpdateContext) error {
	if !u.IsOSUpdate() {
		return nil
	}
	r := u.OSUpdate
	switch r.Phase {
	case osupdate.PhaseBooted:
		return nil
	case osupdate.PhaseNone, osupdate.PhaseDeploying:
		return fmt.Errorf("%w: the OS is not deployed yet", ErrInvalidActionForState)
	case osupdate.PhaseRolledBack:
		// A crash while handling the rollback: finish it.
		return u.finishRollback(ctx)
	case osupdate.PhaseFailed, osupdate.PhaseCanceled:
		u.failOSUpdate(ctx, r.Phase, fmt.Errorf("%w: %s", ErrOSDeployFailed, r.Details))
		return fmt.Errorf("%w: %s", ErrOSDeployFailed, r.Details)
	}
	// Deployed.
	if rebooted, err := u.rebooted(); err != nil || !rebooted {
		return errors.Join(ErrRebootRequired, err)
	}
	booted, err := u.Sysroot.Booted(ctx)
	if err != nil {
		return fmt.Errorf("failed to get the booted OS: %w", err)
	}
	switch booted.Hash {
	case r.ToHash:
		r.Phase = osupdate.PhaseBooted
		if err := r.Save(); err != nil {
			return err
		}
		if err := u.Bootloader.SetBootOK(); err != nil {
			slog.Error("failed to confirm the boot to the bootloader", "error", err)
		}
		u.setRebootSentinel(false)
		slog.Info("Booted the new OS", "commit", booted.Hash)
		if u.Bootloader.BootFwUpdatePending() {
			slog.Info("Reboot again to finish the boot firmware update")
		}
		return nil
	case r.FromHash:
		r.Phase, r.Bad = osupdate.PhaseRolledBack, true
		r.Details = "booted " + booted.Hash + ", expected " + r.ToHash
		if err := r.Save(); err != nil {
			return err
		}
		return u.finishRollback(ctx)
	default:
		err := fmt.Errorf("%w: booted %s, expected %s", ErrOSDeployFailed, booted.Hash, r.ToHash)
		u.setRebootSentinel(false)
		u.failOSUpdate(ctx, osupdate.PhaseFailed, err)
		return err
	}
}

// finishRollback removes the failed deployment, confirms the boot and cancels
// the update. Each action can run again after a crash.
func (u *UpdateContext) finishRollback(ctx context.Context) error {
	r := u.OSUpdate
	slog.Warn("The bootloader rolled back to the previous OS; the target is marked bad",
		"target_id", r.TargetID, "commit", r.ToHash)
	if err := u.Sysroot.Undeploy(ctx, r.ToHash); err != nil {
		slog.Error("failed to undeploy the failed OS", "commit", r.ToHash, "error", err)
	}
	if err := u.Bootloader.SetBootOK(); err != nil {
		slog.Error("failed to confirm the boot to the bootloader", "error", err)
	}
	u.setRebootSentinel(false)
	err := fmt.Errorf("%w: %s", ErrOSRolledBack, r.Details)
	u.failOSUpdate(ctx, osupdate.PhaseRolledBack, err)
	return err
}
