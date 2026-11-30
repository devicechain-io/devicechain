// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package userclient

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// bearerSink is a plain-HTTP server on the same hostname as the TLS servers below
// (httptest serves every one on 127.0.0.1, each on its own port), so the HTTPClient pin
// passes and only a TLS rule can stop a hop to it. It counts every request, and those
// that arrived carrying a bearer.
type bearerSink struct {
	srv     *httptest.Server
	hits    atomic.Int32
	bearers atomic.Int32
}

func newBearerSink(t *testing.T) *bearerSink {
	t.Helper()
	s := &bearerSink{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			s.bearers.Add(1)
		}
		writeData(w, `{"ok":true}`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// tlsPinnedClient returns HTTPClient pinned to 127.0.0.1 from a session whose client
// trusts httptest's certificate and still dials plain HTTP, so a refused hop is the
// policy's doing and not a dial or certificate failure. The session signs in against a
// plain-HTTP auth stub, which is the caller's own choice of endpoint and no redirect.
func tlsPinnedClient(t *testing.T) *http.Client {
	t.Helper()
	stub := &authStub{selectExp: farFuture()}
	auth := httptest.NewServer(http.HandlerFunc(stub.handler))
	t.Cleanup(auth.Close)
	httpc := &http.Client{Transport: tlsTransport(t), Timeout: 5 * time.Second}
	return NewTenantSession(httpc, auth.URL, "u@x", "pw", "acme").HTTPClient("127.0.0.1")
}

// tlsDowngradeChains are the chains a bearer must not follow into plaintext: a direct
// downgrade, one after another TLS hop, and one after a chain that only reached TLS
// part-way.
var tlsDowngradeChains = map[string]func(t *testing.T, sink string) string{
	"https to http": func(t *testing.T, sink string) string {
		return redirectTo(t, true, sink).URL
	},
	"https to https to http": func(t *testing.T, sink string) string {
		return redirectTo(t, true, redirectTo(t, true, sink).URL).URL
	},
	"http to https to http": func(t *testing.T, sink string) string {
		return redirectTo(t, false, redirectTo(t, true, sink).URL).URL
	},
}

// The negative control: with HTTPClient's redirect policy replaced by one that follows
// anywhere, every chain below does deliver the bearer to the plaintext sink, so the zero
// asserted by the next test is the policy refusing and not a sink the fixture could
// never reach.
func TestHTTPClientTLSDowngradeFixtureReachesTheSinkWithoutThePolicy(t *testing.T) {
	for chain, build := range tlsDowngradeChains {
		t.Run(chain, func(t *testing.T) {
			client := tlsPinnedClient(t)
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return nil }
			sink := newBearerSink(t)
			resp, err := client.Get(build(t, sink.srv.URL))
			if err != nil {
				t.Fatalf("a follow-anywhere client: %v", err)
			}
			resp.Body.Close()
			if sink.bearers.Load() != 1 {
				t.Fatalf("a follow-anywhere client carried the bearer to the plaintext sink %d time(s) (hits=%d); "+
					"the fixture cannot show a refused downgrade", sink.bearers.Load(), sink.hits.Load())
			}
		})
	}
}

// The bearer HTTPClient attaches is never sent over plaintext after the chain used TLS:
// the hop that leaves TLS is refused before it is made, so the sink sees no request at
// all, with or without a token.
func TestHTTPClientDoesNotFollowARedirectThatLeavesTLS(t *testing.T) {
	for chain, build := range tlsDowngradeChains {
		t.Run(chain, func(t *testing.T) {
			client := tlsPinnedClient(t)
			sink := newBearerSink(t)
			resp, err := client.Get(build(t, sink.srv.URL))
			if err == nil {
				resp.Body.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "it leaves TLS") {
				t.Fatalf("err = %v, want the redirect that leaves TLS refused", err)
			}
			if n := sink.hits.Load(); n != 0 {
				t.Fatalf("the plaintext sink received %d request(s), %d carrying a bearer", n, sink.bearers.Load())
			}
		})
	}
}

// An upgrade is still followed, and the TLS target receives the bearer: an ingress
// answering 308 from http to https on the same name is the redirect that does happen.
func TestHTTPClientFollowsARedirectThatUpgradesToTLS(t *testing.T) {
	var bearers atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer access-") {
			bearers.Add(1)
		}
		writeData(w, `{"ok":true}`)
	}))
	defer target.Close()
	hop := redirectTo(t, false, target.URL)

	resp, err := tlsPinnedClient(t).Get(hop.URL)
	if err != nil {
		t.Fatalf("an http to https redirect on the pinned host must be followed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || bearers.Load() != 1 {
		t.Fatalf("status = %d, bearers at the TLS target = %d; want 200 and 1", resp.StatusCode, bearers.Load())
	}
}

// A same-host https to https redirect is followed, with the bearer, to a final target that
// answers 200: the TLS rule refuses a hop that LEAVES TLS and nothing else. Without this a
// policy that refused every redirect once the chain used TLS would pass every downgrade test
// above, which only require an error and an empty sink. Each chain also records that its
// intermediate hop was reached, so a refusal one hop early is caught.
func TestHTTPClientFollowsAnHTTPSToHTTPSRedirectWithTheBearer(t *testing.T) {
	chains := map[string]int{"https to https": 1, "https to https to https": 2}
	for name, hops := range chains {
		t.Run(name, func(t *testing.T) {
			var bearers atomic.Int32
			target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer access-") {
					bearers.Add(1)
				}
				writeData(w, `{"ok":true}`)
			}))
			defer target.Close()
			var reached atomic.Int32
			url := target.URL
			for i := 0; i < hops; i++ {
				next := url
				hop := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					reached.Add(1)
					http.Redirect(w, r, next, http.StatusTemporaryRedirect)
				}))
				defer hop.Close()
				url = hop.URL
			}

			resp, err := tlsPinnedClient(t).Get(url)
			if err != nil {
				t.Fatalf("an https to https redirect on the pinned host must be followed: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || bearers.Load() != 1 || int(reached.Load()) != hops {
				t.Fatalf("status = %d, bearers at the final target = %d, hops reached = %d; want 200, 1 and %d",
					resp.StatusCode, bearers.Load(), reached.Load(), hops)
			}
		})
	}
}
