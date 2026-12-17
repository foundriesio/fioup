// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package osupdate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/foundriesio/fioup/pkg/ostree"
)

// Reconcile brings the phase of the current record (see Current) in line with
// the sysroot, after a crash or a reboot, and saves it. It returns the record,
// or nil if there is no current record. Recovery never trusts the database
// alone: composeapp and fioup keep separate databases with no shared
// transaction.
func Reconcile(ctx context.Context, dbPath string, sysroot ostree.Sysroot) (*Record, error) {
	r, err := Current(dbPath)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.Phase != PhaseDeploying && r.Phase != PhaseDeployed {
		return r, nil
	}
	pending, err := sysroot.Pending(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get the pending deployment: %w", err)
	}
	pendingHash := ""
	if pending != nil {
		pendingHash = pending.Hash
	}
	bootID, err := sysroot.BootID()
	if err != nil {
		return nil, err
	}
	if from := r.Phase; reconcile(r, pendingHash, bootID) {
		slog.Info("OS update phase reconciled with the sysroot", "update_id", r.UpdateID,
			"from", from, "to", r.Phase, "pending_hash", pendingHash)
		if err := r.Save(); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// reconcile sets the record's phase from the pending deployment's commit and
// the current boot ID, and reports whether it changed.
func reconcile(r *Record, pendingHash, bootID string) bool {
	rebooted := r.BootID != "" && r.BootID != bootID
	from := r.Phase
	switch r.Phase {
	case PhaseDeploying:
		switch {
		case rebooted:
			// Power cut during or after the deploy: Finalize decides by the
			// booted commit.
			r.Phase = PhaseDeployed
		case pendingHash == r.ToHash:
			// The deploy finished; writing its phase did not.
			r.Phase = PhaseDeployed
		default:
			// The deploy never happened: Deploy runs again.
			r.Phase = PhaseNone
		}
	case PhaseDeployed:
		if !rebooted && pendingHash != r.ToHash {
			// Undeployed by hand before the reboot.
			r.Phase = PhaseCanceled
		}
	}
	return r.Phase != from
}
