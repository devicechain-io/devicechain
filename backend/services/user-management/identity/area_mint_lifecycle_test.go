// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
)

func TestAreaMintDistinguishesDisabledFromUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		read   func(string) (string, error)
		status int
		count  float64
	}{
		{"no mount", func(string) (string, error) { return "", ErrAreaMintNotMounted }, http.StatusUnauthorized, 1},
		{"read failure", func(string) (string, error) { return "", errors.New("read failed") }, http.StatusServiceUnavailable, 0},
		{"parse failure", func(string) (string, error) { return "", errors.New("parse failed") }, http.StatusServiceUnavailable, 0},
		{"empty loaded set", func(string) (string, error) { return "", nil }, http.StatusServiceUnavailable, 0},
		{"short value", func(string) (string, error) { return "short", nil }, http.StatusServiceUnavailable, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := logSink.Capture(t)
			f := newAreaMintFixture(t)
			h := AreaServiceTokenHandler([]string{"automation"}, tc.read, f.issue, f.check, f.metrics)
			req := httptest.NewRequest(http.MethodPost, auth.AreaServiceTokenPath, strings.NewReader(`{"authorities":["device:read"]}`))
			req.Header.Set(auth.AreaCredentialHeader, automationCredential)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status || len(f.issued) != 0 {
				t.Fatalf("status=%d want=%d issued=%d", rec.Code, tc.status, len(f.issued))
			}
			for _, area := range []string{"automation", auth.UnknownCallerLabel} {
				for _, result := range AreaMintResults {
					want := float64(0)
					if area == auth.UnknownCallerLabel && result == AreaMintBadCredential {
						want = tc.count
					}
					if got := f.count(area, result); got != want {
						t.Fatalf("%s/%s=%v want=%v", area, result, got, want)
					}
				}
			}
			reason := "mounted credentials could not be loaded"
			if tc.status == http.StatusUnauthorized {
				reason = "no area-bound mount is configured"
			}
			if !strings.Contains(logs.String(), reason) {
				t.Fatal("missing distinct refusal reason")
			}
			if strings.Contains(logs.String(), automationCredential) || strings.Contains(rec.Body.String(), automationCredential) {
				t.Fatal("credential leaked")
			}
		})
	}
}

// The released caller classifies 503 as unavailable and other non-200 responses
// as refusal. Neither outcome is cached: the next scheduled attempt must recover.
// A virtual clock makes the one-retry-interval bound deterministic.
func TestAreaMintReleasedCallerRecoversAcrossMixedPods(t *testing.T) {
	for _, nextPod := range []int{0, 1} {
		t.Run([]string{"old pod next", "new pod next"}[nextPod], func(t *testing.T) {
			f := newAreaMintFixture(t)
			enabled := false
			read := func(string) (string, error) {
				if !enabled {
					return "", ErrAreaMintNotMounted
				}
				return f.credential("automation")
			}
			current := AreaServiceTokenHandler([]string{"automation"}, read, f.issue, f.check, f.metrics)
			// Before re-enable the baseline pod has no mount and returns its
			// established 503. With its mount restored it serves the same grant.
			baseline := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !enabled {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				current.ServeHTTP(w, r)
			})
			pods := []http.Handler{baseline, current}
			interval := time.Second
			var now time.Duration
			attempt := func(pod int) string {
				req := httptest.NewRequest(http.MethodPost, auth.AreaServiceTokenPath, strings.NewReader(`{"authorities":["device:read"]}`))
				req.Header.Set(auth.AreaCredentialHeader, automationCredential)
				rec := httptest.NewRecorder()
				pods[pod].ServeHTTP(rec, req)
				now += interval
				switch rec.Code {
				case http.StatusOK:
					return "issued"
				case http.StatusServiceUnavailable:
					return "unavailable"
				default:
					return "refused"
				}
			}
			for i := 0; i < 4; i++ {
				want := []string{"unavailable", "refused"}[i%2]
				if got := attempt(i % 2); got != want {
					t.Fatalf("attempt %d=%s want=%s", i, got, want)
				}
			}
			enabled = true
			reenabledAt := now
			if got := attempt(nextPod); got != "issued" {
				t.Fatalf("after re-enable: %s", got)
			}
			if now-reenabledAt > interval || len(f.issued) != 1 {
				t.Fatal("did not recover within one retry interval")
			}
		})
	}
}
