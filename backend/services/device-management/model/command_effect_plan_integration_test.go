// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/effect"
	"github.com/stretchr/testify/require"
)

func TestPostgresCommandEffectsMixedBatch(t *testing.T) {
	f := newPgFixture(t)
	f.api.EffectChecks = true
	f.ctx = auth.WithClaims(f.ctx, &auth.Claims{Tenant: f.tenant, TokenType: auth.TokenTypeAccess, Authorities: []string{"device:read", "event:read"}})
	seedDeviceProfile(t, f.api, f.ctx, "meter")
	_, err := f.api.CreateMetricDefinition(f.ctx, &MetricDefinitionCreateRequest{
		DeviceProfileToken: "meter", Token: "power", MetricKey: "watts", DataType: "DOUBLE", Unit: new("W"),
	})
	require.NoError(t, err)
	_, err = f.api.CreateCommandDefinition(f.ctx, &CommandDefinitionCreateRequest{
		DeviceProfileToken: "meter", Token: "light", CommandKey: "light", ExpectedEffect: new(lampEffect),
	})
	require.NoError(t, err)
	v, err := f.api.PublishDeviceProfile(f.ctx, "meter", nil, nil, "tester")
	require.NoError(t, err)
	_, err = f.api.CreateDeviceType(f.ctx, &DeviceTypeCreateRequest{Token: "lamp", ProfileToken: new("meter")})
	require.NoError(t, err)
	for _, kind := range []string{"lamp", "dt-a"} {
		_, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: kind, DeviceTypeToken: kind})
		require.NoError(t, err)
	}
	f.api.Replacement = testBoundary{}
	got := f.api.ResolveCommandEffects(f.ctx, []string{"lamp", "dt-a", "missing"}, "light")
	plan, err := effect.DecodePlan(got["lamp"].Plan)
	require.NoError(t, err, got["lamp"].Reason)
	require.Equal(t, uint64(v.DeviceProfileId), plan.Target.ProfileID)
	require.Equal(t, v.Version, plan.Target.Version)
	require.Equal(t, new(uint64(0)), plan.Target.Generation)
	require.Equal(t, CommandEffect{Reason: EffectAbsent}, got["dt-a"])
	require.Equal(t, CommandEffect{Reason: EffectUnavailable}, got["missing"])
}
