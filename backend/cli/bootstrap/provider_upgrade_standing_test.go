// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Only the Kubernetes port forward is substituted. The same signer must
// answer in JWKS and at the console, and both issuer pods must prove the
// exact registration before the first route can open.
func TestProviderHandoffPrivateProofs(t *testing.T) {
	f := upgradedForRemoval(t, false)
	ctx, r := t.Context(), f.r
	require.NoError(t, f.handoff("uninstall", "remove"))
	secret, err := f.k.CoreV1().Secrets("fleet").Get(ctx, "fleet-identity-tls", metav1.GetOptions{})
	require.NoError(t, err)
	cert, err := tls.X509KeyPair(secret.Data["tls.crt"], secret.Data["tls.key"])
	require.NoError(t, err)
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	signer := auth.Thumbprint(&key.PublicKey)
	issuer, client, callback := r.p.Issuer, r.p.Client, r.p.Callback
	var standing atomic.Int32
	var fault atomic.Value
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case oidcPaths[0]:
			fmt.Fprintf(w, `{"issuer":%q,"jwks_uri":%q}`, issuer, issuer+oidcPaths[1])
		case oidcPaths[1]:
			jwk := auth.PublicKeyToJWK(&key.PublicKey)
			if fault.Load() == "jwks" {
				jwk.Kid = "wrong"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{jwk}})
		case oidcPaths[2], oidcPaths[3]:
			w.WriteHeader(400)
		case oidcPaths[4]:
			w.WriteHeader(401)
		case "/private/fleet/standing":
			var got struct{ Client, Callback string }
			if json.NewDecoder(req.Body).Decode(&got) != nil || got.Client != client || got.Callback != callback || req.Header.Get("Authorization") == "" ||
				standing.Add(1) == 2 && fault.Load() == "standing" {
				w.WriteHeader(403)
				return
			}
			_, _ = w.Write([]byte("registered"))
		case "/auth/session":
			if fault.Load() != "console" {
				w.Header().Set("X-Fleet-Builtin-Signer", signer)
			}
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	verify, probe := r.verify, r.probe
	r.verify = func(ctx context.Context, final bool) error {
		err := verify(ctx, final)
		r.signer = signer
		return err
	}
	r.probe = func(ctx context.Context, ep providerEndpoint) error {
		if err := r.probePort(ctx, ep, server.Listener.Addr().(*net.TCPAddr).Port); err != nil {
			return err
		}
		return probe(ctx, ep)
	}
	f.writes = nil
	for _, defect := range []string{"standing", "jwks", "console", ""} {
		standing.Store(0)
		fault.Store(defect)
		err = f.handoff("install", "attach")
		if defect == "" {
			require.NoError(t, err)
			require.EqualValues(t, 2, standing.Load())
			require.NoError(t, r.exposure(ctx, 2))
			return
		}
		require.Error(t, err, defect)
		require.NotContains(t, f.writes, "create "+issuerRoute)
		require.NotContains(t, f.writes, "create "+consoleRoute)
		require.NoError(t, r.exposure(ctx, 0))
	}
}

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
	require.True(t, contradicted(err))
	require.NotContains(t, err.Error(), providerDryRunCanary)
	f.r.certs[0].leaf = []byte("unexpected")
	require.True(t, contradicted(f.r.upgradeStanding(ctx, port)))
	require.Equal(t, int32(2), calls.Load())
	s.Close()
	err = f.r.upgradeStanding(ctx, port)
	require.Error(t, err)
	require.False(t, contradicted(err), "a lost connection is not an answer")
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
