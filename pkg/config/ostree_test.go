// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package config

import (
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
