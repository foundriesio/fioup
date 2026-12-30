// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package osupdate

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foundriesio/fioup/pkg/ostree"
	"github.com/stretchr/testify/require"
)

var (
	hashA = strings.Repeat("a", 64)
	hashB = strings.Repeat("b", 64)
	hashC = strings.Repeat("c", 64)
)

func newDB(t *testing.T) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "sql.db")
	require.NoError(t, CreateTable(db))
	// Creating it again is a no-op.
	require.NoError(t, CreateTable(db))
	return db
}

func TestRecordRoundTrip(t *testing.T) {
	db := newDB(t)
	r := New(db, "u1", "t-2", 2, hashA, hashB)
	require.NoError(t, r.Insert())
	require.True(t, r.IsOSUpdate())

	got, err := Get(db, "u1")
	require.NoError(t, err)
	require.Equal(t, "t-2", got.TargetID)
	require.Equal(t, 2, got.Version)
	require.Equal(t, hashA, got.FromHash)
	require.Equal(t, hashB, got.ToHash)
	require.Equal(t, PhaseNone, got.Phase)
	require.False(t, got.Bad)

	got.Phase, got.BootID, got.Bad, got.Details = PhaseDeployed, "boot-1", true, "rolled back"
	require.NoError(t, got.Save())
	got, err = Get(db, "u1")
	require.NoError(t, err)
	require.Equal(t, PhaseDeployed, got.Phase)
	require.Equal(t, "boot-1", got.BootID)
	require.True(t, got.Bad)
	require.Equal(t, "rolled back", got.Details)

	// Inserting the same update again keeps the saved phase.
	require.NoError(t, New(db, "u1", "t-2", 2, hashA, hashB).Insert())
	got, err = Get(db, "u1")
	require.NoError(t, err)
	require.Equal(t, PhaseDeployed, got.Phase)

	_, err = Get(db, "missing")
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, New(db, "missing", "t", 1, hashA, hashA).Save(), ErrNotFound)
}

func TestQueries(t *testing.T) {
	db := newDB(t)
	_, err := Current(db)
	require.ErrorIs(t, err, ErrNotFound)

	insert := func(id, target string, to string, phase Phase, bad bool) {
		r := New(db, id, target, 1, hashA, to)
		require.NoError(t, r.Insert())
		r.Phase, r.Bad = phase, bad
		require.NoError(t, r.Save())
	}
	insert("u1", "t-1", hashA, PhaseNone, false)
	insert("u2", "t-2", hashB, PhaseRolledBack, true)
	_, err = Current(db)
	require.ErrorIs(t, err, ErrNotFound, "no update in deploying, deployed or booted")

	insert("u3", "t-3", hashB, PhaseBooted, false)
	insert("u4", "t-4", hashB, PhaseDeployed, false)
	cur, err := Current(db)
	require.NoError(t, err)
	require.Equal(t, "u4", cur.UpdateID)

	first, err := First(db)
	require.NoError(t, err)
	require.Equal(t, "u1", first.UpdateID)

	byHash, err := ByHash(db, hashB)
	require.NoError(t, err)
	require.Equal(t, "u4", byHash.UpdateID)
	_, err = ByHash(db, strings.Repeat("c", 64))
	require.ErrorIs(t, err, ErrNotFound)

	for target, want := range map[string]bool{"t-1": false, "t-2": true, "t-9": false} {
		bad, err := IsBad(db, target)
		require.NoError(t, err)
		require.Equal(t, want, bad, target)
	}
}

func TestCountFailed(t *testing.T) {
	db := newDB(t)
	count := func(want int) {
		t.Helper()
		got, err := CountFailed(db, "t-2")
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	insert := func(id, target string, phase Phase) {
		r := New(db, id, target, 2, hashA, hashB)
		require.NoError(t, r.Insert())
		r.Phase = phase
		require.NoError(t, r.Save())
	}
	count(0)
	insert("u1", "t-2", PhaseFailed)
	insert("u2", "t-2", PhaseFailed)
	insert("u3", "t-3", PhaseFailed)
	insert("u4", "t-2", PhaseCanceled)
	count(2)
	insert("u5", "t-3", PhaseBooted)
	count(2)
	insert("u6", "t-2", PhaseBooted)
	count(0)
	insert("u7", "t-2", PhaseFailed)
	count(1)
}

func TestReconcileTable(t *testing.T) {
	const saved, same, other = "boot-1", "boot-1", "boot-2"
	for _, tc := range []struct {
		name    string
		phase   Phase
		pending string
		booted  string
		bootID  string
		want    Phase
	}{
		{"deploy never ran", PhaseDeploying, "", hashA, same, PhaseNone},
		{"other deployment pending", PhaseDeploying, hashC, hashA, same, PhaseNone},
		{"deploy done, phase not written", PhaseDeploying, hashB, hashA, same, PhaseDeploying},
		{"power cut during deploy", PhaseDeploying, "", hashA, other, PhaseNone},
		{"power cut after deploy, booted it", PhaseDeploying, "", hashB, other, PhaseDeploying},
		{"power cut after deploy, rolled back", PhaseDeploying, hashB, hashA, other, PhaseDeploying},
		{"reboot pending", PhaseDeployed, hashB, hashA, same, PhaseDeployed},
		{"undeployed by hand", PhaseDeployed, "", hashA, same, PhaseCanceled},
		{"rebooted", PhaseDeployed, "", hashB, other, PhaseDeployed},
		{"booted is final here", PhaseBooted, "", hashB, other, PhaseBooted},
		{"none is left alone", PhaseNone, hashB, hashA, same, PhaseNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Record{FromHash: hashA, ToHash: hashB, Phase: tc.phase, BootID: saved}
			changed := reconcile(r, tc.pending, tc.booted, tc.bootID)
			require.Equal(t, tc.want, r.Phase)
			require.Equal(t, tc.want != tc.phase, changed)
		})
	}
}

type fakeSysroot struct {
	ostree.Sysroot
	pending *ostree.Deployment
	booted  string
	bootID  string
	err     error
}

func (f *fakeSysroot) Pending(context.Context) (*ostree.Deployment, error) {
	return f.pending, f.err
}

func (f *fakeSysroot) Booted(context.Context) (ostree.Deployment, error) {
	return ostree.Deployment{Hash: f.booted, Booted: true}, f.err
}

func (f *fakeSysroot) BootID() (string, error) { return f.bootID, nil }

func TestReconcile(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	sr := &fakeSysroot{bootID: "boot-1"}

	r, err := Reconcile(ctx, db, sr)
	require.NoError(t, err)
	require.Nil(t, r, "no current record")

	rec := New(db, "u1", "t-2", 2, hashA, hashB)
	require.NoError(t, rec.Insert())
	rec.Phase, rec.BootID = PhaseDeploying, "boot-1"
	require.NoError(t, rec.Save())

	// The deploy finished before the crash, what follows it did not.
	sr.pending = &ostree.Deployment{Hash: hashB}
	r, err = Reconcile(ctx, db, sr)
	require.NoError(t, err)
	require.Equal(t, PhaseDeploying, r.Phase)

	// Undeployed by hand: canceled, and no longer current.
	r.Phase = PhaseDeployed
	require.NoError(t, r.Save())
	sr.pending = nil
	r, err = Reconcile(ctx, db, sr)
	require.NoError(t, err)
	require.Equal(t, PhaseCanceled, r.Phase)
	r, err = Reconcile(ctx, db, sr)
	require.NoError(t, err)
	require.Nil(t, r)

	// A sysroot error is returned, and the phase is kept.
	rec.Phase = PhaseDeployed
	require.NoError(t, rec.Save())
	sr.err = errors.New("ostree failed")
	_, err = Reconcile(ctx, db, sr)
	require.Error(t, err)
	got, err := Get(db, "u1")
	require.NoError(t, err)
	require.Equal(t, PhaseDeployed, got.Phase)
}
