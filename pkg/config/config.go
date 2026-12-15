// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package config

import (
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/docker/go-units"
	"github.com/foundriesio/composeapp/pkg/compose"
	v1 "github.com/foundriesio/composeapp/pkg/compose/v1"
	"github.com/foundriesio/fioconfig/sotatoml"
	"github.com/foundriesio/fioconfig/transport"
	"github.com/pelletier/go-toml"
)

type (
	Config struct {
		tomlConfig       *sotatoml.AppConfig
		composeConfig    *compose.Config
		dgBaseURL        *url.URL
		storageWatermark uint64
		reservedStorage  uint64
		proxyProvider    *ProxyProvider
		// rebootCommand is bootloader.reboot_command, or nil if no file sets it.
		rebootCommand *string
	}
	// HttpClientFunc defines a function type for making HTTP requests via a proxy.
	// It takes the method, URL, headers, and body as parameters and returns an HttpRes and an error.
	proxyHTTPClient func(string, string, map[string]string, any) (*transport.HttpRes, error)
	ProxyProvider   struct {
		client           proxyHTTPClient
		proxyUrlProvider string
		proxyCerts       *x509.CertPool
	}
)

const (
	TagKey                          = "pacman.tags"
	ServerBaseUrlKey                = "tls.server"
	StorageDirKey                   = "storage.path"
	StorageDBPathKey                = "storage.sqldb_path"
	HardwareIDKey                   = "provision.primary_ecu_hardware_id"
	StorageUsageWatermark           = "pacman.storage_watermark" // percentage (20-99) of overall storage usable by apps
	ReservedStorageKey              = "pacman.reserved_storage"  // absolute free space to keep reserved (e.g. "2GiB" or "500MB"); takes precedence over StorageUsageWatermark
	ComposeAppsProxyKey             = "pacman.compose_apps_proxy"
	ComposeAppsProxyCaKey           = "import.tls_cacert_path"
	ComposeAppsPruneUnusedImagesKey = "pacman.prune_unused_images"
	UseTUFKey                       = "pacman.use_tuf" // "1" to verify targets with TUF metadata
	PackageManagerTypeKey           = "pacman.type"    // OS updates need it to contain "ostree"
	OSNameKey                       = "pacman.os"      // OSTree OS name; default: the booted deployment's
	SysrootKey                      = "pacman.sysroot" // OSTree sysroot path
	BootedKey                       = "pacman.booted"  // "0": not booted from the sysroot (test mode)
	OSTreeServerKey                 = "pacman.ostree_server"
	RebootCommandKey                = "bootloader.reboot_command"
	RebootSentinelDirKey            = "bootloader.reboot_sentinel_dir"
	RebootSentinelNameKey           = "bootloader.reboot_sentinel_name"
	RollbackModeKey                 = "bootloader.rollback_mode"
	OSTreeUpdateBlockKey            = "pacman.ostree_update_block"

	// OSUpdatesEnv turns on OS updates while they are being developed: set it
	// to "1" to pull and deploy the target's OSTree commit.
	OSUpdatesEnv = "FIOUP_EXPERIMENTAL_OS_UPDATES"

	DefaultSysroot                  = "/"
	StorageDefaultDir               = "/var/sota"
	StorageDefaultDBPath            = "sql.db"
	DefaultConfigFilename           = "sota.toml"
	TargetsDefaultFilename          = "targets.json"
	StorageUsageWatermarkDefaultStr = "95"
	StorageUsageWatermarkDefault    = 95
	MinStorageUsageWatermark        = 20
	MaxStorageUsageWatermark        = 99
)

func NewConfig(tomlConfigPaths []string) (*Config, error) {
	var err error
	cfg := &Config{}

	if len(tomlConfigPaths) == 0 {
		return nil, fmt.Errorf("config: no TOML paths provided")
	}
	// Check if a device is registered by checking if sota.toml exists in any of the provided paths
	registered := false
	for _, p := range tomlConfigPaths {
		s, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				return nil, fmt.Errorf("config: permission denied when accessing path %q: %w", p, err)
			}
			continue
		}
		if s.IsDir() {
			if _, err := os.Stat(filepath.Join(p, DefaultConfigFilename)); err == nil {
				registered = true
				break
			}
		} else if s.Name() == DefaultConfigFilename {
			registered = true
			break
		}
	}
	if !registered {
		return nil, fmt.Errorf("config: no device config is found in the provided paths %q; "+
			"make sure the device is registered", strings.Join(tomlConfigPaths, ", "))
	}
	if cfg.tomlConfig, err = sotatoml.NewAppConfig(tomlConfigPaths); err != nil {
		return nil, fmt.Errorf("config: failed to load TOML from paths %q: %w",
			strings.Join(tomlConfigPaths, ", "), err)
	}
	if cfg.rebootCommand, err = lookupString(tomlConfigPaths, RebootCommandKey); err != nil {
		return nil, fmt.Errorf("config: failed to read %q: %w", RebootCommandKey, err)
	}
	// Check mandatory fields in the TOML config
	if !cfg.tomlConfig.Has(ServerBaseUrlKey) {
		return nil, fmt.Errorf("no %q is found in the TOML config;"+
			" it defines the device gateway base URL", ServerBaseUrlKey)
	}
	cfg.dgBaseURL, err = url.Parse(cfg.tomlConfig.Get(ServerBaseUrlKey))
	if err != nil {
		return nil, fmt.Errorf("invalid value of the device gateway base URL: %w", err)
	}
	// Validate and set the storage usage watermark. pacman.storage_watermark is a
	// percentage of overall storage usable by apps; pacman.reserved_storage is an
	// absolute amount of free space to keep reserved (e.g. "2GiB") and, when set,
	// takes precedence over the percentage watermark.
	cfg.storageWatermark = StorageUsageWatermarkDefault
	watermarkStr := cfg.tomlConfig.GetDefault(StorageUsageWatermark, StorageUsageWatermarkDefaultStr)
	if watermark, err := strconv.Atoi(watermarkStr); err == nil {
		if watermark < MinStorageUsageWatermark || watermark > MaxStorageUsageWatermark {
			slog.Warn("storage usage watermark out of range; using default", "value", watermark, "default", StorageUsageWatermarkDefaultStr)
		} else {
			cfg.storageWatermark = uint64(watermark)
		}
	} else {
		slog.Warn("invalid storage usage watermark value; using default", "value", watermarkStr, "default", StorageUsageWatermarkDefaultStr)
	}
	if reservedStr := cfg.tomlConfig.GetDefault(ReservedStorageKey, ""); reservedStr != "" {
		if reserved, err := parseReservedStorage(reservedStr); err == nil && reserved > 0 {
			if cfg.tomlConfig.Has(StorageUsageWatermark) {
				slog.Warn("both pacman.storage_watermark and pacman.reserved_storage are set; ignoring pacman.storage_watermark",
					"reserved_storage", reservedStr)
			}
			cfg.reservedStorage = uint64(reserved)
			slog.Debug("storage reserved free space set", "bytes", cfg.reservedStorage)
		} else {
			slog.Warn("invalid pacman.reserved_storage value; ignoring", "value", reservedStr)
		}
	}
	if cfg.reservedStorage == 0 {
		slog.Debug("storage usage watermark set", "percent", cfg.storageWatermark)
	}

	var composeProxyProvider compose.ProxyProvider
	if cfg.tomlConfig.Has(ComposeAppsProxyKey) && cfg.tomlConfig.Get(ComposeAppsProxyKey) != "" {
		if p, err := newProxyProvider(cfg.tomlConfig); err == nil {
			cfg.proxyProvider = p
			composeProxyProvider = cfg.proxyProvider.getComposeAppProxy()
			slog.Debug("proxy for compose apps is set", "proxy URL", p.proxyUrlProvider)
		} else {
			slog.Error("failed to create proxy provider for compose apps; skip using proxy", "error", err)
		}
	}
	if cfg.composeConfig, err = newComposeConfig(cfg.tomlConfig, composeProxyProvider); err != nil {
		return nil, fmt.Errorf("failed to create compose config: %w", err)
	}

	return cfg, nil
}

// parseReservedStorage accepts both binary (e.g. "2GiB", "500MiB") and decimal
// (e.g. "2GB", "500MB") byte-size suffixes. The presence of an "ib" suffix
// selects the binary parser; otherwise the decimal parser is used.
func parseReservedStorage(s string) (int64, error) {
	if strings.Contains(strings.ToLower(s), "ib") {
		return units.RAMInBytes(s)
	}
	return units.FromHumanSize(s)
}

func (c *Config) GetHardwareID() string {
	return c.tomlConfig.Get(HardwareIDKey)
}

func (c *Config) GetTargetsFilepath() string {
	return filepath.Join(c.GetStorageDir(), TargetsDefaultFilename)
}

func (c *Config) GetStorageDir() string {
	return c.tomlConfig.GetDefault(StorageDirKey, StorageDefaultDir)
}

func (c *Config) GetTag() string {
	return c.tomlConfig.Get(TagKey)
}

func (c *Config) GetServerBaseURL() *url.URL {
	return c.dgBaseURL
}

func (c *Config) TomlConfig() *sotatoml.AppConfig {
	return c.tomlConfig
}

func (c *Config) ComposeConfig() *compose.Config {
	return c.composeConfig
}

func (c *Config) GetDBPath() string {
	return filepath.Join(c.GetStorageDir(), c.tomlConfig.GetDefault(StorageDBPathKey, StorageDefaultDBPath))
}

func (c *Config) GetEnabledApps() []string {
	if !c.tomlConfig.Has("pacman.compose_apps") {
		// If "compose_apps" is not set then return nil to indicate all apps are enabled
		// (vs. an empty list which would mean no apps are enabled)
		return nil
	}
	apps := c.tomlConfig.Get("pacman.compose_apps")
	parts := strings.Split(apps, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			result = append(result, v)
		}
	}
	return result
}

// GetStorageWatermark returns the configured storage usage watermark as a
// percentage of total storage usable by apps.
func (c *Config) GetStorageWatermark() uint64 {
	return c.storageWatermark
}

// GetReservedStorage returns the absolute amount of free space, in bytes, to
// keep reserved for non-Apps usage. A value of zero means no reservation is
// configured and the percentage watermark from GetStorageWatermark applies.
func (c *Config) GetReservedStorage() uint64 {
	return c.reservedStorage
}

func (c *Config) SetClientForProxy(client proxyHTTPClient) {
	if c.proxyProvider != nil {
		c.proxyProvider.client = client
	}
}

// ostreeBootedFile exists when the system is booted from an OSTree deployment.
var ostreeBootedFile = "/run/ostree-booted"

// OSTreeEnabled reports whether fioup manages the OS through OSTree: pacman.type
// contains "ostree", and the system is booted from OSTree or pacman.booted is
// "0" (test mode, with a sysroot that is not the booted one).
func (c *Config) OSTreeEnabled() bool {
	if !strings.Contains(c.tomlConfig.GetDefault(PackageManagerTypeKey, ""), "ostree") {
		return false
	}
	if c.OSTreeTestMode() {
		return true
	}
	_, err := os.Stat(ostreeBootedFile)
	return err == nil
}

// OSTreeTestMode reports whether pacman.booted is "0": the sysroot is not the
// booted one, and the booted deployment is simulated.
func (c *Config) OSTreeTestMode() bool {
	return c.tomlConfig.GetDefault(BootedKey, "1") == "0"
}

// OSUpdatesEnabled reports whether fioup updates the OS, not only the apps:
// OSTree is enabled and FIOUP_EXPERIMENTAL_OS_UPDATES is "1".
func (c *Config) OSUpdatesEnabled() bool {
	return c.OSTreeEnabled() && os.Getenv(OSUpdatesEnv) == "1"
}

// GetOSTreeServer returns the base URL of the OSTree server, where fioup gets
// the download URLs of the OS: pacman.ostree_server, or <tls.server>/ostree.
func (c *Config) GetOSTreeServer() string {
	if s := c.tomlConfig.GetDefault(OSTreeServerKey, ""); s != "" {
		return s
	}
	return c.dgBaseURL.JoinPath("ostree").String()
}

// GetRebootCommand returns the command the daemon runs to reboot after an OS
// deploy; an empty value means it never reboots. The default is /sbin/reboot,
// or none in OSTree test mode, where the sysroot is not the booted system and
// rebooting the host would prove nothing.
func (c *Config) GetRebootCommand() string {
	if c.rebootCommand != nil {
		return *c.rebootCommand
	}
	if c.OSTreeTestMode() {
		return ""
	}
	return "/sbin/reboot"
}

// lookupString returns the key's value in the highest-priority TOML file that
// has the key, or nil if none does. An empty value counts, so a file can clear
// what a lower-priority one sets: tomlConfig.Get skips empty values, and
// tomlConfig.CombinedConfig replaces whole tables, not keys. A value that is
// not a string counts as empty.
func lookupString(paths []string, key string) (*string, error) {
	// The same order as sotatoml's: by file name, the last one first; of two
	// files with the same name, the one in the later path.
	files := make(map[string]string)
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !st.IsDir() {
			files[st.Name()] = p
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".toml") {
				files[e.Name()] = filepath.Join(p, e.Name())
			}
		}
	}
	for _, name := range slices.Backward(slices.Sorted(maps.Keys(files))) {
		tree, err := toml.LoadFile(files[name])
		if err != nil {
			return nil, fmt.Errorf("failed to load %s: %w", files[name], err)
		}
		if tree.Has(key) {
			value, _ := tree.Get(key).(string)
			return &value, nil
		}
	}
	return nil, nil
}

// GetRebootSentinel returns the file that fioup creates when the device must
// reboot to finish an OS update, as aklite does.
func (c *Config) GetRebootSentinel() string {
	return filepath.Join(c.tomlConfig.GetDefault(RebootSentinelDirKey, "/var/run/aktualizr-session"),
		c.tomlConfig.GetDefault(RebootSentinelNameKey, "need_reboot"))
}

// GetRollbackMode returns the bootloader rollback mode, "none" by default.
func (c *Config) GetRollbackMode() string {
	return c.tomlConfig.GetDefault(RollbackModeKey, "none")
}

// OSTreeUpdateBlock reports whether OS deploys wait while a boot firmware
// update waits for a reboot; on unless pacman.ostree_update_block is "0" or
// "false", as in aklite.
func (c *Config) OSTreeUpdateBlock() bool {
	v := c.tomlConfig.GetDefault(OSTreeUpdateBlockKey, "1")
	return v != "0" && v != "false"
}

// GetSysrootPath returns the OSTree sysroot path, "/" by default.
func (c *Config) GetSysrootPath() string {
	return c.tomlConfig.GetDefault(SysrootKey, DefaultSysroot)
}

// GetOSName returns the configured OSTree OS name, or "" to use the booted
// deployment's.
func (c *Config) GetOSName() string {
	return c.tomlConfig.GetDefault(OSNameKey, "")
}

func (c *Config) GetImagePruningFlag() bool {
	return c.tomlConfig.GetDefault(ComposeAppsPruneUnusedImagesKey, "0") == "1"
}

// UseTUF tells whether to read targets from TUF metadata, verified, instead of from targets.json.
// OS updates always need it: a target's OS commit decides what the device boots.
func (c *Config) UseTUF() bool {
	return c.tomlConfig.GetDefault(UseTUFKey, "0") == "1" || c.OSUpdatesEnabled()
}

func newComposeConfig(config *sotatoml.AppConfig, proxyProvider compose.ProxyProvider) (*compose.Config, error) {
	// TODO: set the defaults in cmd/fioup package instead of here
	return v1.NewDefaultConfig(
		v1.WithStoreRoot(config.GetDefault("pacman.reset_apps_root", "/var/sota/reset-apps")),
		v1.WithComposeRoot(config.GetDefault("pacman.compose_apps_root", "/var/sota/compose-apps")),
		v1.WithUpdateDB(path.Join(config.GetDefault("storage.path", "/var/sota"), "updates.db")),
		v1.WithProxy(proxyProvider),
	)
}

func newProxyProvider(cfg *sotatoml.AppConfig) (*ProxyProvider, error) {
	var proxyCerts *x509.CertPool

	proxyCa := cfg.Get(ComposeAppsProxyCaKey)
	if len(proxyCa) == 0 {
		return nil, fmt.Errorf("path to proxy CA certificates not set in config key %s ", ComposeAppsProxyCaKey)
	}
	proxyCerts = x509.NewCertPool()
	if b, err := os.ReadFile(proxyCa); err == nil {
		if ok := proxyCerts.AppendCertsFromPEM(b); !ok {
			return nil, fmt.Errorf("failed to parse proxy CA certificates from %s", proxyCa)
		}
	} else {
		return nil, fmt.Errorf("failed to read proxy CA certificates from %s: %w", proxyCa, err)
	}

	return &ProxyProvider{
		proxyUrlProvider: cfg.Get(ComposeAppsProxyKey),
		proxyCerts:       proxyCerts,
	}, nil
}

func (p *ProxyProvider) getComposeAppProxy() compose.ProxyProvider {
	return func() *compose.ProxyConfig {
		if p.client == nil {
			slog.Error("gateway client is not initialized; skip using proxy")
			return nil
		}
		resp, err := p.client(http.MethodPost, p.proxyUrlProvider, nil, nil)
		if err != nil {
			slog.Error("failed to request apps proxy URL; skip using proxy", "error", err)
			return nil
		} else if resp.StatusCode != 201 {
			slog.Error("unexpected response code when requesting apps proxy URL; skip using proxy", "code", resp.StatusCode)
			return nil
		}
		var proxyURL *url.URL
		if proxyURL, err = url.ParseRequestURI(resp.String()); err != nil {
			slog.Error("invalid proxy URL received from server; skip using proxy", "url", resp.String(), "error", err)
			return nil
		}
		if proxyURL.Scheme != "http" && proxyURL.Scheme != "https" {
			slog.Error("unsupported proxy URL scheme; skip using proxy", "url", resp.String())
			return nil
		}
		if proxyURL.Host == "" {
			slog.Error("empty proxy URL host; skip using proxy", "url", resp.String())
			return nil
		}
		return &compose.ProxyConfig{
			ProxyURL:   proxyURL,
			ProxyCerts: p.proxyCerts,
		}
	}
}
