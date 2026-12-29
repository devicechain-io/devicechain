// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func packageReader(tenant string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), tenant), &auth.Claims{
		Tenant: tenant, Username: "reader", TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.DeviceRead)},
	})
}

func publishPackageSource(t *testing.T, api *Api, ctx context.Context, profile, unit string) {
	t.Helper()
	p := seedProfileWithRule(t, api, ctx, profile, "hot", true)
	m := &MetricDefinition{DeviceProfileId: p.ID, MetricKey: "temp", DataType: "DOUBLE", Unit: sql.NullString{String: unit, Valid: true}}
	m.Token = "temperature"
	require.NoError(t, api.RDB.DB(ctx).Create(m).Error)
	for _, token := range []string{"cold", "extra"} {
		r := &DetectionRule{DeviceProfileId: p.ID, Enabled: true, Definition: datatypes.JSON(`{"name":"` + token + `"}`)}
		r.Token = token
		require.NoError(t, api.RDB.DB(ctx).Create(r).Error)
	}
	_, err := api.PublishDeviceProfile(ctx, profile, nil, nil, "author")
	require.NoError(t, err)
}

func TestPackagePublishedSelection(t *testing.T) {
	api := newPublishEmitTestApi(t)
	ctx := packageReader("acme")
	publishPackageSource(t, api, ctx, "room", "Cel")
	db := api.RDB.DB(ctx)
	edit := func(name, unit string) {
		require.NoError(t, db.Model(&DetectionRule{}).Where("token = ?", "hot").
			Update("definition", datatypes.JSON(`{"name":"`+name+`"}`)).Error)
		require.NoError(t, db.Model(&MetricDefinition{}).Where("token = ?", "temperature").Update("unit", unit).Error)
	}
	edit("second", "K")
	_, err := api.PublishDeviceProfile(ctx, "room", nil, nil, "author")
	require.NoError(t, err)
	edit("draft", "degF")

	got, err := api.AutomationPackageSource(ctx, "room", 1, []string{"cold", "hot"})
	require.NoError(t, err)
	require.Len(t, got.Rules, 2)
	require.Equal(t, "cold", got.Rules[0].Token)
	require.JSONEq(t, `{"name":"cold"}`, string(got.Rules[0].Definition))
	require.Equal(t, "hot", got.Rules[1].Token)
	require.JSONEq(t, `{"name":"n","type":"threshold"}`, string(got.Rules[1].Definition))
	require.Len(t, got.Metrics, 1)
	require.Equal(t, "temp", got.Metrics[0].MetricKey)
	require.Equal(t, "DOUBLE", got.Metrics[0].DataType)
	require.Equal(t, sql.NullString{String: "Cel", Valid: true}, got.Metrics[0].Unit)

	second, err := api.AutomationPackageSource(ctx, "room", 2, []string{"hot"})
	require.NoError(t, err)
	require.Len(t, second.Rules, 1)
	require.JSONEq(t, `{"name":"second"}`, string(second.Rules[0].Definition))
	require.Len(t, second.Metrics, 1)
	require.Equal(t, "K", second.Metrics[0].Unit.String)
}

func TestPackageTenantIsolation(t *testing.T) {
	api := newPublishEmitTestApi(t)
	other, ctx := packageReader("other"), packageReader("acme")
	publishPackageSource(t, api, other, "room", "K")
	for _, token := range []string{"missing", "room"} {
		got, err := api.AutomationPackageSource(ctx, token, 1, []string{"hot"})
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Nil(t, got)
	}
	publishPackageSource(t, api, ctx, "room", "Cel")
	got, err := api.AutomationPackageSource(ctx, "room", 1, []string{"hot"})
	require.NoError(t, err)
	require.Equal(t, "acme", got.Rules[0].TenantId)
	require.Equal(t, "Cel", got.Metrics[0].Unit.String)
}

func TestPackageSelectionRefusals(t *testing.T) {
	api := newPublishEmitTestApi(t)
	ctx := packageReader("acme")
	publishPackageSource(t, api, ctx, "room", "Cel")
	seedProfileWithRule(t, api, ctx, "draft", "only-draft", true)
	_, err := api.AutomationPackageSource(ctx, "room", 1, []string{"hot"})
	require.NoError(t, err)
	for _, tc := range []struct {
		profile string
		version int32
		tokens  []string
	}{
		{"draft", 1, []string{"only-draft"}},
		{"room", 2, []string{"hot"}},
		{"room", 0, []string{"hot"}},
		{"room", 1, []string{"hot", "only-draft"}},
		{"room", 1, []string{"hot", "cold", "hot"}},
		{"room", 1, []string{""}},
	} {
		got, err := api.AutomationPackageSource(ctx, tc.profile, tc.version, tc.tokens)
		require.Error(t, err, "%+v", tc)
		require.Nil(t, got)
	}
}

func TestPackageRuleLimit(t *testing.T) {
	api := newPublishEmitTestApi(t)
	ctx := packageReader("acme")
	p := seedProfileWithRule(t, api, ctx, "room", "first", true)
	tokens := []string{"first"}
	for _, token := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		r := &DetectionRule{DeviceProfileId: p.ID, Definition: datatypes.JSON(`{}`), Enabled: true}
		r.Token = token
		require.NoError(t, api.RDB.DB(ctx).Create(r).Error)
		tokens = append(tokens, token)
	}
	_, err := api.PublishDeviceProfile(ctx, "room", nil, nil, "author")
	require.NoError(t, err)
	got, err := api.AutomationPackageSource(ctx, "room", 1, tokens[:solutionwire.MaxRules])
	require.NoError(t, err)
	require.Len(t, got.Rules, 8)
	got, err = api.AutomationPackageSource(ctx, "room", 1, nil)
	require.NoError(t, err)
	require.Len(t, got.Rules, len(tokens))
	got, err = api.AutomationPackageSource(ctx, "room", 1, tokens)
	require.Error(t, err)
	require.Nil(t, got)
}

func TestPackageReader(t *testing.T) {
	api := newPublishEmitTestApi(t)
	ctx := packageReader("acme")
	publishPackageSource(t, api, ctx, "room", "Cel")
	got, err := api.AutomationPackageSource(core.WithTenant(context.Background(), "acme"), "room", 1, []string{"hot"})
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
	require.Nil(t, got)
	got, err = api.AutomationPackageSource(core.WithSystemContext(ctx), "room", 1, []string{"hot"})
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Nil(t, got)
	for name, change := range map[string]func(*auth.Claims){
		"agent":           func(c *auth.Claims) { c.ClientId = "agent" },
		"service":         func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"machine name":    func(c *auth.Claims) { c.Username = auth.ServiceAccountSubjectPrefix + "robot" },
		"machine subject": func(c *auth.Claims) { c.Subject = auth.ServiceAccountSubjectPrefix + "robot" },
		"customer":        func(c *auth.Claims) { c.ScopeAnchors = []string{"customer:mine"} },
		"group":           func(c *auth.Claims) { c.ScopeAnchors = []string{"group:mine"} },
		"empty scope":     func(c *auth.Claims) { c.ScopeAnchors = []string{} },
		"missing read":    func(c *auth.Claims) { c.Authorities = []string{string(auth.EventRead)} },
		"wrong tenant":    func(c *auth.Claims) { c.Tenant = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			reader := packageReader("acme")
			claims, _ := auth.ClaimsFromContext(reader)
			change(claims)
			got, err := api.AutomationPackageSource(reader, "room", 1, []string{"hot"})
			require.ErrorIs(t, err, auth.ErrForbidden)
			require.Nil(t, got)
		})
	}
}
