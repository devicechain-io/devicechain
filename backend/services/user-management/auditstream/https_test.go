// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/webhooksig"
	"github.com/stretchr/testify/require"
)

func receiver(t *testing.T, handler http.HandlerFunc) (*Sender, string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	sender := NewSender(egress.NewGuard([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}))
	// Trust the test certificate while exercising the production dial path.
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	sender.transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	return sender, server.URL
}

func signingKeys(t *testing.T) []string {
	t.Helper()
	current, err := webhooksig.GenerateSecret()
	require.NoError(t, err)
	previous, err := webhooksig.GenerateSecret()
	require.NoError(t, err)
	return []string{current, previous}
}

func TestSignedAttemptVerifiesFreshBytesWithBothKeys(t *testing.T) {
	keys := signingKeys(t)
	const id = "fixture-batch"
	var calls atomic.Int32
	bodies := []string{`[{"actor":"fixture"}]`, "[{}]\n"}
	sender, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		raw, err := io.ReadAll(r.Body)
		if err != nil || i >= len(bodies) || string(raw) != bodies[i] || r.Method != http.MethodPost ||
			r.URL.Path != "/audit" || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get(webhooksig.HeaderID) != id {
			t.Error("unexpected audit POST, identity or bytes")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, key := range keys {
			if err := webhooksig.Verify(r.Header, raw, time.Now(), 0, key); err != nil {
				t.Errorf("receiver verification failed: %v", err)
			}
		}
		if i == 0 {
			// Acceptance followed by a lost reply. Only the caller may retry.
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	require.Equal(t, ErrUnconfirmed, sender.SendAttempt(t.Context(), url+"/audit", keys, id, []byte(bodies[0])))
	require.Equal(t, int32(1), calls.Load())
	require.NoError(t, sender.SendAttempt(t.Context(), url+"/audit", keys, id, []byte(bodies[1])))
	require.Equal(t, int32(2), calls.Load())
}

func TestAttemptRejectsUnlistedDNSAnswer(t *testing.T) {
	var hits atomic.Int32
	allowed, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	keys := signingKeys(t)
	blocked := NewSender(egress.NewGuard([]netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}))
	blocked.transport.TLSClientConfig = allowed.transport.TLSClientConfig.Clone()
	// localhost resolves to loopback. A certificate failure alone cannot prove
	// that the guard refused the resolved address before connecting.
	for _, target := range []string{strings.Replace(url, "127.0.0.1", "localhost", 1), url} {
		err := blocked.SendAttempt(t.Context(), target, keys, "fixture", []byte("[]"))
		require.Equal(t, ErrBlocked, err)
	}
	require.Zero(t, hits.Load())
	require.NoError(t, allowed.SendAttempt(t.Context(), url, keys, "fixture", []byte("[]")))
	require.Equal(t, int32(1), hits.Load())
}

func TestAttemptRechecksChangedAddressOnRetry(t *testing.T) {
	var hits atomic.Int32
	sender, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	// Simulate two answers for the same name. Keep the real listed dialer
	// and verify the test certificate against its loopback IP.
	sender.transport.TLSClientConfig.ServerName = "127.0.0.1"
	dial := sender.transport.DialContext
	var attempts atomic.Int32
	sender.transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host := "127.0.0.1"
		if attempts.Add(1) > 1 {
			host = "127.0.0.2"
		}
		return dial(ctx, network, strings.Replace(address, "localhost", host, 1))
	}
	target := strings.Replace(url, "127.0.0.1", "localhost", 1)
	keys := signingKeys(t)
	require.NoError(t, sender.SendAttempt(t.Context(), target, keys, "fixture", []byte("[]")))
	require.Equal(t, ErrBlocked, sender.SendAttempt(t.Context(), target, keys, "fixture", []byte("[]")))
	require.Equal(t, int32(1), hits.Load())
}

func TestAttemptRejectsRedirect(t *testing.T) {
	var hits atomic.Int32
	sender, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/next" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
	})
	err := sender.SendAttempt(t.Context(), url, signingKeys(t), "fixture", []byte("[]"))
	require.Equal(t, ErrRefused, err)
	require.Equal(t, int32(1), hits.Load())
}

func TestAttemptRefusesInvalidInputBeforeSending(t *testing.T) {
	var hits atomic.Int32
	sender, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	})
	keys := signingKeys(t)
	body := []byte("[]")
	for _, target := range []string{
		"", "https://:443", "https://fixture-user@example.invalid",
		strings.Replace(url, "https:", "http:", 1),
		url + "?fixture", url + "?", url + "#fixture", url + "#",
	} {
		require.Equal(t, ErrDestination, sender.SendAttempt(t.Context(), target, keys, "fixture", body))
	}
	for _, bad := range [][]string{nil, {""}, {keys[0], "invalid fixture"}} {
		require.Equal(t, ErrSigning, sender.SendAttempt(t.Context(), url, bad, "fixture", body))
	}
	for _, id := range []string{"", " ", "fixture\nheader"} {
		require.Error(t, sender.SendAttempt(t.Context(), url, keys, id, body))
	}
	require.Equal(t, ErrBatch, sender.SendAttempt(t.Context(), url, keys, "fixture", nil))
	require.Equal(t, ErrBlocked, NewSender(nil).SendAttempt(t.Context(), url, keys, "fixture", body))
	require.Zero(t, hits.Load())
}

func TestAttemptSuppressesEchoes(t *testing.T) {
	keys := signingKeys(t)
	body := []byte(`[{"operation":"fixture-canary"}]`)
	sender, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(bytes.Join([][]byte{raw, []byte(r.Header.Get(webhooksig.HeaderSignature)), []byte(keys[0])}, nil))
	})
	err := sender.SendAttempt(t.Context(), url+"/private-fixture", keys, "fixture", body)
	require.Equal(t, ErrRefused, err)
	require.Equal(t, "audit receiver refused batch", err.Error())
	// A malformed redirect can also put reflected text into a transport error.
	broken, target := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/%zz-fixture-canary")
		w.WriteHeader(http.StatusFound)
	})
	require.Equal(t, ErrUnconfirmed, broken.SendAttempt(t.Context(), target+"/private-fixture", keys, "fixture", body))
}

func TestAttemptDeadlineIncludesStalledSuccessBody(t *testing.T) {
	var started atomic.Bool
	sender, url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started.Store(true)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
			t.Error("attempt left the receiver waiting")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	before := time.Now()
	err := sender.SendAttempt(ctx, url, signingKeys(t), "fixture", []byte("[]"))
	elapsed := time.Since(before)
	require.True(t, started.Load())
	require.Equal(t, ErrTimeout, err)
	require.GreaterOrEqual(t, elapsed, 5*time.Second)
	require.Less(t, elapsed, 8*time.Second)
}
