// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type fakePositions struct {
	fixes map[string]ReportedPosition
	calls int
	after func() // Runs once the fixes were read.
}

func (f *fakePositions) ReportedPositions(context.Context, []string) (map[string]ReportedPosition, error) {
	f.calls++
	if f.after != nil {
		f.after()
	}
	return f.fixes, nil
}

type overlayFixture struct {
	viewFixture
	positions *fakePositions
	other     context.Context // Customer two sees the ground floor's room "a" and not "b".
	frame     geo.Frame
}

// Customer one sees room "b" upstairs, customer two room "a" below, and both the cart.
func seedOverlay(t *testing.T, v viewFixture) overlayFixture {
	t.Helper()
	ctx, tenant := v.db.Statement.Context, v.b.TenantId
	var west Area
	require.NoError(t, v.db.Where("token = ?", "west").First(&west).Error)
	east := &Area{AreaTypeId: west.AreaTypeId}
	east.Token = "east"
	require.NoError(t, v.db.Create(east).Error)
	require.NoError(t, v.db.Model(&BuildingSpace{}).Where("space_key = ?", "a").Update("area_id", east.ID).Error)
	var owns EntityRelationshipType
	require.NoError(t, v.db.Where("token = ?", "owns").First(&owns).Error)
	var theirs Device
	require.NoError(t, v.db.Where("token = ?", "theirs").First(&theirs).Error)
	seedEdge(t, v.api, ctx, tenant, "reaches-east", theirs.ID, owns.ID, "area", "east")
	cart := &Device{}
	cart.Token = "cart"
	require.NoError(t, v.db.Omit("DeviceTypeId").Create(cart).Error)
	seedEdge(t, v.api, ctx, tenant, "cart-one", cart.ID, owns.ID, "customer", "one")
	seedEdge(t, v.api, ctx, tenant, "cart-two", cart.ID, owns.ID, "customer", "two")

	live, err := v.api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	plan, _, err := readBuildingDocument(live.Version.Document, true)
	require.NoError(t, err)
	positions := &fakePositions{fixes: map[string]ReportedPosition{}}
	v.api.ReportedPositions = positions
	return overlayFixture{v, positions, scopedMemberCtx(tenant, "customer:two"), plan.Frame.geoFrame()}
}

// at reports a certain fix at a point of the plan, a minute old.
func (f overlayFixture) at(token string, x, y, z float64) ReportedPosition {
	lat, lon, elevation := f.frame.ToGeodetic(geo.Local{X: x, Y: y, Z: z})
	fix := ReportedPosition{Latitude: &lat, Longitude: &lon, Elevation: &elevation, Accuracy: new(0.2),
		VerticalAccuracy: new(0.1), OccurredAt: time.Now().Add(-time.Minute)}
	f.positions.fixes[token] = fix
	return fix
}

func (f overlayFixture) devices(t *testing.T, ctx context.Context, tokens ...string) []BuildingDevice {
	t.Helper()
	got, err := f.api.BuildingDevices(ctx, "hq", tokens)
	require.NoError(t, err)
	return got
}

func (f overlayFixture) cart(t *testing.T, ctx context.Context) BuildingDevice {
	t.Helper()
	got := f.devices(t, ctx, "cart")
	require.Len(t, got, 1)
	require.NotEmpty(t, got[0].Version)
	got[0].Version = ""
	return got[0]
}

// A position names the plan it was looked up in, like the view it is drawn on.
func TestBuildingDevicesVersion(t *testing.T) {
	f := seedOverlay(t, newViewFixture(t))
	tenantWide := f.db.Statement.Context
	f.at("cart", 2.5, 3, 4)
	same := func(ctx context.Context) string {
		t.Helper()
		version := f.devices(t, ctx, "cart")[0].Version
		require.Equal(t, f.read(t, ctx).Version, version)
		return version
	}
	live, err := f.api.BuildingByToken(tenantWide, "hq")
	require.NoError(t, err)
	require.Equal(t, fmt.Sprint(*live.PublishedVersion), same(tenantWide))
	mine, theirs := same(f.member), same(f.other)
	require.NotEqual(t, mine, theirs)

	// The next version changes only room "a", which customer one does not see.
	next := *live.PublishedVersion + 1
	require.NoError(t, f.db.Exec("UPDATE building_versions SET version = ? WHERE building_id = ?", next, f.b.ID).Error)
	require.NoError(t, f.db.Exec("UPDATE building_spaces SET version = ? WHERE building_id = ?", next, f.b.ID).Error)
	require.NoError(t, f.db.Model(&Building{}).Where("id = ?", f.b.ID).Update("published_version", next).Error)
	require.NoError(t, f.db.Exec(`UPDATE building_spaces SET outline_mm = '[[0,0],[3000,0],[3000,4000]]' WHERE space_key = 'a'`).Error)
	require.Equal(t, fmt.Sprint(next), same(tenantWide))
	require.Equal(t, mine, same(f.member), "a limited member is not told of it")
	require.NotEqual(t, theirs, same(f.other))
}

// Asking about no device does not read the plan, which could tell of hidden rooms by its size.
func TestBuildingDevicesNone(t *testing.T) {
	f := seedOverlay(t, newViewFixture(t))
	require.NoError(t, f.db.Model(&BuildingVersion{}).Where("building_id = ?", f.b.ID).Update("document", []byte("{}")).Error)
	require.Empty(t, f.devices(t, f.member))
	_, err := f.api.BuildingDevices(f.member, "hq", []string{"cart"})
	require.ErrorContains(t, err, "published plan")
	_, err = f.api.BuildingDevices(f.member, "missing", nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestBuildingDevicesTwoCustomers(t *testing.T) {
	checkOverlayCustomers(t, seedOverlay(t, newViewFixture(t)))
}

func checkOverlayCustomers(t *testing.T, f overlayFixture) {
	t.Helper()
	tenantWide := f.db.Statement.Context
	unknown := func(fix ReportedPosition) BuildingDevice {
		return BuildingDevice{Token: "cart", Status: BuildingDeviceUnknown, Accuracy: fix.Accuracy, FixedAt: &fix.OccurredAt}
	}

	fix := f.at("cart", 2.5, 3, 4) // In room "b", which only customer one sees.
	mine := f.cart(t, f.member)
	require.Equal(t, BuildingDevicePlaced, mine.Status)
	require.Equal(t, 1, mine.Floor)
	require.Equal(t, "b", mine.Room)
	require.InDelta(t, 1.5, mine.Point.X, 1e-6)
	require.InDelta(t, 1, mine.Point.Y, 1e-6)
	require.InDelta(t, 1, mine.Point.Z, 1e-6)
	require.Equal(t, unknown(fix), f.cart(t, f.other))
	all := f.cart(t, tenantWide)
	require.Equal(t, 2, all.Floor)
	require.Equal(t, "b", all.Room)

	fix = f.at("cart", 2, 2, 1) // In room "a", which only customer two sees.
	require.Equal(t, unknown(fix), f.cart(t, f.member))
	theirs := f.cart(t, f.other)
	require.Equal(t, "a", theirs.Room)
	require.Equal(t, 1, theirs.Floor)

	// No room, a wall, two floors at once: a limited member cannot tell these from a hidden room.
	for want, p := range map[BuildingDeviceStatus][3]float64{
		BuildingDeviceOutside: {40, 40, 1}, BuildingDeviceRoomUnknown: {4, 2, 1}, BuildingDeviceFloorUnknown: {2, 2, 3},
	} {
		fix = f.at("cart", p[0], p[1], p[2])
		require.Equal(t, unknown(fix), f.cart(t, f.member), want)
		require.Equal(t, unknown(fix), f.cart(t, f.other), want)
		full := unknown(fix)
		full.Status = want
		require.Equal(t, full, f.cart(t, tenantWide))
	}
}

func TestBuildingDevicesAccess(t *testing.T) {
	checkOverlayAccess(t, seedOverlay(t, newViewFixture(t)))
}

func checkOverlayAccess(t *testing.T, f overlayFixture) {
	t.Helper()
	for _, token := range []string{"cart", "mine", "theirs", "absent"} {
		f.at(token, 2.5, 3, 4)
	}
	tokens := func(rows []BuildingDevice) (out []string) {
		for _, r := range rows {
			out = append(out, r.Token)
		}
		return out
	}
	// Only what was asked for, once, and only what the caller sees.
	require.Equal(t, []string{"cart", "mine"}, tokens(f.devices(t, f.member, "theirs", "mine", "cart", "mine", "absent")))
	require.Equal(t, []string{"cart"}, tokens(f.devices(t, f.member, "cart")))
	require.Empty(t, f.devices(t, f.member))

	// Access is taken away after device-state answered.
	f.positions.after = func() {
		require.NoError(t, f.db.Where("token = ?", "cart-one").Delete(&EntityRelationship{}).Error)
	}
	require.Equal(t, []string{"mine"}, tokens(f.devices(t, f.member, "cart", "mine")))
	require.Equal(t, []string{"cart"}, tokens(f.devices(t, f.other, "cart")))
}

func TestBuildingDevicesUncertainFix(t *testing.T) {
	f := seedOverlay(t, newViewFixture(t))
	tenantWide := f.db.Statement.Context
	fix := f.at("cart", 2.5, 3, 4)
	for name, tc := range map[string]struct {
		change      func(*ReportedPosition)
		full, small BuildingDeviceStatus
	}{
		"no height":       {func(p *ReportedPosition) { p.Elevation, p.VerticalAccuracy = nil, new(0.0) }, BuildingDeviceFloorUnknown, BuildingDeviceUnknown},
		"no height error": {func(p *ReportedPosition) { p.VerticalAccuracy = nil }, BuildingDeviceFloorUnknown, BuildingDeviceUnknown},
		"no accuracy":     {func(p *ReportedPosition) { p.Accuracy = nil }, BuildingDeviceRoomUnknown, BuildingDeviceUnknown},
		"stale":           {func(p *ReportedPosition) { p.OccurredAt = time.Now().Add(-6 * time.Minute) }, BuildingDeviceStale, BuildingDeviceStale},
		"future":          {func(p *ReportedPosition) { p.OccurredAt = time.Now().Add(time.Hour) }, BuildingDeviceInvalid, BuildingDeviceInvalid},
		"no point":        {func(p *ReportedPosition) { p.Latitude = nil }, BuildingDeviceNoFix, BuildingDeviceNoFix},
	} {
		t.Run(name, func(t *testing.T) {
			changed := fix
			tc.change(&changed)
			f.positions.fixes["cart"] = changed
			for ctx, want := range map[context.Context]BuildingDeviceStatus{tenantWide: tc.full, f.member: tc.small} {
				got := f.cart(t, ctx)
				require.Equal(t, want, got.Status)
				require.Zero(t, got.Floor)
				require.Empty(t, got.Room)
				require.Nil(t, got.Point)
			}
		})
	}
	delete(f.positions.fixes, "cart")
	require.Equal(t, BuildingDevice{Token: "cart", Status: BuildingDeviceNoFix}, f.cart(t, f.member))
}

func TestBuildingDevicesBound(t *testing.T) {
	f := seedOverlay(t, newViewFixture(t))
	tokens := make([]string, MaxBuildingDevices+1)
	for i := range tokens {
		tokens[i] = fmt.Sprintf("d%d", i)
	}
	require.Empty(t, f.devices(t, f.member, tokens[1:]...))
	f.positions.calls = 0
	_, err := f.api.BuildingDevices(f.member, "hq", tokens)
	_, over := limit.As(err)
	require.True(t, over, "%v", err)
	require.Zero(t, f.positions.calls)
}

// A building the caller cannot see is asked about exactly like one that does not exist.
func TestBuildingDevicesMisses(t *testing.T) {
	f := seedOverlay(t, newViewFixture(t))
	for i, miss := range []struct {
		ctx   context.Context
		token string
	}{
		{f.member, "missing"}, {scopedMemberCtx(f.b.TenantId, "customer:none"), "hq"},
		{core.WithTenant(t.Context(), f.b.TenantId+"-other"), "hq"},
	} {
		got, err := f.api.BuildingDevices(miss.ctx, miss.token, []string{"cart"})
		require.Nil(t, got)
		require.Equal(t, gorm.ErrRecordNotFound, err)
		require.Equal(t, i+1, f.positions.calls)
	}
	f.api.ReportedPositions = nil
	_, err := f.api.BuildingDevices(f.member, "hq", []string{"cart"})
	require.ErrorIs(t, err, ErrReportedPositionsUnavailable)
}

// What a limited member is told is the same whatever stands around the room they see.
func TestBuildingDevicesHideTheirSurroundings(t *testing.T) {
	f := seedOverlay(t, newViewFixture(t))
	live, err := f.api.PublishedBuilding(f.db.Statement.Context, "hq")
	require.NoError(t, err)
	// The member sees room "b", 4 by 4 metres from (1, 2), on the floor from 3 to 6 metres.
	alone := func(p *buildingPlan) { p.Floors[0].Height = 2.5 }
	surroundings := map[string]func(*buildingPlan){
		"floor below": func(p *buildingPlan) { p.Floors[0].Height = 3 },
		"floor above": func(p *buildingPlan) {
			alone(p)
			top := p.Floors[1]
			top.Key, top.Order, top.Z = "top", 10, 6
			top.Rooms = []buildingRoom{{Key: "t", Name: "T", Kind: "ROOM", Polygon: top.Rooms[0].Polygon}}
			p.Floors = append(p.Floors, top)
		},
		"room next door": func(p *buildingPlan) {
			alone(p)
			p.Floors[1].Rooms = append([]buildingRoom{{Key: "n", Name: "N", Kind: "ROOM",
				Polygon: []planPoint{{5, 2}, {7, 2}, {7, 6}, {5, 6}}}}, p.Floors[1].Rooms...)
		},
	}
	answers := func(change func(*buildingPlan)) (out []BuildingDevice) {
		t.Helper()
		plan, _, err := readBuildingDocument(live.Version.Document, true)
		require.NoError(t, err)
		change(plan)
		_, _, err = readBuildingDocument(planBytes(t, *plan), true)
		require.NoError(t, err)
		require.NoError(t, f.db.Model(&BuildingVersion{}).Where("building_id = ? AND version = ?", f.b.ID, live.Version.Version).
			Update("document", planBytes(t, *plan)).Error)
		for _, z := range []float64{2.8, 2.95, 3, 3.05, 3.1, 3.101, 3.2, 4.5, 5.899, 5.9, 5.95, 6, 6.1} {
			for _, x := range []float64{3, 4.7, 4.799, 4.8, 4.9, 5, 5.1, 6} {
				f.at("cart", x, 4, z)
				got := f.cart(t, f.member)
				got.FixedAt = nil
				out = append(out, got)
			}
		}
		return out
	}
	want := answers(alone)
	placed := 0
	for _, a := range want {
		if a.Status == BuildingDevicePlaced {
			placed++
		}
	}
	require.Equal(t, 4*3, placed, "3.101 to 5.899 metres up, and clear of the wall at x = 5")
	for name, change := range surroundings {
		require.Equal(t, want, answers(change), name)
	}
}
