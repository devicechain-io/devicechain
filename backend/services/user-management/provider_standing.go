// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/identity"
)

// This route exists only on the dedicated provider listener. The registration
// probe is answered only after RegisterProviderOpenID verified the seed.
func registerPrivateStanding(mux *http.ServeMux, login *config.ProviderLogin, check func(context.Context, []identity.IdentitySession) ([]identity.IdentitySessionStanding, error)) error {
	secret, enabled := os.LookupEnv("DC_PROVIDER_STANDING")
	if !enabled {
		return nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(secret)
	if err != nil || len(raw) != 32 || login == nil {
		return errors.New("provider standing requires a dedicated credential and seeded login")
	}
	mux.HandleFunc("POST /private/fleet/standing", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := auth.BearerToken(r.Header)
		caller, _, err := credential.MatchSharedCredential(token, []credential.ConfiguredCredential{{Name: "fleet", Value: secret}})
		if r.TLS == nil || len(r.Header.Values("Authorization")) != 1 || !ok || err != nil || caller != "fleet" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var in struct{ Client, Callback, Principal, Sid, Incarnation string }
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || in.Client != login.ClientID || in.Callback != login.Callback {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if in.Principal == "" && in.Sid == "" && in.Incarnation == "" {
			io.WriteString(w, "registered")
			return
		}
		if in.Principal == "" || in.Sid == "" || in.Incarnation == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result, err := check(r.Context(), []identity.IdentitySession{{Principal: in.Principal, Sid: in.Sid}})
		if err != nil || len(result) != 1 || result[0].Principal != in.Principal || result[0].Sid != in.Sid {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if result[0].Qualifies && result[0].Incarnation == in.Incarnation {
			io.WriteString(w, "active")
		} else {
			io.WriteString(w, "revoked")
		}
	})
	return nil
}
