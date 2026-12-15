// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"fmt"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/pkg/errors"
)

type Init struct {
	CheckState bool
}

var (
	ErrInitFailed = errors.New("update initialization failed")
)

func (s *Init) Name() ActionName { return "Initializing" }
func (s *Init) Execute(ctx context.Context, updateCtx *UpdateContext) error {
	var err error
	if updateCtx.UpdateRunner == nil {
		updateCtx.UpdateRunner, err = update.NewUpdate(updateCtx.Config.ComposeConfig(), updateCtx.ToTarget.ID)
	}

	if err := updateCtx.initOSUpdate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInitFailed, err)
	}

	var apps []string
	state := updateCtx.UpdateRunner.Status().State

	if state == update.StateCreated {
		// First time init, stage/init all apps in the target
		apps = updateCtx.ToTarget.AppURIs()
	}
	var wasInitialized bool
	if state == update.StateCreated || state == update.StateInitializing {
		updateCtx.SendEvent(events.UpdateInitStarted)
		err = updateCtx.UpdateRunner.Init(ctx, apps,
			update.WithInitAllowEmptyAppList(true),
			update.WithInitCheckStatus(s.CheckState))
		wasInitialized = true
	}
	status := updateCtx.UpdateRunner.Status()
	updateCtx.Size.Bytes, updateCtx.Size.Blobs = status.TotalBlobsBytes, len(status.Blobs)
	updateCtx.FetchedAt = updateCtx.UpdateRunner.Status().FetchTime
	if wasInitialized {
		updateCtx.SendEvent(events.UpdateInitCompleted, err)
	}
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrInitFailed, err)
	}
	return err
}

// initOSUpdate adds the OS record of the update on an OSTree device with OS
// updates on, before the apps are initialized; on a resume it loads the
// existing record. An update to a target without an OSTree commit keeps the
// booted commit.
func (u *UpdateContext) initOSUpdate() error {
	if u.Sysroot == nil || u.BootedHash == "" || !u.Config.OSUpdatesEnabled() {
		return nil
	}
	toHash := u.ToTarget.OSTreeHash
	if toHash == "" {
		toHash = u.BootedHash
	}
	dbPath := u.Config.GetDBPath()
	updateID := u.UpdateRunner.Status().ID
	if err := osupdate.New(dbPath, updateID, u.ToTarget.ID, u.ToTarget.Version, u.BootedHash, toHash).Insert(); err != nil {
		return err
	}
	r, err := osupdate.Get(dbPath, updateID)
	if err != nil {
		return err
	}
	u.OSUpdate = r
	if u.IsOSUpdate() {
		u.OSHash = r.ToHash
	}
	return nil
}
