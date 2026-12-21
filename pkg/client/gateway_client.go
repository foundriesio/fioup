// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package client

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/foundriesio/fioconfig/transport"
	"github.com/foundriesio/fioup/pkg/config"
)

type (
	GwHttpOperations interface {
		HttpGet(client *http.Client, url string, headers map[string]string) (*transport.HttpRes, error)
		HttpDo(client *http.Client, method, url string, headers map[string]string, data any) (*transport.HttpRes, error)
	}

	GatewayClient struct {
		BaseURL    *url.URL
		HttpClient *http.Client
		Headers    map[string]string

		lastNetInfoFile   string
		lastSotaFile      string
		sotaToReport      []byte
		lastHwinfoFile    string
		hwinfoToReport    []byte
		lastAppStatesFile string
		lastAppStates     map[string]AppState
		ostreeHash        string

		httpOperations GwHttpOperations
	}
)

const (
	UserAgentPrefix = "fioup/"

	HeaderKeyTag    = "x-ats-tags"
	HeaderKeyApps   = "x-ats-dockerapps"
	HeaderKeyTarget = "x-ats-target"
	HeaderKeyOSTree = "x-ats-ostreehash"
)

type transportHttpOperations struct{}

func (transportHttpOperations) HttpGet(client *http.Client, url string, headers map[string]string) (*transport.HttpRes, error) {
	return transport.HttpGet(client, url, headers)
}

func (transportHttpOperations) HttpDo(client *http.Client, method, url string, headers map[string]string, data any) (*transport.HttpRes, error) {
	return transport.HttpDo(client, method, url, headers, data)
}

type (
	GatewayClientOpts struct {
		HttpOperations GwHttpOperations
	}
	GatewayClientOpt func(*GatewayClientOpts)
)

func WithHttpOperations(ops GwHttpOperations) GatewayClientOpt {
	return func(o *GatewayClientOpts) {
		o.HttpOperations = ops
	}
}

func getGatewayClientOpts(options ...GatewayClientOpt) *GatewayClientOpts {
	opts := &GatewayClientOpts{transportHttpOperations{}}
	for _, o := range options {
		o(opts)
	}
	return opts
}

func NewGatewayClient(cfg *config.Config, apps []string, targetID string, options ...GatewayClientOpt) (*GatewayClient, error) {
	opts := getGatewayClientOpts(options...)
	client, err := transport.CreateClient(cfg.TomlConfig())
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTPS HttpClient to talk to Device Gateway: %w", err)
	}
	headers := map[string]string{
		"user-agent": UserAgentPrefix + "/1.0.0", // TODO: figure out version and append here
		HeaderKeyTag: cfg.GetTag(),
	}
	if apps != nil {
		headers[HeaderKeyApps] = strings.Join(apps, ",")
	}
	if targetID != "" {
		headers[HeaderKeyTarget] = targetID
	}

	sota := cfg.GetStorageDir()
	gw := &GatewayClient{
		BaseURL:    cfg.GetServerBaseURL(),
		HttpClient: client,
		Headers:    headers,

		lastNetInfoFile:   filepath.Join(sota, ".last-netinfo"),
		lastSotaFile:      filepath.Join(sota, ".last-sota"),
		lastHwinfoFile:    filepath.Join(sota, ".last-hwinfo"),
		lastAppStatesFile: filepath.Join(sota, ".last-app-states"),

		httpOperations: opts.HttpOperations,
	}
	gw.cleanupLastStateIfRequire(cfg)

	gw.initSota(cfg.TomlConfig())
	gw.initHwinfo()
	gw.initAppStateReporter()
	cfg.SetClientForProxy(func(method string, url string, headers map[string]string, data any) (*transport.HttpRes, error) {
		return gw.httpOperations.HttpDo(gw.HttpClient, method, url, headers, data)
	})
	return gw, nil
}

func (c *GatewayClient) Get(resourcePath string) (*transport.HttpRes, error) {
	return c.httpOperations.HttpGet(c.HttpClient, c.BaseURL.JoinPath(resourcePath).String(), c.Headers)
}

func (c *GatewayClient) getJson(resourcePath string, item any) error {
	res, err := c.Get(resourcePath)
	if err != nil {
		return err
	}
	return res.Json(item)
}

func (c *GatewayClient) Post(resourcePath string, data any) (*transport.HttpRes, error) {
	return c.httpOperations.HttpDo(c.HttpClient, http.MethodPost, c.BaseURL.JoinPath(resourcePath).String(), c.Headers, data)
}

func (c *GatewayClient) Put(resourcePath string, data any) (*transport.HttpRes, error) {
	return c.httpOperations.HttpDo(c.HttpClient, http.MethodPut, c.BaseURL.JoinPath(resourcePath).String(), c.Headers, data)
}

func (c *GatewayClient) UpdateHeaders(apps []string, targetID string) {
	c.Headers[HeaderKeyApps] = strings.Join(apps, ",")
	c.Headers[HeaderKeyTarget] = targetID
}

// OSTreeDownloadURL is a URL to pull OSTree objects from, with the bearer
// token to send.
type OSTreeDownloadURL struct {
	URL         string `json:"download_url"`
	AccessToken string `json:"access_token"`
}

// OSTreeDownloadURLs asks the OSTree server for the URLs to pull the OS from.
func (c *GatewayClient) OSTreeDownloadURLs(ostreeServer string) ([]OSTreeDownloadURL, error) {
	url := strings.TrimRight(ostreeServer, "/") + "/download-urls"
	res, err := c.httpOperations.HttpDo(c.HttpClient, http.MethodPost, url, c.Headers, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get OSTree download URLs: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get OSTree download URLs: HTTP_%d - %s", res.StatusCode, res)
	}
	var urls []OSTreeDownloadURL
	if err := res.Json(&urls); err != nil {
		return nil, fmt.Errorf("failed to parse OSTree download URLs: %w", err)
	}
	if len(urls) == 0 {
		return nil, fmt.Errorf("no OSTree download URLs from %s", url)
	}
	return urls, nil
}

// SetOSTreeHash sets the booted OSTree commit that the client reports, in the
// x-ats-ostreehash header and in the apps states.
func (c *GatewayClient) SetOSTreeHash(hash string) {
	c.ostreeHash = hash
	if hash == "" {
		delete(c.Headers, HeaderKeyOSTree)
	} else {
		c.Headers[HeaderKeyOSTree] = hash
	}
}

func (c *GatewayClient) cleanupLastStateIfRequire(cfg *config.Config) {
	_, err := os.Stat(cfg.GetDBPath())
	if errors.Is(err, fs.ErrNotExist) {
		slog.Debug("DB file doesn't exist, cleaning up last state files to make fioup send the new state to the server")
		// If DB file doesn't exist, it means it's a fresh start, so we need to get a new state and send it to the server,
		// so we should cleanup the last state files to make fioup send the new state to the server.
		for _, file := range []string{c.lastNetInfoFile, c.lastSotaFile, c.lastHwinfoFile, c.lastAppStatesFile} {
			if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("Failed to cleanup last state file", "file", file, "error", err)
			}
		}
	} else if err == nil {
		slog.Debug("DB file exists, keeping last state files to avoid sending the state to the server again")
	} else {
		slog.Warn("Failed to stat DB file, keeping last state files to avoid sending the state to the server again", "error", err)
	}
}
