// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package client

import (
	"net/http"
	"strings"
	"testing"

	"github.com/foundriesio/fioconfig/transport"
	"github.com/stretchr/testify/require"
)

func TestGatewayClient_SetOSTreeHash(t *testing.T) {
	gw := GatewayClient{Headers: map[string]string{}}
	hash := strings.Repeat("a", 64)

	gw.SetOSTreeHash(hash)
	require.Equal(t, hash, gw.Headers[HeaderKeyOSTree])
	require.Equal(t, hash, gw.ostreeHash)

	gw.SetOSTreeHash("")
	require.NotContains(t, gw.Headers, HeaderKeyOSTree)
	require.Empty(t, gw.ostreeHash)
}

type fakeHttpOps struct {
	GwHttpOperations
	method, url string
	res         *transport.HttpRes
}

func (f *fakeHttpOps) HttpDo(_ *http.Client, method, url string, _ map[string]string, _ any) (*transport.HttpRes, error) {
	f.method, f.url = method, url
	return f.res, nil
}

func TestGatewayClient_OSTreeDownloadURLs(t *testing.T) {
	ops := &fakeHttpOps{res: &transport.HttpRes{StatusCode: 200,
		Body: []byte(`[{"download_url": "https://storage.example.com/ostree", "access_token": "tok"}]`)}}
	gw := GatewayClient{Headers: map[string]string{}, httpOperations: ops}

	urls, err := gw.OSTreeDownloadURLs("https://dg.example.com/ostree/")
	require.NoError(t, err)
	require.Equal(t, http.MethodPost, ops.method)
	require.Equal(t, "https://dg.example.com/ostree/download-urls", ops.url)
	require.Equal(t, []OSTreeDownloadURL{{URL: "https://storage.example.com/ostree", AccessToken: "tok"}}, urls)

	ops.res = &transport.HttpRes{StatusCode: 403, Body: []byte("forbidden")}
	_, err = gw.OSTreeDownloadURLs("https://dg.example.com/ostree")
	require.ErrorContains(t, err, "HTTP_403")

	ops.res = &transport.HttpRes{StatusCode: 200, Body: []byte(`[]`)}
	_, err = gw.OSTreeDownloadURLs("https://dg.example.com/ostree")
	require.ErrorContains(t, err, "no OSTree download URLs")
}
