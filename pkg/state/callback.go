// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"syscall"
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
)

func callbackResult(err error) string {
	if err != nil {
		return CallbackResultFailed
	}
	return CallbackResultOK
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
	env := append(os.Environ(), "MESSAGE="+string(msg))
	if u.FromTarget.ID != "" {
		env = append(env, "CURRENT_TARGET_NAME="+u.FromTarget.ID)
	}
	if u.ToTarget.ID != "" {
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
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
