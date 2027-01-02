// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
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
	pod := scalePod("self")
	pod.OptedIn, pod.Buildings = false, true
	api.EnableBuildingCensus("self", func(context.Context) ([]SnapshotScalePod, error) { return []SnapshotScalePod{pod}, nil })
	c, clock := newScaleCensus()
	api.buildingCensus.now = c.now
	settle(t, api.buildingCensus, clock, []SnapshotScalePod{pod})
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

func TestRoomExitOff(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
	api.Zones3D = false
	review, err := api.ReviewZone(ctx, f.Token, nil)
	require.NoError(t, err)
	ctx = WithZoneConfirmation(ctx, confirmed(f.Token, review))
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
}

func TestRoomRetireWithoutV3(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	t.Setenv("DC_BUILDINGS_V3_WRITES", "false")
	require.ErrorIs(t, api.roomWriter(ctx, "hq"), auth.ErrForbidden)
	_, err := api.bindRoomFence(ctx, officeRoom)
	require.ErrorIs(t, err, auth.ErrForbidden)
	c, _ := auth.ClaimsFromContext(ctx)
	rights := c.Authorities
	c.Authorities = []string{string(auth.DeviceWrite)}
	require.ErrorIs(t, api.retireRoomFence(ctx, officeRoom, f.Token), auth.ErrForbidden)
	c.Authorities = rights
	pods := api.buildingCensus.inventory
	api.buildingCensus.inventory = func(context.Context) ([]SnapshotScalePod, error) { return nil, errors.New("no inventory") }
	require.ErrorIs(t, api.retireRoomFence(ctx, officeRoom, f.Token), auth.ErrForbidden)
	api.buildingCensus.inventory = pods
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
}

func TestRoomRules(t *testing.T) {
	api, ctx := roomFixture(t)
	require.True(t, api.RoomRules(ctx))
	for _, key := range []string{"DC_BUILDINGS_ROOM_FENCES", "DC_BUILDINGS_V3_WRITES", "DC_BUILDINGS_PREVIEW"} {
		t.Setenv(key, "false")
		require.False(t, api.RoomRules(ctx), key)
		t.Setenv(key, "true")
	}
	api.Zones3D = false
	require.False(t, api.RoomRules(ctx), "3D zones")
	api.Zones3D = true
	require.True(t, api.RoomRules(ctx))
	api.buildingCensus.inventory = func(context.Context) ([]SnapshotScalePod, error) { return nil, errors.New("no inventory") }
	require.False(t, api.RoomRules(ctx), "write census")
}

func TestRoomRetireStepUpOff(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
	c, _ := auth.ClaimsFromContext(ctx)
	c.MfaTime = nil
	require.ErrorIs(t, api.retireRoomFence(ctx, officeRoom, f.Token), auth.ErrForbidden)
	require.NoError(t, api.RDB.DB(ctx).First(&GeoFence{}, f.ID).Error)
	_, err := roomBinding(api.RDB.DB(ctx), 1, "a")
	require.NoError(t, err)
}

func TestRoomRetireOff(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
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

func TestRoomFenceDeleteRetired(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
	deleted, err := api.DeleteGeoFence(ctx, f.Token)
	require.NoError(t, err)
	require.False(t, deleted)
	require.ErrorIs(t, api.retireRoomFence(ctx, officeRoom, f.Token), ErrBuildingConflict)
	version, err := api.CurrentFenceSetVersion(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, version)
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

func TestRoomFenceRetiredPublish(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	for _, kind := range []string{"raiseAlarm", "sendCommand"} {
		_, err := publishZoneRule(api, ctx, fmt.Sprintf("!geo.inFence(%q)", f.Token), kind)
		require.ErrorContains(t, err, `rule "r"`)
		require.ErrorContains(t, err, f.Token)
	}
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&DeviceProfileVersion{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestRoomFenceRetiredGate(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	def := fmt.Sprintf(`{"name":"Trip","type":"crossing","gate":%q,"gap":"300ms","actions":[{"type":"raiseAlarm","raiseAlarm":{}}]}`, f.Token)
	_, err := api.UpdateDetectionRule(ctx, "r", &DetectionRuleUpdateRequest{Definition: dcgraphql.OptionalStringOf(def)})
	require.NoError(t, err)
	_, err = api.PublishDeviceProfile(ctx, "p", nil, nil, "publisher")
	require.ErrorContains(t, err, f.Token)
}

func TestRoomFenceRetiredRollback(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	old, err := publishZoneRule(api, ctx, fmt.Sprintf("geo.inFence(%q)", f.Token), "raiseAlarm")
	require.NoError(t, err)
	current, err := publishZoneRule(api, ctx, "true", "raiseAlarm")
	require.NoError(t, err)
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
	_, err = api.RollbackDeviceProfile(ctx, "p", old.Version)
	require.ErrorContains(t, err, `rule "r"`)
	require.ErrorContains(t, err, f.Token)
	p, err := api.deviceProfileByToken(ctx, "p")
	require.NoError(t, err)
	require.Equal(t, current.Version, p.ActiveVersion.Int32)
}

func TestRoomFenceOtherTenant(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))
	other := core.WithTenant(ctx, "other")
	claims, _ := auth.ClaimsFromContext(ctx)
	copy := *claims
	copy.Tenant = "other"
	other = auth.WithClaims(other, &copy)
	seedProfileWithRule(t, api, other, "p", "r", true)
	_, err := publishZoneRule(api, other, fmt.Sprintf("geo.inFence(%q)", f.Token), "raiseAlarm")
	require.NoError(t, err)
}

func TestRoomFenceNoReference(t *testing.T) {
	// This fixture has neither room_fences nor geo_fences.
	api := newPublishEmitTestApi(t)
	ctx := ruleActionClaims(auth.CommandWrite)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	_, err := publishZoneRule(api, ctx, "true", "sendCommand")
	require.NoError(t, err)
}

func TestRoomOrdinaryTokens(t *testing.T) {
	api, ctx := roomFixture(t)
	db := api.RDB.DB(ctx)
	// Any unnecessary reservation query now fails even on SQLite.
	require.NoError(t, db.Migrator().DropTable(&roomFence{}))
	for _, token := range []string{"room-yard", "room-0123456789abcdef0", "room-0123456789abcdeF", "room-0123456789abcde\x00"} {
		require.NoError(t, checkRetiredRoomFences(db, map[string]string{token: "alarm"}))
		require.NoError(t, guardRoomFence(db, token, true))
	}
	_, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "room-yard", Geometry: yardGeometry})
	require.NoError(t, err)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	_, err = publishZoneRule(api, ctx, `geo.inFence("room-\u0000")`, "raiseAlarm")
	require.NoError(t, err)
}

func TestRoomFenceManualPrefix(t *testing.T) {
	api, ctx := roomFixture(t)
	_, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "room-yard", Geometry: yardGeometry})
	require.NoError(t, err)
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	_, err = publishZoneRule(api, ctx, `geo.inFence("room-yard")`, "sendCommand")
	require.NoError(t, err)
}

func TestRoomFenceRetirementOpenAlarm(t *testing.T) {
	api, ctx, f := ownedRoom(t)
	alarms := attachAlarmFixture(t, api, "acme")
	seedProfileWithRule(t, api, ctx, "p", "r", true)
	def := fmt.Sprintf(`{"name":"test","type":"threshold","severity":"major","when":{"cel":%q},"actions":[{"type":"raiseAlarm","raiseAlarm":{"alarmKey":%q}}]}`,
		fmt.Sprintf("geo.inFence(%q)", f.Token), f.Token)
	_, err := api.UpdateDetectionRule(ctx, "r", &DetectionRuleUpdateRequest{Definition: dcgraphql.OptionalStringOf(def)})
	require.NoError(t, err)
	_, err = api.PublishDeviceProfile(ctx, "p", nil, nil, "publisher")
	require.NoError(t, err)
	// A published reference blocks retirement even after the switch goes
	// off. Removing it from the draft alone is insufficient.
	const rule = "p/r"
	raiseEdge(t, api, ctx, f.Token, rule, "MAJOR", 1)
	open := loadAlarm(t, api, ctx, f.Token)
	require.Equal(t, string(AlarmStateActive), open.State)
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
	require.ErrorIs(t, api.retireRoomFence(ctx, officeRoom, f.Token), ErrEntityInUse)
	_, err = api.UpdateDetectionRule(ctx, "r", &DetectionRuleUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
	require.NoError(t, err)
	require.ErrorIs(t, api.retireRoomFence(ctx, officeRoom, f.Token), ErrEntityInUse)
	_, err = api.PublishDeviceProfile(ctx, "p", nil, nil, "publisher")
	require.NoError(t, err)
	require.NoError(t, api.retireRoomFence(ctx, officeRoom, f.Token))

	// The same row, before any delivery could have made it again.
	kept := loadAlarm(t, api, ctx, f.Token)
	require.Equal(t, open.ID, kept.ID)
	require.Equal(t, open.State, kept.State)
	require.JSONEq(t, string(open.Contributors), string(kept.Contributors))

	// Re-delivery of the original rise after retirement leaves one active
	// contributor. Neither admin operation contributes a falling edge.
	raiseEdge(t, api, ctx, f.Token, rule, "MAJOR", 1)
	require.Equal(t, string(AlarmStateActive), loadAlarm(t, api, ctx, f.Token).State)
	require.Len(t, alarms.events, 1)
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "true")
	_, err = api.PublishBuilding(ctx, "hq", roomDraft(t, api, ctx, "renamed"), 0, "author")
	require.NoError(t, err)
	require.Equal(t, string(AlarmStateActive), loadAlarm(t, api, ctx, f.Token).State)
	resolveEdge(t, api, ctx, f.Token, rule, 2)
	raiseEdge(t, api, ctx, f.Token, rule, "MAJOR", 1)
	require.Equal(t, string(AlarmStateCleared), loadAlarm(t, api, ctx, f.Token).State)
	require.Len(t, alarms.events, 2)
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
