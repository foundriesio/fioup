// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/db"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
	"github.com/foundriesio/fioup/pkg/target"
	"github.com/stretchr/testify/require"
)

var (
	hashFrom  = strings.Repeat("a", 64)
	hashTo    = strings.Repeat("b", 64)
	hashOther = strings.Repeat("c", 64)
)

// simSysroot simulates the sysroot: a deploy makes the commit boot next, and
// reboot boots a given commit with a new boot ID.
type simSysroot struct {
	ostree.Sysroot
	booted    string
	pending   string
	bootID    string
	commits   map[string]bool
	ref       string
	deploys   int
	undeploys []string
	deployErr error
	dirErr    error
}

func newSimSysroot() *simSysroot {
	return &simSysroot{booted: hashFrom, bootID: "boot-1",
		commits: map[string]bool{hashFrom: true, hashTo: true}, ref: hashTo}
}

func (s *simSysroot) reboot(into string) {
	s.booted, s.pending, s.bootID = into, "", s.bootID+"+"
}

func (s *simSysroot) Booted(context.Context) (ostree.Deployment, error) {
	return ostree.Deployment{Hash: s.booted, Booted: true}, nil
}

func (s *simSysroot) Pending(context.Context) (*ostree.Deployment, error) {
	if s.pending == "" {
		return nil, nil
	}
	return &ostree.Deployment{Hash: s.pending}, nil
}

func (s *simSysroot) BootID() (string, error)             { return s.bootID, nil }
func (s *simSysroot) HasCommit(hash string) (bool, error) { return s.commits[hash], nil }

func (s *simSysroot) Deploy(_ context.Context, hash string) error {
	if s.deployErr != nil {
		return s.deployErr
	}
	s.deploys++
	s.pending = hash
	return nil
}

func (s *simSysroot) Undeploy(_ context.Context, hash string) error {
	s.undeploys = append(s.undeploys, hash)
	if s.pending == hash {
		s.pending = ""
	}
	return nil
}

func (s *simSysroot) DeploymentDir(_ context.Context, hash string) (string, error) {
	return "/sysroot/ostree/deploy/lmp/deploy/" + hash + ".0", s.dirErr
}

func (s *simSysroot) ReadFile(_ context.Context, hash, path string) ([]byte, error) {
	if path != bootloader.VersionFile {
		return nil, fs.ErrNotExist
	}
	return []byte("bootfirmware_version=" + hash[:1]), nil
}

func (s *simSysroot) DeleteRef(context.Context, string) error {
	s.ref = ""
	return nil
}

type recordingBootloader struct {
	calls      []string
	verifyErr  error
	updateErr  error
	installErr error
	// version is what VerifyDeploy read as the target's boot firmware.
	version string
}

func (b *recordingBootloader) UpdateNotify() error {
	b.calls = append(b.calls, "update")
	return b.updateErr
}
func (b *recordingBootloader) InstallNotify(dir string) error {
	b.calls = append(b.calls, "install:"+dir)
	return b.installErr
}
func (b *recordingBootloader) SetBootOK() error          { b.calls = append(b.calls, "bootok"); return nil }
func (b *recordingBootloader) BootFwUpdatePending() bool { return false }
func (b *recordingBootloader) VerifyDeploy(targetVersion func() ([]byte, error)) error {
	data, err := targetVersion()
	if err == nil {
		b.version = string(data)
	}
	return b.verifyErr
}

type simRunner struct {
	update.Runner
	state    update.State
	canceled bool
}

func (r *simRunner) Status() update.Update { return update.Update{ID: "u1", State: r.state} }
func (r *simRunner) Cancel(context.Context) error {
	r.canceled = true
	r.state = update.StateCanceled
	return nil
}

type deployEnv struct {
	u      *UpdateContext
	sr     *simSysroot
	bl     *recordingBootloader
	runner *simRunner
}

// newDeployEnv returns an OS update from hashFrom to toHash, with the apps
// installed, as Init and Install leave it.
func newDeployEnv(t *testing.T, toHash string) *deployEnv {
	t.Helper()
	t.Setenv(config.OSUpdatesEnv, "1")
	u := newOSTreeContext(t, `type = "ostree+compose_apps"`, `booted = "0"`)
	require.NoError(t, db.InitializeDatabase(u.Config.GetDBPath()))
	sender, err := events.NewEventSender(u.Config, nil)
	require.NoError(t, err)
	e := &deployEnv{u: u, sr: newSimSysroot(), bl: &recordingBootloader{},
		runner: &simRunner{state: update.StateInstalled}}
	u.Sysroot, u.Bootloader, u.UpdateRunner, u.EventSender = e.sr, e.bl, e.runner, sender
	u.BootedHash = hashFrom
	u.ToTarget = target.Target{ID: "t-2", Version: 2, OSTreeHash: toHash}
	require.NoError(t, u.initOSUpdate())
	return e
}

// restart drops the in-memory state, as a crash or a new run of fioup does,
// and reconciles the saved OS phase as Check does.
func (e *deployEnv) restart(t *testing.T) {
	t.Helper()
	require.NoError(t, e.u.reconcileOS(context.Background()))
	r := e.u.OSUpdate
	var err error
	e.u.OSUpdate, err = osupdate.Get(e.u.Config.GetDBPath(), "u1")
	require.NoError(t, err)
	if r != nil {
		require.Equal(t, r.Phase, e.u.OSUpdate.Phase)
	}
}

func (e *deployEnv) phase(t *testing.T) osupdate.Phase {
	t.Helper()
	r, err := osupdate.Get(e.u.Config.GetDBPath(), "u1")
	require.NoError(t, err)
	return r.Phase
}

func (e *deployEnv) events(t *testing.T) []string {
	t.Helper()
	evts, _, err := events.GetEvents(e.u.Config.GetDBPath())
	require.NoError(t, err)
	var res []string
	for _, evt := range evts {
		s := string(evt.EventType.Id)
		if evt.Event.Success != nil {
			s += map[bool]string{true: ":ok", false: ":fail"}[*evt.Event.Success]
		}
		res = append(res, s)
	}
	return res
}

func sentinelExists(u *UpdateContext) bool {
	_, err := os.Stat(u.Config.GetRebootSentinel())
	return err == nil
}

func TestDeployThenBootNewOS(t *testing.T) {
	ctx := context.Background()
	e := newDeployEnv(t, hashTo)
	require.True(t, e.u.IsOSUpdate())

	err := (&Deploy{}).Execute(ctx, e.u)
	require.ErrorIs(t, err, ErrRebootRequired)
	require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
	require.Equal(t, hashTo, e.sr.pending)
	require.Empty(t, e.sr.ref, "the deployment keeps the commit; the ref is gone")
	require.Equal(t, []string{"update", "install:/sysroot/ostree/deploy/lmp/deploy/" + hashTo + ".0"}, e.bl.calls)
	require.Empty(t, e.events(t), "Install, not Deploy, reports the update applied")

	// Before the reboot, everything waits for it.
	e.restart(t)
	require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
	require.ErrorIs(t, (&Finalize{}).Execute(ctx, e.u), ErrRebootRequired)
	require.ErrorIs(t, (&Start{}).Execute(ctx, e.u), ErrRebootRequired)
	require.ErrorIs(t, e.u.checkRebootPending(), ErrRebootRequired)
	require.Equal(t, 1, e.sr.deploys)

	// Reboot into the new OS: Finalize confirms the boot, and the apps can start.
	e.sr.reboot(hashTo)
	e.u.BootedHash = hashTo
	e.restart(t)
	require.NoError(t, e.u.checkRebootPending())
	require.NoError(t, (&Deploy{}).Execute(ctx, e.u))
	require.NoError(t, (&Finalize{}).Execute(ctx, e.u))
	require.Equal(t, osupdate.PhaseBooted, e.phase(t))
	require.Equal(t, "bootok", e.bl.calls[len(e.bl.calls)-1])
	require.False(t, sentinelExists(e.u))
	require.False(t, e.runner.canceled)

	// Finalize again, as after a crash before Start: nothing changes.
	e.restart(t)
	require.NoError(t, (&Finalize{}).Execute(ctx, e.u))
	require.Equal(t, osupdate.PhaseBooted, e.phase(t))
}

func TestDeployRollback(t *testing.T) {
	ctx := context.Background()
	e := newDeployEnv(t, hashTo)
	require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
	require.True(t, sentinelExists(e.u))

	// The bootloader rolls back to the old OS.
	e.sr.reboot(hashFrom)
	e.sr.pending = hashTo
	e.restart(t)
	err := (&Finalize{}).Execute(ctx, e.u)
	require.ErrorIs(t, err, ErrOSRolledBack)
	require.Equal(t, osupdate.PhaseRolledBack, e.phase(t))
	require.Equal(t, []string{hashTo}, e.sr.undeploys)
	require.True(t, e.runner.canceled)
	require.False(t, sentinelExists(e.u))
	require.Equal(t, []string{string(events.InstallationCompleted) + ":fail"}, e.events(t))
	require.True(t, e.u.isBadTarget("t-2"))
	require.False(t, e.u.isBadTarget("t-1"))
}

func TestDeployUnexpectedBootedOS(t *testing.T) {
	ctx := context.Background()
	e := newDeployEnv(t, hashTo)
	require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
	e.sr.reboot(hashOther)
	e.restart(t)
	require.ErrorIs(t, (&Finalize{}).Execute(ctx, e.u), ErrOSDeployFailed)
	require.Equal(t, osupdate.PhaseFailed, e.phase(t))
	require.True(t, e.runner.canceled)
	require.False(t, e.u.isBadTarget("t-2"))
}

func TestDeployCrashPoints(t *testing.T) {
	ctx := context.Background()
	t.Run("before the deploy", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		e.u.OSUpdate.Phase, e.u.OSUpdate.BootID = osupdate.PhaseDeploying, "boot-1"
		require.NoError(t, e.u.OSUpdate.Save())
		e.restart(t)
		require.Equal(t, osupdate.PhaseNone, e.phase(t))
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		require.Equal(t, 1, e.sr.deploys)
		require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
	})
	t.Run("power cut during the deploy", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		e.u.OSUpdate.Phase, e.u.OSUpdate.BootID = osupdate.PhaseDeploying, "boot-1"
		require.NoError(t, e.u.OSUpdate.Save())
		// No deployment of the commit: the old OS boots, and it is no rollback.
		e.sr.reboot(hashFrom)
		e.restart(t)
		require.Equal(t, osupdate.PhaseNone, e.phase(t))
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		require.Equal(t, 1, e.sr.deploys)
		require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
		require.False(t, e.u.isBadTarget("t-2"))
	})
	t.Run("after the deploy, before the phase write", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		e.u.OSUpdate.Phase, e.u.OSUpdate.BootID = osupdate.PhaseDeploying, "boot-1"
		require.NoError(t, e.u.OSUpdate.Save())
		e.sr.pending = hashTo
		e.restart(t)
		require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		require.Zero(t, e.sr.deploys)
	})
	t.Run("power cut after the deploy", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		e.u.OSUpdate.Phase, e.u.OSUpdate.BootID = osupdate.PhaseDeploying, "boot-1"
		require.NoError(t, e.u.OSUpdate.Save())
		e.sr.reboot(hashTo)
		e.restart(t)
		require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
		require.NoError(t, (&Deploy{}).Execute(ctx, e.u))
		require.NoError(t, (&Finalize{}).Execute(ctx, e.u))
		require.Equal(t, osupdate.PhaseBooted, e.phase(t))
	})
	t.Run("during the rollback handling", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		e.u.OSUpdate.Phase, e.u.OSUpdate.Bad = osupdate.PhaseRolledBack, true
		require.NoError(t, e.u.OSUpdate.Save())
		e.restart(t)
		require.ErrorIs(t, (&Finalize{}).Execute(ctx, e.u), ErrOSRolledBack)
		require.True(t, e.runner.canceled)
	})
}

func TestDeployFailure(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	e.sr.deployErr = errors.New("no space in /boot")
	err := (&Deploy{}).Execute(context.Background(), e.u)
	require.ErrorIs(t, err, ErrOSDeployFailed)
	require.ErrorContains(t, err, "no space in /boot")
	require.Equal(t, osupdate.PhaseFailed, e.phase(t))
	require.True(t, e.runner.canceled)
	require.Equal(t, []string{string(events.InstallationCompleted) + ":fail"}, e.events(t))
}

// TestDeployFailureAfterDeploy: the commit is deployed, but a later step
// fails. The device must not boot the OS of a failed update.
func TestDeployFailureAfterDeploy(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	e.sr.dirErr = errors.New("cannot list the deployments")
	require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), e.u), ErrOSDeployFailed)
	require.Equal(t, 1, e.sr.deploys)
	require.Equal(t, osupdate.PhaseFailed, e.phase(t))
	require.True(t, e.runner.canceled)
	require.Empty(t, e.sr.pending, "the new OS must not boot next")
	require.Equal(t, []string{"update", "bootok"}, e.bl.calls)
	require.False(t, sentinelExists(e.u))
}

// TestDeployInterrupted: stopping fioup during the deploy is no failure.
func TestDeployInterrupted(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.sr.deployErr = ctx.Err()
	err := (&Deploy{}).Execute(ctx, e.u)
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, ErrOSDeployFailed)
	require.False(t, e.runner.canceled)
	require.Empty(t, e.events(t))

	e.sr.deployErr = nil
	e.restart(t)
	require.Equal(t, osupdate.PhaseNone, e.phase(t))
	require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), e.u), ErrRebootRequired)
	require.Equal(t, 1, e.sr.deploys)
}

// TestDeployCrashBeforeDeployedSaved: fioup is killed after ostree deployed
// the commit and before it saved that. The next run finishes the deploy.
func TestDeployCrashBeforeDeployedSaved(t *testing.T) {
	ctx := context.Background()
	install := "install:/sysroot/ostree/deploy/lmp/deploy/" + hashTo + ".0"
	crash := func(t *testing.T) *deployEnv {
		e := newDeployEnv(t, hashTo)
		require.NotEmpty(t, e.sr.ref)
		e.u.OSUpdate.Phase, e.u.OSUpdate.BootID = osupdate.PhaseDeploying, e.sr.bootID
		require.NoError(t, e.u.OSUpdate.Save())
		e.sr.pending = hashTo
		return e
	}
	t.Run("same boot", func(t *testing.T) {
		e := crash(t)
		e.restart(t)
		require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
		require.Equal(t, []string{install}, e.bl.calls)
		require.True(t, sentinelExists(e.u))
		require.Empty(t, e.sr.ref)
		require.ErrorIs(t, e.u.checkRebootPending(), ErrRebootRequired)
		// Once: the next run has nothing to finish.
		e.restart(t)
		require.Len(t, e.bl.calls, 1)
	})
	t.Run("booted the new OS", func(t *testing.T) {
		e := crash(t)
		e.sr.reboot(hashTo)
		e.restart(t)
		require.Equal(t, []string{install}, e.bl.calls)
		require.Empty(t, e.sr.ref)
		require.False(t, sentinelExists(e.u), "the reboot is done")
		require.NoError(t, e.u.checkRebootPending())
		require.NoError(t, (&Finalize{}).Execute(ctx, e.u))
		require.Equal(t, osupdate.PhaseBooted, e.phase(t))
	})
	t.Run("rolled back", func(t *testing.T) {
		e := crash(t)
		e.sr.reboot(hashFrom)
		e.sr.pending = hashTo
		e.restart(t)
		require.Empty(t, e.bl.calls, "the rejected OS must not request a boot firmware update")
		require.ErrorIs(t, (&Finalize{}).Execute(ctx, e.u), ErrOSRolledBack)
		require.Equal(t, osupdate.PhaseRolledBack, e.phase(t))
		require.Empty(t, e.sr.pending)
	})
	t.Run("finishing fails", func(t *testing.T) {
		e := crash(t)
		e.sr.dirErr = errors.New("cannot list the deployments")
		e.restart(t)
		require.Equal(t, osupdate.PhaseDeploying, e.phase(t))
		require.NoError(t, e.u.checkRebootPending(), "Deploy must be reached")
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrOSDeployFailed)
		require.Equal(t, osupdate.PhaseFailed, e.phase(t))
		require.Empty(t, e.sr.pending)
	})
}

// TestFailedDeploysCountAsAttempts: composeapp sees the apps update of a
// failed OS update as canceled, which does not count.
func TestFailedDeploysCountAsAttempts(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	t1 := target.Target{ID: "t-1", Version: 1, OSTreeHash: hashFrom}
	t2 := target.Target{ID: "t-2", Version: 2, OSTreeHash: hashTo}
	e.u.Mode, e.u.FromTarget, e.u.Targets = UpdateModeNewUpdate, t1, target.Targets{t1, t2}
	sel := func() string {
		require.NoError(t, e.u.selectToTarget(&Check{ToVersion: -1, MaxAttempts: 2}))
		return e.u.ToTarget.ID
	}
	fail := func(id string) {
		r := osupdate.New(e.u.Config.GetDBPath(), id, t2.ID, t2.Version, hashFrom, hashTo)
		require.NoError(t, r.Insert())
		r.Phase = osupdate.PhaseFailed
		require.NoError(t, r.Save())
	}
	require.Equal(t, "t-2", sel())
	fail("f1")
	require.Equal(t, "t-2", sel(), "one attempt left")
	fail("f2")
	require.Equal(t, "t-1", sel(), "no attempt left: sync the current target")

	t.Setenv(config.OSUpdatesEnv, "")
	require.Equal(t, "t-2", sel(), "OS updates off")
}

func TestDeployMissingCommit(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	e.sr.commits[hashTo] = false
	require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), e.u), ErrOSDeployFailed)
	require.Zero(t, e.sr.deploys)
}

func TestDeploySkipped(t *testing.T) {
	ctx := context.Background()
	t.Run("apps-only update", func(t *testing.T) {
		e := newDeployEnv(t, "")
		require.False(t, e.u.IsOSUpdate())
		require.NoError(t, (&Deploy{}).Execute(ctx, e.u))
		require.NoError(t, (&Finalize{}).Execute(ctx, e.u))
		require.Zero(t, e.sr.deploys)
		require.Empty(t, e.bl.calls)
	})
	t.Run("OS updates off", func(t *testing.T) {
		e := newDeployEnv(t, hashTo)
		t.Setenv(config.OSUpdatesEnv, "")
		require.False(t, e.u.IsOSUpdate())
		require.NoError(t, (&Deploy{}).Execute(ctx, e.u))
		require.Zero(t, e.sr.deploys)
	})
}

func TestOSUpdateInFlight(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	require.False(t, e.u.osUpdateInFlight(), "phase none")
	require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), e.u), ErrRebootRequired)
	require.True(t, e.u.osUpdateInFlight(), "deployed")
	e.u.UpdateRunner = &fakeRunner{id: "other"}
	require.False(t, e.u.osUpdateInFlight(), "another update")
}

func TestFromTargetByBootedHash(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	u := e.u
	u.Targets = target.Targets{
		{ID: "t-1", Version: 1, OSTreeHash: hashFrom},
		{ID: "t-2", Version: 2, OSTreeHash: hashTo},
	}
	// The last update was t-2, but the device booted t-1's OS, as after a
	// manual rollback.
	u.FromTarget = u.Targets[1]
	u.BootedHash = hashFrom
	u.fromTargetByBootedHash("u1")
	require.Equal(t, "t-1", u.FromTarget.ID)

	// With OS updates off, the last update's target stays current.
	t.Setenv(config.OSUpdatesEnv, "")
	u.FromTarget = u.Targets[1]
	u.fromTargetByBootedHash("u1")
	require.Equal(t, "t-2", u.FromTarget.ID)
}

// TestFromTargetUnfinishedOSUpdate: the device booted t-2's OS, but t-2's
// apps failed, so t-1 stays current and syncing it rolls the OS back.
func TestFromTargetUnfinishedOSUpdate(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	u := e.u
	u.Targets = target.Targets{
		{ID: "t-1", Version: 1, OSTreeHash: hashFrom},
		{ID: "t-2", Version: 2, OSTreeHash: hashTo},
	}
	require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), u), ErrRebootRequired)
	e.sr.reboot(hashTo)
	e.restart(t)
	require.NoError(t, (&Finalize{}).Execute(context.Background(), u))
	require.Equal(t, osupdate.PhaseBooted, e.phase(t))
	u.BootedHash = hashTo

	t.Run("after an update", func(t *testing.T) {
		u.FromTarget = u.Targets[0]
		u.fromTargetByBootedHash("u0")
		require.Equal(t, "t-1", u.FromTarget.ID)
		require.Equal(t, "t-1", u.getSyncTarget().ID)
	})
	t.Run("before the first update", func(t *testing.T) {
		// No update completed: the current target has the flashed OS.
		require.NoError(t, u.getAndSetCurrentTarget())
		require.Equal(t, "t-1", u.FromTarget.ID)
	})
	t.Run("once it completes", func(t *testing.T) {
		u.FromTarget = u.Targets[1]
		u.fromTargetByBootedHash("u1")
		require.Equal(t, "t-2", u.FromTarget.ID)
	})
}

func TestTargetNotInSyncWithOtherOS(t *testing.T) {
	e := newDeployEnv(t, hashTo)
	e.u.BootedHash = hashFrom
	inSync, err := e.u.isTargetInSync(context.Background())
	require.NoError(t, err)
	require.False(t, inSync)
}
