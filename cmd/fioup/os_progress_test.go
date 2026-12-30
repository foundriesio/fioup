// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/foundriesio/fioup/pkg/ostree"
	"github.com/stretchr/testify/require"
)

func TestOSProgressPrinter(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	var out bytes.Buffer
	p := newOSProgressPrinter(&out, 2, false)
	p(ostree.PullProgress{Phase: "delta", ObjectsDone: 1, ObjectsTotal: 4, BytesDownloaded: 2048})
	p(ostree.PullProgress{Phase: "delta", ObjectsDone: 2, ObjectsTotal: 4, BytesDownloaded: 4096})
	p(ostree.PullProgress{Phase: ostree.PullDone, Commit: hash, BytesDownloaded: 8192})
	require.Equal(t, "  OS: delta    1/4 objects, 2 KiB\n  OS: pulled abababababab, 8 KiB\n", out.String(),
		"one line per phase within 10 seconds, and the end")

	out.Reset()
	p = newOSProgressPrinter(&out, 0, true)
	p(ostree.PullProgress{Phase: "content", ObjectsDone: 1, ObjectsTotal: 2})
	p(ostree.PullProgress{Phase: ostree.PullDone, Commit: hash})
	require.Equal(t, "\r\033[KOS: content  1/2 objects, 0 B\r\033[KOS: pulled abababababab, 0 B\n", out.String())
}
