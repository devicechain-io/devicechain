// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var officeRoom = roomTarget{"hq", 1, "a"}

func roomAuthor(t *testing.T, api *Api, tenant string) context.Context {
	t.Helper()
	enableBuildingV3(t)
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "true")
	api.Zones3D = true
	c, _ := censusRoute(t, api)
	c.inventory = func(context.Context) ([]SnapshotScalePod, error) { return []SnapshotScalePod{scalePod("self")}, nil }
	ctx := core.WithTenant(ruleActionClaims(auth.LocationRead, auth.CommandWrite), tenant)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Tenant, claims.Username, claims.SessionID = tenant, "operator", "session"
	claims.Amr, claims.MfaTime = auth.AmrPasswordOTP(), jwt.NewNumericDate(time.Now())
	return ctx
}

func roomFixture(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api := newPublishEmitTestApi(t)
	ctx := roomAuthor(t, api, "acme")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&GeoFence{}, &GeoFenceSetVersion{}, &GeoFenceGeometryBlob{}, &Area{}, &AreaType{}, &LocalFrame{}, &LocalFrameRevision{}))
	require.NoError(t, schema.NewBuildingsSchema().Migrate(db))
	require.NoError(t, schema.NewRoomIndexSchema().Migrate(db))
	require.NoError(t, schema.NewRoomFencesSchema().Migrate(db))
	b := seedReadyBuilding(t, api, ctx, buildingDocumentForTest(t, api, ctx))
	v, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	return api, approveRoom(t, api, ctx, v)
}

func approveRoom(t *testing.T, api *Api, ctx context.Context, v *BuildingVersion) context.Context {
	t.Helper()
	p, _, err := readBuildingDocument(v.Document, true)
	require.NoError(t, err)
	raw, err := p.roomPrism("a")
	require.NoError(t, err)
	review, err := api.ReviewZone(ctx, "", &raw)
	require.NoError(t, err)
	return WithZoneConfirmation(ctx, confirmed("", review))
}

func ownedRoom(t *testing.T) (*Api, context.Context, *GeoFence) {
	t.Helper()
	api, ctx := roomFixture(t)
	f, err := api.bindRoomFence(ctx, officeRoom)
	require.NoError(t, err)
	review, err := api.ReviewZone(ctx, f.Token, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, review.FenceSetVersion)
	return api, WithZoneConfirmation(ctx, confirmed(f.Token, review)), f
}

func TestRoomFenceStepUp(t *testing.T) {
	api, ctx := roomFixture(t)
	c, _ := auth.ClaimsFromContext(ctx)
	c.MfaTime = nil
	_, err := api.bindRoomFence(ctx, officeRoom)
	require.ErrorIs(t, err, auth.ErrForbidden)
	version, err := api.CurrentFenceSetVersion(ctx)
	require.NoError(t, err)
	require.Zero(t, version)
}

func TestRoomFenceSwitch(t *testing.T) {
	api, ctx := roomFixture(t)
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "")
	_, err := api.bindRoomFence(ctx, officeRoom)
	require.ErrorIs(t, err, ErrFeatureOff)
}

func TestRoomFenceUnique(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	db := api.RDB.DB(ctx)
	binding, err := roomBinding(db, 1, "a")
	require.NoError(t, err)
	require.Equal(t, f.Token, binding.Token)
	raw := string(f.Geometry)
	review, err := api.ReviewZone(ctx, "", &raw)
	require.NoError(t, err)
	_, err = api.bindRoomFence(WithZoneConfirmation(ctx, confirmed("", review)), officeRoom)
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&GeoFence{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestRoomFenceDelete(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	_, err := api.DeleteGeoFence(ctx, f.Token)
	require.ErrorIs(t, err, errBuildingFence)
}

func TestRoomFenceEdit(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	taller := strings.Replace(string(f.Geometry), `"maxZ":`, `"maxZ":1`, 1)
	review, err := api.ReviewZone(ctx, f.Token, &taller)
	require.NoError(t, err)
	ctx = WithZoneConfirmation(ctx, confirmed(f.Token, review))
	for _, edit := range []*GeoFenceUpdateRequest{
		{Geometry: dcgraphql.OptionalStringOf(taller)},
		{Name: dcgraphql.OptionalStringOf("new")},
	} {
		_, err := api.UpdateGeoFence(ctx, f.Token, edit)
		require.ErrorIs(t, err, errBuildingFence)
	}
}

func TestRoomFenceRetiredToken(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	req := &GeoFenceCreateRequest{Token: f.Token, Geometry: yardGeometry}
	_, err := api.CreateGeoFence(ctx, req)
	require.ErrorIs(t, err, errBuildingFence)
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
	_, err = api.CreateGeoFence(ctx, req)
	require.ErrorIs(t, err, errBuildingFence)
	v, err := api.CurrentFenceSetVersion(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, v)
	_, err = roomBinding(api.RDB.DB(ctx), 1, "a")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestRoomFenceAtomic(t *testing.T) {
	api, ctx := roomFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec("CREATE TRIGGER refuse BEFORE INSERT ON geo_fences BEGIN SELECT RAISE(ABORT,'failed fence'); END").Error)
	_, err := api.bindRoomFence(ctx, officeRoom)
	require.ErrorContains(t, err, "failed fence")
	var rows []roomFence
	require.NoError(t, db.Find(&rows).Error)
	require.Empty(t, rows)
}

func TestRoomFenceActiveRule(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	_, err := publishZoneRule(api, ctx, fmt.Sprintf("geo.inFence(%q)", f.Token), "raiseAlarm")
	require.NoError(t, err)
	require.ErrorIs(t, api.retireRoomFence(ctx, officeRoom, f.Token), ErrEntityInUse)
}

func TestRoomFenceStaleFrame(t *testing.T) {
	api, ctx := roomFixture(t)
	_, err := api.UpdateLocalFrame(ctx, "site", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	_, err = api.bindRoomFence(ctx, officeRoom)
	require.ErrorContains(t, err, "confirmed frame")
}

func TestRoomFenceRefusals(t *testing.T) {
	api, ctx := roomFixture(t)
	_, err := api.bindRoomFence(ctx, roomTarget{"hq", 1, "missing"})
	require.ErrorContains(t, err, "missing")
	c, _ := auth.ClaimsFromContext(ctx)
	for _, right := range c.Authorities {
		copy := *c
		copy.Authorities = []string{right}
		_, err = api.bindRoomFence(auth.WithClaims(ctx, &copy), officeRoom)
		require.Error(t, err)
	}
	caps := generousCaps()
	caps.FenceCeiling = 1
	api.GeoFenceCapsResolver = &stubCapsResolver{caps: caps}
	_, err = api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "one", Geometry: yardGeometry})
	require.NoError(t, err)
	_, err = api.bindRoomFence(ctx, officeRoom)
	require.ErrorContains(t, err, "already has")
}
