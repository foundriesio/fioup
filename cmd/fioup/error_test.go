// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"fmt"
	"testing"

	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/state"
)

func TestOSExitCodes(t *testing.T) {
	cases := map[error]int{
		state.ErrRebootRequired:      100,
		state.ErrBootFwUpdatePending: 90,
		fmt.Errorf("%w: %w", state.ErrOSDeployFailed, bootloader.ErrBootFwRejected): 61,
		state.ErrOSRolledBack: 62,
	}
	for err, want := range cases {
		// Map order is random: run each case a few times.
		for range 20 {
			wrapped := fmt.Errorf("failed at state Deploying: %w", err)
			if got := errorToExitCode(wrapped); got != want {
				t.Fatalf("%v: got exit code %d, want %d", err, got, want)
			}
		}
	}
}
