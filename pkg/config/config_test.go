// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pelletier/go-toml"
	"github.com/stretchr/testify/require"
)

func TestConfig_ReportableToml(t *testing.T) {
	load := func(t *testing.T, extra string) *Config {
		tmpdir := t.TempDir()
		sota := fmt.Sprintf(`
[tls]
server = "https://example.com:8443"

[storage]
path = "%s"

[pacman]
reset_apps_root = "%s"
compose_apps_root = "%s"
%s`, tmpdir, tmpdir, tmpdir, extra)
		require.Nil(t, os.WriteFile(filepath.Join(tmpdir, "sota.toml"), []byte(sota), 0o644))
		cfg, err := NewConfig([]string{tmpdir})
		require.Nil(t, err)
		return cfg
	}

	t.Run("secrets are blanked", func(t *testing.T) {
		cfg := load(t, `
[p11]
label = "aktualizr"
pass = "secret-pkcs11-pin"

[provision]
p12_password = "secret-p12-password"
primary_ecu_hardware_id = "intel-corei7-64"
`)
		reported, err := cfg.ReportableToml()
		require.Nil(t, err)
		tree, err := toml.LoadBytes(reported)
		require.Nil(t, err, string(reported))
		require.Equal(t, "", tree.Get(PKCS11PinKey), string(reported))
		require.Equal(t, "", tree.Get(P12PasswordKey), string(reported))
		require.Equal(t, "aktualizr", tree.Get("p11.label"))
		require.Equal(t, "intel-corei7-64", tree.Get(HardwareIDKey))

		// The device's own config keeps the secrets
		require.Equal(t, "secret-pkcs11-pin", cfg.TomlConfig().Get(PKCS11PinKey))
		require.Equal(t, "secret-p12-password", cfg.TomlConfig().Get(P12PasswordKey))
	})

	t.Run("no secrets set", func(t *testing.T) {
		reported, err := load(t, "").ReportableToml()
		require.Nil(t, err)
		tree, err := toml.LoadBytes(reported)
		require.Nil(t, err, string(reported))
		require.False(t, tree.Has(PKCS11PinKey), string(reported))
		require.False(t, tree.Has(P12PasswordKey), string(reported))
		require.Equal(t, "https://example.com:8443", tree.Get(ServerBaseUrlKey))
	})
}
