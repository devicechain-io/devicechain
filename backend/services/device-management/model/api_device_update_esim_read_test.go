// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

// 🔴 A COMMITTED UPDATE STAYS A SUCCESS WHEN THE eSIM READ FOR THE ANSWER FAILS. v1.18 had no
// eSIM part, so an update that committed returned success; the new optional part must not turn
// it into an error. The device comes back without inventory.
func TestAnUpdateThatCommittedAnswersWhenTheESIMReadFails(t *testing.T) {
	api, ctx := configTestApi(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "mode", ValueType: "STRING"}})

	// Control: with the inventory readable the update answers normally.
	got, err := api.UpdateDevice(ctx, "dev", &DeviceUpdateRequest{Name: dcgraphql.OptionalStringOf("first")})
	require.NoError(t, err)
	require.NotNil(t, got)

	require.NoError(t, api.RDB.DB(ctx).Migrator().DropTable(&DeviceESIM{}))
	_, err = api.DevicesById(ctx, []uint{got.ID})
	require.ErrorIs(t, err, errESIMRead, "control: the read really fails now")

	got, err = api.UpdateDevice(ctx, "dev", &DeviceUpdateRequest{Name: dcgraphql.OptionalStringOf("second")})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "second", got.Name.String)

	stored, err := api.deviceRowsByToken(ctx, []string{"dev"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, "second", stored[0].Name.String, "the update committed")
}
