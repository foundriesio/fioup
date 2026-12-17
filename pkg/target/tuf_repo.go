// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package target

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/foundriesio/composeapp/pkg/compose"
	"github.com/foundriesio/fiotuf/tuf"
	"github.com/foundriesio/fioup/pkg/client"
	"github.com/foundriesio/fioup/pkg/config"
)

type (
	tufRepo struct {
		dgClient   *client.GatewayClient
		tufClient  *tuf.FioTuf
		targets    Targets
		hardwareID string
		// TODO: implement fetching targets version from "tuf.FioTuf"
		version int
	}
)

func NewTufRepo(cfg *config.Config, dgClient *client.GatewayClient, hardwareID string) (Repo, error) {
	tufClient, err := tuf.NewFioTuf(cfg.TomlConfig(), dgClient.HttpClient)
	if err != nil {
		return nil, fmt.Errorf("failed to create TUF HttpClient to talk to TUF repo: %w", err)
	}
	return &tufRepo{
		dgClient:   dgClient,
		tufClient:  tufClient,
		hardwareID: hardwareID,
	}, nil
}

func (r *tufRepo) update() error {
	// We need to figure out the way set headers (r.dgClient.Headers) to r.tufClient, so it adds
	// headers we need to the requests it makes to DG
	if err := r.tufClient.RefreshTuf(""); err != nil {
		return fmt.Errorf("failed to update TUF metadata: %w", err)
	}
	return r.loadTargets()
}

func (r *tufRepo) LoadTargets(update bool) (Targets, int, error) {
	if update {
		if err := r.update(); err != nil {
			return nil, -1, err
		}
	} else {
		if err := r.tufClient.LoadLocal(); err != nil {
			return nil, -1, err
		}
		if err := r.loadTargets(); err != nil {
			return nil, -1, err
		}
	}
	return r.targets, r.version, nil
}

func (r *tufRepo) loadTargets() error {
	r.targets = nil
	for id, targetValue := range r.tufClient.GetTargets() {
		var targetDetails Custom
		var b []byte
		b, _ = targetValue.Custom.MarshalJSON()
		err := json.Unmarshal(b, &targetDetails)
		if err != nil {
			slog.Debug("invalid value of target custom field is found", "target custom", targetValue)
			continue
		}

		if len(targetDetails.HardwareID) == 0 {
			slog.Debug("target with no hardware ID is found", "target custom", targetValue)
			continue
		}
		var match bool
		for _, hwID := range targetDetails.HardwareID {
			if hwID == r.hardwareID {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		version, err := strconv.Atoi(targetDetails.Version)
		if err != nil {
			slog.Debug("invalid value of target version is found", "target custom", targetValue)
			continue
		}

		var apps []App
		isValidTarget := true
		for appName, appField := range targetDetails.Apps {
			appRef, err := compose.ParseAppRef(appField.URI)
			if err != nil {
				slog.Error(
					"failed to parse app URI in target",
					"target", id,
					"app", appName,
					"uri", appField.URI,
					"error", err,
				)
				isValidTarget = false
				// This is an invalid target, continue processing other targets instead of
				// returning an error since the target file may contain multiple targets and some of them may be valid.
				break
			}
			// The app name embedded in the URI must match the app name declared
			// in the target configuration. A mismatch indicates a misconfigured
			// target. This validation is required because composectl derives the
			// app name from the URI passed through its CLI or API.
			if appRef.Name != appName {
				slog.Error(
					"app name mismatch between target and URI",
					"target", id,
					"target_app", appName,
					"uri_app", appRef.Name,
					"uri", appField.URI,
				)
				isValidTarget = false
				// This is an invalid target, continue processing other targets instead of
				// returning an error since the target file may contain multiple targets and some of them may be valid.
				break
			}
			apps = append(apps, App{
				Name: appName,
				URI:  appField.URI,
			})
		}
		if isValidTarget {
			r.targets = append(r.targets, Target{
				ID:         id,
				Version:    version,
				Apps:       apps,
				OSTreeHash: ostreeHashOf(targetDetails, hex.EncodeToString(targetValue.Hashes["sha256"])),
			})
		}
	}
	return nil
}
