// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
)

// CancelOS undoes the OS side of an update before the update is canceled: it
// undeploys a deployed commit that has not booted yet, confirms the current
// boot, and frees the pulled commit. If the bootloader rolled back from the
// commit, it marks the target bad, as Finalize would. It refuses once the
// device runs the new OS; an update or a sync goes back instead. It does
// nothing if sysroot is nil or the update has no OS record.
func CancelOS(ctx context.Context, cfg *config.Config, sysroot ostree.Sysroot, bl bootloader.Bootloader,
	updateID string) error {
	if sysroot == nil {
		return nil
	}
	dbPath := cfg.GetDBPath()
	if _, err := osupdate.Reconcile(ctx, dbPath, sysroot); err != nil {
		return fmt.Errorf("failed to reconcile the OS update state: %w", err)
	}
	r, err := osupdate.Get(dbPath, updateID)
	if errors.Is(err, osupdate.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch r.Phase {
	case osupdate.PhaseBooted:
		return fmt.Errorf("%w: the device runs the new OS of target %s", ErrInvalidActionForState, r.TargetID)
	case osupdate.PhaseDeploying, osupdate.PhaseDeployed:
		// Reconcile kept deploying only if the commit was deployed.
		bootID, err := sysroot.BootID()
		if err != nil {
			return err
		}
		if bootID != r.BootID {
			booted, err := sysroot.Booted(ctx)
			if err != nil {
				return err
			}
			switch booted.Hash {
			case r.ToHash:
				return fmt.Errorf("%w: the device runs the new OS of target %s", ErrInvalidActionForState, r.TargetID)
			case r.FromHash:
				slog.Warn("The bootloader rolled back to the previous OS; the target is marked bad",
					"target_id", r.TargetID, "commit", r.ToHash)
				r.Phase, r.Bad = osupdate.PhaseRolledBack, true
				r.Details = "booted " + booted.Hash + ", expected " + r.ToHash
				if err := r.Save(); err != nil {
					return err
				}
			}
		}
		fallthrough
	case osupdate.PhaseRolledBack:
		// Also when a crash stopped Finalize after it saved the phase: the
		// rejected OS could still boot next.
		slog.Info("Undeploying the OS of the canceled update", "commit", r.ToHash)
		if err := sysroot.Undeploy(ctx, r.ToHash); err != nil {
			return fmt.Errorf("failed to undeploy the OS: %w", err)
		}
		if err := bl.SetBootOK(); err != nil {
			slog.Error("failed to confirm the boot to the bootloader", "error", err)
		}
	}
	if r.Phase == osupdate.PhaseNone || r.Phase == osupdate.PhaseDeploying || r.Phase == osupdate.PhaseDeployed {
		r.Phase, r.Details = osupdate.PhaseCanceled, "canceled"
		if err := r.Save(); err != nil {
			return err
		}
	}
	if err := sysroot.DeleteRef(ctx, ostree.PendingRef); err != nil {
		slog.Warn("failed to delete the pending ref", "error", err)
	}
	setRebootSentinel(cfg, false)
	return nil
}
