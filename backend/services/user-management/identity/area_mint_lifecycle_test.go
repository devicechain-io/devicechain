// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
