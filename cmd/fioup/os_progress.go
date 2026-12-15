// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/foundriesio/fioup/pkg/api"
	"github.com/foundriesio/fioup/pkg/ostree"
	uploader "github.com/foundriesio/ostreeuploader/pkg/ostree"
	"github.com/mattn/go-isatty"
)

// osProgressPrinter prints the OS pull's progress: in place on a terminal,
// otherwise a line every 10 seconds and when the phase changes.
func osProgressPrinter(indent int) api.OSFetchProgressFunc {
	return newOSProgressPrinter(os.Stdout, indent, isatty.IsTerminal(os.Stdout.Fd()))
}

func newOSProgressPrinter(w io.Writer, indent int, tty bool) api.OSFetchProgressFunc {
	interval := 10 * time.Second
	if tty {
		interval = 500 * time.Millisecond
	}
	var (
		last      time.Time
		lastPhase ostree.PullPhase
	)
	return func(p ostree.PullProgress) {
		done := p.Phase == ostree.PullDone
		if !done && p.Phase == lastPhase && time.Since(last) < interval {
			return
		}
		last, lastPhase = time.Now(), p.Phase
		line := fmt.Sprintf("%*sOS: %-8s %d/%d objects, %s", indent, "", p.Phase, p.ObjectsDone, p.ObjectsTotal,
			uploader.FormatBytes(p.BytesDownloaded))
		if done {
			line = fmt.Sprintf("%*sOS: pulled %s, %s", indent, "", shortHash(p.Commit),
				uploader.FormatBytes(p.BytesDownloaded))
		}
		switch {
		case tty && done:
			_, _ = fmt.Fprintf(w, "\r\033[K%s\n", line)
		case tty:
			_, _ = fmt.Fprintf(w, "\r\033[K%s", line)
		default:
			_, _ = fmt.Fprintln(w, line)
		}
	}
}

// shortHash returns the first 12 characters of an OSTree commit.
func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}
