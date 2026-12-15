// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"fmt"
	"log/slog"

	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/target"
)

// osChange describes how the OS changes from one target to the other, or
// returns "" if the update leaves it alone, as it does with OS updates off.
func osChange(from, to target.Target) string {
	if !config.OSUpdatesEnabled() || to.OSTreeHash == "" || to.OSTreeHash == from.OSTreeHash {
		return ""
	}
	fromHash := "unknown"
	if from.OSTreeHash != "" {
		fromHash = shortHash(from.OSTreeHash)
	}
	return fmt.Sprintf("%s -> %s", fromHash, shortHash(to.OSTreeHash))
}

// rolledBack reports whether the device rolled back from the target's OS:
// an update then skips the target, unless given its version.
func rolledBack(t target.Target) bool {
	if !config.OSUpdatesEnabled() {
		return false
	}
	bad, err := osupdate.IsBad(config.GetDBPath(), t.ID)
	if err != nil {
		slog.Debug("failed to check if the device rolled back from the target", "target_id", t.ID, "error", err)
	}
	return bad
}
