// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type viewFixture struct {
	api    *Api
	db     *gorm.DB
	member context.Context
	b      *Building
	owner  *EntityRelationship
}

func newViewFixture(t *testing.T) viewFixture {
	t.Helper()
	api, ctx, b := readyBuilding(t)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&EntityRelationshipType{}, &EntityGroup{}))
	return seedView(t, api, ctx, b)
}

func seedView(t *testing.T, api *Api, ctx context.Context, b *Building) viewFixture {
	t.Helper()
	db := api.RDB.DB(ctx)
	tenant := b.TenantId
	plan := twoFloors(t, string(b.Draft))
	plan.Floors[0].Rooms[0].Area = nil
	plan.Floors[1].Order = 9
	plan.Floors[1].Rooms[0].Polygon = []planPoint{{1, 2}, {5, 2}, {5, 6}, {1, 6}}
	_, err := api.PublishBuilding(ctx, b.Token, storePlan(t, api, ctx, b, plan), 0, "editor")
	require.NoError(t, err)
	tracked := seedRelType(t, api, ctx, tenant, "owns", true)
	near := seedRelType(t, api, ctx, tenant, "near", false)
	var owner *EntityRelationship
	for _, token := range []string{"mine", "theirs"} {
		d := &Device{}
		d.Token = token
		require.NoError(t, db.Omit("DeviceTypeId").Create(d).Error)
		require.NoError(t, db.Create(&Placement{BuildingId: b.ID, DeviceId: d.ID, DeviceToken: token,
			FloorKey: "upper", SpaceKey: new("b"), XMm: new(int32(2500)), YMm: new(int32(3000)), ZMm: new(int32(100))}).Error)
		if token == "mine" {
			seedEdge(t, api, ctx, tenant, "reaches", d.ID, tracked, "area", "west")
			seedEdge(t, api, ctx, tenant, "nearby", d.ID, near, "customer", "neighbor")
			owner = seedEdge(t, api, ctx, tenant, "owner", d.ID, tracked, "customer", "one")
		} else {
			seedEdge(t, api, ctx, tenant, "other", d.ID, tracked, "customer", "two")
		}
	}
	return viewFixture{api, db, scopedMemberCtx(tenant, "customer:one"), b, owner}
}

func (f viewFixture) miss(t *testing.T, ctx context.Context, token string) {
	t.Helper()
	got, err := f.api.BuildingView(ctx, token)
	require.Nil(t, got)
	require.Equal(t, gorm.ErrRecordNotFound, err)
}

func (f viewFixture) read(t *testing.T, ctx context.Context) *BuildingView {
	t.Helper()
	got, err := f.api.BuildingView(ctx, f.b.Token)
	require.NoError(t, err)
	return got
}

func TestBuildingViewScope(t *testing.T) {
	checkViewScope(t, newViewFixture(t))
}

func checkViewScope(t *testing.T, f viewFixture) {
	t.Helper()
	counter := countQueries(t, f.api)
	got := f.read(t, f.member)
	require.NotEmpty(t, got.Version)
	require.Equal(t, &BuildingView{Token: "hq", Name: "HQ", Version: got.Version, Rooms: []BuildingViewRoom{{
		Floor: 1, Key: "b", AreaToken: "west", OutlineMm: [][2]int64{{0, 0}, {4000, 0}, {4000, 4000}, {0, 4000}},
		Devices: []BuildingViewDevice{{Token: "mine", XMm: 1500, YMm: 1000, ZMm: 100}},
	}}}, got)
	require.Len(t, counter.taken(), 2)
	counter.reset()
	all := f.read(t, f.db.Statement.Context)
	require.Len(t, all.Rooms, 2)
	require.Empty(t, all.Rooms[0].AreaToken)
	require.Equal(t, 2, all.Rooms[1].Floor)
	require.Len(t, all.Rooms[1].Devices, 2)
	require.Len(t, counter.taken(), 2)
	f.miss(t, scopedMemberCtx(f.b.TenantId, "customer:two"), "hq")
	f.miss(t, scopedMemberCtx(f.b.TenantId, "customer:neighbor"), "hq")
	_, err := f.api.PublishedBuilding(f.member, "hq")
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)

	// A publication that changes only the room this member does not see must not show in
	// their version. The tenant-wide one advances.
	ctx := f.db.Statement.Context
	b, err := f.api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	plan, _, err := readBuildingDocument(b.Draft, true)
	require.NoError(t, err)
	hidden := &plan.Floors[0].Rooms[0]
	require.Equal(t, all.Rooms[0].Key, hidden.Key)
	hidden.Polygon = []planPoint{{0, 0}, {3, 0}, {3, 3}, {0, 3}}
	_, err = f.api.PublishBuilding(ctx, "hq", storePlan(t, f.api, ctx, b, *plan), b.PlacementEpoch, "editor")
	require.NoError(t, err)
	after := f.read(t, ctx)
	require.NotEqual(t, all.Rooms[0].OutlineMm, after.Rooms[0].OutlineMm)
	require.Equal(t, []string{"1", "2"}, []string{all.Version, after.Version})
	require.Equal(t, got, f.read(t, f.member))
}

func TestBuildingViewUntracked(t *testing.T) {
	f := newViewFixture(t)
	f.miss(t, scopedMemberCtx(f.b.TenantId, "customer:neighbor"), "hq")
	var near EntityRelationshipType
	require.NoError(t, f.db.Where("token = ?", "near").First(&near).Error)
	require.NoError(t, f.db.Model(&EntityRelationship{}).Where("token = ?", "reaches").Update("relationship_type_id", near.ID).Error)
	f.miss(t, f.member, "hq")
}

func TestBuildingViewRecycledArea(t *testing.T) {
	checkRecycledArea(t, newViewFixture(t))
}

func checkRecycledArea(t *testing.T, f viewFixture) {
	t.Helper()
	var west Area
	require.NoError(t, f.db.Where("token = ?", "west").First(&west).Error)
	require.NoError(t, f.db.Delete(&west).Error)
	replacement := &Area{AreaTypeId: west.AreaTypeId}
	replacement.Token = west.Token
	require.NoError(t, f.db.Create(replacement).Error)
	f.miss(t, f.member, "hq")
}

func TestBuildingViewGroupVersion(t *testing.T) {
	checkViewGroup(t, newViewFixture(t))
}

func checkViewGroup(t *testing.T, f viewFixture) {
	t.Helper()
	g := &EntityGroup{MemberType: "device", MembershipMode: "dynamic",
		ActiveVersion: sql.NullInt32{Int32: 1, Valid: true}, AccessScopeAt: sql.NullTime{Time: time.Now(), Valid: true}}
	g.Token = "crew"
	require.NoError(t, f.db.Create(g).Error)
	require.NoError(t, f.db.Create(&EntityGroupMembership{GroupId: g.ID, GroupToken: g.Token,
		EntityId: f.owner.SourceId, EntityType: "device", SelectorVersion: 1}).Error)
	ctx := scopedMemberCtx(f.b.TenantId, "group:crew")
	require.Len(t, f.read(t, ctx).Rooms[0].Devices, 1)
	require.NoError(t, f.db.Model(g).Update("active_version", 2).Error)
	f.miss(t, ctx, "hq")
}

func TestBuildingViewTenant(t *testing.T) {
	checkViewTenant(t, newViewFixture(t))
}

func checkViewTenant(t *testing.T, f viewFixture) {
	t.Helper()
	other := core.WithTenant(t.Context(), f.b.TenantId+"-other")
	f.miss(t, other, "hq")
	otherBuilding := seedReadyBuilding(t, f.api, other, buildingDocumentForTest(t, f.api, other))
	_, err := f.api.PublishBuilding(other, "hq", buildingStamp(otherBuilding), 0, "editor")
	require.NoError(t, err)
	require.Len(t, f.read(t, other).Rooms, 1)
	require.Len(t, f.read(t, f.member).Rooms, 1)
	f.miss(t, scopedMemberCtx(otherBuilding.TenantId, "customer:one"), "hq")
}

func TestBuildingViewUniformMiss(t *testing.T) {
	f := newViewFixture(t)
	f.miss(t, f.member, "missing")
	f.miss(t, scopedMemberCtx(f.b.TenantId, "customer:none"), "hq")
	require.NoError(t, f.db.Model(f.b).Update("published_version", nil).Error)
	f.miss(t, f.member, "hq")
}

func TestBuildingViewIndex(t *testing.T) {
	f := newViewFixture(t)
	// An old pod can publish a room without geometry during overlap.
	require.NoError(t, f.db.Exec("UPDATE building_spaces SET outline_mm = NULL WHERE building_id = ? AND space_key = 'b'", f.b.ID).Error)
	f.miss(t, f.member, "hq")
	require.Len(t, f.read(t, f.db.Statement.Context).Rooms, 1)
	require.NoError(t, f.db.Model(f.b).Update("published_version", 2).Error)
	f.miss(t, f.db.Statement.Context, "hq")
}

func TestBuildingViewDeviceIdentity(t *testing.T) {
	f := newViewFixture(t)
	require.NoError(t, f.db.Model(&Placement{}).Where("device_id = ?", f.owner.SourceId).Update("device_token", "theirs").Error)
	require.Empty(t, f.read(t, f.member).Rooms[0].Devices)
	require.Len(t, f.read(t, f.db.Statement.Context).Rooms[1].Devices, 1)
}
