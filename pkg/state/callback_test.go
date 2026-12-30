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
	"time"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/db"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/target"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCallbackTestContext(t *testing.T, prog string) *UpdateContext {
	dir := t.TempDir()
	sota := `[tls]
server = "https://updates.example.com"
[provision]
primary_ecu_hardware_id = "amd64-linux"
[pacman]
tags = "main"
reset_apps_root = "` + dir + `"
compose_apps_root = "` + dir + `"
`
	if prog != "" {
		sota += `callback_program = "` + prog + `"` + "\n"
	}
	sota += `[storage]
path = "` + dir + `"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sota.toml"), []byte(sota), 0644))
	cfg, err := config.NewConfig([]string{filepath.Join(dir, "sota.toml")})
	require.NoError(t, err)
	return &UpdateContext{Config: cfg}
}

// completeEmptyUpdate makes the target the current one, with an update that has no apps.
func completeEmptyUpdate(t *testing.T, u *UpdateContext, targetID string) {
	t.Helper()
	ctx := context.Background()
	r, err := update.NewUpdate(u.Config.ComposeConfig(), targetID)
	require.NoError(t, err)
	require.NoError(t, r.Init(ctx, nil, update.WithInitAllowEmptyAppList(true)))
	require.NoError(t, r.Fetch(ctx))
	require.NoError(t, r.Install(ctx))
	require.NoError(t, r.Start(ctx))
	require.NoError(t, r.Complete(ctx))
}

func writeCallbackScript(t *testing.T, header, body string) (prog, out string) {
	dir := t.TempDir()
	prog = filepath.Join(dir, "callback.sh")
	out = filepath.Join(dir, "out")
	script := header + `echo "$MESSAGE|$CURRENT_TARGET_NAME|$INSTALL_TARGET_NAME|$RESULT" >> ` + out + "\n" + body
	require.NoError(t, os.WriteFile(prog, []byte(script), 0755))
	return prog, out
}

func TestRunCallback(t *testing.T) {
	tests := []struct {
		name   string
		header string
		body   string
		msg    CallbackMessage
		result string
		from   string
		to     string
		want   string
	}{
		{
			name:   "install-pre",
			header: "#!/bin/sh\n",
			msg:    CallbackInstallPre,
			from:   "amd64-linux-1",
			to:     "amd64-linux-2",
			want:   "install-pre|amd64-linux-1|amd64-linux-2|",
		},
		{
			name:   "install-post with result",
			header: "#!/bin/sh\n",
			msg:    CallbackInstallPost,
			result: CallbackResultOK,
			to:     "amd64-linux-2",
			want:   "install-post||amd64-linux-2|OK",
		},
		{
			name: "no shebang runs with sh",
			msg:  CallbackDownloadPre,
			to:   "amd64-linux-2",
			want: "download-pre||amd64-linux-2|",
		},
		{
			name:   "no matching target",
			header: "#!/bin/sh\n",
			msg:    CallbackCheckPost,
			from:   "amd64-linux-1",
			to:     target.UnknownTarget.ID,
			result: CallbackResultFailed,
			want:   "check-for-update-post|amd64-linux-1||FAILED",
		},
		{
			name:   "non-zero exit is ignored",
			header: "#!/bin/sh\n",
			body:   "exit 3\n",
			msg:    CallbackInstallPre,
			want:   "install-pre|||",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prog, out := writeCallbackScript(t, tt.header, tt.body)
			u := newCallbackTestContext(t, prog)
			if tt.from != "" {
				completeEmptyUpdate(t, u, tt.from)
			}
			u.ToTarget = target.Target{ID: tt.to}
			if tt.to == target.UnknownTarget.ID {
				u.ToTarget = target.UnknownTarget
			}

			u.runCallback(context.Background(), tt.msg, tt.result)

			got, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Equal(t, tt.want, strings.TrimSpace(string(got)))
		})
	}
}

func TestRunCallback_NotConfiguredOrMissing(t *testing.T) {
	// Neither should fail or panic
	newCallbackTestContext(t, "").runCallback(context.Background(), CallbackInstallPre, "")
	newCallbackTestContext(t, filepath.Join(t.TempDir(), "missing")).
		runCallback(context.Background(), CallbackInstallPre, "")
}

func TestRunCallback_Cancelled(t *testing.T) {
	prog, out := writeCallbackScript(t, "#!/bin/sh\n", "sleep 30\n")
	u := newCallbackTestContext(t, prog)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	u.runCallback(ctx, CallbackInstallPre, "")

	_, err := os.Stat(out)
	assert.True(t, os.IsNotExist(err), "a cancelled context must not run the callback")
}

func TestRunCallback_CurrentTargetFollowsUpdates(t *testing.T) {
	sourced := filepath.Join(t.TempDir(), "sourced")
	prog, out := writeCallbackScript(t, "#!/bin/sh\n", `. "$CURRENT_TARGET" && echo "$TARGET_NAME" >> `+sourced+"\n")
	u := newCallbackTestContext(t, prog)
	// Check sets FromTarget once; the callback must not depend on it
	u.FromTarget = target.Target{ID: "amd64-linux-1", Version: 1}
	u.runCallback(context.Background(), CallbackCheckPre, "")
	completeEmptyUpdate(t, u, "amd64-linux-1")
	u.runCallback(context.Background(), CallbackInstallPre, "")
	completeEmptyUpdate(t, u, "amd64-linux-2")
	u.runCallback(context.Background(), CallbackInstallPost, CallbackResultOK)

	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "check-for-update-pre|||\ninstall-pre|amd64-linux-1||\ninstall-post|amd64-linux-2||OK\n", string(got))
	names, err := os.ReadFile(sourced)
	require.NoError(t, err, "a script must be able to source CURRENT_TARGET")
	assert.Equal(t, "unknown\namd64-linux-1\namd64-linux-2\n", string(names))
	file, err := os.ReadFile(filepath.Join(u.Config.GetStorageDir(), "current-target"))
	require.NoError(t, err)
	assert.Equal(t, "TARGET_NAME=\"amd64-linux-2\"\nCUSTOM_VERSION=\"2\"\nTAG=\"\"\n", string(file))
}

func TestWriteCurrentTarget(t *testing.T) {
	known := target.Target{ID: "lmp-2", Version: 2, Custom: &target.Custom{
		ContainersSHA: "c0", LmpManifestSHA: "a0", SubscriberOverridesSHA: "b0", Tags: []string{"main", "devel"}}}
	const knownFile = `TARGET_NAME="lmp-2"
CUSTOM_VERSION="2"
LMP_MANIFEST_SHA="a0"
META_SUBSCRIBER_OVERRIDES_SHA="b0"
CONTAINERS_SHA="c0"
TAG="main,devel"
`
	tests := []struct {
		name   string
		old    string
		target target.Target
		want   string
	}{
		{"new file", "", known, knownFile},
		{"other target", "TARGET_NAME=\"lmp-1\"\nTAG=\"main\"\n", known, knownFile},
		{"metadata added", "TARGET_NAME=\"lmp-2\"\n", known, knownFile},
		{"metadata not known, same target", knownFile, target.Target{ID: "lmp-2", Version: 2}, knownFile},
		{"metadata not known, other target", knownFile, target.Target{ID: "lmp-20", Version: 20},
			"TARGET_NAME=\"lmp-20\"\nCUSTOM_VERSION=\"20\"\nTAG=\"\"\n"},
		{"unknown target keeps aktualizr-lite's file", knownFile, target.UnknownTarget, knownFile},
		{"unknown target, no file", "", target.UnknownTarget,
			"TARGET_NAME=\"unknown\"\nCUSTOM_VERSION=\"\"\nTAG=\"\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "current-target")
			if tt.old != "" {
				require.NoError(t, os.WriteFile(path, []byte(tt.old), 0o644))
			}
			require.NoError(t, writeCurrentTarget(path, &tt.target))
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))
		})
	}
}

// Scripts source the file, so a value must not run as shell code.
func TestWriteCurrentTarget_Quoting(t *testing.T) {
	dir := t.TempDir()
	path, marker := filepath.Join(dir, "current-target"), filepath.Join(dir, "marker")
	name := "a\"$(touch " + marker + ")`touch " + marker + "`\\$HOME"
	require.NoError(t, writeCurrentTarget(path, &target.Target{ID: name, Version: 1}))
	out, err := exec.Command("/bin/sh", "-c", `. "$1" && printf %s "$TARGET_NAME"`, "sh", path).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, name, string(out))
	assert.NoFileExists(t, marker)
}

func TestRunCallback_OutputGoesToStderr(t *testing.T) {
	prog, _ := writeCallbackScript(t, "#!/bin/sh\n", "echo from-stdout\necho from-stderr >&2\n")
	u := newCallbackTestContext(t, prog)
	capture := func(f **os.File) func() string {
		saved := *f
		tmp, err := os.Create(filepath.Join(t.TempDir(), "output"))
		require.NoError(t, err)
		*f = tmp
		return func() string {
			*f = saved
			require.NoError(t, tmp.Close())
			b, err := os.ReadFile(tmp.Name())
			require.NoError(t, err)
			return string(b)
		}
	}
	stdout, stderr := capture(&os.Stdout), capture(&os.Stderr)
	u.runCallback(context.Background(), CallbackCheckPre, "")
	gotErr, gotOut := stderr(), stdout()
	assert.Empty(t, gotOut, "fioup check --format json prints JSON here")
	assert.Equal(t, "from-stdout\nfrom-stderr\n", gotErr)
}

type stateRunner struct {
	update.Runner
	state update.State
}

func (r *stateRunner) Status() update.Update { return update.Update{ID: "u1", State: r.state} }

// Canceling while the program holds a step back must not start the step, nor
// report one that failed.
func TestPreCallback_CanceledDuringHold(t *testing.T) {
	for _, tt := range []struct {
		name  string
		state update.State
		run   func(context.Context, *UpdateContext) error
	}{
		{"check", update.StateFetched, (&Check{UpdateTargets: true}).Execute},
		{"fetch", update.StateInitialized, (&Fetch{}).Execute},
		{"stop", update.StateFetched, (&Stop{}).Execute},
		{"start", update.StateInstalled, (&Start{}).Execute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			prog, out := writeCallbackScript(t, "#!/bin/sh\n", "exec sleep 30\n")
			u := newCallbackTestContext(t, prog)
			require.NoError(t, db.InitializeDatabase(u.Config.GetDBPath()))
			sender, err := events.NewEventSender(u.Config, nil)
			require.NoError(t, err)
			u.EventSender, u.UpdateRunner = sender, &stateRunner{state: tt.state}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				for ctx.Err() == nil {
					if _, err := os.Stat(out); err == nil {
						cancel()
					}
					time.Sleep(5 * time.Millisecond)
				}
			}()
			require.ErrorIs(t, tt.run(ctx, u), context.Canceled)

			evts, _, err := events.GetEvents(u.Config.GetDBPath())
			require.NoError(t, err)
			assert.Empty(t, evts)
		})
	}
}
