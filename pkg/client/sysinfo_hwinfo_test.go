// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package client

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatewayClient_initHwinfoWithoutLshw(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	var logs bytes.Buffer
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })

	gw := GatewayClient{}
	gw.initHwinfo()

	require.Nil(t, gw.hwinfoToReport)
	require.Contains(t, logs.String(), "lshw not available")
	require.NotContains(t, logs.String(), "level=ERROR")
}
