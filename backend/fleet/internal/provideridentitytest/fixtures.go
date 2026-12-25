// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package provideridentitytest supplies signed credentials for fleet identity tests.
package provideridentitytest

import (
	"crypto/rsa"
	"maps"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

const (
	BuiltinIssuer  = "https://provider-um.example.test/identity"
	ExternalIssuer = "https://external.example.test/identity"
	ManagedIssuer  = "https://managed-um.example.test/identity"
	ClientID       = "fleet-console"
	Nonce          = "fixture-nonce"
	Principal      = "operator@example.test"
	BuiltinSub     = "builtin-opaque-subject"
	ExternalSub    = "External-Subject"
	Epoch          = auth.SessionEpoch("original-epoch")
	RecreatedEpoch = auth.SessionEpoch("recreated-epoch")
	SID            = auth.SessionID("11c05b88-96cd-4b5a-a301-f5febaf1c8b1")
	RecreatedSID   = auth.SessionID("28d07d1c-2925-46a5-8083-84328d5a7acc")
)

type Fixtures struct {
	Now              time.Time
	BuiltinKeys      map[string]*rsa.PublicKey
	ExternalKeys     map[string]*rsa.PublicKey
	ManagedKeys      map[string]*rsa.PublicKey
	BuiltinIDToken   string
	ExternalIDToken  string
	RecreatedIDToken string
	ManagedIDToken   string
	WrongKeyIDToken  string
	BuiltinBearer    string
	RecreatedBearer  string
	// ManagedBearer is a genuine managed-instance identity token re-signed by the
	// trusted key, so only its issuer differs. WrongKeyBearer names the built-in
	// issuer and key ID but is signed by the managed instance.
	ManagedBearer  string
	WrongKeyBearer string
}

func New(t testing.TB) Fixtures {
	t.Helper()
	builtin, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	external, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	managed, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	kid := auth.Thumbprint(&builtin.PublicKey)
	// Spell the claims independently of the production struct's JSON tags.
	claims := jwt.MapClaims{
		"iss": BuiltinIssuer, "sub": BuiltinSub, "aud": ClientID, "nonce": Nonce,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"auth_time": now.Add(-3 * time.Minute).Unix(), "amr": auth.AmrPasswordOTP(),
		"dc_principal": Principal, "sep": Epoch, "sid": SID,
		"mfa_time": now.Add(-2 * time.Minute).Unix(),
	}
	signID := func(key *rsa.PrivateKey, overrides jwt.MapClaims) string {
		payload := maps.Clone(claims)
		maps.Copy(payload, overrides)
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, payload)
		token.Header["kid"] = kid
		raw, err := token.SignedString(key)
		require.NoError(t, err)
		return raw
	}
	bearers := auth.NewIssuer(builtin, BuiltinIssuer, 5*time.Minute, time.Hour)
	original, err := bearers.IssueIdentity(Principal, Epoch, SID, nil, nil, "original")
	require.NoError(t, err)
	recreated, err := bearers.IssueIdentity(Principal, RecreatedEpoch, RecreatedSID, nil, nil, "recreated")
	require.NoError(t, err)
	foreign, err := auth.NewIssuer(builtin, ManagedIssuer, 5*time.Minute, time.Hour).
		IssueIdentity(Principal, Epoch, SID, nil, nil, "managed")
	require.NoError(t, err)
	impostor, _, err := jwt.NewParser().ParseUnverified(original.Token, jwt.MapClaims{})
	require.NoError(t, err)
	wrongKeyBearer, err := impostor.SignedString(managed)
	require.NoError(t, err)
	recreatedIDToken := signID(builtin, jwt.MapClaims{
		"sub": "replacement-opaque-subject", "sep": RecreatedEpoch, "sid": RecreatedSID,
	})
	// The external issuer even copies the private claim names, but its
	// assertions belong to an independent grant namespace.
	externalIDToken := signID(external, jwt.MapClaims{"iss": ExternalIssuer, "sub": ExternalSub, "email": Principal})
	return Fixtures{
		Now:              now,
		BuiltinKeys:      map[string]*rsa.PublicKey{kid: &builtin.PublicKey},
		ExternalKeys:     map[string]*rsa.PublicKey{kid: &external.PublicKey},
		ManagedKeys:      map[string]*rsa.PublicKey{kid: &managed.PublicKey},
		BuiltinIDToken:   signID(builtin, nil),
		ExternalIDToken:  externalIDToken,
		RecreatedIDToken: recreatedIDToken,
		ManagedIDToken:   signID(managed, jwt.MapClaims{"iss": ManagedIssuer}),
		WrongKeyIDToken:  signID(managed, nil), // same issuer, audience and kid as the built-in token
		BuiltinBearer:    original.Token,
		RecreatedBearer:  recreated.Token,
		ManagedBearer:    foreign.Token,
		WrongKeyBearer:   wrongKeyBearer,
	}
}
