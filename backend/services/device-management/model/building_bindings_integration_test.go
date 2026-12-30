// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func bindingPostgres(t *testing.T) (*pgFixture, *Building) {
	t.Helper()
	enableBuildingV3(t)
	was := unitWaitLimit
	t.Cleanup(func() { unitWaitLimit = was })
	unitWaitLimit = "20s"
	f := newPgFixture(t)
	f.ctx = auth.WithClaims(f.ctx, &auth.Claims{Authorities: []string{string(auth.LocationInstalledRead)}})
	f.api.SessionKicker = nil
	create := func(token string) string {
		d, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "dt-a"})
		require.NoError(t, err)
		return fmt.Sprint(d.ID)
	}
	doc := bindingDoc(buildingDocumentForTest(t, f.api, f.ctx), create("motor"), create("meter"))
	return f, seedReadyBuilding(t, f.api, f.ctx, doc)
}

func TestBindingRollbackReusePostgres(t *testing.T) {
	f, b := bindingPostgres(t)
	v, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	ok, err := f.api.DeleteDevice(f.ctx, "meter")
	require.NoError(t, err)
	require.True(t, ok)
	recreateDeviceAfterTokenQuarantine(t, f.api, f.ctx, &DeviceCreateRequest{Token: "meter", DeviceTypeToken: "dt-a"})
	current, err := f.api.BuildingByToken(f.ctx, "hq")
	require.NoError(t, err)
	saved, err := f.api.RollbackBuilding(f.ctx, "hq", v.Version, buildingStamp(current))
	require.NoError(t, err)
	require.NotContains(t, string(saved.Draft), `"meter"`)
	require.Contains(t, string(saved.Draft), `"motor"`)
}
