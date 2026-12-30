// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRoomPublishPostgres(t *testing.T) {
	for _, race := range []string{"zone edit", "retirement", "second publish"} {
		t.Run(race, func(t *testing.T) {
			f := newPgFixture(t)
			api := f.api
			ctx := roomAuthor(t, api, f.tenant)
			b := seedReadyBuilding(t, api, ctx, buildingDocumentForTest(t, api, ctx))
			v, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
			require.NoError(t, err)
			fence, err := api.bindRoomFence(approveRoom(t, api, ctx, v), officeRoom)
			require.NoError(t, err)
			if race == "zone edit" {
				_, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "yard", Geometry: yardGeometry})
				require.NoError(t, err)
			}
			stamp := roomDraft(t, api, ctx, "a")
			a := reviewRooms(t, api, ctx, stamp)
			require.Len(t, a, 1)
			publish := func() error {
				_, err := api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
				return err
			}
			var second func() error
			var wait string
			switch race {
			case "second publish":
				// Two full publishes serialize on the building. Start the second
				// at the room phase so its valid review actually tests the fence
				// locks and the comparison against the winner's committed prisms.
				draft, err := api.BuildingByToken(ctx, "hq")
				require.NoError(t, err)
				require.Equal(t, stamp, buildingStamp(draft))
				plan, _, err := readBuildingDocument(draft.Draft, true)
				require.NoError(t, err)
				caps := api.geoFenceCaps(ctx)
				wait = "%geo_fences%FOR UPDATE%"
				second = func() error {
					db := api.RDB.DB(ctx)
					return db.Transaction(func(tx *gorm.DB) error {
						_, _, err := api.publishRooms(tx, draft, plan, a, caps)
						return err
					}, readCommittedTx(db)...)
				}
			case "retirement":
				wait = "%buildings%FOR UPDATE%"
				r, err := api.ReviewZone(ctx, fence.Token, nil)
				require.NoError(t, err)
				second = func() error {
					return api.retireRoomFence(WithZoneConfirmation(ctx, confirmed(fence.Token, r)), officeRoom, fence.Token)
				}
			case "zone edit":
				raw := string(fence.Geometry)
				r, err := api.ReviewZone(ctx, "yard", &raw)
				require.NoError(t, err)
				wait = "%pg_advisory_xact_lock%"
				second = func() error {
					_, err := api.UpdateGeoFence(WithZoneConfirmation(ctx, confirmed("yard", r)), "yard", &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalStringOf(raw)})
					return err
				}
			}
			sys := f.mgr.Database.WithContext(core.WithSystemContext(ctx))
			done := make(chan error, 1)
			creates := f.mgr.Database.Callback().Create()
			require.NoError(t, creates.After("gorm:create").Register("test:publish", func(tx *gorm.DB) {
				if tx.Statement.Table == "building_versions" && tx.Error == nil {
					go func() { done <- second() }()
					waitForRowWaiter(t, sys, done, race, backendPID(t, tx), wait)
				}
			}))
			t.Cleanup(func() { _ = creates.Remove("test:publish") })
			require.NoError(t, publish())
			if race == "zone edit" {
				require.ErrorContains(t, <-done, "fence-set")
			} else if race == "second publish" {
				require.ErrorContains(t, <-done, "confirm all changed room fences")
			} else {
				require.ErrorIs(t, <-done, ErrBuildingConflict)
			}
			version, err := api.CurrentFenceSetVersion(ctx)
			require.NoError(t, err)
			require.Equal(t, a[0].FenceSetVersion+1, version)
		})
	}
}
