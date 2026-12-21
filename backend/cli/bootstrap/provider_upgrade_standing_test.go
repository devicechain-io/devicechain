// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestProviderUpgradeStanding(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	ctx := t.Context()
	secret, err := f.k.CoreV1().Secrets("fleet").Get(ctx, "fleet-identity-tls", metav1.GetOptions{})
	require.NoError(t, err)
	pair, err := tls.X509KeyPair(secret.Data["tls.crt"], secret.Data["tls.key"])
	require.NoError(t, err)
	var calls atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/private/fleet/standing" || req.Method != "POST" || req.Header.Get("Authorization") == "" {
			w.WriteHeader(403)
			return
		}
		if calls.Add(1) > 1 {
			http.Error(w, providerDryRunCanary, 403)
			return
		}
		_, _ = w.Write([]byte("registered"))
	}))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	s.StartTLS()
	defer s.Close()
	port := s.Listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, f.r.upgradeStanding(ctx, port))
	err = f.r.upgradeStanding(ctx, port)
	require.Error(t, err)
	require.NotContains(t, err.Error(), providerDryRunCanary)
	f.r.certs[0].leaf = []byte("unexpected")
	require.Error(t, f.r.upgradeStanding(ctx, port))
	require.Equal(t, int32(2), calls.Load())
}

// The standing check sends exactly the registered client and callback
// under the standing credential, and accepts only the exact reply. A Secret
// that changed since the snapshot is refused before any request is sent.
func TestProviderUpgradeStandingExactRequest(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	ctx, r := t.Context(), f.r
	api := f.k.CoreV1().Secrets("fleet")
	secret, err := api.Get(ctx, "fleet-identity-tls", metav1.GetOptions{})
	require.NoError(t, err)
	pair, err := tls.X509KeyPair(secret.Data["tls.crt"], secret.Data["tls.key"])
	require.NoError(t, err)
	standing, err := api.Get(ctx, "fleet-standing", metav1.GetOptions{})
	require.NoError(t, err)
	r.versions = map[string]string{"fleet-standing": string(standing.UID) + "/" + standing.ResourceVersion}
	var calls atomic.Int32
	reply := "registered"
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		var got struct{ Client, Callback string }
		body, _ := io.ReadAll(req.Body)
		if req.URL.Path != "/private/fleet/standing" || req.Method != http.MethodPost ||
			req.Header.Get("Authorization") != "Bearer "+string(standing.Data["credential"]) ||
			json.Unmarshal(body, &got) != nil || got.Client != r.p.Client || got.Callback != r.p.Callback {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(reply))
	}))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	s.StartTLS()
	defer s.Close()
	port := s.Listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, r.upgradeStanding(ctx, port))
	require.Equal(t, int32(1), calls.Load())

	// A 200 with anything but the exact reply is not a registration.
	reply = "ok"
	require.Error(t, r.upgradeStanding(ctx, port))
	require.Equal(t, int32(2), calls.Load())
	reply = "registered"

	// The Secret changed after the snapshot: refuse without a request.
	r.versions["fleet-standing"] = string(standing.UID) + "/other"
	require.Error(t, r.upgradeStanding(ctx, port))
	require.Equal(t, int32(2), calls.Load())
}
