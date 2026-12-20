// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

func TestProviderPrivateStanding(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	t.Setenv("DC_PROVIDER_STANDING", key)
	mux := http.NewServeMux()
	login := &config.ProviderLogin{ClientID: "fleet", Callback: "https://fleet.example/auth/callback/builtin"}
	var outage bool
	require.NoError(t, registerPrivateStanding(mux, login, func(ctx context.Context, pairs []identity.IdentitySession) ([]identity.IdentitySessionStanding, error) {
		if outage {
			return nil, errors.New("offline")
		}
		return []identity.IdentitySessionStanding{{Principal: pairs[0].Principal, Sid: pairs[0].Sid, Incarnation: "original", Qualifies: true}}, nil
	}))
	request := func(body, secret string, code int, want string) {
		r := httptest.NewRequest("POST", "https://identity/private/fleet/standing", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		require.Equal(t, code, w.Code)
		require.Equal(t, want, w.Body.String())
	}
	const probe = `{"Client":"fleet","Callback":"https://fleet.example/auth/callback/builtin"}`
	request(probe, key, 200, "registered")
	request(probe, "wrong", 403, "")
	request(strings.Replace(probe, "builtin", "external", 1), key, 400, "")
	request(strings.Replace(probe, "fleet", "other", 1), key, 400, "")
	query := strings.TrimSuffix(probe, "}") + `,"Principal":"user","Sid":"sid","Incarnation":"original"}`
	request(query, key, 200, "active")
	request(strings.Replace(query, "original", "changed", 1), key, 200, "revoked")
	outage = true
	request(query, key, 503, "")
}
