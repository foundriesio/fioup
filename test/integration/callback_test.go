package integration_tests

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foundriesio/fioup/pkg/api"
)

// TestCallbackSequence checks that pacman.callback_program is run at the same
// steps, and with the same messages, as in aktualizr-lite.
func TestCallbackSequence(t *testing.T) {
	it := newIntegrationTest(t)
	logPath := it.setCallback()

	target1 := it.genNewTarget(100, 2, 50, false, "")
	target2 := it.genNewTarget(101, 2, 60, false, "")

	// Separate steps
	targets := []*Target{target1}
	it.saveTargetsJson(targets)
	_, _, err := api.Check(it.ctx, it.config, it.apiOpts...)
	checkErr(t, err)
	checkErr(t, api.Fetch(it.ctx, it.config, -1, it.apiOpts...))
	checkErr(t, api.Install(it.ctx, it.config, it.apiOpts...))
	checkErr(t, api.Start(it.ctx, it.config, it.apiOpts...))
	verifyCallbacks(t, logPath, []string{
		"check-for-update-pre|", "check-for-update-post|OK",
		"download-pre|", "download-post|OK",
		"install-pre|", "install-post|NEEDS_COMPLETION",
		"install-final-pre|", "install-post|OK",
	})

	// Single update
	targets = []*Target{target1, target2}
	it.saveTargetsJson(targets)
	checkErr(t, api.Update(it.ctx, it.config, -1, it.apiOpts...))
	verifyCallbacks(t, logPath, []string{
		"check-for-update-pre|", "check-for-update-post|OK",
		"download-pre|", "download-post|OK",
		"install-pre|", "install-post|OK",
	})
}

func (it *integrationTest) setCallback() string {
	it.t.Helper()
	prog := filepath.Join(it.tempDir, "callback.sh")
	logPath := filepath.Join(it.tempDir, "callback.log")
	script := fmt.Sprintf("#!/bin/sh\necho \"$MESSAGE|$RESULT\" >> %s\n", logPath)
	if err := os.WriteFile(prog, []byte(script), 0755); err != nil {
		it.t.Fatal(err)
	}
	toml := fmt.Sprintf("[pacman]\ncallback_program = \"%s\"\n", prog)
	if err := os.WriteFile(filepath.Join(it.tempDir, "z-99-callback.toml"), []byte(toml), 0644); err != nil {
		it.t.Fatal(err)
	}
	it.refreshConfig()
	return logPath
}

func verifyCallbacks(t *testing.T, logPath string, expected []string) {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("Failed to read callback log: %v", err)
	}
	calls := strings.Split(strings.TrimSpace(string(data)), "\n")
	if strings.Join(calls, ",") != strings.Join(expected, ",") {
		t.Fatalf("Unexpected callbacks:\n got: %v\nwant: %v", calls, expected)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
}
