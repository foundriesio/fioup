// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"testing"

	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/stretchr/testify/require"
)

func cancelOS(e *deployEnv) error {
	return CancelOS(context.Background(), e.u.Config, e.sr, e.bl, "u1")
}

func TestCancelOS(t *testing.T) {
	ctx := context.Background()
	t.Run("before the deploy", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		require.NoError(t, cancelOS(e))
		require.Equal(t, osupdate.PhaseCanceled, e.phase(t))
		require.Empty(t, e.sr.undeploys)
		require.Empty(t, e.sr.ref, "the pulled commit is freed")
	})
	t.Run("reboot pending", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		require.True(t, sentinelExists(e.u))
		require.NoError(t, cancelOS(e))
		require.Equal(t, osupdate.PhaseCanceled, e.phase(t))
		require.Equal(t, []string{hashTo}, e.sr.undeploys)
		require.Empty(t, e.sr.pending)
		require.Equal(t, "bootok", e.bl.calls[len(e.bl.calls)-1])
		require.False(t, sentinelExists(e.u))
		// The reboot is no longer pending.
		e.restart(t)
		require.NoError(t, e.u.checkRebootPending())
	})
	t.Run("crash during the deploy", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		e.u.OSUpdate.Phase, e.u.OSUpdate.BootID = osupdate.PhaseDeploying, "boot-1"
		require.NoError(t, e.u.OSUpdate.Save())
		e.sr.pending = hashTo
		require.NoError(t, cancelOS(e))
		require.Equal(t, osupdate.PhaseCanceled, e.phase(t))
		require.Empty(t, e.sr.pending)
	})
	t.Run("rebooted into the new OS", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		e.sr.reboot(hashTo)
		require.ErrorIs(t, cancelOS(e), ErrInvalidActionForState, "before Finalize")
		e.restart(t)
		require.NoError(t, (&Finalize{}).Execute(ctx, e.u))
		require.ErrorIs(t, cancelOS(e), ErrInvalidActionForState, "after Finalize")
		require.Equal(t, osupdate.PhaseBooted, e.phase(t))
		require.Empty(t, e.sr.undeploys)
	})
	t.Run("rolled back before Finalize", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		e.sr.reboot(hashFrom)
		e.sr.pending = hashTo
		require.NoError(t, cancelOS(e))
		require.Equal(t, osupdate.PhaseRolledBack, e.phase(t))
		require.True(t, e.u.isBadTarget("t-2"), "the bootloader rejected the target")
		require.Equal(t, []string{hashTo}, e.sr.undeploys)
	})
	t.Run("no OS record", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		require.NoError(t, CancelOS(context.Background(), e.u.Config, e.sr, e.bl, "other"))
		require.NoError(t, CancelOS(context.Background(), e.u.Config, nil, e.bl, "u1"))
		require.Equal(t, osupdate.PhaseNone, e.phase(t))
	})
}
