// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRoomFenceRetirementRollbackPostgres(t *testing.T) {
	for _, first := range []string{"retire", "rollback"} {
		t.Run(first, func(t *testing.T) {
			f := newPgFixture(t)
			ctx := roomAuthor(t, f.api, f.tenant)
			b := seedReadyBuilding(t, f.api, ctx, buildingDocumentForTest(t, f.api, ctx))
			v, err := f.api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
			require.NoError(t, err)
			fence, err := f.api.bindRoomFence(approveRoom(t, f.api, ctx, v), officeRoom)
			require.NoError(t, err)
			review, err := f.api.ReviewZone(ctx, fence.Token, nil)
			require.NoError(t, err)
			ctx = WithZoneConfirmation(ctx, confirmed(fence.Token, review))
			seedProfileWithRule(t, f.api, ctx, "p", "r", true)
			old, err := publishZoneRule(f.api, ctx, fmt.Sprintf("geo.inFence(%q)", fence.Token), "raiseAlarm")
			require.NoError(t, err)
			current, err := publishZoneRule(f.api, ctx, "true", "raiseAlarm")
			require.NoError(t, err)

			retire := func(api *Api) error {
				api.buildingCensus = f.api.buildingCensus
				return api.retireRoomFence(ctx, officeRoom, fence.Token)
			}
			rollback := func(api *Api) error {
				_, err := api.RollbackDeviceProfile(ctx, "p", old.Version)
				return err
			}
			z := zoneRace{f: f, ctx: ctx}
			want := current.Version
			if first == "retire" {
				require.ErrorContains(t, z.race(t, "geo_fence_set_versions", retire, rollback), fence.Token)
				require.Zero(t, f.count(&GeoFence{}))
			} else {
				require.ErrorIs(t, z.race(t, "device_profile_activations", rollback, retire), ErrEntityInUse)
				require.EqualValues(t, 1, f.count(&GeoFence{}))
				want = old.Version
			}
			p, err := f.api.deviceProfileByToken(ctx, "p")
			require.NoError(t, err)
			require.Equal(t, want, p.ActiveVersion.Int32)
		})
	}
}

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
