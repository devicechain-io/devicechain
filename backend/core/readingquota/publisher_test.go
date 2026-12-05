// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPublisherLoadsMountedIdentityAndFundsOnlyItsSource(t *testing.T) {
	const endpointEnv = "DC_READING_QUOTA_ENDPOINT"
	const capabilitiesEnv = "DC_READING_QUOTA_CAPABILITIES_DIR"
	t.Setenv(endpointEnv, "")
	t.Setenv(capabilitiesEnv, "")
	publisher, err := LoadPublisher("dc")
	require.NoError(t, err)
	require.Nil(t, publisher)

	dir := t.TempDir()
	t.Setenv(capabilitiesEnv, dir)
	_, err = LoadPublisher("dc")
	require.Error(t, err)
	identity, sources := quotaTestIdentity(t, "devicechain-reading-quota://dc/acme/capture/2")
	var probes atomic.Int32
	authority := &testAuthority{probe: func(context.Context) error {
		probes.Add(1)
		return nil
	}}
	server, _ := quotaTestServer(t, Handler("dc", authority, 1), sources)
	t.Setenv(endpointEnv, server.URL)
	put := func(name, kind string, data []byte) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600))
	}
	put("server-ca.crt", "CERTIFICATE", server.Certificate().Raw)
	_, err = LoadPublisher("dc")
	require.Error(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(identity.PrivateKey)
	require.NoError(t, err)
	put("unrelated-filename.crt", "CERTIFICATE", identity.Certificate[0])
	put("unrelated-filename.key", "PRIVATE KEY", key)
	_, err = LoadPublisher("other")
	require.ErrorIs(t, err, ErrPermission)
	publisher, err = LoadPublisher("dc")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		publisher.Run(ctx)
	}()
	require.False(t, publisher.Spend("other", "capture", 1))
	require.False(t, publisher.Spend("acme", "other", 1))
	require.False(t, publisher.Spend("acme", "capture", 1), "the publish path must not wait for an RPC")
	require.Eventually(t, func() bool { return publisher.Spend("acme", "capture", 1) }, 2*time.Second, 10*time.Millisecond)
	require.False(t, publisher.Spend("other", "capture", 1))
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("publisher did not settle its lease")
	}
	authority.mu.Lock()
	defer authority.mu.Unlock()
	require.EqualValues(t, 1, probes.Load())
	require.Len(t, authority.requests, 1)
	require.Equal(t, "acme", authority.issued.Tenant)
	require.Equal(t, "capture", authority.issued.Scope)
	require.EqualValues(t, 2, authority.issued.Generation)
	require.EqualValues(t, 1, authority.closed.Spent)
}
