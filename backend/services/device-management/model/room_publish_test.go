// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func roomDraft(t *testing.T, api *Api, ctx context.Context, key string) string {
	t.Helper()
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	p, _, err := readBuildingDocument(b.Draft, true)
	require.NoError(t, err)
	r := &p.Floors[0].Rooms[0]
	r.Key = key
	r.Polygon = []planPoint{{0, 0}, {4, 0}, {4, 4}, {2, 3}, {0, 4}}
	return storePlan(t, api, ctx, b, *p)
}

func TestRoomPublishMissing(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	_, err := api.PublishBuilding(ctx, "hq", roomDraft(t, api, ctx, "renamed"), 0, "author")
	require.ErrorContains(t, err, "room a")
}

func TestRoomPublishUnconfirmed(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	_, err := api.PublishBuilding(ctx, "hq", roomDraft(t, api, ctx, "a"), 0, "author")
	require.Error(t, err)
}

func reviewRooms(t *testing.T, api *Api, ctx context.Context, stamp string) []ZoneConfirmation {
	t.Helper()
	review, err := api.ReviewRoomFences(ctx, "hq", stamp)
	require.NoError(t, err)
	var approvals []ZoneConfirmation
	for _, change := range review {
		require.Equal(t, GeoFenceGeometryHash([]byte(change.Geometry)), change.GeometryDigest)
		approvals = append(approvals, change.ZoneConfirmation)
	}
	return approvals
}

func TestRoomPublishSwitch(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
	api.Zones3D = false
	c, _ := auth.ClaimsFromContext(ctx)
	c.MfaTime = nil
	a := reviewRooms(t, api, ctx, stamp)
	require.Len(t, a, 1)
	_, err := api.PublishBuilding(ctx, "hq", stamp, 0, "author")
	require.ErrorIs(t, err, ErrFeatureOff)
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", a...)
	require.ErrorIs(t, err, ErrFeatureOff)
}

func TestRoomPublishStale(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	a := reviewRooms(t, api, ctx, stamp)
	require.Len(t, a, 1)
	bad := a[0]
	bad.GeometryDigest = "different"
	_, err := api.publishBuilding(ctx, "hq", stamp, 0, "author", []ZoneConfirmation{bad})
	require.Error(t, err)
	_, err = api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "one", Geometry: yardGeometry})
	require.NoError(t, err)
	before, err := api.CurrentGeoFenceSetSnapshot(ctx)
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", a...)
	require.ErrorContains(t, err, "fence-set")
	after, err := api.CurrentGeoFenceSetSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
	fresh := reviewRooms(t, api, ctx, stamp)
	require.Len(t, fresh, 1)
	require.Equal(t, a[0].GeometryDigest, fresh[0].GeometryDigest)
	require.Greater(t, fresh[0].FenceSetVersion, a[0].FenceSetVersion)
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", fresh...)
	require.NoError(t, err)
}

func TestRoomPublishFrame(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	a := reviewRooms(t, api, ctx, stamp)
	_, err := api.UpdateLocalFrame(ctx, "site", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	_, err = api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
	require.ErrorContains(t, err, "refreshBuildingFrame")
	_, err = api.ReviewRoomFences(ctx, "hq", stamp)
	require.ErrorContains(t, err, "refreshBuildingFrame")
}

func TestRefreshBuildingFrameStaleConfirmation(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	old := reviewRooms(t, api, ctx, stamp)
	_, err := api.UpdateLocalFrame(ctx, "site", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	b, err := api.RefreshBuildingFrame(ctx, "hq", stamp)
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "editor", old...)
	require.ErrorIs(t, err, ErrBuildingConflict)
	before, err := api.CurrentGeoFenceSetSnapshot(ctx)
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "editor", old...)
	require.ErrorContains(t, err, "previewBuildingPublication")
	after, err := api.CurrentGeoFenceSetSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
	fresh := reviewRooms(t, api, ctx, buildingStamp(b))
	require.Len(t, fresh, 1)
	require.Greater(t, fresh[0].FrameRevision, old[0].FrameRevision)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "editor", fresh...)
	require.NoError(t, err)
}

func TestRoomPublishBudget(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	a := reviewRooms(t, api, ctx, stamp)
	caps := generousCaps()
	caps.PositionBudget = 5
	api.GeoFenceCapsResolver = &stubCapsResolver{caps: caps}
	_, err := api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
	require.ErrorContains(t, err, "distinct")
	caps.PositionBudget, caps.PositionCeiling = 100, 5
	api.GeoFenceCapsResolver = &stubCapsResolver{caps: caps}
	_, err = api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
	require.ErrorContains(t, err, "positions")
}

func TestRoomPublishAtomic(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	a := reviewRooms(t, api, ctx, stamp)
	db := api.RDB.DB(ctx)
	events := &captureFenceSets{}
	api.GeoFenceSetPublisher = events
	require.NoError(t, db.Exec(`CREATE TRIGGER stop_publish BEFORE UPDATE OF published_version ON buildings
		BEGIN SELECT RAISE(ABORT, 'late failure'); END`).Error)
	_, err := api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
	require.ErrorContains(t, err, "late failure")
	require.Empty(t, events.events)
	var current GeoFence
	require.NoError(t, db.First(&current, f.ID).Error)
	require.JSONEq(t, string(f.Geometry), string(current.Geometry))
	v, err := api.CurrentFenceSetVersion(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, v)
}

func TestRoomPublishAuthority(t *testing.T) {
	api, ctx, _ := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	a := reviewRooms(t, api, ctx, stamp)
	c, _ := auth.ClaimsFromContext(ctx)
	copy := *c
	copy.Authorities = []string{string(auth.LocationRead)}
	_, err := api.publishBuilding(auth.WithClaims(ctx, &copy), "hq", stamp, 0, "author", a)
	require.Error(t, err)
	c.MfaTime = jwt.NewNumericDate(time.Now().Add(-time.Hour))
	_, err = api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
	require.Error(t, err)
}

func twoBoundRooms(t *testing.T) (*Api, context.Context, []string, *Building, buildingPlan) {
	t.Helper()
	api, ctx := roomFixture(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	p := twoFloors(t, string(b.Draft))
	v, err := api.PublishBuilding(ctx, "hq", storePlan(t, api, ctx, b, p), 0, "author")
	require.NoError(t, err)
	var tokens []string
	for _, key := range []string{"a", "b"} {
		raw, err := p.roomPrism(key)
		require.NoError(t, err)
		r, err := api.ReviewZone(ctx, "", &raw)
		require.NoError(t, err)
		f, err := api.bindRoomFence(WithZoneConfirmation(ctx, confirmed("", r)), roomTarget{"hq", v.Version, key})
		require.NoError(t, err)
		tokens = append(tokens, f.Token)
	}
	b, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	return api, ctx, tokens, b, p
}

func TestRoomPublishOnce(t *testing.T) {
	api, ctx, tokens, b, p := twoBoundRooms(t)
	p.Floors[0].Height, p.Floors[1].Z = 4, 4
	stamp := storePlan(t, api, ctx, b, p)
	a := reviewRooms(t, api, ctx, stamp)
	require.Len(t, a, 2)
	events := &captureFenceSets{}
	api.GeoFenceSetPublisher = events
	_, err := api.publishBuilding(ctx, "hq", stamp, 0, "author", a[:1])
	require.Error(t, err)
	_, err = api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
	require.NoError(t, err)
	require.Len(t, events.events, 1)
	require.EqualValues(t, 3, events.events[0].Version)
	for i, key := range []string{"a", "b"} {
		want, err := p.roomPrism(key)
		require.NoError(t, err)
		f, err := api.GeoFencesByToken(ctx, tokens[i:i+1])
		require.NoError(t, err)
		require.JSONEq(t, want, string(f[0].Geometry))
	}
	b, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	api.Zones3D = false
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	require.Len(t, events.events, 1)
}

// Give the publisher a current draft stamp but a real approval for an earlier
// second room. The first room has already been edited when the second fails.
func TestRoomPublishEarlierShapeAtomic(t *testing.T) {
	api, ctx, tokens, b, p := twoBoundRooms(t)
	p.Floors[0].Height, p.Floors[1].Z = 4, 4
	stamp := storePlan(t, api, ctx, b, p)
	old := reviewRooms(t, api, ctx, stamp)
	require.Len(t, old, 2)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	p.Floors[1].Height++
	stamp = storePlan(t, api, ctx, b, p)
	fresh := reviewRooms(t, api, ctx, stamp)
	require.Len(t, fresh, 2)
	require.Equal(t, old[0], fresh[0])
	require.NotEqual(t, old[1].GeometryDigest, fresh[1].GeometryDigest)
	require.Equal(t, tokens[1], old[1].FenceToken)
	require.Equal(t, fresh[1].FenceSetVersion, old[1].FenceSetVersion)

	before, err := api.CurrentGeoFenceSetSnapshot(ctx)
	require.NoError(t, err)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&Device{}))
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	events := &captureFenceSets{}
	api.GeoFenceSetPublisher = events
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", old...)
	require.ErrorIs(t, err, ErrBuildingConflict)
	require.Empty(t, events.events)
	after, err := api.CurrentGeoFenceSetSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after)
	still, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Equal(t, live.Version.Version, still.Version.Version)
	require.JSONEq(t, string(live.Version.Document), string(still.Version.Document))
	require.Len(t, before.Fences, 2)
	for _, frozen := range before.Fences {
		f, err := api.GeoFencesByToken(ctx, []string{frozen.Token})
		require.NoError(t, err)
		require.JSONEq(t, string(frozen.Geometry), string(f[0].Geometry))
	}
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", fresh...)
	require.NoError(t, err)
	require.Len(t, events.events, 1)
}

func TestRoomPublishRuleAfterReview(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	approval := reviewRooms(t, api, ctx, stamp)
	require.Len(t, approval, 1)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	expr := fmt.Sprintf("geo.inFence(%q)", f.Token)
	_, err := publishZoneRule(api, ctx, expr, "raiseAlarm")
	require.NoError(t, err)
	_, err = publishZoneRule(api, ctx, expr, "sendCommand")
	require.ErrorIs(t, err, errZoneAction)

	// A new alarm-only subscriber does not change the review. The denied
	// command is still in the draft, so consulting drafts here would fail.
	require.Equal(t, approval, reviewRooms(t, api, ctx, stamp))
	caps := generousCaps()
	caps.PositionBudget = 5
	api.GeoFenceCapsResolver = &stubCapsResolver{caps: caps}
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", approval...)
	require.ErrorContains(t, err, "distinct")
	api.GeoFenceCapsResolver = nil
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", approval...)
	require.NoError(t, err)
}

func TestRoomPublishRechecksActiveSnapshot(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	stamp := roomDraft(t, api, ctx, "a")
	approval := reviewRooms(t, api, ctx, stamp)
	seedProfileWithRule(t, api, ctx, "p", "r", true)

	// Today's profile writer already refuses commands against a room. Model
	// a legacy active snapshot by changing just the token in a published
	// command. The draft still names the harmless token.
	v, err := publishZoneRule(api, ctx, `geo.inFence("other")`, "sendCommand")
	require.NoError(t, err)
	legacy := strings.ReplaceAll(string(v.Snapshot), "other", f.Token)
	require.Contains(t, legacy, f.Token)
	require.NoError(t, api.RDB.DB(ctx).Model(v).Update("snapshot", []byte(legacy)).Error)
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", approval...)
	require.ErrorIs(t, err, errZoneAction)
	vNow, err := api.CurrentFenceSetVersion(ctx)
	require.NoError(t, err)
	require.Equal(t, approval[0].FenceSetVersion, vNow)
	_, err = publishZoneRule(api, ctx, "true", "raiseAlarm")
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author", approval...)
	require.NoError(t, err)
}
