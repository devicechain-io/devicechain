// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ocspclient

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/stretchr/testify/require"
)

func crlServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// fetchVia fetches without the egress guard, which refuses the loopback address a test server has.
func fetchVia(t *testing.T, url string, limit int) ([]byte, Reason) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return NewCRLFetcher(NewHTTPClient(http.DefaultTransport), 1).FetchCRL(ctx, url, limit)
}

func TestFetchCRLReturnsTheList(t *testing.T) {
	srv := crlServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("list")) })
	got, reason := fetchVia(t, srv.URL, 4)
	require.Equal(t, ReasonNone, reason)
	require.Equal(t, "list", string(got))
}

// Attack: a tenant names an address inside the cluster to make the service read it.
func TestFetchCRLRefusesAPrivateAddress(t *testing.T) {
	hits := 0
	srv := crlServer(t, func(w http.ResponseWriter, _ *http.Request) { hits++; _, _ = w.Write([]byte("internal")) })
	_, reason := NewCRLFetcher(NewHTTPClient(egress.NewGuard(nil).Transport()), 1).FetchCRL(context.Background(), srv.URL, 100)
	require.Equal(t, ReasonBlocked, reason)
	require.Zero(t, hits)
}

// Attack: a public server answers with a redirect to somewhere the tenant could not name.
func TestFetchCRLDoesNotFollowARedirect(t *testing.T) {
	hits := 0
	target := crlServer(t, func(w http.ResponseWriter, _ *http.Request) { hits++; _, _ = w.Write([]byte("list")) })
	srv := crlServer(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) })
	_, reason := fetchVia(t, srv.URL, 100)
	require.Equal(t, ReasonBadResponse, reason)
	require.Zero(t, hits)
}

// Attack: a server answers without end, or with a small compressed body that expands, to fill memory.
func TestFetchCRLStopsAtTheSizeBound(t *testing.T) {
	// It never ends, so only a bounded read comes back with an answer before the deadline.
	plain := crlServer(t, func(w http.ResponseWriter, _ *http.Request) {
		for {
			if _, err := w.Write(bytes.Repeat([]byte("x"), 1<<10)); err != nil {
				return
			}
		}
	})
	_, reason := fetchVia(t, plain.URL, 100)
	require.Equal(t, ReasonTooLarge, reason)

	bomb := crlServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		_, _ = z.Write(bytes.Repeat([]byte("x"), 1<<20))
		_ = z.Close()
	})
	_, reason = fetchVia(t, bomb.URL, 10_000)
	require.Equal(t, ReasonTooLarge, reason)
}

func TestFetchCRLSaysWhyThereIsNone(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"status": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusNotFound) },
		"empty":  func(http.ResponseWriter, *http.Request) {},
	} {
		t.Run(name, func(t *testing.T) {
			_, reason := fetchVia(t, crlServer(t, h).URL, 100)
			require.Equal(t, ReasonBadResponse, reason)
		})
	}
	t.Run("slow", func(t *testing.T) {
		release := make(chan struct{})
		srv := crlServer(t, func(http.ResponseWriter, *http.Request) { <-release })
		defer close(release)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, reason := NewCRLFetcher(NewHTTPClient(http.DefaultTransport), 1).FetchCRL(ctx, srv.URL, 100)
		require.Equal(t, ReasonTimeout, reason)
	})
}
