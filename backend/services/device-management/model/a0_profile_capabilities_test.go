// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/semantic/capability"
	"github.com/stretchr/testify/require"
)

func capabilityModelFixture(t *testing.T) (*Api, context.Context, *DeviceProfile) {
	t.Helper()
	api, ctx := semanticTestApi(t)
	api.ProfileCapabilitiesEnabled = true
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).AutoMigrate(&Device{}, &DeviceESIM{}))
	profile, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "lighting"})
	require.NoError(t, err)
	_, err = api.SetDeviceProfileConfigurationDeclaration(ctx, profile.Token, []ConfigurationKey{
		{Key: "dim", ValueType: "DOUBLE"},
		{Key: "output", ValueType: "DOUBLE"},
		{Key: "mode", ValueType: "STRING"},
	})
	require.NoError(t, err)
	return api, ctx, profile
}

func TestProfileBindingValidatesVocabularyAndEndpoint(t *testing.T) {
	api, ctx, profile := capabilityModelFixture(t)
	req := []ProfileCapabilityBindingInput{{Capability: capability.DimLevel, Role: capability.Setpoint, EndpointKey: "dim"}}
	_, err := api.SetDeviceProfileCapabilityBindings(ctx, profile.Token, 0, req)
	require.ErrorIs(t, err, capability.VocabularyUnavailable)
	enable(t, api, ctx, capability.LightingPackID)
	req[0].EndpointKey = "mode"
	_, err = api.SetDeviceProfileCapabilityBindings(ctx, profile.Token, 0, req)
	require.ErrorIs(t, err, capability.ProfileBindingInvalid)
	req[0].EndpointKey = "dim"
	_, err = api.SetDeviceProfileCapabilityBindings(ctx, profile.Token, 0, req)
	require.NoError(t, err)
}

func TestDiscoverProfileBindingsUsesExactVersionAndTenant(t *testing.T) {
	api, ctx, profile := capabilityModelFixture(t)
	enable(t, api, ctx, capability.LightingPackID)
	req := []ProfileCapabilityBindingInput{{Capability: capability.DimLevel, Role: capability.Setpoint, EndpointKey: "dim"}}
	_, err := api.SetDeviceProfileCapabilityBindings(ctx, profile.Token, 0, req)
	require.NoError(t, err)
	first, err := api.PublishDeviceProfile(ctx, profile.Token, nil, nil, "tester")
	require.NoError(t, err)
	req[0].EndpointKey = "output"
	_, err = api.SetDeviceProfileCapabilityBindings(ctx, profile.Token, 1, req)
	require.NoError(t, err)
	_, err = api.PublishDeviceProfile(ctx, profile.Token, nil, nil, "tester")
	require.NoError(t, err)
	_, err = api.RollbackDeviceProfile(ctx, profile.Token, first.Version)
	require.NoError(t, err)

	addDevice := func(ctx context.Context) {
		t.Helper()
		typ := DeviceType{ProfileId: &profile.ID}
		typ.Token = "lamp"
		require.NoError(t, api.RDB.DB(ctx).Create(&typ).Error)
		dev := Device{DeviceTypeId: typ.ID}
		dev.Token = "light"
		require.NoError(t, api.RDB.DB(ctx).Create(&dev).Error)
	}
	addDevice(ctx)
	got, err := api.DiscoverDeviceCapabilities(ctx, "light")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, first.Version, got.ProfileVersion)
	require.Len(t, got.Bindings, 1)
	require.Equal(t, "dim", got.Bindings[0].EndpointKey)

	other := core.WithTenant(ctx, "other")
	addDevice(other)
	got, err = api.DiscoverDeviceCapabilities(other, "light")
	require.NoError(t, err)
	require.Nil(t, got)
}
