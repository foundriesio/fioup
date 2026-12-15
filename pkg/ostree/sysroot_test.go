// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package ostree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// Output of `ostree admin status` after deploying hashB while booted in hashA.
var pendingStatus = "  lmp " + hashB + ".0 (pending)\n" +
	"    origin refspec: " + hashB + "\n" +
	"* lmp " + hashA + ".1\n" +
	"    Version: 4.0.20\n" +
	"    origin refspec: " + hashA + "\n"

func fakeSysroot(t *testing.T, status string, testMode bool) *sysroot {
	t.Helper()
	return &sysroot{
		path:     t.TempDir(),
		testMode: testMode,
		runStatus: func(context.Context, string) ([]byte, error) {
			return []byte(status), nil
		},
	}
}

func TestParseAdminStatus(t *testing.T) {
	status := pendingStatus + "  lmp " + hashA + ".0 (rollback)\n" +
		"    Unlocked: development\n" +
		"  lmp " + hashB + ".2 (finalization locked)\n"
	deployments, err := parseAdminStatus([]byte(status))
	if err != nil {
		t.Fatal(err)
	}
	want := []Deployment{
		{OS: "lmp", Hash: hashB, Serial: 0, Index: 0},
		{OS: "lmp", Hash: hashA, Serial: 1, Index: 1, Booted: true},
		{OS: "lmp", Hash: hashA, Serial: 0, Index: 2},
		{OS: "lmp", Hash: hashB, Serial: 2, Index: 3},
	}
	if len(deployments) != len(want) {
		t.Fatalf("got %+v, want %+v", deployments, want)
	}
	for i := range want {
		if deployments[i] != want[i] {
			t.Errorf("deployment %d: got %+v, want %+v", i, deployments[i], want[i])
		}
	}
	if d, err := parseAdminStatus([]byte("No deployments.\n")); err != nil || d != nil {
		t.Errorf("no deployments: got %+v, %v", d, err)
	}
}

func TestBootedAndPending(t *testing.T) {
	ctx := context.Background()
	s := fakeSysroot(t, pendingStatus, false)
	booted, err := s.Booted(ctx)
	if err != nil || booted.Hash != hashA || booted.Serial != 1 {
		t.Errorf("booted: got %+v, %v", booted, err)
	}
	pending, err := s.Pending(ctx)
	if err != nil || pending == nil || pending.Hash != hashB {
		t.Errorf("pending: got %+v, %v", pending, err)
	}

	// After the reboot into hashB, nothing is pending.
	s = fakeSysroot(t, "* lmp "+hashB+".0\n  lmp "+hashA+".1 (rollback)\n", false)
	if pending, err := s.Pending(ctx); err != nil || pending != nil {
		t.Errorf("pending after reboot: got %+v, %v", pending, err)
	}

	// A sysroot that is not the booted one.
	s = fakeSysroot(t, "  lmp "+hashA+".0\n", false)
	if _, err := s.Booted(ctx); err != ErrNotBooted {
		t.Errorf("not booted: got %v, want ErrNotBooted", err)
	}
}

func TestTestModeBooted(t *testing.T) {
	ctx := context.Background()
	// ostree marks nothing booted in a sysroot it is not booted from.
	s := fakeSysroot(t, strings.ReplaceAll(pendingStatus, "* lmp", "  lmp"), true)

	// No fioup-booted file: the first deployment is the booted one.
	if booted, err := s.Booted(ctx); err != nil || booted.Hash != hashB {
		t.Errorf("default: got %+v, %v", booted, err)
	}
	if pending, err := s.Pending(ctx); err != nil || pending != nil {
		t.Errorf("default pending: got %+v, %v", pending, err)
	}

	// fioup-booted selects the booted deployment, as after a rollback.
	if err := os.WriteFile(filepath.Join(s.path, BootedHashFile), []byte(hashA+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if booted, err := s.Booted(ctx); err != nil || booted.Hash != hashA || booted.Index != 1 {
		t.Errorf("fioup-booted: got %+v, %v", booted, err)
	}
	if pending, err := s.Pending(ctx); err != nil || pending == nil || pending.Hash != hashB {
		t.Errorf("fioup-booted pending: got %+v, %v", pending, err)
	}
}

func TestHasCommit(t *testing.T) {
	s := fakeSysroot(t, "", false)
	repo := filepath.Join(s.path, "ostree", "repo")
	for _, d := range []string{filepath.Join(repo, "objects", hashA[:2]), filepath.Join(repo, "state")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		if got, err := s.HasCommit(hashA); err != nil || got != want {
			t.Errorf("HasCommit = %v, %v; want %v", got, err, want)
		}
	}
	check(false)
	commit := filepath.Join(repo, "objects", hashA[:2], hashA[2:]+".commit")
	if err := os.WriteFile(commit, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	check(true)
	partial := filepath.Join(repo, "state", hashA+".commitpartial")
	if err := os.WriteFile(partial, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := s.HasCommit("../etc"); err == nil {
		t.Error("HasCommit accepted an invalid hash")
	}
}

func TestBootID(t *testing.T) {
	saved := bootIDPath
	t.Cleanup(func() { bootIDPath = saved })
	bootIDPath = filepath.Join(t.TempDir(), "boot_id")
	if err := os.WriteFile(bootIDPath, []byte("kernel-id\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := fakeSysroot(t, "", true)
	if id, err := s.BootID(); err != nil || id != "kernel-id" {
		t.Errorf("no fioup-boot-id: got %q, %v", id, err)
	}
	if err := os.WriteFile(filepath.Join(s.path, BootIDFile), []byte("test-id\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if id, err := s.BootID(); err != nil || id != "test-id" {
		t.Errorf("test mode: got %q, %v", id, err)
	}
	s.testMode = false
	if id, err := s.BootID(); err != nil || id != "kernel-id" {
		t.Errorf("not test mode: got %q, %v", id, err)
	}
}
