// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package register

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/docker/distribution/uuid"
	ini "gopkg.in/ini.v1"
)

type RegisterOptions struct {
	Production  bool
	SotaDir     string
	DeviceGroup string
	Factory     string
	PacmanTag   string
	ApiToken    string
	UUID        string
	ComposeApps []string

	Name           string
	ApiTokenHeader string
	Force          bool
	HardwareID     string
	DeviceApi      string // device registration API, such as https://<server>/v1/devices
	OauthApi       string // OAuth2 base URL of the server

	dockerCfgPath string
}

const (
	LMP_OS_STR     = "/etc/os-release"
	OS_FACTORY_TAG = "LMP_FACTORY_TAG"
	OS_FACTORY     = "LMP_FACTORY"
	GIT_COMMIT     = "unknown"

	// Environment Variables
	ENV_DEVICE_FACTORY = "DEVICE_FACTORY"
	ENV_PRODUCTION     = "PRODUCTION"
	ENV_OAUTH_BASE     = "OAUTH_BASE"
	ENV_DEVICE_API     = "DEVICE_API"

	// Files
	AKLITE_LOCK = "/var/lock/aklite.lock"
	SOTA_DIR    = "/var/sota"
	SOTA_PEM    = "/client.pem"
	SOTA_SQL    = "/sql.db"

	SOTA_CLIENT = "aktualizr-lite"
)

func getFactoryTagsInfo(osRelease string) (factory, fsrc, tag, tsrc string) {
	if env := os.Getenv(ENV_DEVICE_FACTORY); env != "" {
		factory = env
		fsrc = "environment"
	}
	if _, err := os.Stat(osRelease); err != nil {
		return
	}
	cfg, err := ini.Load(osRelease)
	if err != nil {
		slog.Warn("Can't parse OS release file", "path", osRelease)
		return
	}
	tag = cfg.Section("").Key(OS_FACTORY_TAG).String()
	tag = strings.ReplaceAll(tag, "\"", "")
	if tag != "" {
		tsrc = osRelease
	}
	if factory != "" {
		return
	}
	factory = cfg.Section("").Key(OS_FACTORY).String()
	factory = strings.ReplaceAll(factory, "\"", "")
	if factory != "" {
		fsrc = osRelease
	}
	return
}

// setEndpoints sets the server endpoints left unset on the command line from the environment, and otherwise
// from the FoundriesFactory defaults.
func setEndpoints(opt *RegisterOptions) {
	if opt.DeviceApi == "" {
		opt.DeviceApi = cmp.Or(os.Getenv(ENV_DEVICE_API), DEVICE_API)
	}
	if opt.OauthApi == "" {
		opt.OauthApi = cmp.Or(os.Getenv(ENV_OAUTH_BASE), OAUTH_API)
	}
}

func validateUUID(opt *RegisterOptions) error {
	_, err := uuid.Parse(opt.UUID)
	if err == nil {
		return nil
	}
	return fmt.Errorf("invalid UUID: %s", opt.UUID)
}

// func validateHSM(opt *LmpOptions) error {
// 	if opt.HsmModule == "" {
// 		if opt.HsmSoPin != "" || opt.HsmPin != "" {
// 			return errors.New("HSM incorrectly configured")
// 		}
// 		return nil
// 	}
// 	if opt.HsmSoPin == "" || opt.HsmPin == "" /* || pkcs11CheckHSM(opt) */ {
// 		return errors.New("HSM incorrectly configured")
// 	}
// 	return nil
// }

func getUUID(opt *RegisterOptions) error {
	if opt.UUID != "" {
		return validateUUID(opt)
	}
	if opt.UUID == "" {
		opt.UUID = uuid.Generate().String()
		slog.Debug("Generated UUID",
			"uuid", opt.UUID)
	}
	return validateUUID(opt)
}

func updateOptions(opt *RegisterOptions) error {
	factory, fsrc, tag, tsrc := getFactoryTagsInfo(LMP_OS_STR)
	if opt.Factory == "" || opt.Factory == "lmp" {
		return errors.New("missing factory definition")
	}
	if opt.PacmanTag == "" {
		return errors.New("missing tag definition")
	}
	if factory != opt.Factory {
		fsrc = "cli"
	}
	slog.Debug("Factory source",
		"source", fsrc)

	if tag != opt.PacmanTag {
		tsrc = "cli"
	}
	slog.Debug("Tag source",
		"source", tsrc)
	// if err := validateHSM(opt); err != nil {
	// 	return err
	// }
	if os.Getenv(ENV_PRODUCTION) != "" {
		opt.Production = true
	}
	setEndpoints(opt)
	if err := getUUID(opt); err != nil {
		return err
	}
	if opt.Name == "" {
		slog.Debug("Setting device name to UUID")
		opt.Name = opt.UUID
	}

	return nil
}
