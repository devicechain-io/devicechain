// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

// Device.tokenIncarnationOpenedAt is what update-management gates inventory reports by: null for
// a device whose token was never reused, the opening for one that reused it, and an ERROR (never
// a null) for a device the incarnation row does not name as open.
func TestTokenIncarnationOpenedAtOverGraphQL(t *testing.T) {
	ctx := withAuthorities(importWireCtx(t), auth.DeviceRead, auth.DeviceWrite)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&model.DeviceTokenIncarnation{}))
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, token := range []string{"fresh", "reused", "closed"} {
		_, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	devices, err := api.DevicesByToken(ctx, []string{"reused", "closed"})
	require.NoError(t, err)
	byToken := map[string]*model.Device{}
	for _, d := range devices {
		byToken[d.Token] = d
	}
	tenant := byToken["reused"].TenantId
	opened := time.Date(2026, 12, 4, 10, 0, 0, 123456000, time.UTC)
	require.NoError(t, db.Create(&model.DeviceTokenIncarnation{TenantId: tenant, Token: "reused", Generation: 7,
		DeviceId: &byToken["reused"].ID, OpenedAt: &opened}).Error)
	require.NoError(t, db.Create(&model.DeviceTokenIncarnation{TenantId: tenant, Token: "closed", Generation: 8}).Error)

	read := func(token string) (*string, []string) {
		result := schema.Exec(ctx, `query($t: [String!]!) { devicesByToken(tokens: $t) { tokenIncarnationOpenedAt } }`,
			"", map[string]any{"t": []any{token}})
		var errs []string
		for _, e := range result.Errors {
			errs = append(errs, e.Message)
		}
		var out struct {
			DevicesByToken []struct {
				TokenIncarnationOpenedAt *string `json:"tokenIncarnationOpenedAt"`
			} `json:"devicesByToken"`
		}
		if len(result.Data) > 0 && string(result.Data) != "null" {
			require.NoError(t, json.Unmarshal(result.Data, &out))
		}
		if len(out.DevicesByToken) == 0 {
			return nil, errs
		}
		return out.DevicesByToken[0].TokenIncarnationOpenedAt, errs
	}

	got, errs := read("fresh")
	require.Empty(t, errs)
	require.Nil(t, got)

	got, errs = read("reused")
	require.Empty(t, errs)
	require.NotNil(t, got)
	parsed, err := time.Parse(time.RFC3339Nano, *got)
	require.NoError(t, err)
	require.True(t, parsed.Equal(opened), "got %s", *got)

	got, errs = read("closed")
	require.Nil(t, got)
	require.NotEmpty(t, errs, "a device without an open claim is an error, never a null")
}

func TestTokenIncarnationOpeningIsAnErrorForAScopedReader(t *testing.T) {
	ctx := auth.WithClaims(context.Background(), &auth.Claims{
		TokenType:    auth.TokenTypeAccess,
		Tenant:       "acme",
		Authorities:  []string{string(auth.DeviceRead)},
		ScopeAnchors: []string{"customer:north"},
	})
	// Exercise the field on a device the scoped reader has already been allowed to see.
	device := &DeviceResolver{}
	got, err := device.TokenIncarnationOpenedAt(ctx)
	require.ErrorIs(t, err, auth.ErrScopeUnsupported, "a hidden opening must not be reported as a successful null")
	require.Nil(t, got)
}
