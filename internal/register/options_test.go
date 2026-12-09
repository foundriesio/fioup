// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear
package register

import "testing"

func TestSetEndpoints(t *testing.T) {
	check := func(opt RegisterOptions, deviceApi, oauthApi string) {
		t.Helper()
		setEndpoints(&opt)
		if opt.DeviceApi != deviceApi || opt.OauthApi != oauthApi {
			t.Fatalf("Expected %q and %q, got %q and %q", deviceApi, oauthApi, opt.DeviceApi, opt.OauthApi)
		}
	}

	t.Setenv(ENV_DEVICE_API, "")
	t.Setenv(ENV_OAUTH_BASE, "")
	check(RegisterOptions{}, DEVICE_API, OAUTH_API)

	t.Setenv(ENV_DEVICE_API, "http://env:8080/v1/devices")
	t.Setenv(ENV_OAUTH_BASE, "http://env:8080/oauth2")
	check(RegisterOptions{}, "http://env:8080/v1/devices", "http://env:8080/oauth2")

	// The command line takes precedence over the environment
	check(RegisterOptions{DeviceApi: "http://cli:8080/v1/devices", OauthApi: "http://cli:8080/oauth2"},
		"http://cli:8080/v1/devices", "http://cli:8080/oauth2")
}
