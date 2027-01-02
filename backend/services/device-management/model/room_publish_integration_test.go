// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"bytes"
	"fmt"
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

// The activation commits after review and while publication is waiting for
// active_rules. Retirement proves the new alarm really does reference this room.
func TestRoomPublishRuleAfterReviewPostgres(t *testing.T) {
	f := newPgFixture(t)
	api := f.api
	ctx := roomAuthor(t, api, f.tenant)
	b := seedReadyBuilding(t, api, ctx, buildingDocumentForTest(t, api, ctx))
	v, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	fence, err := api.bindRoomFence(approveRoom(t, api, ctx, v), officeRoom)
	require.NoError(t, err)
	stamp := roomDraft(t, api, ctx, "a")
	approval := reviewRooms(t, api, ctx, stamp)
	require.Len(t, approval, 1)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	z := zoneRace{f: f, ctx: ctx}
	err = z.race(t, "device_profile_versions", func(writer *Api) error {
		_, err := publishZoneRule(writer, ctx, fmt.Sprintf("geo.inFence(%q)", fence.Token), "raiseAlarm")
		return err
	}, func(publisher *Api) error {
		publisher.buildingCensus = api.buildingCensus
		_, err := publisher.PublishBuilding(ctx, "hq", stamp, 0, "author", approval...)
		return err
	})
	require.NoError(t, err)
	review, err := api.ReviewZone(ctx, fence.Token, nil)
	require.NoError(t, err)
	require.Equal(t, approval[0].FenceSetVersion+1, review.FenceSetVersion)
	err = api.retireRoomFence(WithZoneConfirmation(ctx, confirmed(fence.Token, review)), roomTarget{"hq", v.Version + 1, "a"}, fence.Token)
	require.ErrorIs(t, err, ErrEntityInUse)
}

// The rule that commits while publication waits is one today's profile writer refuses: an
// earlier release could have published it. Only a read of the active rules made after the
// wait sees it, so a stale one would publish the room.
func TestRoomPublishCommandAfterReviewPostgres(t *testing.T) {
	f := newPgFixture(t)
	api := f.api
	ctx := roomAuthor(t, api, f.tenant)
	b := seedReadyBuilding(t, api, ctx, buildingDocumentForTest(t, api, ctx))
	v, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	fence, err := api.bindRoomFence(approveRoom(t, api, ctx, v), officeRoom)
	require.NoError(t, err)
	stamp := roomDraft(t, api, ctx, "a")
	approval := reviewRooms(t, api, ctx, stamp)
	require.Len(t, approval, 1)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	creates := f.mgr.Database.Callback().Create()
	require.NoError(t, creates.Before("gorm:create").Register("test:legacy_rule", func(tx *gorm.DB) {
		if row, ok := tx.Statement.Dest.(*DeviceProfileVersion); ok {
			row.Snapshot = bytes.ReplaceAll(row.Snapshot, []byte("other"), []byte(fence.Token))
		}
	}))
	t.Cleanup(func() { _ = creates.Remove("test:legacy_rule") })
	err = zoneRace{f: f, ctx: ctx}.race(t, "device_profile_versions", func(writer *Api) error {
		row, err := publishZoneRule(writer, ctx, `geo.inFence("other")`, "sendCommand")
		if err == nil {
			require.Contains(t, string(row.Snapshot), fence.Token)
		}
		return err
	}, func(publisher *Api) error {
		publisher.buildingCensus = api.buildingCensus
		_, err := publisher.PublishBuilding(ctx, "hq", stamp, 0, "author", approval...)
		return err
	})
	require.ErrorIs(t, err, errZoneAction)
	now, err := api.CurrentFenceSetVersion(ctx)
	require.NoError(t, err)
	require.Equal(t, approval[0].FenceSetVersion, now)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Equal(t, v.Version, live.Version.Version)
}
