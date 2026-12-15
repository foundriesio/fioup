// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package api

import (
	"context"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/db"
	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
	"github.com/foundriesio/fioup/pkg/state"
)

func Cancel(ctx context.Context, cfg *config.Config) (string, error) {
	currentUpdate, err := update.GetCurrentUpdate(cfg.ComposeConfig())
	if err != nil {
		return "", err
	}
	status := currentUpdate.Status()
	if sysroot := ostree.NewFromConfig(cfg); sysroot != nil {
		if err := db.InitializeDatabase(cfg.GetDBPath()); err != nil {
			return status.ClientRef, err
		}
		if err := state.CancelOS(ctx, cfg, sysroot, bootloader.FromConfig(cfg), status.ID); err != nil {
			return status.ClientRef, err
		}
	}
	return status.ClientRef, currentUpdate.Cancel(ctx)
}
