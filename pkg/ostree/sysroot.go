// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

// Package ostree reads the state of an OSTree sysroot: its deployments, which
// one is booted, which one boots next, and which commits its repo holds.
package ostree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/foundriesio/fioup/pkg/config"
)

type (
	// Deployment is one deployment of a sysroot.
	Deployment struct {
		OS     string `json:"os"`
		Hash   string `json:"hash"`
		Serial int    `json:"serial"`
		// Index is the boot order; 0 is the deployment that boots next.
		Index  int  `json:"index"`
		Booted bool `json:"booted"`
	}

	// Sysroot is an OSTree sysroot.
	Sysroot interface {
		// Path returns the sysroot path.
		Path() string
		// Deployments returns the deployments in boot order.
		Deployments(ctx context.Context) ([]Deployment, error)
		// Booted returns the booted deployment, or ErrNotBooted.
		Booted(ctx context.Context) (Deployment, error)
		// Pending returns the deployment that boots next, or nil if it is the
		// booted one.
		Pending(ctx context.Context) (*Deployment, error)
		// HasCommit reports whether the repo holds the whole commit: its
		// commit object is present and it is not marked partial.
		HasCommit(hash string) (bool, error)
		// BootID returns the ID of the current boot; it changes on every boot.
		BootID() (string, error)

		// RepoPath returns the path of the sysroot's repo.
		RepoPath() string
		// Pull fetches a commit into the repo, from the first remote that works.
		Pull(ctx context.Context, hash string, remotes []Remote, progress func(PullProgress)) error
		// UpdateSize estimates the storage a pull from one commit to another needs.
		UpdateSize(ctx context.Context, from, to string, remotes []Remote) (UpdateSize, error)
		// SetRef points a ref at a commit, which keeps it from being pruned.
		SetRef(ctx context.Context, name, hash string) error
		// DeleteRef removes a ref; a missing ref is not an error.
		DeleteRef(ctx context.Context, name string) error

		// Deploy deploys a commit to boot next.
		Deploy(ctx context.Context, hash string) error
		// Undeploy removes the commit's deployments that are not booted.
		Undeploy(ctx context.Context, hash string) error
		// DeploymentDir returns the directory of a commit's deployment.
		DeploymentDir(ctx context.Context, hash string) (string, error)
		// ReadFile returns a file of a commit in the repo; a missing file
		// gives an error that wraps fs.ErrNotExist.
		ReadFile(ctx context.Context, hash, path string) ([]byte, error)
	}

	sysroot struct {
		path     string
		os       string
		testMode bool
		// runStatus returns the output of `ostree admin status` for path.
		runStatus func(ctx context.Context, path string) ([]byte, error)
	}
)

// BootedHashFile is the file, relative to the sysroot, that holds the booted
// commit in test mode. Tests write it to simulate a reboot into a deployment,
// or a rollback.
const BootedHashFile = "fioup-booted"

// BootIDFile is the file, relative to the sysroot, that holds the boot ID in
// test mode, if it exists. Tests change it to simulate a reboot, as
// test/fixtures/ostree-simulate-reboot.sh does when set as the reboot command.
const BootIDFile = "fioup-boot-id"

// bootIDPath is the kernel's ID of the current boot.
var bootIDPath = "/proc/sys/kernel/random/boot_id"

var (
	ErrNotBooted = errors.New("not booted from an OSTree deployment")

	hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// New returns the sysroot at path, for the OS named osName, or for the booted
// deployment's OS if osName is "". In test mode (pacman.booted = "0") the
// booted deployment is the one whose commit is in <path>/fioup-booted, or the
// first deployment if that file does not exist.
func New(path, osName string, testMode bool) Sysroot {
	return &sysroot{path: path, os: osName, testMode: testMode, runStatus: runAdminStatus}
}

// NewFromConfig returns the sysroot fioup is configured to manage, or nil if
// OSTree is not enabled (see config.OSTreeEnabled).
func NewFromConfig(cfg *config.Config) Sysroot {
	if !cfg.OSTreeEnabled() {
		return nil
	}
	return New(cfg.GetSysrootPath(), cfg.GetOSName(), cfg.OSTreeTestMode())
}

func (s *sysroot) Path() string { return s.path }

func (s *sysroot) Deployments(ctx context.Context) ([]Deployment, error) {
	out, err := s.runStatus(ctx, s.path)
	if err != nil {
		return nil, err
	}
	deployments, err := parseAdminStatus(out)
	if err != nil {
		return nil, err
	}
	if s.testMode {
		markTestBooted(deployments, s.testBootedHash())
	}
	return deployments, nil
}

func (s *sysroot) Booted(ctx context.Context) (Deployment, error) {
	deployments, err := s.Deployments(ctx)
	if err != nil {
		return Deployment{}, err
	}
	for _, d := range deployments {
		if d.Booted {
			return d, nil
		}
	}
	return Deployment{}, ErrNotBooted
}

func (s *sysroot) Pending(ctx context.Context) (*Deployment, error) {
	deployments, err := s.Deployments(ctx)
	if err != nil {
		return nil, err
	}
	if len(deployments) == 0 || deployments[0].Booted {
		return nil, nil
	}
	next := deployments[0]
	return &next, nil
}

func (s *sysroot) HasCommit(hash string) (bool, error) {
	if !hashRe.MatchString(hash) {
		return false, fmt.Errorf("invalid commit hash %q", hash)
	}
	repo := filepath.Join(s.path, "ostree", "repo")
	if _, err := os.Stat(filepath.Join(repo, "objects", hash[:2], hash[2:]+".commit")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if _, err := os.Stat(filepath.Join(repo, "state", hash+".commitpartial")); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}

func (s *sysroot) BootID() (string, error) {
	path := bootIDPath
	if s.testMode {
		if p := filepath.Join(s.path, BootIDFile); fileExists(p) {
			path = p
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("failed to read the boot ID: %w", err)
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return "", fmt.Errorf("empty boot ID in %s", path)
	}
	return id, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// testBootedHash returns the commit in <sysroot>/fioup-booted, or "".
func (s *sysroot) testBootedHash() string {
	b, err := os.ReadFile(filepath.Join(s.path, BootedHashFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// markTestBooted marks as booted the first deployment of hash, or the first
// deployment if hash is "". ostree marks nothing booted in a sysroot that is
// not the booted one.
func markTestBooted(deployments []Deployment, hash string) {
	for i := range deployments {
		deployments[i].Booted = false
	}
	for i := range deployments {
		if hash == "" || deployments[i].Hash == hash {
			deployments[i].Booted = true
			return
		}
	}
}

func runAdminStatus(ctx context.Context, path string) ([]byte, error) {
	args := []string{"admin", "status"}
	if path != "" && path != config.DefaultSysroot {
		args = append(args, "--sysroot="+path)
	}
	cmd := exec.CommandContext(ctx, "ostree", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ostree %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
