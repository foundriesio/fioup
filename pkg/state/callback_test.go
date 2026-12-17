// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
			u.FromTarget = target.Target{ID: tt.from}
			u.ToTarget = target.Target{ID: tt.to}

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
