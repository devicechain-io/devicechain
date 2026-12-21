// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
)

// 🔴 AN UPDATE MUST NOT REWRITE CREDENTIAL MATERIAL THE CREATE STORED VERBATIM.
//
// This is the defect the whole partial-update arc exists to remove, in the one place
// it did the most damage — and it was reintroduced by the fix, from the other side.
// The required fold TRIMMED what it accepted, while no create path trims, so:
//
//	create with " s3cret "                 -> stored " s3cret "
//	restate the same secret on update      -> stored "s3cret"
//	the fleet presenting its created secret -> "provision secret did not match"
//
// A client that reads an entity and sends its fields back is not exotic: it is what
// every convergence loop does, including the simulator's own ensure* paths, whose
// comment describes the request as a full restatement. So a padded secret — legal on
// create today — was silently rotated by an edit that reported success, and the whole
// fleet stopped registering.
//
// These drive the real Api rather than the fold, because the fold passing in isolation
// is exactly what was true while this was broken: the asymmetry lives BETWEEN create
// and update, so only a test that uses both can see it.

func TestRestatingAProvisioningProfileDoesNotRotateItsSecret(t *testing.T) {
	api := newPartialUpdateApi(t, append(append([]any{}, deviceProfileTables...), &ProvisioningProfile{})...)
	ctx := partialUpdateCtx()
	if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "dt"}); err != nil {
		t.Fatalf("seed device type: %v", err)
	}
	// The key is padded on purpose: CreateProvisioningProfile stores it exactly, so this is a
	// value a real profile can hold.
	seeded, err := api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{
		Token: "pp-1", ProvisionKey: " fleet-key ",
		Strategy: string(ProvisionAllowNew), DeviceTypeToken: "dt", Enabled: true,
	})
	if err != nil {
		t.Fatalf("seed provisioning profile: %v", err)
	}
	issued := seeded.IssuedSecret

	// The restatement: every field sent back exactly as stored.
	if _, err := api.UpdateProvisioningProfile(ctx, "pp-1", &ProvisioningProfileUpdateRequest{
		ProvisionKey:    dcgraphql.OptionalStringOf(" fleet-key "),
		Strategy:        dcgraphql.OptionalStringOf(string(ProvisionAllowNew)),
		DeviceTypeToken: dcgraphql.OptionalStringOf("dt"),
		Enabled:         dcgraphql.OptionalBoolOf(true),
	}); err != nil {
		t.Fatalf("restating the stored fields was refused: %v", err)
	}

	rows, err := api.ProvisioningProfilesByToken(ctx, []string{"pp-1"})
	p := requireOne(t, "provisioning profile", rows, err)
	if got := provisionSecretStr(p.ProvisionSecretDigest, issued); got != issued {
		t.Errorf("the provision secret no longer verifies — an edit rotated it, and the fleet "+
			"presenting the issued one now fails to register (verifies as %q)", got)
	}
	if !p.ProvisionSecretIssued {
		t.Error("an edit cleared the issued marker, which sends the whole fleet away with a 401")
	}
	if p.ProvisionKey != " fleet-key " {
		t.Errorf("provisionKey = %q, want %q — the key a fleet presents to be LOOKED UP was "+
			"rewritten, so nothing resolves to this profile any more", p.ProvisionKey, " fleet-key ")
	}
}

func TestRestatingACredentialIdDoesNotRewriteIt(t *testing.T) {
	const padded = " a-minted-bearer-0123456789abcdef "
	api := newPartialUpdateApi(t, append(append([]any{}, deviceProfileTables...), &DeviceCredential{}, &DeviceReplacement{})...)
	ctx := partialUpdateCtx()
	if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "dt"}); err != nil {
		t.Fatalf("seed device type: %v", err)
	}
	if _, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dev", DeviceTypeToken: "dt"}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	if _, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{
		Token: "dcred-1", DeviceToken: "dev", CredentialType: string(CredentialAccessToken),
		CredentialId: padded, Enabled: true,
	}); err != nil {
		t.Fatalf("seed credential: %v", err)
	}

	if _, err := api.UpdateDeviceCredential(ctx, "dcred-1", &DeviceCredentialUpdateRequest{
		CredentialType: dcgraphql.OptionalStringOf(string(CredentialAccessToken)),
		CredentialId:   dcgraphql.OptionalStringOf(padded),
		Enabled:        dcgraphql.OptionalBoolOf(true),
	}); err != nil {
		t.Fatalf("restating the stored fields was refused: %v", err)
	}

	rows, err := api.DeviceCredentialsByToken(ctx, []string{"dcred-1"})
	c := requireOne(t, "device credential", rows, err)
	// The id is stored as the token's digest, byte for byte: restating it must leave the
	// stored value as it was, and the padded token (not its trimmed form) still resolves.
	if c.CredentialId != testTokenDigest(partialUpdateTenant, padded) {
		t.Errorf("credentialId = %q, want the digest of %q — the identifier the DEVICE presents at connect "+
			"time was rewritten by an edit that restated it", c.CredentialId, padded)
	}
	if _, err := api.AuthenticateDevice(ctx, &PresentedCredential{
		CredentialType: string(CredentialAccessToken), CredentialId: padded}, time.Now()); err != nil {
		t.Errorf("the token as sent no longer authenticates: %v", err)
	}
	if _, err := api.AuthenticateDevice(ctx, &PresentedCredential{
		CredentialType: string(CredentialAccessToken), CredentialId: strings.TrimSpace(padded)}, time.Now()); err == nil {
		t.Error("the trimmed token authenticates: a digest of something no device sends was stored")
	}
}

// THE COUNTERWEIGHT. Both tests above are satisfied by an update that writes nothing at
// all, so one of them has to show a real change still landing.
func TestRotatingAProvisioningSecretStillTakes(t *testing.T) {
	api := newPartialUpdateApi(t, append(append([]any{}, deviceProfileTables...), &ProvisioningProfile{})...)
	ctx := partialUpdateCtx()
	if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "dt"}); err != nil {
		t.Fatalf("seed device type: %v", err)
	}
	seeded, err := api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{
		Token: "pp-1", ProvisionKey: "fleet-key",
		Strategy: string(ProvisionAllowNew), DeviceTypeToken: "dt", Enabled: true,
	})
	if err != nil {
		t.Fatalf("seed provisioning profile: %v", err)
	}
	rotated, err := api.RotateProvisioningProfileSecret(ctx, "pp-1")
	if err != nil {
		t.Fatalf("a rotation was refused: %v", err)
	}
	rows, err := api.ProvisioningProfilesByToken(ctx, []string{"pp-1"})
	if got := provisionSecretStr(requireOne(t, "provisioning profile", rows, err).ProvisionSecretDigest,
		seeded.IssuedSecret, rotated.IssuedSecret); got != rotated.IssuedSecret || got == seeded.IssuedSecret {
		t.Fatalf("the stored secret verifies as %q, want the rotated one", got)
	}
}
