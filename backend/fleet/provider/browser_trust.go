// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/golang-jwt/jwt/v5"
)

// IDTokenVerifier is bound at startup to one issuer, client and independently
// trusted key set. Verify must authenticate the signature, issuer, audience and
// expiry. The browser handler additionally checks the transaction and claims.
type IDTokenVerifier interface {
	Verify(context.Context, string) (*oidc.IDToken, error)
}

// BrowserStanding is the live, uncached UM check used by the built-in login.
type BrowserStanding = commitpoint.Standing

// BrowserIssuer comes from trusted provisioning and pinned discovery. Transport
// must authenticate the token endpoint with this issuer's TLS trust roots.
// The verifier and transport are never selected by inspecting a credential.
type BrowserIssuer struct {
	Issuer, ClientID  string
	AuthURL, TokenURL string
	Transport         http.RoundTripper
	Verifier          IDTokenVerifier
}

// OIDC parses the payload only after the selected S5 trust root has
// authenticated the signed bytes. No discovery or key selection from claims.
type pinnedKeys struct {
	trust *KeyTrust
	mode  IdentityIssuerMode
}

func (k pinnedKeys) VerifySignature(ctx context.Context, raw string) ([]byte, error) {
	if err := k.trust.VerifyIDTokenClaims(ctx, k.mode, raw, jwt.MapClaims{}); err != nil {
		return nil, err
	}
	return base64.RawURLEncoding.DecodeString(strings.Split(raw, ".")[1])
}

func (t *KeyTrust) BrowserIssuer(mode IdentityIssuerMode) *BrowserIssuer {
	issuer := t.issuers[mode]
	if issuer == nil {
		return nil
	}
	p := issuer.pins
	return &BrowserIssuer{Issuer: p.Issuer, ClientID: p.ClientID, AuthURL: p.AuthorizationURL, TokenURL: p.TokenURL, Transport: issuer.client.Transport,
		Verifier: oidc.NewVerifier(p.Issuer, pinnedKeys{t, mode}, &oidc.Config{ClientID: p.ClientID, SupportedSigningAlgs: []string{"RS256"}})}
}
