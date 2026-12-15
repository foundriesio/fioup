// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
	"github.com/foundriesio/fioup/pkg/target"
	"github.com/stretchr/testify/require"
)

type fakeRunner struct {
	update.Runner
	id string
}

func (f *fakeRunner) Status() update.Update { return update.Update{ID: f.id} }

func newOSTreeContext(t *testing.T) *UpdateContext {
	t.Helper()
	dir := t.TempDir()
	sota := `[tls]
server = "https://updates.example.com"
[pacman]
reset_apps_root = "` + dir + `"
compose_apps_root = "` + dir + `"
[storage]
path = "` + dir + `"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sota.toml"), []byte(sota), 0644))
	cfg, err := config.NewConfig([]string{filepath.Join(dir, "sota.toml")})
	require.NoError(t, err)
	require.NoError(t, osupdate.CreateTable(cfg.GetDBPath()))
	return &UpdateContext{Config: cfg, Sysroot: ostree.New(dir, true)}
}

func TestInit_OSUpdateRecord(t *testing.T) {
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)

	u := newOSTreeContext(t)
	u.BootedHash = hashA
	u.UpdateRunner = &fakeRunner{id: "u1"}
	u.ToTarget = target.Target{ID: "t-2", Version: 2, OSTreeHash: hashB}
	require.NoError(t, u.initOSUpdate())
	require.Equal(t, "u1", u.OSUpdate.UpdateID)
	require.Equal(t, hashA, u.OSUpdate.FromHash)
	require.Equal(t, hashB, u.OSUpdate.ToHash)
	require.Equal(t, osupdate.PhaseNone, u.OSUpdate.Phase)
	require.True(t, u.OSUpdate.IsOSUpdate())

	// A resumed Init keeps the saved record.
	u.OSUpdate.Phase = osupdate.PhaseDeploying
	require.NoError(t, u.OSUpdate.Save())
	u.OSUpdate = nil
	require.NoError(t, u.initOSUpdate())
	require.Equal(t, osupdate.PhaseDeploying, u.OSUpdate.Phase)

	// A target without an OSTree commit is an apps-only update.
	u.UpdateRunner = &fakeRunner{id: "u2"}
	u.ToTarget = target.Target{ID: "t-3", Version: 3}
	require.NoError(t, u.initOSUpdate())
	require.Equal(t, hashA, u.OSUpdate.ToHash)
	require.False(t, u.OSUpdate.IsOSUpdate())

	// No record without OSTree.
	u = &UpdateContext{UpdateRunner: &fakeRunner{id: "u3"}}
	require.NoError(t, u.initOSUpdate())
	require.Nil(t, u.OSUpdate)
}
