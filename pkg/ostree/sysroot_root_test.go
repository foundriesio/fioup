// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package ostree

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitTree commits a minimal deployable tree to the sysroot's repo.
func commitTree(t *testing.T, repo, subject string) string {
	t.Helper()
	tree := t.TempDir()
	for _, f := range []string{"usr/etc/os-release", "usr/lib/modules/6.1.0/vmlinuz"} {
		p := filepath.Join(tree, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		content := "ID=lmp\nVERSION_ID=" + subject + "\n"
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return run(t, "ostree", "commit", "--repo="+repo, "--branch=lmp", "--subject="+subject, "--tree=dir="+tree)
}

// TestRealReadFile reads files of a commit, as rollback protection reads the
// target's boot firmware version before the deploy.
func TestRealReadFile(t *testing.T) {
	if _, err := exec.LookPath("ostree"); err != nil {
		t.Skip("needs the ostree command")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "ostree", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, "ostree", "init", "--repo="+repo, "--mode=bare-user-only")
	hash := commitTree(t, repo, "a")
	s := New(root, "", true)
	data, err := s.ReadFile(context.Background(), hash, "/usr/etc/os-release")
	if err != nil || !strings.Contains(string(data), "VERSION_ID=a") {
		t.Fatalf("got %q, %v", data, err)
	}
	if _, err := s.ReadFile(context.Background(), hash, "/usr/lib/firmware/version.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: got %v, want fs.ErrNotExist", err)
	}
}

// TestRealSysroot runs the real ostree on a sysroot that is not the booted
// one, as in test mode. Run it with `make test-root`.
func TestRealSysroot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to deploy")
	}
	if _, err := exec.LookPath("ostree"); err != nil {
		t.Skip("needs the ostree command")
	}
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "ostree", "repo")
	run(t, "ostree", "admin", "init-fs", "--modern", root)
	run(t, "ostree", "admin", "os-init", "--sysroot="+root, "lmp")
	s := New(root, "", true)

	if d, err := s.Deployments(ctx); err != nil || len(d) != 0 {
		t.Fatalf("empty sysroot: got %+v, %v", d, err)
	}

	t.Cleanup(func() {
		// Deployments are immutable; undeploy so TempDir can remove them.
		_ = exec.Command("ostree", "admin", "undeploy", "--sysroot="+root, "1").Run()
		_ = exec.Command("ostree", "admin", "undeploy", "--sysroot="+root, "0").Run()
	})
	hashA := commitTree(t, repo, "a")
	if err := s.Deploy(ctx, hashA); err != nil {
		t.Fatal(err)
	}
	// Booted in hashA, as on a device.
	if err := os.WriteFile(filepath.Join(root, BootedHashFile), []byte(hashA), 0o644); err != nil {
		t.Fatal(err)
	}
	hashB := commitTree(t, repo, "b")
	if err := s.Deploy(ctx, hashB); err != nil {
		t.Fatal(err)
	}

	deployments, err := s.Deployments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(deployments) != 2 || deployments[0].Hash != hashB || deployments[1].Hash != hashA ||
		deployments[0].OS != "lmp" {
		t.Fatalf("deployments: got %+v, want %s then %s", deployments, hashB, hashA)
	}

	if booted, err := s.Booted(ctx); err != nil || booted.Hash != hashA {
		t.Errorf("booted: got %+v, %v; want %s", booted, err, hashA)
	}
	if pending, err := s.Pending(ctx); err != nil || pending == nil || pending.Hash != hashB {
		t.Errorf("pending: got %+v, %v; want %s", pending, err, hashB)
	}
	for _, h := range []string{hashA, hashB} {
		if ok, err := s.HasCommit(h); err != nil || !ok {
			t.Errorf("HasCommit(%s) = %v, %v", h, ok, err)
		}
	}
	if ok, err := s.HasCommit(strings.Repeat("0", 64)); err != nil || ok {
		t.Errorf("HasCommit(missing) = %v, %v", ok, err)
	}

	checkUndeploy(t, ctx, s, hashA, hashB)
}

// checkUndeploy checks the deployment of hashB, pending while hashA is booted,
// then undeploys both: only hashB goes.
func checkUndeploy(t *testing.T, ctx context.Context, s Sysroot, hashA, hashB string) {
	t.Helper()
	dir, err := s.DeploymentDir(ctx, hashB)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "usr/etc/os-release")); err != nil || !strings.Contains(string(b), "VERSION_ID=b") {
		t.Errorf("deployment dir %s: %q, %v", dir, b, err)
	}

	// Undeploying the booted commit does nothing; the pending one goes.
	if err := s.Undeploy(ctx, hashA); err != nil {
		t.Fatal(err)
	}
	if err := s.Undeploy(ctx, hashB); err != nil {
		t.Fatal(err)
	}
	deployments, err := s.Deployments(ctx)
	if err != nil || len(deployments) != 1 || deployments[0].Hash != hashA {
		t.Errorf("after undeploy: got %+v, %v; want only %s", deployments, err, hashA)
	}
	if pending, err := s.Pending(ctx); err != nil || pending != nil {
		t.Errorf("pending after undeploy: got %+v, %v", pending, err)
	}
}

// TestRealPull pulls a commit from an archive repo into the sysroot's bare
// repo, checks it with ostree fsck, deploys it, and sets and deletes the ref.
func TestRealPull(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to write a bare repo")
	}
	if _, err := exec.LookPath("ostree"); err != nil {
		t.Skip("needs the ostree command")
	}
	ctx := context.Background()
	root := t.TempDir()
	run(t, "ostree", "admin", "init-fs", "--modern", root)
	run(t, "ostree", "admin", "os-init", "--sysroot="+root, "lmp")
	t.Cleanup(func() {
		_ = exec.Command("ostree", "admin", "undeploy", "--sysroot="+root, "0").Run()
	})
	src := filepath.Join(t.TempDir(), "src")
	run(t, "ostree", "init", "--mode=archive", "--repo="+src)
	hash := commitTree(t, src, "a")
	s := New(root, "", true)

	if ok, err := s.HasCommit(hash); err != nil || ok {
		t.Fatalf("HasCommit before the pull = %v, %v", ok, err)
	}
	remotes := []Remote{
		{URL: "file://" + filepath.Join(t.TempDir(), "missing")},
		{URL: "file://" + src},
	}
	var progress int
	if err := s.Pull(ctx, hash, remotes, func(PullProgress) { progress++ }); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.HasCommit(hash); err != nil || !ok {
		t.Fatalf("HasCommit after the pull = %v, %v", ok, err)
	}
	if progress == 0 {
		t.Error("no progress reported")
	}
	run(t, "ostree", "fsck", "--repo="+s.RepoPath())

	if err := s.SetRef(ctx, PendingRef, hash); err != nil {
		t.Fatal(err)
	}
	// Setting it again replaces it.
	if err := s.SetRef(ctx, PendingRef, hash); err != nil {
		t.Fatal(err)
	}
	if got := run(t, "ostree", "rev-parse", "--repo="+s.RepoPath(), PendingRef); got != hash {
		t.Errorf("ref: got %s, want %s", got, hash)
	}
	run(t, "ostree", "admin", "deploy", "--sysroot="+root, "--os=lmp", hash)
	for i := 0; i < 2; i++ {
		if err := s.DeleteRef(ctx, PendingRef); err != nil {
			t.Fatalf("DeleteRef %d: %v", i, err)
		}
	}
	if out := run(t, "ostree", "refs", "--repo="+s.RepoPath()); strings.Contains(out, PendingRef) {
		t.Errorf("ref left after DeleteRef: %s", out)
	}

	// Pulling a commit the remotes don't have fails.
	if err := s.Pull(ctx, strings.Repeat("0", 64), remotes, nil); err == nil {
		t.Error("pull of a missing commit succeeded")
	}
}

// TestRealSimulatedReboot deploys in test mode and "reboots" with the
// simulated reboot script that test setups use as their reboot command.
func TestRealSimulatedReboot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to deploy")
	}
	if _, err := exec.LookPath("ostree"); err != nil {
		t.Skip("needs the ostree command")
	}
	script, err := filepath.Abs("../../test/fixtures/ostree-simulate-reboot.sh")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "ostree", "repo")
	run(t, "ostree", "admin", "init-fs", "--modern", root)
	run(t, "ostree", "admin", "os-init", "--sysroot="+root, "lmp")
	t.Cleanup(func() {
		for range 3 {
			_ = exec.Command("ostree", "admin", "undeploy", "--sysroot="+root, "0").Run()
		}
	})
	s := New(root, "", true)
	bootedIs := func(want string) {
		t.Helper()
		if b, err := s.Booted(ctx); err != nil || b.Hash != want {
			t.Fatalf("booted: got %s, %v; want %s", b.Hash, err, want)
		}
	}

	hashA := commitTree(t, repo, "a")
	if err := s.Deploy(ctx, hashA); err != nil {
		t.Fatal(err)
	}
	bootedIs(hashA)
	bootID, err := s.BootID()
	if err != nil {
		t.Fatal(err)
	}

	// No fioup-booted file yet: the deploy pins the booted commit, so the
	// new deployment does not look booted before the reboot.
	hashB := commitTree(t, repo, "b")
	if err := s.Deploy(ctx, hashB); err != nil {
		t.Fatal(err)
	}
	bootedIs(hashA)
	if p, err := s.Pending(ctx); err != nil || p == nil || p.Hash != hashB {
		t.Fatalf("pending: got %+v, %v", p, err)
	}

	run(t, script, root)
	bootedIs(hashB)
	if p, err := s.Pending(ctx); err != nil || p != nil {
		t.Errorf("pending after the reboot: got %+v, %v", p, err)
	}
	newID, err := s.BootID()
	if err != nil || newID == bootID {
		t.Fatalf("boot ID after the reboot: %q, %v; was %q", newID, err, bootID)
	}

	// A rollback keeps the booted commit, with a new boot ID.
	hashC := commitTree(t, repo, "c")
	if err := s.Deploy(ctx, hashC); err != nil {
		t.Fatal(err)
	}
	run(t, script, "--rollback", root)
	bootedIs(hashB)
	if id, err := s.BootID(); err != nil || id == newID {
		t.Fatalf("boot ID after the rollback: %q, %v; was %q", id, err, newID)
	}
	if p, err := s.Pending(ctx); err != nil || p == nil || p.Hash != hashC {
		t.Errorf("pending after the rollback: got %+v, %v; want %s", p, err, hashC)
	}
}
