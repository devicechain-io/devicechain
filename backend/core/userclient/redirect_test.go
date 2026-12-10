// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package userclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// crossHostRedirect answers every request with a 307 to a sink reached under a DIFFERENT
// hostname ("localhost" rather than the 127.0.0.1 httptest serves on), and counts what
// reached the sink. 307 is the status that makes net/http re-send a POST body.
type crossHostRedirect struct {
	redirector *httptest.Server
	sink       *httptest.Server
	hits       atomic.Int32
	passwords  atomic.Int32 // sink requests whose body carried the login password
}

const redirectPassword = "pw-must-not-travel"
const redirectLocationMarker = "reflected-secret-in-location"

func newCrossHostRedirect(t *testing.T) *crossHostRedirect {
	t.Helper()
	f := &crossHostRedirect{}
	f.sink = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if b, _ := io.ReadAll(r.Body); strings.Contains(string(b), redirectPassword) {
			f.passwords.Add(1)
		}
		writeErrors(w, "sink")
	}))
	t.Cleanup(f.sink.Close)
	sinkURL := strings.Replace(f.sink.URL, "127.0.0.1", "localhost", 1)
	if sinkURL == f.sink.URL {
		t.Fatalf("httptest served %s, not 127.0.0.1; the fixture cannot name a second host", f.sink.URL)
	}
	f.redirector = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sinkURL+"?echo="+redirectLocationMarker, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(f.redirector.Close)
	return f
}

// The negative control: a client outside this package, following anywhere, DOES carry
// the login body, password and all, to the other host. So the zero the tests below
// assert is the policy refusing, not a sink the fixture could never reach. (Login can no
// longer be the control: it now applies the shared check before any caller policy.)
func TestCrossHostRedirectFixtureReachesTheSinkWithoutTheSharedCheck(t *testing.T) {
	f := newCrossHostRedirect(t)
	follow := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return nil }}
	resp, err := follow.Post(f.redirector.URL, "application/json",
		strings.NewReader(`{"variables":{"password":"`+redirectPassword+`"}}`))
	if err == nil {
		resp.Body.Close()
	}
	if f.passwords.Load() != 1 {
		t.Fatalf("a follow-anywhere client did not carry the password to the sink (hits=%d, err=%v); "+
			"the fixture cannot show a refused redirect", f.hits.Load(), err)
	}
}

func TestLoginChecksHostBeforeCallingRedirectPolicy(t *testing.T) {
	f := newCrossHostRedirect(t)
	var calls int
	_, err := Login(context.Background(), &http.Client{
		Transport:     sharedTransport,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { calls++; return nil },
	}, f.redirector.URL, "u@x", redirectPassword)
	if err == nil || calls != 0 || f.hits.Load() != 0 {
		t.Fatalf("cross-host redirect: err=%v, callback calls=%d, sink hits=%d", err, calls, f.hits.Load())
	}
}

// A login never follows a redirect to another host, on the package's own client or on a
// caller's client that stated no redirect policy.
func TestLoginDoesNotFollowACrossHostRedirect(t *testing.T) {
	for name, httpc := range map[string]*http.Client{
		"package default":          nil,
		"caller client, no policy": {Transport: &http.Transport{}, Timeout: 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCrossHostRedirect(t)
			_, err := Login(context.Background(), httpc, f.redirector.URL, "u@x", redirectPassword)
			if err == nil || !strings.Contains(err.Error(), "refusing to follow a redirect") {
				t.Fatalf("Login err = %v, want the cross-host redirect refused", err)
			}
			if strings.Contains(err.Error(), redirectLocationMarker) {
				t.Fatalf("Login err exposed Location: %v", err)
			}
			if n := f.hits.Load(); n != 0 {
				t.Fatalf("the other host received %d request(s), %d carrying the password", n, f.passwords.Load())
			}
		})
	}
}

func TestTransportErrorUsesOnlyTheOriginalEndpointOrigin(t *testing.T) {
	const secret = "endpoint-private-marker"
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	endpoint := strings.Replace(srv.URL, "://", "://user:"+secret+"@", 1) + "/" + secret + "?echo=" + secret
	_, err := Login(t.Context(), nil, endpoint, "u@x", "pw")
	if err == nil || !strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected only the original endpoint origin, got %v", err)
	}
}

// A same-host redirect is still followed: the ingress answering 308 from one path or
// scheme to another on the same name is the case that happens, and refusing it would
// break a working login for no gain.
func TestLoginFollowsASameHostRedirect(t *testing.T) {
	stub := &authStub{selectExp: farFuture()}
	target := httptest.NewServer(http.HandlerFunc(stub.handler))
	defer target.Close()
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusPermanentRedirect)
	}))
	defer hop.Close()

	ia, err := Login(context.Background(), nil, hop.URL, "u@x", "pw")
	if err != nil {
		t.Fatalf("Login over a same-host 308: %v", err)
	}
	if ia.IdentityToken != "id-tok" {
		t.Fatalf("identity token = %q, want the target's", ia.IdentityToken)
	}
}

func TestLoginHonorsTheCallersPolicyOnSafeRedirects(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/other?echo="+redirectLocationMarker, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	in := &http.Client{
		Transport: &http.Transport{},
		Timeout:   time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			calls++
			return http.ErrUseLastResponse
		},
	}
	_, err := Login(t.Context(), in, srv.URL, "u@x", "pw")
	if calls != 1 || err == nil || !strings.Contains(err.Error(), "returned 307") || strings.Contains(err.Error(), redirectLocationMarker) {
		t.Fatalf("caller stopping a same-host redirect: callback calls=%d, err=%v", calls, err)
	}
}
