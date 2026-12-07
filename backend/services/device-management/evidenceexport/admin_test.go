// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

func operatorContext(authorities ...string) context.Context {
	return auth.WithClaims(context.Background(), &auth.Claims{Username: "operator", TokenType: auth.TokenTypeIdentity, Authorities: authorities})
}

// Trust is read-only: it never initializes. Initialize is the explicit action, idempotent,
// and trust then publishes exactly the keyring's document.
func TestTheOperatorInitializesExplicitlyAndPublishesExistingTrust(t *testing.T) {
	keys := newKeyring(t)
	op := NewOperator(keys)
	read := operatorContext(string(auth.SettingsRead))
	write := operatorContext(string(auth.SettingsWrite))
	if _, _, err := op.Trust(read); !errors.Is(err, errNotInitialized) {
		t.Fatalf("trust before initialization = %v", err)
	}
	if _, err := keys.Issuer(context.Background()); err == nil {
		t.Fatal("reading trust initialized the issuer")
	}
	issuer, err := op.Initialize(write)
	if err != nil || issuer == "" {
		t.Fatalf("initialize = %q, %v", issuer, err)
	}
	if again, err := op.Initialize(write); err != nil || again != issuer {
		t.Fatalf("a second initialize = %q, %v", again, err)
	}
	got, doc, err := op.Trust(read)
	if err != nil || got != issuer {
		t.Fatalf("trust = %q, %v", got, err)
	}
	want, _ := keys.TrustBundle(context.Background())
	if !bytes.Equal(doc, want) {
		t.Fatal("published trust differs from the keyring's")
	}
	if _, err := bulkevidence.ParseTrust(bytes.NewReader(doc)); err != nil {
		t.Fatalf("published trust does not parse: %v", err)
	}
}

type trustWithoutIssuer struct {
	Keys
}

func (trustWithoutIssuer) TrustBundle(context.Context) ([]byte, error) {
	return []byte(`{}`), nil
}

func TestOperatorRefusesTrustWithoutIssuerID(t *testing.T) {
	op := NewOperator(trustWithoutIssuer{})
	issuer, doc, err := op.Trust(operatorContext(string(auth.SettingsRead)))
	if !errors.Is(err, errInvalidRegistry) || issuer != "" || doc != nil {
		t.Fatalf("Trust without an issuer ID = (%q, %q, %v), want empty issuer, nil document, and %v", issuer, doc, err, errInvalidRegistry)
	}
}

// Each call checks its own system-tier authority. A tenant access token holding "*" cannot
// satisfy it, and neither can an identity token holding the other one.
func TestTheOperatorChecksASystemAuthority(t *testing.T) {
	keys := newKeyring(t)
	op := NewOperator(keys)
	tenantStar := auth.WithClaims(context.Background(), &auth.Claims{Tenant: "tenant-a", Username: "alice",
		TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}})
	for name, ctx := range map[string]context.Context{
		"tenant access token with *": tenantStar,
		"identity without the grant": operatorContext(string(auth.SettingsRead)),
		"no claims":                  context.Background(),
	} {
		if _, err := op.Initialize(ctx); err == nil {
			t.Errorf("%s initialized the issuer", name)
		}
	}
	if _, err := keys.Issuer(context.Background()); err == nil {
		t.Fatal("a refused caller initialized the issuer")
	}
	if _, err := op.Initialize(operatorContext(string(auth.SettingsWrite))); err != nil {
		t.Fatal(err)
	}
	for name, ctx := range map[string]context.Context{
		"tenant access token with *": tenantStar,
		"identity without the grant": operatorContext(string(auth.SettingsWrite)),
	} {
		if _, _, err := op.Trust(ctx); err == nil {
			t.Errorf("%s read the trust", name)
		}
	}
	if _, _, err := op.Trust(operatorContext("*")); err != nil {
		t.Fatalf("an identity token holding * was refused: %v", err)
	}
}

func TestAnOperatorWithoutKeysRefuses(t *testing.T) {
	op := NewOperator(nil)
	if _, _, err := op.Trust(operatorContext("*")); !errors.Is(err, errKeysUnavailable) {
		t.Fatalf("trust = %v", err)
	}
	if _, err := op.Initialize(operatorContext("*")); !errors.Is(err, errKeysUnavailable) {
		t.Fatalf("initialize = %v", err)
	}
}
