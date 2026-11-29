// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/credential"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// floorTokens are an access token of exactly the minimum and one byte short of it.
func floorTokens() (exact, below string) {
	exact = strings.Repeat("k", credential.MinAccessTokenBytes)
	return exact, exact[:len(exact)-1]
}

// An ACCESS_TOKEN id below credential.MinAccessTokenBytes is refused on create, with
// INVALID_VALUE and a message that never repeats the token. The boundary is pinned on both
// sides.
func TestAnAccessTokenBelowTheMinimumIsRefusedOnCreate(t *testing.T) {
	api, ctx := resolveFixture(t)
	exact, below := floorTokens()
	create := func(token, id string) error {
		_, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: token, DeviceToken: "dev",
			CredentialType: string(CredentialAccessToken), CredentialId: id, Enabled: true})
		return err
	}

	require.ErrorIs(t, create("short", below), ErrAccessTokenTooShort)
	require.ErrorIs(t, create("tiny", "abc"), ErrAccessTokenTooShort)
	require.NoError(t, create("exact", exact), "a token of exactly the minimum is accepted")
	_, err := api.AuthenticateDevice(ctx, accessToken(below), time.Now())
	require.Error(t, err, "the refused token was never stored")

	require.Equal(t, "INVALID_VALUE", ErrAccessTokenTooShort.Extensions()["code"])
	require.NotContains(t, ErrAccessTokenTooShort.Error(), below)

	// The floor is the access token's: an MQTT username may still be short.
	secret := "a-long-enough-password"
	_, err = api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "basic-short-id", DeviceToken: "dev",
		CredentialType: string(CredentialMqttBasic), CredentialId: "u1", CredentialValue: &secret, Enabled: true})
	require.NoError(t, err)
}

// An update that SETS an access token id is held to the floor, including a change of type to
// ACCESS_TOKEN; one that leaves a stored short token alone is not refused over it.
func TestAnAccessTokenBelowTheMinimumIsRefusedOnUpdate(t *testing.T) {
	api, ctx := resolveFixture(t)
	exact, below := floorTokens()
	_, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "t-1", DeviceToken: "dev",
		CredentialType: string(CredentialAccessToken), CredentialId: exact, Enabled: true})
	require.NoError(t, err)

	_, err = api.UpdateDeviceCredential(ctx, "t-1", &DeviceCredentialUpdateRequest{CredentialId: dcgraphql.OptionalStringOf(below)})
	require.ErrorIs(t, err, ErrAccessTokenTooShort)
	_, err = api.AuthenticateDevice(ctx, accessToken(exact), time.Now())
	require.NoError(t, err, "a refused rotation leaves the old token working")

	_, err = api.UpdateDeviceCredential(ctx, "c-1", &DeviceCredentialUpdateRequest{
		CredentialType: dcgraphql.OptionalStringOf(string(CredentialAccessToken)),
		CredentialId:   dcgraphql.OptionalStringOf(below)})
	require.ErrorIs(t, err, ErrAccessTokenTooShort, "a change of type to ACCESS_TOKEN is held to the floor")

	// A token stored before the floor existed: an edit that does not set the id is accepted.
	require.NoError(t, api.RDB.DB(ctx).Exec("UPDATE device_credentials SET credential_id = ? WHERE token = ?",
		testTokenDigest(partialUpdateTenant, "old"), "t-1").Error)
	_, err = api.UpdateDeviceCredential(ctx, "t-1", &DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(true)})
	require.NoError(t, err, "an edit that does not rotate must not be refused over the stored token")
	_, err = api.UpdateDeviceCredential(ctx, "t-1", &DeviceCredentialUpdateRequest{CredentialId: dcgraphql.OptionalStringOf("old")})
	require.ErrorIs(t, err, ErrAccessTokenTooShort, "re-setting the short token is a rotation and is refused")
}

// A replacement that supplies its own access token is held to the floor; one that lets the
// server mint the token is not affected.
func TestAReplacementWithAShortAccessTokenIsRefused(t *testing.T) {
	api, ctx := replacementTestApi(t)
	device := seedReplacementDevice(t, api, ctx, "dozer-01")
	_, below := floorTokens()

	_, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: device.Token, CredentialId: &below},
		"tech@acme.example", time.Now())
	require.ErrorIs(t, err, ErrAccessTokenTooShort)

	result, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: device.Token},
		"tech@acme.example", time.Now())
	require.NoError(t, err, "a minted token meets the floor")
	require.GreaterOrEqual(t, len(result.NewCredential.IssuedCredentialId), credential.MinAccessTokenBytes)
}

// 🔴 AN IMPORTED ACCESS TOKEN IS NOT HELD TO THE FLOOR. An import of factory credentials
// brings over a token the device already carries, which the operator cannot lengthen without
// reflashing it, so a short one is CREATED, authenticates and is counted; and a re-run of the
// same file reports EXISTS, as a re-run of a file imported before the upgrade must. Tested at
// the import caller, through the write, not only at row validation.
func TestAnImportedShortAccessTokenIsAcceptedCountedAndReRunsAsExists(t *testing.T) {
	api, ctx := newImportApi(t)
	_, below := floorTokens()
	twenty := "abcdefghij0123456789" // the length some platforms issue
	rows := func() []*DeviceImportRow {
		return []*DeviceImportRow{credRow(1, "ACCESS_TOKEN", below, ""), credRow(2, "ACCESS_TOKEN", twenty, "")}
	}

	res := mustImport(t, api, ctx, rows(), DeviceImportModeCredentials, false)
	require.Equal(t, []string{"CREATED", "CREATED"}, outcomes(res), "%+v", res.Rows)

	before := testutil.ToFloat64(shortAccessTokenAuthentications)
	device, err := api.AuthenticateDevice(ctx, accessToken(twenty), time.Now())
	require.NoError(t, err, "an imported short token authenticates")
	require.NotNil(t, device)
	require.Equal(t, before+1, testutil.ToFloat64(shortAccessTokenAuthentications), "and is counted, so it gets rotated")

	res = mustImport(t, api, ctx, rows(), DeviceImportModeCredentials, false)
	require.Equal(t, []string{"EXISTS", "EXISTS"}, outcomes(res), "a re-run of the same file is safe")

	// The exemption is the import's alone: a single create of the same length is refused.
	_, err = api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "single", DeviceToken: "dev-0001",
		CredentialType: string(CredentialAccessToken), CredentialId: "zyxwvutsrq9876543210", Enabled: true})
	require.ErrorIs(t, err, ErrAccessTokenTooShort)
}

// 🔴 A TOKEN STORED BEFORE THE FLOOR KEEPS WORKING, AND IS COUNTED. It authenticates exactly
// as before; each authentication by it increments the counter, and one by a token at the
// floor does not.
func TestAStoredShortAccessTokenAuthenticatesAndIsCounted(t *testing.T) {
	api, ctx := resolveFixture(t)
	exact, _ := floorTokens()
	_, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "t-long", DeviceToken: "dev",
		CredentialType: string(CredentialAccessToken), CredentialId: exact, Enabled: true})
	require.NoError(t, err)
	_, err = api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "t-old", DeviceToken: "dev",
		CredentialType: string(CredentialAccessToken), CredentialId: strings.Repeat("o", credential.MinAccessTokenBytes), Enabled: true})
	require.NoError(t, err)
	// As a row written before the floor would hold it.
	require.NoError(t, api.RDB.DB(ctx).Exec("UPDATE device_credentials SET credential_id = ? WHERE token = ?",
		testTokenDigest(partialUpdateTenant, "legacy-tok"), "t-old").Error)

	before := testutil.ToFloat64(shortAccessTokenAuthentications)
	device, err := api.AuthenticateDevice(ctx, accessToken("legacy-tok"), time.Now())
	require.NoError(t, err, "a stored short token authenticates until it is rotated")
	require.NotNil(t, device)
	require.Equal(t, before+1, testutil.ToFloat64(shortAccessTokenAuthentications))

	_, err = api.AuthenticateDevice(ctx, accessToken(exact), time.Now())
	require.NoError(t, err)
	require.Equal(t, before+1, testutil.ToFloat64(shortAccessTokenAuthentications),
		"a token at the floor is not counted")

	_, err = api.AuthenticateDevice(ctx, accessToken("legacy-tox"), time.Now())
	require.Error(t, err)
	require.Equal(t, before+1, testutil.ToFloat64(shortAccessTokenAuthentications),
		"a short token that does not authenticate is not counted")
}
