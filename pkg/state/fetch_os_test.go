// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package state

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/foundriesio/fioconfig/transport"
	"github.com/foundriesio/fioup/internal/osupdate"
	"github.com/foundriesio/fioup/pkg/client"
	"github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/ostree"
	"github.com/foundriesio/fioup/pkg/target"
	uploader "github.com/foundriesio/ostreeuploader/pkg/ostree"
	"github.com/stretchr/testify/require"
)

// fakeSysroot records the pull and ref calls; a pull adds the commit.
type fakeSysroot struct {
	ostree.Sysroot
	commits  map[string]bool
	pullErr  error
	sizeErr  error
	size     uint64
	pulls    []string
	ref      string
	pullFrom []ostree.Remote
}

func (f *fakeSysroot) HasCommit(hash string) (bool, error) { return f.commits[hash], nil }

func (f *fakeSysroot) Pull(_ context.Context, hash string, remotes []ostree.Remote, progress func(ostree.PullProgress)) error {
	f.pulls = append(f.pulls, hash)
	f.pullFrom = remotes
	if f.pullErr != nil {
		return f.pullErr
	}
	progress(ostree.PullProgress{Phase: uploader.PhaseContent, ObjectsDone: 1, ObjectsTotal: 1})
	f.commits[hash] = true
	return nil
}

func (f *fakeSysroot) UpdateSize(context.Context, string, string, []ostree.Remote) (ostree.UpdateSize, error) {
	return ostree.UpdateSize{Uncompressed: f.size}, f.sizeErr
}

func (f *fakeSysroot) SetRef(_ context.Context, name, hash string) error {
	f.ref = name + "=" + hash
	return nil
}

func newPullContext(t *testing.T) (*UpdateContext, *fakeSysroot) {
	t.Helper()
	u := newOSTreeContext(t)
	sr := &fakeSysroot{commits: map[string]bool{}}
	u.Sysroot = sr
	u.ToTarget = target.Target{ID: "t-2", Version: 2}
	u.OSUpdate = osupdate.New(u.Config.GetDBPath(), "u1", "t-2", 2,
		strings.Repeat("a", 64), strings.Repeat("b", 64))
	return u, sr
}

func TestPullOS(t *testing.T) {
	ctx := context.Background()
	u, sr := newPullContext(t)
	to := u.OSUpdate.ToHash
	remotes := []ostree.Remote{{URL: "file:///repo"}}

	var progressCalls int
	require.NoError(t, u.pullOS(ctx, remotes, func(ostree.PullProgress) { progressCalls++ }))
	require.Equal(t, []string{to}, sr.pulls)
	require.Equal(t, remotes, sr.pullFrom)
	require.Equal(t, 1, progressCalls)
	require.Equal(t, ostree.PendingRef+"="+to, sr.ref)

	// The repo has the whole commit: no pull, the ref is set again.
	sr.ref = ""
	require.NoError(t, u.pullOS(ctx, remotes, nil))
	require.Len(t, sr.pulls, 1)
	require.Equal(t, ostree.PendingRef+"="+to, sr.ref)

	// A failed pull sets no ref.
	u, sr = newPullContext(t)
	sr.pullErr = fmt.Errorf("pull: %w", ostree.ErrNoSpace)
	err := u.pullOS(ctx, remotes, nil)
	require.ErrorIs(t, err, ostree.ErrNoSpace)
	require.Empty(t, sr.ref)
}

func TestOSUpdateSize(t *testing.T) {
	ctx := context.Background()
	u, sr := newPullContext(t)
	sr.size = 1000
	size, err := u.osUpdateSize(ctx, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1000, size)

	sr.sizeErr = uploader.ErrSizeUnavailable
	size, err = u.osUpdateSize(ctx, nil)
	require.NoError(t, err)
	require.Zero(t, size)

	sr.sizeErr = errors.New("network down")
	_, err = u.osUpdateSize(ctx, nil)
	require.Error(t, err)

	// Nothing to pull: no size query.
	sr.commits[u.OSUpdate.ToHash] = true
	size, err = u.osUpdateSize(ctx, nil)
	require.NoError(t, err)
	require.Zero(t, size)
}

func TestOSRemotesFromFileServer(t *testing.T) {
	repo := "file://" + t.TempDir()
	u := newOSTreeContext(t, `ostree_server = "`+repo+`"`)
	remotes, err := u.osRemotes()
	require.NoError(t, err)
	require.Equal(t, []ostree.Remote{{URL: repo}}, remotes)
}

type fakeGatewayOps struct {
	client.GwHttpOperations
	res *transport.HttpRes
	err error
}

func (f *fakeGatewayOps) HttpDo(*http.Client, string, string, map[string]string, any) (*transport.HttpRes, error) {
	return f.res, f.err
}

// TestOSRemotesFromGateway: the download URLs first, then the OSTree server
// with the device's mTLS client, which is all there is if they fail.
func TestOSRemotesFromGateway(t *testing.T) {
	server := "https://ostree.example.com/ostree"
	u := newOSTreeContext(t, `ostree_server = "`+server+`"`)
	ops := &fakeGatewayOps{res: &transport.HttpRes{StatusCode: 200,
		Body: []byte(`[{"download_url": "https://storage.example.com/ostree", "access_token": "tok"}]`)}}
	var err error
	u.Client, err = client.NewGatewayClient(deviceConfig(t), nil, "", client.WithHttpOperations(ops))
	require.NoError(t, err)
	u.ToTarget = target.Target{ID: "t-2"}
	gateway := ostree.Remote{URL: server, Headers: map[string]string{"X-Correlation-ID": "t-2"},
		Client: u.Client.HttpClient}

	remotes, err := u.osRemotes()
	require.NoError(t, err)
	require.Equal(t, []ostree.Remote{
		{URL: "https://storage.example.com/ostree",
			Headers: map[string]string{"Authorization": "Bearer tok", "X-Correlation-ID": "t-2"}},
		gateway,
	}, remotes)

	ops.res, ops.err = nil, errors.New("connection refused")
	remotes, err = u.osRemotes()
	require.NoError(t, err)
	require.Equal(t, []ostree.Remote{gateway}, remotes)
}

// deviceConfig returns a configuration with a device certificate, which
// the gateway client needs.
func deviceConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "device"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDer, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	certPath, keyPath := filepath.Join(dir, "client.pem"), filepath.Join(dir, "pkey.pem")
	require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDer}), 0o600))
	sota := `[tls]
server = "https://updates.example.com"
ca_source = "file"
pkey_source = "file"
cert_source = "file"
[import]
tls_cacert_path = "` + certPath + `"
tls_clientcert_path = "` + certPath + `"
tls_pkey_path = "` + keyPath + `"
[pacman]
reset_apps_root = "` + dir + `"
compose_apps_root = "` + dir + `"
[storage]
path = "` + dir + `"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sota.toml"), []byte(sota), 0o600))
	cfg, err := config.NewConfig([]string{filepath.Join(dir, "sota.toml")})
	require.NoError(t, err)
	return cfg
}
