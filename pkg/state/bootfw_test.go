// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestDeployWaitsForBootFwUpdate(t *testing.T) {
	ctx := context.Background()
	e := newDeployEnv(t, hashTo)
	e.bl.verifyErr = bootloader.ErrBootFwUpdatePending

	// Stop leaves the apps running.
	e.runner.state = update.StateFetched
	require.ErrorIs(t, (&Stop{}).Execute(ctx, e.u), ErrBootFwUpdatePending)

	e.runner.state = update.StateInstalled
	err := (&Deploy{}).Execute(ctx, e.u)
	require.ErrorIs(t, err, ErrBootFwUpdatePending)
	require.NotErrorIs(t, err, ErrRebootRequired, "one exit code: 90, not 100")
	require.Equal(t, osupdate.PhaseNone, e.phase(t))
	require.Zero(t, e.sr.deploys)
	require.False(t, e.runner.canceled, "the update goes on after the reboot")
	require.Equal(t, "bootfirmware_version=b", e.bl.version, "the target's commit is read")

	// After the reboot, the same update deploys.
	e.sr.reboot(hashFrom)
	e.bl.verifyErr = nil
	e.restart(t)
	require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
	require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
}

func TestDeployRejectsBootFw(t *testing.T) {
	ctx := context.Background()
	e := newDeployEnv(t, hashTo)
	e.bl.verifyErr = fmt.Errorf("%w: rollback protection", bootloader.ErrBootFwRejected)

	err := (&Deploy{}).Execute(ctx, e.u)
	require.ErrorIs(t, err, ErrOSDeployFailed)
	require.ErrorIs(t, err, bootloader.ErrBootFwRejected)
	require.Equal(t, osupdate.PhaseFailed, e.phase(t))
	require.Zero(t, e.sr.deploys)
	require.True(t, e.runner.canceled)
	require.Contains(t, e.events(t), string(events.InstallationCompleted)+":fail")
	bad, err := osupdate.IsBad(e.u.Config.GetDBPath(), "t-2")
	require.NoError(t, err)
	require.True(t, bad, "the target is never selected again")
}

func TestDeployKeepsCommitWhenInstallNotifyFails(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	e.bl.installErr = errors.New("fw_setenv failed")
	require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), e.u), ErrRebootRequired)
	require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
	require.Equal(t, hashTo, e.sr.pending)
}

func TestDeployWhenUpdateNotifyFails(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	e.bl.updateErr = errors.New("fw_setenv failed")
	require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), e.u), ErrRebootRequired)
	require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
	require.Equal(t, hashTo, e.sr.pending)
}

func TestConfirmBoot(t *testing.T) {
	ctx := context.Background()
	t.Setenv(config.OSUpdatesEnv, "1")
	cfg := newOSTreeContext(t, `type = "ostree+compose_apps"`, `booted = "0"`).Config
	ConfirmBoot(ctx, cfg, nil, &recordingBootloader{})

	sr, bl := newSimSysroot(), &recordingBootloader{}
	sr.pending = hashTo
	ConfirmBoot(ctx, cfg, sr, bl)
	require.Empty(t, bl.calls, "a deployment waits to boot")

	sr.reboot(hashTo)
	ConfirmBoot(ctx, cfg, sr, bl)
	require.Equal(t, []string{"bootok"}, bl.calls)

	// With OS updates off, fioup leaves the bootloader alone.
	t.Setenv(config.OSUpdatesEnv, "")
	bl = &recordingBootloader{}
	ConfirmBoot(ctx, cfg, sr, bl)
	require.Empty(t, bl.calls)
}
