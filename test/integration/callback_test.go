package integration_tests

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foundriesio/fioup/pkg/api"
	"github.com/foundriesio/fioup/pkg/state"
)

// TestCallbackSequence checks that pacman.callback_program is run at the same
// steps, and with the same messages and targets, as in aktualizr-lite. Each call
// is MESSAGE|RESULT|CURRENT_TARGET_NAME|INSTALL_TARGET_NAME.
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
	id1, id2 := target1.ID, target2.ID
	verifyCallbacks(t, logPath, []string{
		"check-for-update-pre|||", "check-for-update-post|OK||" + id1,
		"download-pre|||" + id1, "download-post|OK||" + id1,
		"install-pre|||" + id1, "install-post|NEEDS_COMPLETION||" + id1,
		"install-final-pre|||" + id1, "install-post|OK|" + id1 + "|" + id1,
	})
	it.verifyCurrentTargetFile(target1)

	// Single update
	targets = []*Target{target1, target2}
	it.saveTargetsJson(targets)
	checkErr(t, api.Update(it.ctx, it.config, -1, it.apiOpts...))
	verifyCallbacks(t, logPath, []string{
		"check-for-update-pre||" + id1 + "|", "check-for-update-post|OK|" + id1 + "|" + id2,
		"download-pre||" + id1 + "|" + id2, "download-post|OK|" + id1 + "|" + id2,
		"install-pre||" + id1 + "|" + id2, "install-post|OK|" + id2 + "|" + id2,
	})
	it.verifyCurrentTargetFile(target2)

	// A newer target replaces an ongoing update: the daemon cancels it, and the check did not fail
	target3 := it.genNewTarget(102, 1, 70, false, "")
	target4 := it.genNewTarget(103, 1, 80, false, "")
	it.saveTargetsJson([]*Target{target1, target2, target3})
	_, _, err = api.Check(it.ctx, it.config, it.apiOpts...)
	checkErr(t, err)
	checkErr(t, api.Fetch(it.ctx, it.config, -1, it.apiOpts...))
	checkErr(t, os.Remove(logPath))
	it.saveTargetsJson([]*Target{target1, target2, target3, target4})
	expectErr(t, it.daemonIteration(), state.ErrNewerVersionIsAvailable)
	verifyCallbacks(t, logPath, []string{
		"check-for-update-pre||" + id2 + "|", "check-for-update-post|OK|" + id2 + "|" + target3.ID,
	})
}

// verifyCurrentTargetFile checks the file that CURRENT_TARGET points to.
func (it *integrationTest) verifyCurrentTargetFile(target *Target) {
	it.t.Helper()
	data, err := os.ReadFile(filepath.Join(it.tempDir, "current-target"))
	checkErr(it.t, err)
	for _, line := range []string{
		fmt.Sprintf("TARGET_NAME=%q\n", target.ID),
		fmt.Sprintf("CUSTOM_VERSION=\"%d\"\n", target.Version),
		"CONTAINERS_SHA=\"5c0d79ba139344e856f844299bcda57880e1ec46\"\n",
		"TAG=\"main\"\n",
	} {
		if !strings.Contains(string(data), line) {
			it.t.Fatalf("Current target file has no %q:\n%s", line, data)
		}
	}
}

func (it *integrationTest) setCallback() string {
	it.t.Helper()
	prog := filepath.Join(it.tempDir, "callback.sh")
	logPath := filepath.Join(it.tempDir, "callback.log")
	script := fmt.Sprintf("#!/bin/sh\necho \"$MESSAGE|$RESULT|$CURRENT_TARGET_NAME|$INSTALL_TARGET_NAME\" >> %s\n", logPath)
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
