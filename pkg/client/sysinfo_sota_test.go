// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package client

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foundriesio/fioup/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestGatewayClient_uploadSotaToml(t *testing.T) {
	// There's not much we can really test but we can make sure the caching logic is correct
	tmpdir := t.TempDir()
	sotaFile := filepath.Join(tmpdir, "sota.toml")
	sota := fmt.Sprintf(`
[tls]
server = "https://example.com:8443"

[storage]
path = "%s"

[pacman]
reset_apps_root = "%s"
compose_apps_root = "%s"
	`, tmpdir, tmpdir, tmpdir)

	require.Nil(t, os.WriteFile(sotaFile, []byte(sota), 0o744))

	cfg, err := config.NewConfig([]string{tmpdir})
	require.Nil(t, err)

	gw := GatewayClient{}
	gw.initSota(cfg.TomlConfig())
	require.NotNil(t, gw.sotaToReport)
	gw.sotaToReport = nil
	require.Nil(t, gw.uploadSotaToml())
}

func TestGatewayClient_initSotaLeavesOutSecrets(t *testing.T) {
	tmpdir := t.TempDir()
	sota := fmt.Sprintf(`
[tls]
server = "https://example.com:8443"

[p11]
label = "aktualizr"
pass = "secret-pkcs11-pin"

[provision]
p12_password = "secret-p12-password"
primary_ecu_hardware_id = "intel-corei7-64"

[storage]
path = "%s"

[pacman]
reset_apps_root = "%s"
compose_apps_root = "%s"
	`, tmpdir, tmpdir, tmpdir)
	require.Nil(t, os.WriteFile(filepath.Join(tmpdir, "sota.toml"), []byte(sota), 0o644))

	cfg, err := config.NewConfig([]string{tmpdir})
	require.Nil(t, err)

	gw := GatewayClient{}
	gw.initSota(cfg.TomlConfig())
	require.NotNil(t, gw.sotaToReport)
	reported := string(gw.sotaToReport)
	require.False(t, strings.Contains(reported, "secret-"), reported)
	require.Contains(t, reported, `label = "aktualizr"`)
	require.Contains(t, reported, `primary_ecu_hardware_id = "intel-corei7-64"`)

	// The secrets stay in the device's own config
	require.Equal(t, "secret-pkcs11-pin", cfg.TomlConfig().Get("p11.pass"))
}
