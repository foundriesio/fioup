// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foundriesio/fioup/internal/db"
	"github.com/foundriesio/fioup/internal/osupdate"
	cfg "github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/target"
	"github.com/stretchr/testify/require"
)

// setOSUpdatesConfig sets the command's config to an OSTree device in test
// mode, with OS updates on.
func setOSUpdatesConfig(t *testing.T) {
	t.Helper()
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
}

func TestOSChange(t *testing.T) {
	setOSUpdatesConfig(t)
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	require.Equal(t, "aaaaaaaaaaaa -> bbbbbbbbbbbb", osChange(target.Target{OSTreeHash: a}, target.Target{OSTreeHash: b}))
	require.Equal(t, "unknown -> bbbbbbbbbbbb", osChange(target.Target{}, target.Target{OSTreeHash: b}))
	require.Empty(t, osChange(target.Target{OSTreeHash: a}, target.Target{OSTreeHash: a}), "same OS")
	require.Empty(t, osChange(target.Target{OSTreeHash: a}, target.Target{}), "no OS in the target")
	t.Setenv(cfg.OSUpdatesEnv, "")
	require.Empty(t, osChange(target.Target{OSTreeHash: a}, target.Target{OSTreeHash: b}), "OS updates off")
}

func TestRolledBack(t *testing.T) {
	setOSUpdatesConfig(t)
	bad, good := target.Target{ID: "t-2", Version: 2}, target.Target{ID: "t-3", Version: 3}
	require.False(t, rolledBack(bad), "no database yet")
	require.NoError(t, db.InitializeDatabase(config.GetDBPath()))
	r := osupdate.New(config.GetDBPath(), "u1", bad.ID, bad.Version, strings.Repeat("a", 64), strings.Repeat("b", 64))
	require.NoError(t, r.Insert())
	r.Phase, r.Bad = osupdate.PhaseRolledBack, true
	require.NoError(t, r.Save())
	require.True(t, rolledBack(bad))
	require.False(t, rolledBack(good))
	t.Setenv(cfg.OSUpdatesEnv, "")
	require.False(t, rolledBack(bad), "OS updates off")
}
