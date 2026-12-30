// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRoomFencePostgres(t *testing.T) {
	for _, race := range []string{"create", "bind"} {
		t.Run(race, func(t *testing.T) {
			f := newPgFixture(t)
			ctx := roomAuthor(t, f.api, f.tenant)
			b := seedReadyBuilding(t, f.api, ctx, buildingDocumentForTest(t, f.api, ctx))
			v, err := f.api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
			require.NoError(t, err)
			ctx = approveRoom(t, f.api, ctx, v)
			sys := f.mgr.Database.WithContext(core.WithSystemContext(ctx))
			done := make(chan error, 1)
			creates := f.mgr.Database.Callback().Create()
			require.NoError(t, creates.After("gorm:create").Register("test:room_race", func(tx *gorm.DB) {
				if tx.Statement.Table != "room_fences" || tx.Error != nil {
					return
				}
				token := tx.Statement.Dest.(*roomFence).Token
				go func() {
					if race == "bind" {
						_, err := f.api.bindRoomFence(ctx, officeRoom)
						done <- err
						return
					}
					_, err := f.api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: token, Geometry: yardGeometry})
					done <- err
				}()
				wait := map[string]string{"bind": "%buildings%FOR UPDATE%", "create": "%pg_advisory_xact_lock%"}
				waitForRowWaiter(t, sys, done, race, backendPID(t, tx), wait[race])
			}))
			t.Cleanup(func() { _ = creates.Remove("test:room_race") })
			_, err = f.api.bindRoomFence(ctx, officeRoom)
			require.NoError(t, err)
			if race == "create" {
				require.ErrorIs(t, <-done, errBuildingFence)
			} else {
				require.Error(t, <-done)
			}
			require.EqualValues(t, 1, f.count(&GeoFence{}))
		})
	}
}
