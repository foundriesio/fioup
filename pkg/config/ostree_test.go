// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pelletier/go-toml"
)

func loadOSTreeConfig(t *testing.T, values map[string]string) *Config {
	t.Helper()
	dir := t.TempDir()
	tree, err := toml.TreeFromMap(nil)
	checkErr(t, err)
	tree.Set(ServerBaseUrlKey, "https://updates.example.com")
	tree.Set("pacman.reset_apps_root", dir)
	tree.Set("pacman.compose_apps_root", dir)
	tree.Set("storage.path", dir)
	for k, v := range values {
		tree.Set(k, v)
	}
	b, err := toml.Marshal(tree)
	checkErr(t, err)
	checkErr(t, os.WriteFile(filepath.Join(dir, DefaultConfigFilename), b, 0o644))
	cfg, err := NewConfig([]string{dir})
	checkErr(t, err)
	return cfg
}

func TestOSTreeEnabled(t *testing.T) {
	booted := filepath.Join(t.TempDir(), "ostree-booted")
	saved := ostreeBootedFile
	ostreeBootedFile = booted
	t.Cleanup(func() { ostreeBootedFile = saved })

	ostreeType := map[string]string{PackageManagerTypeKey: "ostree+compose_apps"}
	appsType := map[string]string{PackageManagerTypeKey: "compose_apps"}
	testMode := map[string]string{PackageManagerTypeKey: "ostree+compose_apps", BootedKey: "0"}

	// Not booted from OSTree, as on Debian: off even though register writes
	// an "ostree+compose_apps" type.
	if loadOSTreeConfig(t, ostreeType).OSTreeEnabled() {
		t.Error("enabled on a host not booted from OSTree")
	}
	if !loadOSTreeConfig(t, testMode).OSTreeEnabled() {
		t.Error("disabled in test mode")
	}
	checkErr(t, os.WriteFile(booted, nil, 0o644))
	if !loadOSTreeConfig(t, ostreeType).OSTreeEnabled() {
		t.Error("disabled on a host booted from OSTree")
	}
	if loadOSTreeConfig(t, appsType).OSTreeEnabled() {
		t.Error("enabled with a pacman.type without ostree")
	}
	if loadOSTreeConfig(t, nil).OSTreeEnabled() {
		t.Error("enabled with no pacman.type")
	}
}

func TestOSTreeSettings(t *testing.T) {
	cfg := loadOSTreeConfig(t, nil)
	if cfg.GetSysrootPath() != "/" || cfg.GetOSName() != "" || cfg.OSTreeTestMode() {
		t.Errorf("defaults: sysroot=%q os=%q test=%v", cfg.GetSysrootPath(), cfg.GetOSName(), cfg.OSTreeTestMode())
	}
	cfg = loadOSTreeConfig(t, map[string]string{SysrootKey: "/sysroot", OSNameKey: "lmp", BootedKey: "0"})
	if cfg.GetSysrootPath() != "/sysroot" || cfg.GetOSName() != "lmp" || !cfg.OSTreeTestMode() {
		t.Errorf("set: sysroot=%q os=%q test=%v", cfg.GetSysrootPath(), cfg.GetOSName(), cfg.OSTreeTestMode())
	}
}

func TestOSUpdatesEnabled(t *testing.T) {
	testMode := map[string]string{PackageManagerTypeKey: "ostree+compose_apps", BootedKey: "0"}
	t.Setenv(OSUpdatesEnv, "")
	if loadOSTreeConfig(t, testMode).OSUpdatesEnabled() {
		t.Error("enabled without " + OSUpdatesEnv)
	}
	t.Setenv(OSUpdatesEnv, "1")
	if !loadOSTreeConfig(t, testMode).OSUpdatesEnabled() {
		t.Error("disabled with " + OSUpdatesEnv + "=1")
	}
	if loadOSTreeConfig(t, map[string]string{PackageManagerTypeKey: "compose_apps"}).OSUpdatesEnabled() {
		t.Error("enabled without OSTree")
	}
}

func TestUseTUF(t *testing.T) {
	osUpdates := map[string]string{PackageManagerTypeKey: "ostree+compose_apps", BootedKey: "0"}
	for _, tc := range []struct {
		name   string
		values map[string]string
		env    string
		want   bool
	}{
		{"default", nil, "", false},
		{"set", map[string]string{UseTUFKey: "1"}, "", true},
		{"OS updates off", osUpdates, "", false},
		{"OS updates on", osUpdates, "1", true},
		{"OS updates on, no OSTree", nil, "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(OSUpdatesEnv, tc.env)
			if got := loadOSTreeConfig(t, tc.values).UseTUF(); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetOSTreeServer(t *testing.T) {
	if s := loadOSTreeConfig(t, nil).GetOSTreeServer(); s != "https://updates.example.com/ostree" {
		t.Errorf("default: got %q", s)
	}
	cfg := loadOSTreeConfig(t, map[string]string{OSTreeServerKey: "file:///var/ostree-repo"})
	if s := cfg.GetOSTreeServer(); s != "file:///var/ostree-repo" {
		t.Errorf("set: got %q", s)
	}
}

func TestGetRebootCommand(t *testing.T) {
	if c := loadOSTreeConfig(t, nil).GetRebootCommand(); c != "/sbin/reboot" {
		t.Errorf("default: got %q", c)
	}
	if c := loadOSTreeConfig(t, map[string]string{RebootCommandKey: ""}).GetRebootCommand(); c != "" {
		t.Errorf("empty: got %q, want no command", c)
	}
	if c := loadOSTreeConfig(t, map[string]string{RebootCommandKey: "systemctl reboot"}).GetRebootCommand(); c != "systemctl reboot" {
		t.Errorf("set: got %q", c)
	}
	// Test mode never reboots the host unless the config says how.
	if c := loadOSTreeConfig(t, map[string]string{BootedKey: "0"}).GetRebootCommand(); c != "" {
		t.Errorf("test mode: got %q, want no command", c)
	}
	cfg := loadOSTreeConfig(t, map[string]string{BootedKey: "0", RebootCommandKey: "simulate-reboot"})
	if c := cfg.GetRebootCommand(); c != "simulate-reboot" {
		t.Errorf("test mode, set: got %q", c)
	}
}

// TestGetRebootCommandOverride: the highest-priority file that has the key
// decides, also with an empty value, which means never reboot.
func TestGetRebootCommandOverride(t *testing.T) {
	const base = "[tls]\nserver = \"https://updates.example.com\"\n"
	set := func(value string) string { return "[bootloader]\nreboot_command = " + value + "\n" }
	other := "[bootloader]\nreboot_sentinel_name = \"x\"\n"
	for _, tc := range []struct {
		name string
		// files in the vendor directory, then in the device's one
		vendor, device map[string]string
		want           string
	}{
		{"not set", nil, map[string]string{"sota.toml": base}, "/sbin/reboot"},
		{"cleared by a higher file", nil,
			map[string]string{"sota.toml": base + set(`"/lower"`), "z-50.toml": set(`""`)}, ""},
		{"set again by a higher file", nil,
			map[string]string{"sota.toml": base + set(`""`), "z-50.toml": set(`"/higher"`)}, "/higher"},
		{"higher file with other keys of the table", nil,
			map[string]string{"sota.toml": base + set(`""`), "z-50.toml": other}, ""},
		{"cleared in the middle", nil,
			map[string]string{"sota.toml": base + set(`"/lower"`), "z-50.toml": set(`""`), "z-60.toml": other}, ""},
		{"priority goes by name, not directory",
			map[string]string{"z-90.toml": set(`""`)}, map[string]string{"sota.toml": base + set(`"/lower"`)}, ""},
		{"same name, later directory",
			map[string]string{"z-90.toml": set(`"/vendor"`)},
			map[string]string{"sota.toml": base, "z-90.toml": set(`""`)}, ""},
		{"not a string", nil,
			map[string]string{"sota.toml": base + set(`"/lower"`), "z-50.toml": set("false")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dirs []string
			for _, files := range []map[string]string{tc.vendor, tc.device} {
				dir := t.TempDir()
				for name, content := range files {
					checkErr(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
				}
				dirs = append(dirs, dir)
			}
			// The storage and app paths are in a file of their own, given by path.
			storage := filepath.Join(t.TempDir(), "a-storage.toml")
			checkErr(t, os.WriteFile(storage, []byte(fmt.Sprintf(
				"[storage]\npath = %q\n[pacman]\nreset_apps_root = %q\ncompose_apps_root = %q\n",
				dirs[0], dirs[0], dirs[0])), 0o644))
			cfg, err := NewConfig(append(dirs, storage))
			checkErr(t, err)
			if got := cfg.GetRebootCommand(); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBootloaderConfig(t *testing.T) {
	cfg := loadOSTreeConfig(t, nil)
	if m := cfg.GetRollbackMode(); m != "none" {
		t.Errorf("default rollback mode: got %q", m)
	}
	if !cfg.OSTreeUpdateBlock() {
		t.Error("deploys must wait for a boot firmware update by default")
	}
	cfg = loadOSTreeConfig(t, map[string]string{RollbackModeKey: "fiovb", OSTreeUpdateBlockKey: "0"})
	if m := cfg.GetRollbackMode(); m != "fiovb" {
		t.Errorf("rollback mode: got %q", m)
	}
	if cfg.OSTreeUpdateBlock() {
		t.Error("ostree_update_block = 0 must turn the block off")
	}
	if loadOSTreeConfig(t, map[string]string{OSTreeUpdateBlockKey: "false"}).OSTreeUpdateBlock() {
		t.Error("ostree_update_block = false must turn the block off")
	}
}
