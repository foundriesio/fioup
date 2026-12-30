// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/pkg/target"
)

// CallbackMessage is the update step passed to the callback program in MESSAGE.
// The values and the environment match aktualizr-lite's pacman.callback_program.
type CallbackMessage string

const (
	CallbackCheckPre        CallbackMessage = "check-for-update-pre"
	CallbackCheckPost       CallbackMessage = "check-for-update-post"
	CallbackDownloadPre     CallbackMessage = "download-pre"
	CallbackDownloadPost    CallbackMessage = "download-post"
	CallbackInstallPre      CallbackMessage = "install-pre"
	CallbackInstallFinalPre CallbackMessage = "install-final-pre"
	CallbackInstallPost     CallbackMessage = "install-post"

	CallbackResultOK              = "OK"
	CallbackResultFailed          = "FAILED"
	CallbackResultNeedsCompletion = "NEEDS_COMPLETION"

	// currentTargetFile describes the current target, as shell variables. It is
	// in the storage directory, and CURRENT_TARGET holds its path.
	currentTargetFile = "current-target"
)

// shellQuoter escapes a value for a double-quoted shell string.
var shellQuoter = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")

func callbackResult(err error) string {
	if err != nil {
		return CallbackResultFailed
	}
	return CallbackResultOK
}

// runPreCallback runs the callback before a step. The program can hold the step
// back, so ctx can be canceled by the time it exits: the step must not start
// then, and the error says so.
func (u *UpdateContext) runPreCallback(ctx context.Context, msg CallbackMessage) error {
	u.runCallback(ctx, msg, "")
	return ctx.Err()
}

// runCallback runs the configured callback program and waits for it to exit.
// There is no timeout, so the program can hold the update back, for example
// until a running job is done. A failure to run it, or a non-zero exit, is
// logged and the update carries on, as in aktualizr-lite.
func (u *UpdateContext) runCallback(ctx context.Context, msg CallbackMessage, result string) {
	if u.Config == nil {
		return
	}
	prog := u.Config.GetCallbackProgram()
	if prog == "" {
		return
	}
	if _, err := os.Stat(prog); err != nil {
		slog.Error("callback program not found", "program", prog, "error", err)
		return
	}
	current := u.currentTarget()
	currentPath := filepath.Join(u.Config.GetStorageDir(), currentTargetFile)
	if err := writeCurrentTarget(currentPath, &current); err != nil {
		slog.Error("failed to write the current target file", "path", currentPath, "error", err)
	}
	env := append(os.Environ(), "MESSAGE="+string(msg), "CURRENT_TARGET="+currentPath)
	if !current.IsUnknown() {
		env = append(env, "CURRENT_TARGET_NAME="+current.ID)
	}
	if u.ToTarget.ID != "" && !u.ToTarget.IsUnknown() {
		env = append(env, "INSTALL_TARGET_NAME="+u.ToTarget.ID)
	}
	if result != "" {
		env = append(env, "RESULT="+result)
	}

	slog.Debug("running callback", "program", prog, "message", msg)
	err := execCallback(ctx, env, prog)
	if errors.Is(err, syscall.ENOEXEC) {
		// A script without a shebang: run it with sh, as aktualizr-lite does
		err = execCallback(ctx, env, "/bin/sh", prog)
	}
	if err != nil {
		slog.Error("callback failed", "program", prog, "message", msg, "error", err)
	}
}

func execCallback(ctx context.Context, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	// Not stdout: it would mix with the output of commands such as "fioup check --format json"
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// currentTarget returns the target of the last successful update, or
// target.UnknownTarget. Each callback reads it again, as in aktualizr-lite:
// FromTarget is not set before Check, and names the previous target once an
// update completes.
func (u *UpdateContext) currentTarget() target.Target {
	last, err := update.GetLastSuccessfulUpdate(u.Config.ComposeConfig())
	if err != nil {
		if !errors.Is(err, update.ErrUpdateNotFound) {
			slog.Error("failed to get the current target", "error", err)
		}
		return target.UnknownTarget
	}
	if t := u.Targets.GetTargetByID(last.ClientRef); !t.IsUnknown() {
		return t
	}
	t := target.Target{ID: last.ClientRef}
	if t.Version, err = ExtractTargetVersion(last.ClientRef); err != nil {
		slog.Debug("no version in the current target's name", "target_id", t.ID, "error", err)
	}
	return t
}

// writeCurrentTarget writes the target to the file at path, in aktualizr-lite's
// format. If the target's metadata is not known, it keeps a file that already
// describes the target; if the target is unknown, it keeps any file, such as
// the one aktualizr-lite left.
func writeCurrentTarget(path string, t *target.Target) error {
	var b strings.Builder
	add := func(name, value string) {
		fmt.Fprintf(&b, "%s=\"%s\"\n", name, shellQuoter.Replace(value))
	}
	add("TARGET_NAME", t.ID)
	nameLine := b.String()
	version := ""
	if t.Version >= 0 {
		version = strconv.Itoa(t.Version)
	}
	add("CUSTOM_VERSION", version)
	var tags []string
	if t.Custom != nil {
		for _, sha := range [][2]string{
			{"LMP_MANIFEST_SHA", t.Custom.LmpManifestSHA},
			{"META_SUBSCRIBER_OVERRIDES_SHA", t.Custom.SubscriberOverridesSHA},
			{"CONTAINERS_SHA", t.Custom.ContainersSHA},
		} {
			if sha[1] != "" {
				add(sha[0], sha[1])
			}
		}
		tags = t.Custom.Tags
	}
	add("TAG", strings.Join(tags, ","))

	if old, err := os.ReadFile(path); err == nil {
		if string(old) == b.String() || t.IsUnknown() ||
			t.Custom == nil && strings.HasPrefix(string(old), nameLine) {
			return nil
		}
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
