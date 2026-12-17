// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package ostree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"

	uploader "github.com/foundriesio/ostreeuploader/pkg/ostree"
)

type (
	// Remote is an OSTree repo to pull from: a base URL and the headers,
	// such as a bearer token, to send with every request. Client, if set,
	// makes the requests, such as one with the device's mTLS credentials.
	Remote struct {
		URL     string
		Headers map[string]string
		Client  *http.Client
	}

	PullProgress = uploader.PullProgress
	PullPhase    = uploader.PullPhase
	UpdateSize   = uploader.UpdateSize
)

// PullDone is the phase of the last progress of a successful pull.
const PullDone PullPhase = "done"

// ErrNoSpace is returned, wrapped, when a pull runs out of storage.
var ErrNoSpace = uploader.ErrInsufficientStorage

// PendingRef is the ref that keeps a pulled commit from being pruned until it
// is deployed.
const PendingRef = "fioup/pending"

// RepoPath returns the path of the sysroot's repo.
func (s *sysroot) RepoPath() string {
	return filepath.Join(s.path, "ostree", "repo")
}

func (s *sysroot) repo() *uploader.Repo {
	return uploader.OpenRepo(s.RepoPath())
}

// Pull fetches the commit and its objects into the sysroot's repo, from the
// first remote that works. A pull that stopped half way resumes: objects
// already in the repo are not fetched again.
func (s *sysroot) Pull(ctx context.Context, hash string, remotes []Remote, progress func(PullProgress)) error {
	if !hashRe.MatchString(hash) {
		return fmt.Errorf("invalid commit hash %q", hash)
	}
	if len(remotes) == 0 {
		return errors.New("no remote to pull the OS from")
	}
	from := ""
	if booted, err := s.Booted(ctx); err == nil {
		// A static delta from the booted commit is the cheapest pull.
		from = booted.Hash
	}
	var errs []error
	for _, r := range remotes {
		res, err := s.repo().Pull(ctx, uploader.PullOptions{
			Remote:   uploader.RemoteConfig{BaseURL: r.URL, Headers: r.Headers, Client: r.Client},
			Commit:   hash,
			From:     from,
			Progress: progress,
		})
		if err == nil {
			if progress != nil {
				progress(PullProgress{Phase: PullDone, Commit: hash, BytesDownloaded: res.BytesDownloaded,
					ObjectsDone: res.MetaFetched + res.ContentFetched, ObjectsTotal: res.MetaFetched + res.ContentFetched})
			}
			return nil
		}
		if ctx.Err() != nil || errors.Is(err, ErrNoSpace) {
			return err
		}
		slog.Warn("failed to pull the OS commit; trying the next remote", "remote", r.URL, "error", err)
		errs = append(errs, fmt.Errorf("%s: %w", r.URL, err))
	}
	return fmt.Errorf("failed to pull commit %s: %w", hash, errors.Join(errs...))
}

// UpdateSize estimates the storage needed to pull the commit, from the first
// remote that can tell. It subtracts the objects already in the repo.
func (s *sysroot) UpdateSize(ctx context.Context, from, to string, remotes []Remote) (UpdateSize, error) {
	var errs []error
	for _, r := range remotes {
		size, err := uploader.RemoteUpdateSize(ctx, uploader.RemoteConfig{BaseURL: r.URL, Headers: r.Headers, Client: r.Client},
			from, to, s.repo())
		if err == nil {
			return size, nil
		}
		if ctx.Err() != nil {
			return UpdateSize{}, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", r.URL, err))
	}
	return UpdateSize{}, fmt.Errorf("failed to get the OS update size: %w", errors.Join(errs...))
}

// SetRef points the ref at the commit, replacing any other target.
func (s *sysroot) SetRef(ctx context.Context, name, hash string) error {
	if !hashRe.MatchString(hash) {
		return fmt.Errorf("invalid commit hash %q", hash)
	}
	if err := s.DeleteRef(ctx, name); err != nil {
		return err
	}
	return runOSTree(ctx, "refs", "--repo="+s.RepoPath(), "--create="+name, hash)
}

// DeleteRef removes the ref; a missing ref is not an error.
func (s *sysroot) DeleteRef(ctx context.Context, name string) error {
	out, err := outputOSTree(ctx, "refs", "--repo="+s.RepoPath(), "--list", name)
	if err != nil || strings.TrimSpace(out) == "" {
		// `ostree refs --list` fails for an unknown ref on some versions.
		return nil
	}
	return runOSTree(ctx, "refs", "--repo="+s.RepoPath(), "--delete", name)
}

func runOSTree(ctx context.Context, args ...string) error {
	_, err := outputOSTree(ctx, args...)
	return err
}

func outputOSTree(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "ostree", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("ostree %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// ReadFile returns a file of a commit in the repo. A missing file gives an
// error that wraps fs.ErrNotExist.
func (s *sysroot) ReadFile(ctx context.Context, hash, path string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ostree", "cat", "--repo="+s.RepoPath(), hash, path)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "No such file") || strings.Contains(msg, "not found") {
			return nil, fmt.Errorf("%s in commit %s: %w", path, hash, fs.ErrNotExist)
		}
		return nil, fmt.Errorf("ostree cat %s %s: %w: %s", hash, path, err, msg)
	}
	return out, nil
}
