// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package client

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatewayClient_SetOSTreeHash(t *testing.T) {
	gw := GatewayClient{Headers: map[string]string{}}
	hash := strings.Repeat("a", 64)

	gw.SetOSTreeHash(hash)
	require.Equal(t, hash, gw.Headers[HeaderKeyOSTree])
	require.Equal(t, hash, gw.ostreeHash)

	gw.SetOSTreeHash("")
	require.NotContains(t, gw.Headers, HeaderKeyOSTree)
	require.Empty(t, gw.ostreeHash)
}
