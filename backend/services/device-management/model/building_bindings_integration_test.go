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
