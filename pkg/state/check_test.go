package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/target"
)

func TestCheck_VersionExtraction(t *testing.T) {
	{
		//  Positive test case
		v, err := ExtractTargetVersion("arm64-linux-21")
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if v != 21 {
			t.Fatalf("Expected version 21, got %d", v)
		}
	}
	{
		// Negative test case
		v, err := ExtractTargetVersion("arm64-linux-21-main")
		if err == nil {
			t.Fatalf("Expected error, got version %d", v)
		}
		if v != -1 {
			t.Fatalf("Expected version -1 on error, got %d", v)
		}
	}
}

func TestCheck_GetTargetOutOfUpdate(t *testing.T) {
	appURIs := []string{
		"registry.io/repo/app@sha256:c8087fe1b69ccc025c6cedb8747d98e132d7bf8be8081cb2403ebd3b6545ed6a",
	}
	{
		// Positive test case
		u := &update.Update{
			ClientRef: "arm64-linux-42",
			URIs:      appURIs,
		}
		target, err := getTargetOutOfUpdate(u)
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}
		if target == nil {
			t.Fatalf("Expected non-nil target")
		}
		if target.Version != 42 {
			t.Fatalf("Expected version 42, got %d", target.Version)
		}
		if len(target.Apps) != 1 {
			t.Fatalf("Expected 1 app, got %d", len(target.Apps))
		}
		if target.Apps[0].URI != appURIs[0] {
			t.Fatalf("Expected app URI %s, got %s", appURIs[0], target.Apps[0].URI)
		}
	}
	{
		// Negative test case
		u := &update.Update{
			ClientRef: "arm64-linux-42-main",
			URIs:      appURIs,
		}
		target, err := getTargetOutOfUpdate(u)
		if err == nil {
			t.Fatalf("Expected error, got target: %+v", target)
		}
		if !strings.Contains(err.Error(), "failed to extract target version") {
			t.Fatalf("Unexpected error message: %v", err)
		}
		if target != nil {
			t.Fatalf("Expected nil target on error, got: %+v", target)
		}
	}
}

func TestCheck_TargetNotFoundNamesFilter(t *testing.T) {
	dir := t.TempDir()
	sota := `[tls]
server = "https://updates.example.com"
[provision]
primary_ecu_hardware_id = "amd64-linux"
[pacman]
tags = "main"
reset_apps_root = "` + dir + `"
compose_apps_root = "` + dir + `"
[storage]
path = "` + dir + `"
`
	if err := os.WriteFile(filepath.Join(dir, "sota.toml"), []byte(sota), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.NewConfig([]string{filepath.Join(dir, "sota.toml")})
	if err != nil {
		t.Fatal(err)
	}
	u := &UpdateContext{Config: cfg}
	u.Mode = UpdateModeNewUpdate

	// No target for this device: the error names what it looked for
	err = u.selectToTarget(&Check{ToVersion: -1})
	if !errors.Is(err, ErrTargetNotFound) {
		t.Fatalf("Expected ErrTargetNotFound, got: %v", err)
	}
	if want := `for tag "main" and hardware ID "amd64-linux"`; !strings.Contains(err.Error(), want) {
		t.Fatalf("Expected error to contain %q, got: %v", want, err)
	}
	err = u.selectToTarget(&Check{ToVersion: 2})
	if want := `with version 2 for tag "main" and hardware ID "amd64-linux"`; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Expected error to contain %q, got: %v", want, err)
	}
}

func TestCheck_CurrentTargetFromBootedHash(t *testing.T) {
	dir := t.TempDir()
	sota := `[tls]
server = "https://updates.example.com"
[pacman]
reset_apps_root = "` + dir + `"
compose_apps_root = "` + dir + `"
[storage]
path = "` + dir + `"
`
	if err := os.WriteFile(filepath.Join(dir, "sota.toml"), []byte(sota), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.NewConfig([]string{filepath.Join(dir, "sota.toml")})
	if err != nil {
		t.Fatal(err)
	}
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	u := &UpdateContext{Config: cfg, Targets: target.Targets{
		{ID: "t-1", Version: 1, OSTreeHash: hashA},
		{ID: "t-3", Version: 3, OSTreeHash: hashA},
		{ID: "t-4", Version: 4, OSTreeHash: hashB},
	}}

	// No last successful update: the newest target with the booted commit.
	u.BootedHash = hashA
	if err := u.getAndSetCurrentTarget(); err != nil || u.FromTarget.ID != "t-3" {
		t.Errorf("booted %s: got %q, %v; want t-3", hashA[:4], u.FromTarget.ID, err)
	}
	for _, booted := range []string{"", strings.Repeat("c", 64)} {
		u.BootedHash = booted
		if err := u.getAndSetCurrentTarget(); err == nil || !u.FromTarget.IsUnknown() {
			t.Errorf("booted %q: got %q, %v; want unknown and an error", booted, u.FromTarget.ID, err)
		}
	}
}
