// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"testing"

	"github.com/foundriesio/fioup/pkg/target"
	"github.com/stretchr/testify/require"
)

func TestCurrentVersion(t *testing.T) {
	targets := target.Targets{{ID: "main-43", Version: 43}}
	for _, tc := range []struct {
		name, targetID, expected string
	}{
		{"listed by the server", "main-43", "43"},
		{"no longer listed", "main-42", "42"},
		{"nothing installed", "unknown", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, currentVersion(targets.GetTargetByID(tc.targetID), tc.targetID))
		})
	}
}
