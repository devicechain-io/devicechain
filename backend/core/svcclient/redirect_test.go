// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
)

// redirectFixture is a peer that answers every request with a 307 to sink, and a sink
// that records whether anything reached it and what credentials it carried.
type redirectFixture struct {
	redirector *httptest.Server
	sink       *httptest.Server
	hits       atomic.Int32
	secrets    atomic.Int32 // sink requests that carried the shared service secret
	bearers    atomic.Int32 // sink requests that carried an Authorization header
}

func newRedirectFixture(t *testing.T) *redirectFixture {
	t.Helper()
	f := &redirectFixture{}
	f.sink = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		if r.Header.Get(auth.ServiceSecretHeader) != "" {
			f.secrets.Add(1)
		}
		if r.Header.Get("Authorization") != "" {
			f.bearers.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(f.sink.Close)
	// The Location keeps the request path, so the sink sees the same endpoint shape it
	// would on a real hop. 307 is the code that makes net/http re-send the POST body.
	f.redirector = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, f.sink.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(f.redirector.Close)
	return f
}

// The negative control: the fixture DOES carry a credential to the sink when the client
// runs net/http's default redirect policy, so the zero counts the tests below assert are
// the policy's doing, not a fixture that could never have been reached.
func TestRedirectFixtureReachesTheSinkUnderTheDefaultPolicy(t *testing.T) {
	f := newRedirectFixture(t)
	req, err := http.NewRequest(http.MethodPost, f.redirector.URL+auth.ServiceTokenPath, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(auth.ServiceSecretHeader, "shh")
	resp, err := (&http.Client{Transport: sharedTransport}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if f.hits.Load() != 1 || f.secrets.Load() != 1 {
		t.Fatalf("the default policy did not carry the secret to the sink (hits=%d secrets=%d); "+
			"the fixture cannot show a refused redirect", f.hits.Load(), f.secrets.Load())
	}
}

// The mint never follows a redirect. Its credential is the shared service secret in a
// custom header, which net/http keeps on a cross-host hop, beside a POST body it re-sends
// on a 307 — so following would hand the secret to whatever the Location names.
func TestMintDoesNotFollowARedirect(t *testing.T) {
	f := newRedirectFixture(t)
	c := clientFor(f.redirector, "shh")

	err := c.Query(context.Background(), f.sink.URL, "tenant-a", "query{x}", nil, nil)
	if !errors.Is(err, ErrServiceToken) {
		t.Fatalf("Query err = %v, want ErrServiceToken from a mint that was answered with a redirect", err)
	}
	if !strings.Contains(err.Error(), "307") {
		t.Fatalf("Query err = %v, want it to name the 307 the mint endpoint answered", err)
	}
	if n := f.hits.Load(); n != 0 {
		t.Fatalf("the redirect target received %d request(s) (%d with the service secret); "+
			"the mint followed the redirect", n, f.secrets.Load())
	}
}

// A query never follows a redirect either, with the minted bearer or without it, and
// that holds for the client WithQueryTimeout builds as well as the default one.
func TestQueryDoesNotFollowARedirect(t *testing.T) {
	for name, opts := range map[string][]Option{
		"default":            nil,
		"with query timeout": {WithQueryTimeout(5 * time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			var mints int32
			mint := mintServer(t, "shh", &mints)
			defer mint.Close()
			f := newRedirectFixture(t)

			c := clientFor(mint, "shh")
			for _, opt := range opts {
				opt(c)
			}
			err := c.Query(context.Background(), f.redirector.URL+"/graphql", "tenant-a", "query{x}", nil, nil)
			var se *StatusError
			if !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect {
				t.Fatalf("Query err = %v, want a StatusError carrying the peer's 307", err)
			}
			if n := f.hits.Load(); n != 0 {
				t.Fatalf("the redirect target received %d request(s) (%d with a bearer); the query "+
					"followed the redirect", n, f.bearers.Load())
			}
		})
	}
}
