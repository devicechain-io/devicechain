// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package diagnostics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/stretchr/testify/require"
)

const offerPath = "/instance/sample/devices/sender/diagnostics/offers"

func TestCrashOfferOff(t *testing.T) {
	s := Storage{API: &model.Api{}}
	mux := http.NewServeMux()
	s.RegisterOffers(mux, "instance")
	for _, path := range []string{offerPath, "/unknown"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		require.Equal(t, http.StatusNotFound, w.Code)
		require.Equal(t, "404 page not found\n", w.Body.String())
	}
}

func TestCrashOfferHTTP(t *testing.T) {
	s, p, req := fixture(t)
	db := p.db
	k, err := credential.DeriveDeviceSecretKey(make([]byte, 32))
	require.NoError(t, err)
	s.API.DeviceSecretKey = k
	const proof = "fixture-access-example"
	_, err = s.API.CreateDeviceCredential(db.Statement.Context, &model.DeviceCredentialCreateRequest{
		Token: "fixture", DeviceToken: "sender", CredentialType: string(model.CredentialAccessToken), CredentialId: proof, Enabled: true,
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.DiagnosticConsent{Enabled: true}).Error)
	require.NoError(t, db.Create(&model.DiagnosticConsent{DeviceID: req.DeviceID, Enabled: true}).Error)
	mux := http.NewServeMux()
	s.RegisterOffers(mux, "instance")
	post := func(path, content string) *httptest.ResponseRecorder {
		body := strings.NewReader(content)
		r := httptest.NewRequest("POST", path, body)
		r.Header.Set("Authorization", "Bearer "+proof)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code == http.StatusUnauthorized {
			require.Equal(t, len(content), body.Len())
		}
		return w
	}
	sample := `{"id":"fixture","kind":"crash","sizeBytes":42,"sha256":"` + strings.Repeat("a", 64) + `"}`
	w := post(strings.Replace(offerPath, "/sample/", "/other/", 1), sample)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, w.Body.String(), post(strings.Replace(offerPath, "/sender/", "/unknown/", 1), sample).Body.String())
	for _, bad := range []string{sample + "{}", sample + strings.Repeat(" ", 4096),
		`{"extra":1,` + sample[1:], `{"kind":"crash",` + sample[1:], strings.Replace(sample, "sha256", "SHA256", 1)} {
		require.Equal(t, http.StatusBadRequest, post(offerPath, bad).Code)
	}
	w = post(offerPath, sample)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "attemptId")
	require.NotContains(t, w.Body.String(), *req.SHA256)
	again := post(offerPath, sample)
	require.JSONEq(t, w.Body.String(), again.Body.String())
	require.Equal(t, http.StatusBadRequest, post(offerPath, "{}").Code)
	require.Equal(t, http.StatusTooManyRequests, post(offerPath, "{}").Code)
}
