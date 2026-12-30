// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/foundriesio/fioup/pkg/ostree"
	uploader "github.com/foundriesio/ostreeuploader/pkg/ostree"
)

// OSProgressFunc receives the progress of an OS pull.
type OSProgressFunc func(ostree.PullProgress)

// IsOSUpdate reports whether the update changes the OS, and OS updates are on.
func (u *UpdateContext) IsOSUpdate() bool {
	return u.Sysroot != nil && u.OSUpdate != nil && u.OSUpdate.IsOSUpdate() && u.Config.OSUpdatesEnabled()
}

// osRemotes returns the remotes to pull the OS from, as aklite does: the
// download URLs the OSTree server gives, with their bearer tokens, then the
// server itself with the device's mTLS credentials, which is all there is if
// the download URLs fail. A server that is not an HTTP server, such as a
// file:// repo, is the only remote.
func (u *UpdateContext) osRemotes() ([]ostree.Remote, error) {
	server := u.Config.GetOSTreeServer()
	if !strings.HasPrefix(server, "http") {
		return []ostree.Remote{{URL: server}}, nil
	}
	urls, err := u.Client.OSTreeDownloadURLs(server)
	if err != nil {
		slog.Warn("failed to get the OS download URLs; pulling from the OSTree server", "error", err)
	}
	remotes := make([]ostree.Remote, 0, len(urls)+1)
	for _, url := range urls {
		remotes = append(remotes, ostree.Remote{
			URL: url.URL,
			Headers: map[string]string{
				"Authorization":    "Bearer " + url.AccessToken,
				"X-Correlation-ID": u.ToTarget.ID,
			},
		})
	}
	remotes = append(remotes, ostree.Remote{
		URL:     server,
		Headers: map[string]string{"X-Correlation-ID": u.ToTarget.ID},
		Client:  u.Client.HttpClient,
	})
	return remotes, nil
}

// osUpdateSize returns the storage the OS pull needs, or 0 if the commit is
// already in the repo, or the size is not known.
func (u *UpdateContext) osUpdateSize(ctx context.Context, remotes []ostree.Remote) (uint64, error) {
	if has, err := u.Sysroot.HasCommit(u.OSUpdate.ToHash); err != nil || has {
		return 0, err
	}
	size, err := u.Sysroot.UpdateSize(ctx, u.OSUpdate.FromHash, u.OSUpdate.ToHash, remotes)
	if err != nil {
		if errors.Is(err, uploader.ErrSizeUnavailable) {
			// As aklite: without a delta or sizes metadata, the pull's own
			// out-of-space check is the backstop.
			slog.Info("the OS update size is unknown; pulling without a storage check", "error", err)
			return 0, nil
		}
		return 0, err
	}
	slog.Debug("OS update size", "download", size.Compressed, "storage", size.Uncompressed, "method", size.Method)
	return size.Uncompressed, nil
}

// pullOS pulls the target's commit, unless the repo has all of it, and keeps
// it from being pruned until it is deployed.
func (u *UpdateContext) pullOS(ctx context.Context, remotes []ostree.Remote, progress OSProgressFunc) error {
	hash := u.OSUpdate.ToHash
	has, err := u.Sysroot.HasCommit(hash)
	if err != nil {
		return err
	}
	if !has {
		if progress == nil {
			progress = logOSProgress()
		}
		slog.Info("Pulling the OS", "commit", hash)
		if err := u.Sysroot.Pull(ctx, hash, remotes, progress); err != nil {
			return err
		}
		if has, err = u.Sysroot.HasCommit(hash); err != nil {
			return err
		} else if !has {
			return fmt.Errorf("commit %s is not complete after the pull", hash)
		}
	}
	return u.Sysroot.SetRef(ctx, ostree.PendingRef, hash)
}

// logOSProgress logs the pull progress at most every 10 seconds, and when
// the pull moves to another phase.
func logOSProgress() OSProgressFunc {
	var last time.Time
	var lastPhase ostree.PullPhase
	return func(p ostree.PullProgress) {
		if p.Phase == ostree.PullDone {
			slog.Info("Pulled the OS", "commit", p.Commit, "downloaded", uploader.FormatBytes(p.BytesDownloaded))
			return
		}
		if p.Phase == lastPhase && time.Since(last) < 10*time.Second {
			return
		}
		last, lastPhase = time.Now(), p.Phase
		slog.Info("Pulling the OS", "phase", p.Phase, "objects", p.ObjectsDone, "total", p.ObjectsTotal,
			"downloaded", uploader.FormatBytes(p.BytesDownloaded))
	}
}
