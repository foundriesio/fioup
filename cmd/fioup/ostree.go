// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"fmt"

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
