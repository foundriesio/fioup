// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/foundriesio/composeapp/pkg/compose"
	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/status"
	"github.com/foundriesio/fioup/pkg/target"
	"github.com/oklog/ulid/v2"
	"github.com/pkg/errors"
)

type (
	Check struct {
		UpdateTargets  bool
		AllowNewUpdate bool
		Force          bool
		Action         string
		AllowedStates  []update.State
		ToVersion      int
		SyncCurrent    bool
		MaxAttempts    int
		RequireLatest  bool
		EnableTUF      bool
	}
)

var (
	ErrCheckNoUpdate           = errors.New("selected target is already running")
	ErrNewerVersionIsAvailable = errors.New("can't resume current update, there is a newer version available")
	ErrInvalidOngoingUpdate    = errors.New("invalid ongoing update")
	ErrTargetNotFound          = errors.New("target not found")
	ErrNoMatchingTarget        = errors.New("no matching target available")
	ErrNoUpdateInProgress      = errors.New("there is no update in progress")
	ErrMetaUpdateFailed        = errors.New("failed to load or update targets metadata")
	ErrInvalidActionForState   = errors.New("invalid action for update state")
)

func (s *Check) Name() ActionName { return "Checking" }
func (s *Check) Execute(ctx context.Context, updateCtx *UpdateContext) error {
	var err error
	// Set a flag to indicate if the update is forced, which will be used in later stages to determine if certain checks should be skipped
	updateCtx.IsForcedUpdate = s.Force
	// Check if there is an ongoing update and set action type accordingly and fail if given action is not allowed
	updateCtx.UpdateRunner, err = update.GetCurrentUpdate(updateCtx.Config.ComposeConfig())
	if errors.Is(err, update.ErrUpdateNotFound) {
		if !s.AllowNewUpdate {
			return fmt.Errorf("%w: no update in progress to %s;"+
				" please run %q or %q first", ErrNoUpdateInProgress, s.Action, "fioup update", "fioup fetch")
		}
		updateCtx.Mode = UpdateModeNewUpdate
		err = nil
	} else {
		updateCtx.Mode = UpdateModeResume
	}
	if err != nil {
		return fmt.Errorf("failed to get info about current update: %w", err)
	}

	// Check if action is allowed at the current state of the update
	if len(s.AllowedStates) > 0 {
		currentState := updateCtx.UpdateRunner.Status().State
		if !currentState.IsOneOf(s.AllowedStates...) {
			return fmt.Errorf("%w: cannot %s current update if it is in state %q", ErrInvalidActionForState, s.Action, currentState)
		}
	}

	if updateCtx.Sysroot != nil {
		// Bring the OS phase in line with the sysroot before using it.
		if err = updateCtx.reconcileOS(ctx); err != nil {
			return err
		}
		if err = updateCtx.checkRebootPending(); err != nil {
			return err
		}
	}

	var targetRepo target.Repo
	if s.EnableTUF || updateCtx.Config.UseTUF() {
		targetRepo, err = target.NewTufRepo(updateCtx.Config, updateCtx.Client, updateCtx.Config.GetHardwareID())
	} else {
		targetRepo, err = target.NewPlainRepo(updateCtx.Client, updateCtx.Config.GetTargetsFilepath(), updateCtx.Config.GetHardwareID())
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMetaUpdateFailed, err)
	}

	currentTargetsVersion := -1
	newTargetsVersion := -1
	var targets target.Targets

	defer func() {
		if err != nil || (newTargetsVersion != -1 && newTargetsVersion != currentTargetsVersion) {
			updateCtx.sendMetadataUpdateCompletedEvent(currentTargetsVersion, newTargetsVersion, err)
		}
	}()

	// Load current targets
	targets, currentTargetsVersion, err = targetRepo.LoadTargets(false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		if !s.UpdateTargets {
			return fmt.Errorf("%w: %w", ErrMetaUpdateFailed, err)
		}
		// Such as expired TUF metadata on a device that was offline: the refresh replaces it
		slog.Debug("failed to load current targets, refreshing them", "error", err)
	}
	if s.UpdateTargets {
		targets, newTargetsVersion, err = targetRepo.LoadTargets(s.UpdateTargets)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrMetaUpdateFailed, err)
		}
	}
	updateCtx.Targets = targets

	// Get FromTarget: get last successful update to set FromTarget
	if err = updateCtx.getAndSetCurrentTarget(); err == nil {
		updateCtx.Client.UpdateHeaders(updateCtx.FromTarget.AppNames(), updateCtx.FromTarget.ID)
	} else {
		slog.Debug("failed to determine the current target, consider it as unknown", "error", err)
	}

	if err = updateCtx.selectToTarget(s); err != nil {
		return err
	}

	updateCtx.ToTarget.ShortlistApps(updateCtx.Config.GetEnabledApps())
	if updateCtx.ToTarget.ID == updateCtx.FromTarget.ID {
		updateCtx.Type = UpdateTypeSync
	} else {
		updateCtx.Type = UpdateTypeUpdate
	}
	updateCtx.AppDiff.Add, updateCtx.AppDiff.Remove, updateCtx.AppDiff.Sync,
		updateCtx.AppDiff.Update, updateCtx.AppDiff.UpdateTo = updateCtx.FromTarget.Diff(&updateCtx.ToTarget)
	if updateCtx.UpdateRunner != nil {
		updateCtx.InitializedAt = updateCtx.UpdateRunner.Status().InitTime
	}
	if !s.Force && !updateCtx.isUpdateRequired(ctx) {
		// If this is not a forced new sync update, then check the current status and decide whether the sync is needed.
		// If all current target apps are fetched, installed, and running, then no update is needed - hence ErrCheckNoUpdate is returned.
		slog.Info("Skipping running target", "target_id", updateCtx.ToTarget.ID)
		return ErrCheckNoUpdate
	}
	return nil
}

func (u *UpdateContext) selectToTarget(s *Check) error {
	if u.Mode == UpdateModeResume {
		// Get ToTarget if resuming update
		target, err := u.getOngoingUpdateTarget()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidOngoingUpdate, err)
		}
		u.ToTarget = *target
		if s.ToVersion != -1 {
			// make sure ToVersion matches the ongoing update, otherwise fail
			if u.ToTarget.Version != s.ToVersion {
				return fmt.Errorf("%w: cannot start or resume update to version %d since there is an ongoing update to version %d",
					ErrInvalidActionForState, s.ToVersion, u.ToTarget.Version)
			}
		} else {
			if s.RequireLatest && !u.osUpdateInFlight() {
				// When running in daemon mode, do not resume the ongoing update if the latest target has changed
				// Calling code is expected to cancel the ongoing update in this case
				latestTarget := u.Targets.GetLatestTarget()
				if latestTarget.ID != u.ToTarget.ID {
					slog.Debug("Latest target is not the same as the ongoing update target, and should be cancelled", "ongoing_update_target_id", u.ToTarget.ID, "latest_target_id", latestTarget.ID)
					return ErrNewerVersionIsAvailable
				}
			}
		}
	} else {
		if s.ToVersion == -1 {
			if s.SyncCurrent {
				u.ToTarget = u.getSyncTarget()
				if u.ToTarget.ID == target.UnknownTarget.ID {
					return fmt.Errorf("%w: could not find current target to be synced", ErrTargetNotFound)
				}
			} else {
				u.ToTarget = u.Targets.GetLatestTarget()
				if u.ToTarget.ID == target.UnknownTarget.ID {
					return fmt.Errorf("%w: could not find latest target %s", ErrTargetNotFound, u.targetFilter())
				}
				if u.isBadTarget(u.ToTarget.ID) {
					slog.Info("The device rolled back from the latest target; syncing the current target",
						"latest_target_id", u.ToTarget.ID)
					u.ToTarget = u.getSyncTarget()
				}
			}
			if s.MaxAttempts > 0 {
				count, err := u.countFailedUpdates(u.ToTarget.ID)
				if err != nil {
					slog.Warn("Could not count failed updates for target", "target_id", u.ToTarget.ID, "error", err)
				} else {
					slog.Debug("Checking failed updates count for target", "target_id", u.ToTarget.ID, "count", count)
					if count >= s.MaxAttempts {
						slog.Info("Latest target installation attempts has reached the limit. Syncing current target", "latest_target_id", u.ToTarget.ID, "count", count)
						u.ToTarget = u.getSyncTarget()
					}
				}
			}
		} else {
			u.ToTarget = u.Targets.GetTargetByVersion(s.ToVersion)
			if u.ToTarget.ID == target.UnknownTarget.ID {
				return fmt.Errorf("%w: could not find target with version %d %s", ErrTargetNotFound, s.ToVersion,
					u.targetFilter())
			}
		}
	}
	return nil
}

// countFailedUpdates counts the updates to the target that failed since one
// worked. composeapp does not count a failed OS update: its apps update is
// canceled, not failed.
func (u *UpdateContext) countFailedUpdates(targetID string) (int, error) {
	count, err := update.CountFailedUpdates(u.Config.ComposeConfig(), targetID)
	if err != nil || u.Sysroot == nil || !u.Config.OSUpdatesEnabled() {
		return count, err
	}
	failed, err := osupdate.CountFailed(u.Config.GetDBPath(), targetID)
	if err != nil {
		return 0, err
	}
	return count + failed, nil
}

// checkRebootPending returns ErrRebootRequired while a deployed OS waits for
// the reboot: nothing else can run until then.
func (u *UpdateContext) checkRebootPending() error {
	if u.OSUpdate == nil || u.OSUpdate.Phase != osupdate.PhaseDeployed {
		return nil
	}
	rebooted, err := u.rebooted()
	if err != nil {
		return err
	}
	if !rebooted {
		return fmt.Errorf("%w: target %s is deployed", ErrRebootRequired, u.OSUpdate.TargetID)
	}
	return nil
}

// osUpdateInFlight reports whether the ongoing update's OS is deployed or
// booted: a newer target must not cancel it then.
func (u *UpdateContext) osUpdateInFlight() bool {
	r := u.OSUpdate
	if r == nil || u.UpdateRunner == nil || r.UpdateID != u.UpdateRunner.Status().ID {
		return false
	}
	switch r.Phase {
	case osupdate.PhaseDeploying, osupdate.PhaseDeployed, osupdate.PhaseBooted:
		return true
	}
	return false
}

// targetFilter describes which targets the device takes, so an error can tell a missing update from a mismatched one.
func (u *UpdateContext) targetFilter() string {
	return fmt.Sprintf("for tag %q and hardware ID %q", u.Config.GetTag(), u.Config.GetHardwareID())
}

func (u *UpdateContext) getSyncTarget() target.Target {
	// If the current target is still listed, then get its full info from the targets list
	// This is required in order to have all apps in updateCtx.ToTarget, as the running
	// target may have been installed while some apps were disabled
	targetFromList := u.Targets.GetTargetByVersion(u.FromTarget.Version)
	if targetFromList.ID != target.UnknownTarget.ID {
		return targetFromList
	} else {
		slog.Debug("current target not found in the targets list from the server", "current_target_id", u.FromTarget.ID)
		return u.FromTarget
	}
}

func (u *UpdateContext) isUpdateRequired(ctx context.Context) bool {
	if u.Type != UpdateTypeSync || u.Mode != UpdateModeNewUpdate {
		// Update may not be required only for the new sync update, otherwise an update is required
		return true
	}
	// If all current target apps are fetched, installed, and running, then no update is needed
	running, err := u.isTargetInSync(ctx)
	if err != nil {
		slog.Error("Failed to check if target is running; assume it is not", "error", err)
		return true
	}
	return !running
}

func (u *UpdateContext) isTargetInSync(ctx context.Context) (bool, error) {
	slog.Debug("Checking target", "target_id", u.ToTarget.ID)
	if u.Config.OSUpdatesEnabled() && u.BootedHash != "" && u.ToTarget.OSTreeHash != "" &&
		u.ToTarget.OSTreeHash != u.BootedHash {
		slog.Debug("The booted OS is not the target's", "booted", u.BootedHash, "target", u.ToTarget.OSTreeHash)
		return false, nil
	}
	hasAppListChanged := u.checkAppDiff()
	if hasAppListChanged && len(u.AppDiff.Sync) == 0 {
		// There is some difference between a list of apps in FromTarget and ToTarget
		// and taking into account the enabled apps in the config,
		// so return the false without checking the status, as the target is definitely not in sync,
		// unless there are some apps in the "diff.sync" list which indicates that we need to check
		// the status of these apps anyway for the non-forced update.
		return false, nil
	}
	var err error
	u.CurrentStatus, err = status.GetCurrentStatus(ctx, u.Config.ComposeConfig())
	if err != nil {
		return false, fmt.Errorf("error checking apps status: %w", err)
	}

	if hasAppListChanged {
		// If an app list has changed, then no need to check details of the app status,
		// as the target is definitely not in sync.
		return false, nil
	}

	for _, appURI := range u.ToTarget.AppURIs() {
		appStatus, ok := u.CurrentStatus.AppStatuses[appURI]
		if !ok {
			slog.Debug("Required app is not present on the host", "app", appURI)
			return false, nil
		}
		if !appStatus.Fetched {
			slog.Debug("Required app is not fetched", "app", appURI)
			return false, nil
		}
		if !appStatus.Installed {
			slog.Debug("Required app is not installed", "app", appURI)
			return false, nil
		}
		if !appStatus.Running {
			slog.Debug("Required app is not running", "app", appURI)
			return false, nil
		}
	}
	slog.Info("Required applications are fetched, installed, and running")
	return true, nil
}

func (u *UpdateContext) checkAppDiff() bool {
	diffToCheck := []struct {
		diff     target.Apps
		diffType string
	}{
		{u.AppDiff.Add, "add"},
		{u.AppDiff.Remove, "remove"},
		{u.AppDiff.Update, "update"},
	}
	isDiffDetected := false
	for _, diffItem := range diffToCheck {
		for _, app := range diffItem.diff {
			slog.Debug("app list diff detected", "type", diffItem.diffType, "app", app.Name)
			isDiffDetected = true
		}
	}
	return isDiffDetected
}

func (u *UpdateContext) getAndSetCurrentTarget() error {
	u.FromTarget = target.UnknownTarget
	lastUpdate, err := update.GetLastSuccessfulUpdate(u.Config.ComposeConfig())
	if err != nil {
		// Before the first update, the device runs the OS it was flashed with:
		// its current target is the newest one with that commit.
		hash := u.BootedHash
		if u.bootedUnfinished("") {
			if r, err := osupdate.First(u.Config.GetDBPath()); err == nil {
				hash = r.FromHash
			}
		}
		if t := u.Targets.GetLatestTargetByOSTreeHash(hash); !t.IsUnknown() {
			slog.Debug("no last successful update; current target found by the flashed OSTree commit",
				"target_id", t.ID, "ostree_hash", hash)
			u.FromTarget = t
			return nil
		}
		return fmt.Errorf("no last successful update found: %w", err)
	}
	if target := u.Targets.GetTargetByID(lastUpdate.ClientRef); !target.IsUnknown() {
		target.ShortlistAppsByURI(lastUpdate.URIs)
		u.FromTarget = target
		u.fromTargetByBootedHash(lastUpdate.ID)
		return nil
	}
	slog.Debug("no target found in the targets list for the current target ID," +
		" trying to compose it from the last successful update")
	// Try to compose target from the last successful update info
	if target, err := getTargetOutOfUpdate(lastUpdate); err == nil {
		if u.BootedHash != "" {
			// The OS record of the update keeps the target's commit.
			if r, err := osupdate.Get(u.Config.GetDBPath(), lastUpdate.ID); err == nil {
				target.OSTreeHash = r.ToHash
			} else {
				slog.Debug("no OS record for the last successful update", "update_id", lastUpdate.ID, "error", err)
			}
		}
		u.FromTarget = *target
		u.fromTargetByBootedHash(lastUpdate.ID)
		return nil
	} else {
		return fmt.Errorf("failed to compose current target from last successful update: %w", err)
	}
}

// fromTargetByBootedHash makes the newest target with the booted commit the
// current one, when the last update's target has another commit: the device
// runs what it booted, as after a manual rollback. An update that booted its
// OS but never completed does not count: the last update's target stays
// current, so that syncing it rolls the OS back. With OS updates off, it only
// logs the difference.
func (u *UpdateContext) fromTargetByBootedHash(lastUpdateID string) {
	if u.BootedHash == "" || u.FromTarget.OSTreeHash == "" || u.FromTarget.OSTreeHash == u.BootedHash {
		return
	}
	if u.bootedUnfinished(lastUpdateID) {
		slog.Info("The booted OS is from an update that did not complete; the current target is the last update's",
			"target_id", u.FromTarget.ID, "booted_ostree_hash", u.BootedHash)
		return
	}
	if u.Config.OSUpdatesEnabled() {
		if t := u.Targets.GetLatestTargetByOSTreeHash(u.BootedHash); !t.IsUnknown() {
			slog.Info("The booted OS is not the last update's; the current target is the newest one with it",
				"last_target_id", u.FromTarget.ID, "target_id", t.ID, "booted_ostree_hash", u.BootedHash)
			u.FromTarget = t
			return
		}
	}
	slog.Warn("the booted OSTree commit is not the current target's",
		"target_id", u.FromTarget.ID, "target_ostree_hash", u.FromTarget.OSTreeHash,
		"booted_ostree_hash", u.BootedHash, "os_updates", u.Config.OSUpdatesEnabled())
}

// bootedUnfinished reports whether the booted commit came from an OS update
// other than lastUpdateID that never completed, such as one whose apps failed
// to start on the new OS.
func (u *UpdateContext) bootedUnfinished(lastUpdateID string) bool {
	if u.BootedHash == "" || !u.Config.OSUpdatesEnabled() {
		return false
	}
	r, err := osupdate.Current(u.Config.GetDBPath())
	if err != nil {
		return false
	}
	return r.Phase == osupdate.PhaseBooted && r.ToHash == u.BootedHash && r.UpdateID != lastUpdateID
}

// isBadTarget reports whether the device rolled back from the target.
func (u *UpdateContext) isBadTarget(targetID string) bool {
	if u.Sysroot == nil || !u.Config.OSUpdatesEnabled() {
		return false
	}
	bad, err := osupdate.IsBad(u.Config.GetDBPath(), targetID)
	if err != nil {
		slog.Warn("failed to check if the target is bad", "target_id", targetID, "error", err)
	}
	return bad
}

func (u *UpdateContext) getOngoingUpdateTarget() (*target.Target, error) {
	ongoingUpdate := u.UpdateRunner.Status()
	if target := u.Targets.GetTargetByID(ongoingUpdate.ClientRef); !target.IsUnknown() {
		target.ShortlistAppsByURI(ongoingUpdate.URIs)
		return &target, nil
	}
	slog.Debug("no target found in the targets list for the ongoing update target ID," +
		" trying to compose it from the ongoing update")
	// Try to compose target from the ongoing update info
	target, err := getTargetOutOfUpdate(&ongoingUpdate)
	if err != nil {
		return nil, fmt.Errorf("failed to compose ongoing update target from ongoing update: %w", err)
	}
	return target, nil
}

func (u *UpdateContext) sendMetadataUpdateCompletedEvent(currentTargetsVersion, newTargetsVersion int, err error) {
	type metadataUpdateDetails struct {
		FromVersion int `json:"from_version"`
		ToVersion   int `json:"to_version"`
	}
	type metadataUpdateErrDetails struct {
		CurrentVersion int    `json:"current_version"`
		Error          string `json:"error"`
	}
	var details interface{}
	if err != nil {
		details = metadataUpdateErrDetails{
			CurrentVersion: currentTargetsVersion,
			Error:          err.Error(),
		}
	} else if newTargetsVersion != -1 {
		// Only send details if we have a valid new version, indicating that an update was performed
		details = metadataUpdateDetails{
			FromVersion: currentTargetsVersion,
			ToVersion:   newTargetsVersion,
		}
	}

	status := err == nil
	detailsStr := ""
	if b, err := json.Marshal(details); err != nil {
		slog.Error("failed to marshal metadata update details", "err", err)
	} else {
		detailsStr = string(b)
	}
	entropy := ulid.Monotonic(rand.New(rand.NewSource(time.Now().UnixNano())), 0)
	id, err := ulid.New(ulid.Timestamp(time.Now()), entropy)
	if err != nil {
		slog.Error("failed to generate ULID for metadata update completed event", "err", err)
		return
	}
	if err := u.EventSender.EnqueueEvent(events.MetadataUpdateCompleted,
		"meta-"+id.String(), u.ToTarget, events.WithEventStatus(status), events.WithEventDetails(detailsStr)); err != nil {
		slog.Error("failed to send event", "event", events.MetadataUpdateCompleted, "err", err)
	}
}

func getTargetOutOfUpdate(update *update.Update) (*target.Target, error) {
	version, err := ExtractTargetVersion(update.ClientRef)
	if err != nil {
		return nil, fmt.Errorf("failed to extract target version from last successful update ClientRef: %w", err)
	}
	apps, err := parseAppURIs(update.URIs)
	if err != nil {
		return nil, fmt.Errorf("failed to parse app URIs from last successful update: %w", err)
	}
	return &target.Target{
		ID:      update.ClientRef,
		Apps:    apps,
		Version: version,
	}, nil
}

func parseAppURIs(appURIs []string) ([]target.App, error) {
	var apps []target.App
	for _, uri := range appURIs {
		appRef, err := compose.ParseAppRef(uri)
		if err != nil {
			return nil, fmt.Errorf("failed to parse app URI %q: %w", uri, err)
		}
		apps = append(apps, target.App{
			Name: appRef.Name,
			URI:  appRef.String(),
		})
	}
	return apps, nil
}

// ExtractTargetVersion returns the version that ends a target ID, e.g. 42 for "raspberrypi4-64-lmp-42".
func ExtractTargetVersion(targetID string) (int, error) {
	parts := strings.Split(targetID, "-")
	if len(parts) < 2 {
		return -1, fmt.Errorf("invalid target ID format")
	}
	versionStr := parts[len(parts)-1]
	version, err := strconv.Atoi(versionStr)
	if err != nil {
		return -1, fmt.Errorf("invalid version in target ID: %w", err)
	}
	return version, nil
}
