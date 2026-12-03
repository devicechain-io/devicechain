// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
)

// mixedIssuer is user-management's Service during a rolling upgrade: ONE address, behind which
// each mint lands on either a previous-release pod or a current one. While the area is disabled
// the two disagree (503 from the old pod, 401 from the new one, the statuses the issuer's own
// tests pin); once it is enabled again both serve the grant. The test picks the pod that answers
// the next request, and every request is recorded.
type mixedIssuer struct {
	srv *httptest.Server

	mu          sync.Mutex
	enabled     bool
	newPod      bool
	mints       int
	credentials []string
}

func newMixedIssuer(t *testing.T) *mixedIssuer {
	t.Helper()
	m := &mixedIssuer{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.mints++
		m.credentials = append(m.credentials, r.Header.Get(auth.AreaCredentialHeader))
		enabled, newPod := m.enabled, m.newPod
		m.mu.Unlock()
		switch {
		case r.URL.Path != auth.AreaServiceTokenPath:
			http.Error(w, "not found", http.StatusNotFound)
		case enabled:
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "area-token", ExpiresAt: 1 << 40})
		case newPod:
			http.Error(w, "invalid area credential", http.StatusUnauthorized)
		default:
			http.Error(w, "area-bound service-token minting is not configured", http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mixedIssuer) route(newPod bool) {
	m.mu.Lock()
	m.newPod = newPod
	m.mu.Unlock()
}

func (m *mixedIssuer) enable() {
	m.mu.Lock()
	m.enabled = true
	m.mu.Unlock()
}

func (m *mixedIssuer) seen() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mints
}

// One long-lived area-bound Client, as a service holds one, calls through a disabled area's mixed
// old/new issuer pods and then through its re-enable. What it must hold is what the 401 leans on:
//
//   - the old pod's 503 is an outage (IsUnavailable) and the new pod's 401 is a refusal (not);
//   - NEITHER answer is remembered: every later call asks the issuer again, whichever answer came
//     before it, so a refusal cannot outlive the condition that caused it;
//   - the first call after re-enable mints and reaches its target, whichever pod serves it.
//
// The Client schedules no retries of its own. Recovery is "the next call", and that is the only
// bound asserted here: the number of calls it takes (one), not a duration.
func TestAreaBoundClientRecoversAcrossMixedIssuerPods(t *testing.T) {
	for _, recoverOnNewPod := range []bool{false, true} {
		name := "re-enabled mint served by the old pod"
		if recoverOnNewPod {
			name = "re-enabled mint served by the new pod"
		}
		t.Run(name, func(t *testing.T) {
			withAreaCredential(t, testAreaCredential)
			issuer := newMixedIssuer(t)
			um := &recordingUM{srv: issuer.srv}

			var targetMu sync.Mutex
			var bearers []string
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetMu.Lock()
				bearers = append(bearers, r.Header.Get("Authorization"))
				targetMu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
			}))
			t.Cleanup(target.Close)
			reached := func() []string {
				targetMu.Lock()
				defer targetMu.Unlock()
				return append([]string(nil), bearers...)
			}

			c := New(um.cfg(), "the-shared-secret", "automation", []string{string(auth.DeviceRead)})
			query := func() error {
				return c.Query(context.Background(), target.URL, "tenant-a", "query{x}", nil, nil)
			}

			// Disabled. old, new, old, new, then new, new, old: every ordering of the two answers,
			// including a refusal straight after a refusal.
			for i, newPod := range []bool{false, true, false, true, true, true, false} {
				issuer.route(newPod)
				before := issuer.seen()
				err := query()
				if !errors.Is(err, ErrServiceToken) {
					t.Fatalf("call %d: err = %v, want ErrServiceToken", i, err)
				}
				wantStatus, wantUnavailable := http.StatusServiceUnavailable, true
				if newPod {
					wantStatus, wantUnavailable = http.StatusUnauthorized, false
				}
				var se *StatusError
				if !errors.As(err, &se) || se.Status != wantStatus {
					t.Fatalf("call %d: status not carried, want %d: %v", i, wantStatus, err)
				}
				if got := IsUnavailable(err); got != wantUnavailable {
					t.Fatalf("call %d: IsUnavailable(%d) = %v, want %v", i, wantStatus, got, wantUnavailable)
				}
				if got := issuer.seen() - before; got != 1 {
					t.Fatalf("call %d: %d mint requests reached the issuer, want exactly 1 (a failed mint was remembered, or retried in-call)", i, got)
				}
				if c.token != "" {
					t.Fatalf("call %d: a token was cached from a failed mint", i)
				}
			}
			if got := reached(); len(got) != 0 {
				t.Fatalf("the target was called without a token: %v", got)
			}

			// Re-enabled. The very next call recovers; nothing has to expire first.
			issuer.enable()
			issuer.route(recoverOnNewPod)
			before := issuer.seen()
			if err := query(); err != nil {
				t.Fatalf("first call after re-enable: %v", err)
			}
			if got := issuer.seen() - before; got != 1 {
				t.Fatalf("first call after re-enable made %d mint requests, want 1", got)
			}
			// And the token it minted is the one in use: a second call rides the cache.
			if err := query(); err != nil {
				t.Fatalf("second call after re-enable: %v", err)
			}
			if got := issuer.seen() - before; got != 1 {
				t.Fatalf("a successful mint was not cached: %d mint requests for two calls", got)
			}
			got := reached()
			if len(got) != 2 || got[0] != "Bearer area-token" || got[1] != "Bearer area-token" {
				t.Fatalf("target saw %v, want two calls bearing the minted token", got)
			}

			issuer.mu.Lock()
			defer issuer.mu.Unlock()
			for i, cred := range issuer.credentials {
				if cred != testAreaCredential {
					t.Fatalf("mint %d did not present the area credential", i)
				}
			}
		})
	}
}
