// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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

// realBootEnv is an OS update on a real sysroot in test mode, with the real
// bootloader code running the fake environment tools of
// test/fixtures/fake-bootenv.sh. The reboot is ostree-simulate-reboot.sh,
// which also updates the boot firmware as the bootloader does.
type realBootEnv struct {
	u        *UpdateContext
	runner   *simRunner
	root     string
	repo     string
	bootenv  string
	reboots  string
	fromHash string
	toHash   string
}

var bootenvTools = []string{"fw_printenv", "fw_setenv", "fiovb_printenv", "fiovb_setenv",
	"fioefi_printenv", "fioefi_setenv"}

func runCmd(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	require.NoError(t, err, "%s %s: %s", name, strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "test", "fixtures", name))
	require.NoError(t, err)
	return p
}

// commitOS commits a deployable tree, with the boot firmware version fw
// unless it is empty.
func commitOS(t *testing.T, repo, subject, fw string) string {
	t.Helper()
	tree := t.TempDir()
	files := map[string]string{
		"usr/etc/os-release":            "ID=lmp\nVERSION_ID=" + subject + "\n",
		"usr/lib/modules/6.1.0/vmlinuz": "kernel " + subject + "\n",
	}
	if fw != "" {
		files["usr/lib/firmware/version.txt"] = "bootfirmware_version=" + fw + "\n"
	}
	for f, content := range files {
		p := filepath.Join(tree, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	return runCmd(t, "ostree", "commit", "--repo="+repo, "--branch=lmp", "--subject="+subject, "--tree=dir="+tree)
}

// newRealBootEnv boots a commit with boot firmware fromFw and starts an
// update to one with toFw, with the apps installed, as Install leaves it.
func newRealBootEnv(t *testing.T, mode, fromFw, toFw string) *realBootEnv {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root to deploy")
	}
	if _, err := exec.LookPath("ostree"); err != nil {
		t.Skip("needs the ostree command")
	}

	// The fake tools come first in PATH; never run the real ones.
	bin := t.TempDir()
	runCmd(t, fixture(t, "fake-bootenv.sh"), "install", bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tool := range bootenvTools {
		p, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(bin, tool), p, "%s must be the fake one", tool)
	}
	e := &realBootEnv{root: t.TempDir(), bootenv: t.TempDir(), reboots: fixture(t, "ostree-simulate-reboot.sh")}
	t.Setenv("FIOUP_TEST_BOOTENV", e.bootenv)

	ctx := context.Background()
	e.repo = filepath.Join(e.root, "ostree", "repo")
	runCmd(t, "ostree", "admin", "init-fs", "--modern", e.root)
	runCmd(t, "ostree", "admin", "os-init", "--sysroot="+e.root, "lmp")
	t.Cleanup(func() {
		// Deployments are immutable; undeploy so TempDir can remove them.
		for range 3 {
			_ = exec.Command("ostree", "admin", "undeploy", "--sysroot="+e.root, "0").Run()
		}
	})
	sysroot := ostree.New(e.root, "lmp", true)
	e.fromHash = commitOS(t, e.repo, "from", fromFw)
	require.NoError(t, sysroot.Deploy(ctx, e.fromHash))
	require.NoError(t, os.WriteFile(filepath.Join(e.root, ostree.BootIDFile), []byte("boot-0\n"), 0o644))
	if fromFw != "" {
		e.set(t, "bootfirmware_version", fromFw)
	}
	e.toHash = commitOS(t, e.repo, "to", toFw)

	t.Setenv(config.OSUpdatesEnv, "1")
	u := newOSTreeContext(t, `type = "ostree+compose_apps"`, `booted = "0"`)
	require.NoError(t, db.InitializeDatabase(u.Config.GetDBPath()))
	sender, err := events.NewEventSender(u.Config, nil)
	require.NoError(t, err)
	e.runner = &simRunner{state: update.StateInstalled}
	u.Sysroot, u.UpdateRunner, u.EventSender = sysroot, e.runner, sender
	u.Bootloader = bootloader.New(bootloader.Options{Mode: mode, UpdateBlock: true})
	u.BootedHash = e.fromHash
	u.ToTarget = target.Target{ID: "t-2", Version: 2, OSTreeHash: e.toHash}
	require.NoError(t, u.initOSUpdate())
	e.u = u
	return e
}

func (e *realBootEnv) set(t *testing.T, name, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.bootenv, name), []byte(value+"\n"), 0o644))
}

// get returns a variable of the bootloader environment, or "" if it is not set.
func (e *realBootEnv) get(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.bootenv, name))
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(t, err)
	return strings.TrimSpace(string(b))
}

// reboot runs the simulated reboot, then reconciles as the next run of fioup
// does.
func (e *realBootEnv) reboot(t *testing.T, rollback bool) {
	t.Helper()
	args := []string{e.root}
	if rollback {
		args = append([]string{"--rollback"}, args...)
	}
	runCmd(t, e.reboots, args...)
	ctx := context.Background()
	booted, err := e.u.Sysroot.Booted(ctx)
	require.NoError(t, err)
	e.u.BootedHash = booted.Hash
	_, err = osupdate.Reconcile(ctx, e.u.Config.GetDBPath(), e.u.Sysroot)
	require.NoError(t, err)
	e.u.OSUpdate, err = osupdate.Get(e.u.Config.GetDBPath(), "u1")
	require.NoError(t, err)
}

func (e *realBootEnv) phase(t *testing.T) osupdate.Phase {
	t.Helper()
	r, err := osupdate.Get(e.u.Config.GetDBPath(), "u1")
	require.NoError(t, err)
	return r.Phase
}

func (e *realBootEnv) pending(t *testing.T) string {
	t.Helper()
	p, err := e.u.Sysroot.Pending(context.Background())
	require.NoError(t, err)
	if p == nil {
		return ""
	}
	return p.Hash
}

// TestRealBootFwUpdate updates the OS with a newer boot firmware in each
// rollback mode, through the reboot that updates the firmware.
func TestRealBootFwUpdate(t *testing.T) {
	for _, tc := range []struct {
		mode           string
		masked, bootFw bool
	}{
		{mode: bootloader.ModeUbootGeneric},
		{mode: bootloader.ModeUbootMasked, masked: true, bootFw: true},
		{mode: bootloader.ModeFioVB, masked: true, bootFw: true},
		{mode: bootloader.ModeFioEFI, masked: true, bootFw: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx := context.Background()
			e := newRealBootEnv(t, tc.mode, "1", "2")

			require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
			require.Equal(t, osupdate.PhaseDeployed, e.phase(t))
			require.Equal(t, e.toHash, e.pending(t))
			require.Equal(t, "0", e.get(t, "bootcount"))
			require.Equal(t, "0", e.get(t, "rollback"))
			if tc.masked {
				require.Equal(t, "1", e.get(t, "upgrade_available"))
			} else {
				require.Empty(t, e.get(t, "upgrade_available"))
			}
			if !tc.bootFw {
				require.Empty(t, e.get(t, "bootupgrade_available"), "no boot firmware update in %s", tc.mode)
				return
			}
			require.Equal(t, "1", e.get(t, "bootupgrade_available"))
			require.Equal(t, "1", e.get(t, "bootfirmware_version"), "the bootloader updates it, not fioup")
			if tc.mode == bootloader.ModeFioEFI {
				dir, err := e.u.Sysroot.DeploymentDir(ctx, e.toHash)
				require.NoError(t, err)
				require.Equal(t, dir, e.get(t, ".target_sysroot"))
			}

			e.reboot(t, false)
			require.Equal(t, e.toHash, e.u.BootedHash)
			require.NoError(t, (&Finalize{}).Execute(ctx, e.u))
			require.Equal(t, osupdate.PhaseBooted, e.phase(t))
			require.Equal(t, "2", e.get(t, "bootfirmware_version"))
			require.Equal(t, "0", e.get(t, "bootupgrade_available"))
			require.Equal(t, "0", e.get(t, "upgrade_available"), "the boot is confirmed")
		})
	}
}

// TestRealBootFwUnchanged deploys targets that need no boot firmware update.
func TestRealBootFwUnchanged(t *testing.T) {
	for name, toFw := range map[string]string{"same version": "1", "no version file": ""} {
		t.Run(name, func(t *testing.T) {
			e := newRealBootEnv(t, bootloader.ModeUbootMasked, "1", toFw)
			require.ErrorIs(t, (&Deploy{}).Execute(context.Background(), e.u), ErrRebootRequired)
			require.Equal(t, e.toHash, e.pending(t))
			require.Empty(t, e.get(t, "bootupgrade_available"))
		})
	}
}

// TestRealBootFwUpdateBlock waits for a pending boot firmware update before
// the next OS deploy, unless the update block is off.
func TestRealBootFwUpdateBlock(t *testing.T) {
	ctx := context.Background()
	e := newRealBootEnv(t, bootloader.ModeUbootMasked, "1", "2")
	e.set(t, "bootupgrade_available", "1")

	require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrBootFwUpdatePending)
	require.Equal(t, osupdate.PhaseNone, e.phase(t))
	require.Empty(t, e.pending(t))
	require.False(t, e.runner.canceled, "the update goes on after the reboot")

	// The reboot updates the firmware of the booted OS; then the OS deploys.
	e.reboot(t, false)
	require.Equal(t, e.fromHash, e.u.BootedHash)
	require.Equal(t, "0", e.get(t, "bootupgrade_available"))
	require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
	require.Equal(t, e.toHash, e.pending(t))

	t.Run("block off", func(t *testing.T) {
		e := newRealBootEnv(t, bootloader.ModeUbootMasked, "1", "2")
		e.set(t, "bootupgrade_available", "1")
		e.u.Bootloader = bootloader.New(bootloader.Options{Mode: bootloader.ModeUbootMasked})
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		require.Equal(t, e.toHash, e.pending(t))
	})
}

// TestRealBootFwRollbackProtection rejects a target with an older boot
// firmware when rollback protection is on.
func TestRealBootFwRollbackProtection(t *testing.T) {
	ctx := context.Background()
	e := newRealBootEnv(t, bootloader.ModeUbootMasked, "2", "1")
	e.set(t, "rollback_protection", "1")

	err := (&Deploy{}).Execute(ctx, e.u)
	require.ErrorIs(t, err, ErrOSDeployFailed)
	require.ErrorIs(t, err, bootloader.ErrBootFwRejected)
	require.Equal(t, osupdate.PhaseFailed, e.phase(t))
	require.Empty(t, e.pending(t))
	require.Empty(t, e.get(t, "upgrade_available"), "the bootloader was never told of the update")
	require.True(t, e.u.isBadTarget("t-2"))

	t.Run("newer", func(t *testing.T) {
		e := newRealBootEnv(t, bootloader.ModeUbootMasked, "2", "3")
		e.set(t, "rollback_protection", "1")
		require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)
		require.Equal(t, e.toHash, e.pending(t))
	})
}

// TestRealOSRollback rolls the OS back at the reboot: the boot firmware
// stays as it was.
func TestRealOSRollback(t *testing.T) {
	ctx := context.Background()
	e := newRealBootEnv(t, bootloader.ModeUbootMasked, "1", "2")
	require.ErrorIs(t, (&Deploy{}).Execute(ctx, e.u), ErrRebootRequired)

	e.reboot(t, true)
	require.Equal(t, e.fromHash, e.u.BootedHash)
	require.ErrorIs(t, (&Finalize{}).Execute(ctx, e.u), ErrOSRolledBack)
	require.Equal(t, osupdate.PhaseRolledBack, e.phase(t))
	require.Empty(t, e.pending(t), "the bad deployment is gone")
	require.Equal(t, "1", e.get(t, "bootfirmware_version"))
	require.True(t, e.runner.canceled)
	require.True(t, e.u.isBadTarget("t-2"))
}
