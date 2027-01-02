// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package httpsink

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func partner(t *testing.T, handler http.HandlerFunc) (*http.Transport, Request) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	tr := loopbackAllowedTransport().(*http.Transport)
	tr.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
	return tr, Request{
		URL: server.URL + "/?q=private-query", Body: []byte("private-request"),
		Auth: Auth{Mode: AuthBearer}, Secret: "fictional-credential",
		Headers: map[string]string{"Authorization": "ignored", "X-DC-Tenant": "ignored"},
	}
}

func TestExchangeReplyLimit(t *testing.T) {
	for _, size := range []int{64 << 10, 64<<10 + 1} {
		payload := strings.Repeat(" ", size-2) + "{}"
		tr, req := partner(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "Bearer fictional-credential", r.Header.Get("Authorization"))
			assert.Empty(t, r.Header.Get("X-DC-Tenant"))
			w.Header().Set("Content-Type", "Application/JSON; charset=utf-8")
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, payload)
		})
		got, err := exchange(t.Context(), tr, req, ExchangeOptions{RequireJSON: true})
		require.True(t, got.MayHaveSent)
		require.Equal(t, 429, got.StatusCode)
		require.Equal(t, "30", got.RetryAfter)
		if size == 64<<10 {
			require.NoError(t, err)
			require.Equal(t, payload, string(got.Body))
		} else {
			require.Error(t, err)
			require.Nil(t, got.Body)
		}
	}
}

func TestExchangeCompressedOverflow(t *testing.T) {
	tr, req := partner(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		io.WriteString(gz, strings.Repeat("x", 64<<10+1))
		gz.Close()
	})
	got, err := exchange(t.Context(), tr, req, ExchangeOptions{})
	require.Error(t, err)
	require.Equal(t, 200, got.StatusCode)
	require.Nil(t, got.Body)
}

func TestExchangeNoRedirect(t *testing.T) {
	var followed atomic.Bool
	tr, req := partner(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/second" {
			followed.Store(true)
			return
		}
		w.Header().Set("Location", "/second")
		w.WriteHeader(http.StatusFound)
	})
	got, err := exchange(t.Context(), tr, req, ExchangeOptions{})
	require.NoError(t, err)
	require.False(t, followed.Load())
	require.Equal(t, 302, got.StatusCode)
}

func TestExchangeRejectsUnsafeReplies(t *testing.T) {
	for _, tc := range []struct{ media, body string }{
		{"text/plain", "{}"},
		{"application/json", "private-reply"},
		{"application/json", "{} {}"},
	} {
		tr, req := partner(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.media)
			io.WriteString(w, tc.body)
		})
		got, err := exchange(t.Context(), tr, req, ExchangeOptions{RequireJSON: true})
		require.Error(t, err)
		require.Equal(t, 200, got.StatusCode)
		require.Nil(t, got.Body)
		require.NotContains(t, err.Error(), "private")
	}
}

func TestExchangeSlowBody(t *testing.T) {
	release := make(chan struct{})
	tr, req := partner(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "private-reply")
		w.(http.Flusher).Flush()
		<-release
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, err := exchange(ctx, tr, req, ExchangeOptions{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, 200, got.StatusCode)
	require.Nil(t, got.Body)
}

func TestExchangeLostConnection(t *testing.T) {
	for _, phase := range []string{"during", "after", "reply"} {
		t.Run(phase, func(t *testing.T) {
			var calls atomic.Int32
			tr, req := partner(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if phase == "during" {
					io.CopyN(io.Discard, r.Body, 1)
				} else {
					io.Copy(io.Discard, r.Body)
				}
				if phase == "reply" {
					w.Header().Set("Content-Length", "100")
					io.WriteString(w, "private-reply")
					return
				}
				panic(http.ErrAbortHandler)
			})
			if phase == "during" {
				req.Body = []byte(strings.Repeat("private-request", 1<<17))
			}
			got, err := exchange(t.Context(), tr, req, ExchangeOptions{})
			require.Error(t, err)
			require.EqualValues(t, 1, calls.Load())
			require.True(t, got.MayHaveSent)
			require.Equal(t, map[string]int{"reply": 200}[phase], got.StatusCode)
			require.Nil(t, got.Body)
			require.NotContains(t, err.Error(), "private")
			require.NotContains(t, err.Error(), req.Secret)
		})
	}
}

func TestExchangeBeforeSend(t *testing.T) {
	tr, req := partner(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	got, err := Exchange(t.Context(), nil, req, ExchangeOptions{})
	require.ErrorIs(t, err, egress.ErrBlocked)
	require.Zero(t, got)

	// A failed TLS handshake closes the connection before any HTTP bytes.
	tr.TLSClientConfig = nil
	got, err = exchange(t.Context(), tr, req, ExchangeOptions{})
	require.Error(t, err)
	require.Zero(t, got)
	require.NotContains(t, err.Error(), "private-query")

	for _, target := range []string{"http://example.invalid", "https://fictional-credential@example.invalid"} {
		req.URL = target
		got, err = Exchange(t.Context(), nil, req, ExchangeOptions{})
		require.Error(t, err)
		require.Zero(t, got)
		require.NotContains(t, err.Error(), req.Secret)
	}
}
