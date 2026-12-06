// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-device-management/evidenceexport"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/auth/authtest"
)

func TestEvidenceBearerHTTPContract(t *testing.T) {
	authtest.RunBearerCases(t, auth.PlaneGraphQL, func(t *testing.T, c authtest.BearerCase) string {
		bearer := evidenceBearer(func() *auth.Validator { return c.Validator }, func() *auth.PlanePolicy { return c.Policy })
		service := evidenceexport.New(nil, nil, nil, nil)
		r := httptest.NewRequest(http.MethodGet, evidenceexport.DownloadPath+"?token=change", nil)
		r.Header.Set("Authorization", c.Header)
		w := httptest.NewRecorder()
		service.Handler(bearer).ServeHTTP(w, r)
		want := http.StatusUnauthorized
		if c.Outcome == "valid" {
			// The bearer table's valid fixture still has no evidence authority.
			want = http.StatusForbidden
		}
		if w.Code != want {
			t.Errorf("response = %d %q, want %d", w.Code, w.Body.String(), want)
		}
		return authtest.Response(w.Code, w.Header(), w.Body.String())
	})
}
