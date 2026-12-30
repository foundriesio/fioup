// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	cfg "github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/target"
	"github.com/stretchr/testify/require"
)

func TestOSChange(t *testing.T) {
	dir := t.TempDir()
	sota := `[tls]
server = "https://updates.example.com"
[pacman]
type = "ostree+compose_apps"
booted = "0"
reset_apps_root = "` + dir + `"
compose_apps_root = "` + dir + `"
[storage]
path = "` + dir + `"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sota.toml"), []byte(sota), 0o644))
	c, err := cfg.NewConfig([]string{dir})
	require.NoError(t, err)
	saved := config
	t.Cleanup(func() { config = saved })
	config = c
	t.Setenv(cfg.OSUpdatesEnv, "1")

	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	require.Equal(t, "aaaaaaaaaaaa -> bbbbbbbbbbbb", osChange(target.Target{OSTreeHash: a}, target.Target{OSTreeHash: b}))
	require.Equal(t, "unknown -> bbbbbbbbbbbb", osChange(target.Target{}, target.Target{OSTreeHash: b}))
	require.Empty(t, osChange(target.Target{OSTreeHash: a}, target.Target{OSTreeHash: a}), "same OS")
	require.Empty(t, osChange(target.Target{OSTreeHash: a}, target.Target{}), "no OS in the target")
	t.Setenv(cfg.OSUpdatesEnv, "")
	require.Empty(t, osChange(target.Target{OSTreeHash: a}, target.Target{OSTreeHash: b}), "OS updates off")
}
