// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// WithNotAfter shortens a token's life and never lengthens it.
func TestWithNotAfterOnlyShortens(t *testing.T) {
	iss, _, _ := amrFixture(t)
	own := issued(t, iss)
	soon := time.Now().Add(30 * time.Second).Truncate(time.Second)
	if got := issued(t, iss, WithNotAfter(soon)); !got.Equal(soon) {
		t.Fatalf("expires %v, want %v", got, soon)
	}
	for _, at := range []time.Time{{}, time.Now().Add(1000 * time.Hour)} {
		if got := issued(t, iss, WithNotAfter(at)); got.Sub(own).Abs() > 5*time.Second {
			t.Fatalf("bound %v: expires %v, want about %v", at, got, own)
		}
	}
}

func issued(t *testing.T, iss *Issuer, opts ...MintOption) time.Time {
	t.Helper()
	tok, err := iss.IssueTenantAccess("acme", "a@acme.com", nil, nil, false, "j", opts...)
	if err != nil {
		t.Fatal(err)
	}
	var claims jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(tok.Token, &claims); err != nil {
		t.Fatal(err)
	}
	if tok.ExpiresAt.Unix() != claims.ExpiresAt.Unix() {
		t.Fatalf("answered %v, signed %v", tok.ExpiresAt, claims.ExpiresAt)
	}
	return claims.ExpiresAt.Time
}
