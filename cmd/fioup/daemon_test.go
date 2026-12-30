// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	cfg "github.com/foundriesio/fioup/pkg/config"
	"github.com/stretchr/testify/require"
)

// useRebootConfig loads a config with the given [bootloader] lines, and
// records the reboot commands the daemon runs instead of running them.
func useRebootConfig(t *testing.T, bootloader string, runErr error) *[]string {
	t.Helper()
	dir := t.TempDir()
	sota := `[tls]
server = "https://updates.example.com"
[pacman]
reset_apps_root = "` + dir + `"
compose_apps_root = "` + dir + `"
[bootloader]
` + bootloader + `
[storage]
path = "` + dir + `"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sota.toml"), []byte(sota), 0o644))
	c, err := cfg.NewConfig([]string{dir})
	require.NoError(t, err)
	savedConfig, savedRun := config, runRebootCommand
	t.Cleanup(func() { config, runRebootCommand = savedConfig, savedRun })
	config = c
	var ran []string
	runRebootCommand = func(command string) ([]byte, error) {
		ran = append(ran, command)
		return nil, runErr
	}
	return &ran
}

func TestDaemonReboot(t *testing.T) {
	ran := useRebootConfig(t, `reboot_command = "/usr/local/bin/reboot-now"`, nil)
	u := &updater{}
	u.reboot()
	u.reboot()
	require.Equal(t, []string{"/usr/local/bin/reboot-now"}, *ran, "once per daemon run")

	ran = useRebootConfig(t, ``, nil)
	(&updater{}).reboot()
	require.Equal(t, []string{"/sbin/reboot"}, *ran, "the default")

	ran = useRebootConfig(t, `reboot_command = ""`, nil)
	(&updater{}).reboot()
	require.Empty(t, *ran, "an empty command never reboots")

	ran = useRebootConfig(t, `reboot_command = "fails"`, errors.New("exit status 1"))
	(&updater{}).reboot()
	require.Equal(t, []string{"fails"}, *ran, "a failure is only logged")
}
