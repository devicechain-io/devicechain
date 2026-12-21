// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/tls"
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
