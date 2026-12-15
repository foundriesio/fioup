// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/foundriesio/composeapp/pkg/compose"
	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/bootloader"
	"github.com/foundriesio/fioup/pkg/client"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
	"github.com/foundriesio/fioup/pkg/status"
	"github.com/foundriesio/fioup/pkg/target"
)

type (
	// UpdateType defines the update type, update to another version or sync the current version
	UpdateType string
	// UpdateMode defines the update mode, new or resume
	UpdateMode string
	// ActionName Name of the state action
	ActionName string
	// ActionState interface for all states
	ActionState interface {
		Name() ActionName
		Execute(ctx context.Context, updateCtx *UpdateContext) error
	}

	UpdateSize struct {
		Bytes int64 `json:"bytes"`
		Blobs int   `json:"blobs"`
	}

	UpdateInfo struct {
		TotalStates     int
		CurrentStateNum int
		CurrentState    ActionName
		FromTarget      target.Target
		ToTarget        target.Target
		Mode            UpdateMode
		Type            UpdateType
		Size            UpdateSize
		AppDiff         struct {
			Remove   target.Apps
			Add      target.Apps
			Sync     target.Apps
			Update   target.Apps
			UpdateTo target.Apps
		}
		CurrentStatus  *status.CurrentStatus
		InitializedAt  time.Time
		FetchedAt      time.Time
		AlreadyFetched bool
		IsForcedUpdate bool
		// BootedHash is the OSTree commit of the booted deployment, or "" if
		// OSTree is not enabled.
		BootedHash string
		// OSHash is the OSTree commit the update deploys, or "" if it leaves
		// the OS alone. Init sets it.
		OSHash string
	}

	// UpdateContext holds the state machine context
	UpdateContext struct {
		UpdateInfo

		Config       *config.Config
		EventSender  *events.EventSender
		Client       *client.GatewayClient
		Targets      target.Targets
		StorageUsage *StorageStat
		// Sysroot is the OSTree sysroot, or nil if OSTree is not enabled.
		Sysroot ostree.Sysroot
		// OSUpdate is the OS side of the current update, set by Check if an
		// OS update is in progress, and by Init.
		OSUpdate *osupdate.Record
		// Bootloader is notified around OS deploys.
		Bootloader bootloader.Bootloader

		UpdateRunner update.Runner
	}

	StorageStat struct {
		Size      uint64  `json:"size"`
		Free      uint64  `json:"free"`
		Reserved  uint64  `json:"reserved"`
		Available uint64  `json:"available"`
		Required  *uint64 `json:"required,omitempty"`
	}

	downloadDetails struct {
		Fetched  UpdateSize `json:"fetched"`
		Progress int        `json:"progress_percent"`
	}
	downloadStartedDetails struct {
		StorageStat     *StorageStat `json:"storage_stat,omitempty"`
		ToBeFetched     UpdateSize   `json:"total_to_be_fetched"`
		downloadDetails `json:",inline"`
	}
	downloadCompletedDetails struct {
		Error           string       `json:"error,omitempty"`
		StorageStat     *StorageStat `json:"storage_stat,omitempty"`
		downloadDetails `json:",inline"`
	}
)

var (
	UpdateModeNewUpdate UpdateMode = "new"
	UpdateModeResume    UpdateMode = "resume"
	UpdateTypeUpdate    UpdateType = "update"
	UpdateTypeSync      UpdateType = "sync"
)

func (u *UpdateContext) SendEvent(event events.EventTypeValue, eventErr ...error) {
	var opts []events.EnqueueEventOption
	var eventError error
	if len(eventErr) > 0 {
		eventStatus := eventErr[0] == nil
		opts = append(opts, events.WithEventStatus(eventStatus))
		eventError = eventErr[0]
	}
	if details := u.getUpdateDetails(event, eventError); details != "" {
		opts = append(opts, events.WithEventDetails(details))
	}
	if err := u.EventSender.EnqueueEvent(event, u.UpdateRunner.Status().ID, u.ToTarget, opts...); err != nil {
		slog.Error("failed to send event", "event", event, "err", err)
	}
}

func (u *UpdateContext) getUpdateDetails(eventType events.EventTypeValue, eventErr error) string {
	var detailsString string
	var details interface{}
	switch eventType {
	case events.UpdateInitStarted:
		details = u.getUpdateInitStartedDetails()
	case events.UpdateInitCompleted:
		details = u.getUpdateInitCompletedDetails(eventErr)
	case events.DownloadStarted:
		details = u.getDownloadStartedDetails()
	case events.DownloadCompleted:
		details = u.getDownloadCompletedDetails(eventErr)
	case events.InstallationStarted:
		details = u.getInstallationStartedDetails()
	case events.InstallationCompleted:
		details = u.getInstallationCompletedDetails(eventErr)
	}
	if details == nil {
		return ""
	}
	if detailBytes, err := json.MarshalIndent(details, "", "  "); err == nil {
		detailsString = string(detailBytes)
	} else {
		slog.Error("failed to marshal event details; no any details will be added to the update event context",
			"event", eventType, "err", err)
	}
	return detailsString
}

func (u *UpdateContext) getUpdateInitStartedDetails() interface{} {
	type UpdateFromTo struct {
		From []string `json:"from"`
		To   []string `json:"to"`
	}
	type actionsType struct {
		Remove []string     `json:"remove"`
		Add    []string     `json:"add"`
		Sync   []string     `json:"sync"`
		Update UpdateFromTo `json:"update"`
	}
	type updateInitStartedDetails struct {
		FromTarget    string             `json:"from_target"`
		ToTarget      string             `json:"to_target"`
		Type          UpdateType         `json:"type"`
		Reason        string             `json:"reason,omitempty"`
		Actions       actionsType        `json:"actions"`
		CurrentStatus []status.AppStatus `json:"current_status,omitempty"`
	}
	var currentStatus []status.AppStatus
	if u.CurrentStatus != nil {
		currentStatus = u.CurrentStatus.AppStatusList()
	}
	var reason string
	if u.Type == UpdateTypeUpdate {
		reason = "update to a new version"
	} else if u.CurrentStatus == nil {
		reason = "user-forced sync of the current target"
	} else {
		reason = "sync the current target; one or more apps are out of sync - not fetched or not installed or not running," +
			" see 'current_status' for details"
	}
	return &updateInitStartedDetails{
		FromTarget: u.FromTarget.ID,
		ToTarget:   u.ToTarget.ID,
		Type:       u.Type,
		Reason:     reason,
		Actions: actionsType{
			Remove: u.AppDiff.Remove.URIs(),
			Add:    u.AppDiff.Add.URIs(),
			Sync:   u.AppDiff.Sync.URIs(),
			Update: UpdateFromTo{
				From: u.AppDiff.Update.URIs(),
				To:   u.AppDiff.UpdateTo.URIs(),
			},
		},
		CurrentStatus: currentStatus,
	}
}

func (u *UpdateContext) getUpdateInitCompletedDetails(eventErr error) interface{} {
	if eventErr == nil {
		return &struct {
			ToFetch UpdateSize `json:"total_to_fetch"`
		}{
			ToFetch: u.Size,
		}
	} else {
		return &struct {
			Error string `json:"error,omitempty"`
		}{
			Error: eventErr.Error(),
		}
	}
}

func (u *UpdateContext) getDownloadDetails() downloadDetails {
	s := u.UpdateRunner.Status()
	details := downloadDetails{
		Fetched: UpdateSize{
			Bytes: s.FetchedBytes,
			Blobs: s.FetchedBlobs,
		},
	}
	if u.Size.Bytes == 0 {
		// Nothing to fetch, consider as 100% fetched
		details.Progress = 100
	} else if s.State == update.StateFetching || s.State == update.StateFetched {
		details.Progress = int((float64(s.FetchedBytes) / float64(u.Size.Bytes)) * 100)
	}
	return details
}

func (u *UpdateContext) getDownloadStartedDetails() interface{} {
	return &downloadStartedDetails{
		StorageStat:     u.StorageUsage,
		ToBeFetched:     u.Size,
		downloadDetails: u.getDownloadDetails(),
	}
}

func (u *UpdateContext) getDownloadCompletedDetails(eventErr error) interface{} {
	details := &downloadCompletedDetails{
		StorageStat:     u.StorageUsage,
		downloadDetails: u.getDownloadDetails(),
	}
	if eventErr != nil {
		details.Error = eventErr.Error()
	}
	return details
}

func (u *UpdateContext) getInstallationStartedDetails() interface{} {
	type installationActions struct {
		ToBeStopped   []string `json:"stop"`
		ToBeInstalled []string `json:"install"`
		ToBePruned    []string `json:"prune"`
	}
	return &struct {
		Actions installationActions `json:"actions"`
	}{
		Actions: installationActions{
			ToBeStopped:   u.FromTarget.AppURIs(),
			ToBeInstalled: u.ToTarget.AppURIs(),
			ToBePruned:    append(u.AppDiff.Remove.URIs(), u.AppDiff.Update.URIs()...),
		},
	}
}

func (u *UpdateContext) getInstallationCompletedDetails(eventErr error) interface{} {
	type installationCompletedDetails struct {
		Error       string             `json:"error,omitempty"`
		AppStatuses []status.AppStatus `json:"current_status,omitempty"`
		StorageStat *StorageStat       `json:"storage_stat,omitempty"`
	}
	details := installationCompletedDetails{
		StorageStat: u.StorageUsage,
	}
	if u.CurrentStatus != nil {
		details.AppStatuses = u.CurrentStatus.AppStatusList()
	}
	if eventErr != nil {
		details.Error = eventErr.Error()
	}
	return &details
}

func (u *UpdateContext) getAndSetStorageUsageInfo() error {
	var watermark uint64
	var inBytes bool
	if reserved := u.Config.GetReservedStorage(); reserved > 0 {
		watermark, inBytes = reserved, true
	} else {
		watermark = u.Config.GetStorageWatermark()
	}
	ui, err := compose.GetUsageInfo(u.Config.ComposeConfig().StoreRoot, 0, watermark, inBytes)
	if err != nil {
		return fmt.Errorf("failed to get storage usage info: %w", err)
	}
	u.StorageUsage = &StorageStat{
		Size:      ui.SizeB,
		Free:      ui.Free,
		Reserved:  ui.Reserved,
		Available: ui.Available,
	}
	return nil
}
