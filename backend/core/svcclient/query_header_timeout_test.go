// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
)

// Tests in this package are serial. Replace the base rather than mutate a live
// transport, scaling the production 30s header limit down without a long sleep.
func scaledHeaderTransport(t *testing.T) {
	t.Helper()
	base, pools := sharedTransport, queryTransports
	sharedTransport = base.Clone()
	sharedTransport.ResponseHeaderTimeout = 50 * time.Millisecond
	queryTransports = make(map[time.Duration]*http.Transport)
	t.Cleanup(func() {
		sharedTransport.CloseIdleConnections()
		for _, tr := range queryTransports {
			tr.CloseIdleConnections()
		}
		sharedTransport, queryTransports = base, pools
	})
}

func TestQueryWaitsForHeadersWithinItsTimeout(t *testing.T) {
	scaledHeaderTransport(t)
	var mints int32
	mint := mintServer(t, "shh", &mints)
	defer mint.Close()
	c := clientFor(mint, "shh")
	WithQueryTimeout(800 * time.Millisecond)(c)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delay := 200 * time.Millisecond // beyond the base header limit, inside the query bound
		if r.URL.Path == "/too-slow" {
			delay = 1600 * time.Millisecond
		}
		time.Sleep(delay)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ok": true}})
	}))
	defer target.Close()
	var out struct{ OK bool }
	if err := c.Query(context.Background(), target.URL, "tenant", "query{ok}", nil, &out); err != nil {
		t.Fatalf("headers inside query bound were cut off: %v", err)
	}
	if !out.OK {
		t.Fatal("query did not decode the delayed response")
	}
	// Raising the header bound must still reject responses outside the query budget.
	err := c.Query(context.Background(), target.URL+"/too-slow", "tenant", "query{ok}", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrServiceToken) {
		t.Fatalf("beyond-query-timeout control = %v, want query deadline exceeded", err)
	}
}

func TestLongQueryKeepsMintHeaderBound(t *testing.T) {
	scaledHeaderTransport(t)
	mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "token", ExpiresAt: 1 << 40})
	}))
	defer mint.Close()
	c := clientFor(mint, "shh")
	WithQueryTimeout(800 * time.Millisecond)(c)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("query reached target despite mint exceeding its header bound")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer target.Close()
	err := c.Query(context.Background(), target.URL, "tenant", "query{x}", nil, nil)
	var timeout interface{ Timeout() bool }
	if !errors.Is(err, ErrServiceToken) || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("slow mint = %v, want token timeout", err)
	}
}

func TestQueryTimeoutTransportPools(t *testing.T) {
	newClient := func(d time.Duration) *Client {
		return New(config.UserManagementConfiguration{}, "secret", "test", nil, WithQueryTimeout(d))
	}
	a, b, other := newClient(time.Minute), newClient(time.Minute), newClient(2*time.Minute)
	if a.http.Transport != b.http.Transport {
		t.Fatal("equal query timeouts do not share a connection pool")
	}
	if a.http.Transport == other.http.Transport {
		t.Fatal("distinct long query timeouts share a transport")
	}
	for _, c := range []*Client{a, other} {
		tr := c.http.Transport.(*http.Transport)
		if tr.ResponseHeaderTimeout != c.QueryTimeout() {
			t.Fatalf("header bound = %v, want %v", tr.ResponseHeaderTimeout, c.QueryTimeout())
		}
		if tr.Proxy != nil || tr.DialContext == nil || tr.TLSHandshakeTimeout != sharedTransport.TLSHandshakeTimeout ||
			tr.MaxIdleConnsPerHost != sharedTransport.MaxIdleConnsPerHost || tr.IdleConnTimeout != sharedTransport.IdleConnTimeout {
			t.Fatal("query transport lost internal routing, connection bounds or pool settings")
		}
		if c.mintHTTP.Transport != sharedTransport {
			t.Fatal("long query changed the mint pool")
		}
	}
	if sharedTransport.ResponseHeaderTimeout != 30*time.Second {
		t.Fatal("long query changed the base header timeout")
	}
	short := newClient(time.Second)
	if short.http.Transport != sharedTransport {
		t.Fatal("short query needlessly left the base pool")
	}
}
