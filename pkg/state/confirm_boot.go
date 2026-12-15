// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"log/slog"

	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
)

// ConfirmBoot tells the bootloader that the current boot is good, unless a
// deployment waits to boot. As in aklite, a running fioup is proof enough: a
// lost network or a failed app is no reason to roll the OS back. It does
// nothing if sysroot is nil, or with OS updates off: then fioup leaves the
// bootloader alone.
func ConfirmBoot(ctx context.Context, cfg *config.Config, sysroot ostree.Sysroot, bl bootloader.Bootloader) {
	if sysroot == nil || !cfg.OSUpdatesEnabled() {
		return
	}
	pending, err := sysroot.Pending(ctx)
	if err != nil {
		slog.Warn("failed to get the pending OSTree deployment; not confirming the boot", "error", err)
		return
	}
	if pending != nil {
		return
	}
	if err := bl.SetBootOK(); err != nil {
		slog.Error("failed to confirm the boot to the bootloader", "error", err)
	}
}
