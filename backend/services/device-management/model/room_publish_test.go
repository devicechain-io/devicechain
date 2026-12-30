// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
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
	_, err = api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
	require.ErrorContains(t, err, "fence-set")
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
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "editor", old...)
	require.ErrorContains(t, err, "previewBuildingPublication")
	fresh := reviewRooms(t, api, ctx, buildingStamp(b))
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

func TestRoomPublishOnce(t *testing.T) {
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
	p.Floors[0].Height, p.Floors[1].Z = 4, 4
	stamp := storePlan(t, api, ctx, b, p)
	a := reviewRooms(t, api, ctx, stamp)
	require.Len(t, a, 2)
	events := &captureFenceSets{}
	api.GeoFenceSetPublisher = events
	_, err = api.publishBuilding(ctx, "hq", stamp, 0, "author", a[:1])
	require.Error(t, err)
	v, err = api.publishBuilding(ctx, "hq", stamp, 0, "author", a)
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
