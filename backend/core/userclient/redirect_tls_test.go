// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package userclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const redirectRefreshToken = "rt-must-not-travel"

// plaintextSink is a plain-HTTP server on the same hostname as the TLS servers below
// (httptest serves every one on 127.0.0.1, each on its own port), so the hostname check
// passes and only a TLS rule can stop a hop to it. It counts every request, and those
// whose body carried a credential.
type plaintextSink struct {
	srv         *httptest.Server
	hits        atomic.Int32
	credentials atomic.Int32
}

func newPlaintextSink(t *testing.T) *plaintextSink {
	t.Helper()
	s := &plaintextSink{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), redirectPassword) || strings.Contains(string(b), redirectRefreshToken) {
			s.credentials.Add(1)
		}
		writeErrors(w, "sink")
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// redirectTo is a server (TLS or not) answering every request with a 307 to target, the
// status that makes net/http re-send a POST body.
func redirectTo(t *testing.T, tls bool, target string) *httptest.Server {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	})
	var s *httptest.Server
	if tls {
		s = httptest.NewTLSServer(h)
	} else {
		s = httptest.NewServer(h)
	}
	t.Cleanup(s.Close)
	return s
}

// tlsTransport trusts httptest's certificate (shared by every TLS server it starts) and
// still dials plain HTTP, so a refused hop is the policy's doing and not a dial failure.
func tlsTransport(t *testing.T) http.RoundTripper {
	t.Helper()
	s := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(s.Close)
	return s.Client().Transport
}

// The clients a TLS downgrade must be refused on: the package default's own policy (on a
// transport that trusts the test certificate, since the default's own transport cannot),
// and a caller client that states no policy and so has one filled in.
func downgradeClients(t *testing.T) map[string]*http.Client {
	rt := tlsTransport(t)
	return map[string]*http.Client{
		"package default policy":   {Transport: rt, Timeout: 5 * time.Second, CheckRedirect: defaultClient.CheckRedirect},
		"caller client, no policy": {Transport: rt, Timeout: 5 * time.Second},
	}
}

// The negative control: a client outside this package, following anywhere, does carry
// the login password and the refresh token from the TLS endpoint to the plaintext sink,
// so the zero asserted below is the policy refusing and not a sink the fixture could
// never reach. (Login and Refresh cannot be the control: they now apply the shared check
// before any caller policy.)
func TestTLSDowngradeFixtureReachesTheSinkWithoutTheSharedCheck(t *testing.T) {
	follow := &http.Client{
		Transport:     tlsTransport(t),
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return nil },
	}
	sink := newPlaintextSink(t)
	tlsHop := redirectTo(t, true, sink.srv.URL)
	for _, body := range []string{
		`{"variables":{"password":"` + redirectPassword + `"}}`,
		`{"variables":{"refreshToken":"` + redirectRefreshToken + `"}}`,
	} {
		resp, err := follow.Post(tlsHop.URL, "application/json", strings.NewReader(body))
		if err == nil {
			resp.Body.Close()
		}
	}
	if sink.credentials.Load() != 2 {
		t.Fatalf("a follow-anywhere client carried %d of 2 credentials to the plaintext sink (hits=%d); "+
			"the fixture cannot show a refused downgrade", sink.credentials.Load(), sink.hits.Load())
	}
}

func TestLoginAndRefreshCheckTLSBeforeCallingRedirectPolicy(t *testing.T) {
	var calls int
	follow := &http.Client{
		Transport:     tlsTransport(t),
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { calls++; return nil },
	}
	sink := newPlaintextSink(t)
	tlsHop := redirectTo(t, true, sink.srv.URL)
	_, loginErr := Login(context.Background(), follow, tlsHop.URL, "u@x", redirectPassword)
	_, refreshErr := Refresh(context.Background(), follow, tlsHop.URL, redirectRefreshToken)
	if loginErr == nil || refreshErr == nil || calls != 0 || sink.hits.Load() != 0 {
		t.Fatalf("TLS downgrade: login=%v, refresh=%v, callback calls=%d, sink hits=%d",
			loginErr, refreshErr, calls, sink.hits.Load())
	}
}

// A login or a refresh sent over TLS is never re-sent over plaintext, whether the hop
// leaves TLS directly or after another TLS hop, and a chain that reached TLS part-way
// does not leave it either.
func TestLoginAndRefreshDoNotFollowARedirectThatLeavesTLS(t *testing.T) {
	chains := map[string]func(t *testing.T, sink string) string{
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
	calls := map[string]func(httpc *http.Client, endpoint string) error{
		"login": func(httpc *http.Client, endpoint string) error {
			_, err := Login(context.Background(), httpc, endpoint, "u@x", redirectPassword)
			return err
		},
		"refresh": func(httpc *http.Client, endpoint string) error {
			_, err := Refresh(context.Background(), httpc, endpoint, redirectRefreshToken)
			return err
		},
	}
	for cname, httpc := range downgradeClients(t) {
		for chain, build := range chains {
			for call, do := range calls {
				t.Run(cname+"/"+chain+"/"+call, func(t *testing.T) {
					sink := newPlaintextSink(t)
					err := do(httpc, build(t, sink.srv.URL))
					if err == nil || !strings.Contains(err.Error(), "it leaves TLS") {
						t.Fatalf("err = %v, want the redirect that leaves TLS refused", err)
					}
					if n := sink.hits.Load(); n != 0 {
						t.Fatalf("the plaintext sink received %d request(s), %d carrying a credential", n, sink.credentials.Load())
					}
				})
			}
		}
	}
}

// An upgrade is still followed: an ingress answering 308 from http to https on the same
// name is the redirect that does happen.
func TestLoginFollowsARedirectThatUpgradesToTLS(t *testing.T) {
	stub := &authStub{selectExp: farFuture()}
	target := httptest.NewTLSServer(http.HandlerFunc(stub.handler))
	defer target.Close()
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusPermanentRedirect)
	}))
	defer hop.Close()

	for name, httpc := range map[string]*http.Client{
		"package default policy":   {Transport: target.Client().Transport, Timeout: 5 * time.Second, CheckRedirect: defaultClient.CheckRedirect},
		"caller client, no policy": {Transport: target.Client().Transport, Timeout: 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			ia, err := Login(context.Background(), httpc, hop.URL, "u@x", "pw")
			if err != nil {
				t.Fatalf("Login over an http to https 308: %v", err)
			}
			if ia.IdentityToken != "id-tok" {
				t.Fatalf("identity token = %q, want the TLS target's", ia.IdentityToken)
			}
		})
	}
}

// The chain cap is the policy's own: supplying a CheckRedirect replaces net/http's
// default, and with it the default's limit, so without the cap a same-host loop would
// run until the client's timeout. A login against a loop stops with the limit error after
// exactly maxRedirects requests, on the package default and on a caller client that
// states no policy.
func TestLoginStopsASameHostRedirectLoopAtTheLimit(t *testing.T) {
	for name, httpc := range map[string]*http.Client{
		"package default":          nil,
		"caller client, no policy": {Transport: &http.Transport{}, Timeout: 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.Redirect(w, r, r.URL.Path, http.StatusTemporaryRedirect)
			}))
			defer loop.Close()

			_, err := Login(context.Background(), httpc, loop.URL+"/graphql", "u@x", "pw")
			if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
				t.Fatalf("Login err = %v, want the redirect limit", err)
			}
			if n := hits.Load(); n != maxRedirects {
				t.Fatalf("the loop received %d request(s), want exactly %d", n, maxRedirects)
			}
		})
	}
}

// A same-host https to https redirect is followed, and the sign-in body reaches the final
// target: the TLS rule refuses only a hop that leaves TLS. The downgrade tests above need
// only an error and an empty sink, so a policy refusing every redirect after TLS would pass
// them all; this is what fails it.
func TestLoginFollowsAnHTTPSToHTTPSRedirect(t *testing.T) {
	for cname, httpc := range downgradeClients(t) {
		for _, hops := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d hop(s)", cname, hops), func(t *testing.T) {
				stub := &authStub{selectExp: farFuture()}
				target := httptest.NewTLSServer(http.HandlerFunc(stub.handler))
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
				ia, err := Login(context.Background(), httpc, url, "u@x", "pw")
				if err != nil {
					t.Fatalf("Login over an https to https redirect: %v", err)
				}
				if ia.IdentityToken != "id-tok" || int(reached.Load()) != hops {
					t.Fatalf("identity token = %q, hops reached = %d; want the final target's and %d", ia.IdentityToken, reached.Load(), hops)
				}
				stub.mu.Lock()
				logins := stub.logins
				stub.mu.Unlock()
				if logins != 1 {
					t.Fatalf("the final target saw %d login(s), want 1", logins)
				}
			})
		}
	}
}
