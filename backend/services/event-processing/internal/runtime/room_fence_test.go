// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	dm "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/auth"
	dc "github.com/devicechain-io/dc-microservice/core"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func withPublishedRoom(t *testing.T, run func(*testing.T, context.Context, *dm.Api, string, string)) {
	t.Helper()
	for _, key := range []string{"DC_BUILDINGS_PREVIEW", "DC_BUILDINGS_V2_WRITES", "DC_BUILDINGS_V3_WRITES", "DC_BUILDINGS_ROOM_FENCES"} {
		t.Setenv(key, "true")
	}
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&dm.LocalFrame{}, &dm.LocalFrameRevision{}, &dm.Device{}, &dm.DeviceProfile{}, &dm.DeviceProfileVersion{},
		&dm.Area{}, &dm.AreaType{}, &dm.GeoFence{}, &dm.GeoFenceGeometryBlob{}, &dm.GeoFenceSetVersion{}))
	require.NoError(t, schema.NewBuildingsSchema().Migrate(db))
	require.NoError(t, schema.NewRoomIndexSchema().Migrate(db))
	require.NoError(t, schema.NewRoomFencesSchema().Migrate(db))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := dm.NewApi(&rdb.RdbManager{Database: db})
	api.Zones3D = true
	synctest.Test(t, func(t *testing.T) {
		api.EnableBuildingCensus("self", func(context.Context) ([]dm.SnapshotScalePod, error) {
			return []dm.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", Buildings: true}}, nil
		})
		for range 8 {
			require.NoError(t, api.RunSnapshotScaleCensus(t.Context()))
			time.Sleep(dm.SnapshotScaleCensusPeriod)
		}
		ctx := auth.WithClaims(dc.WithTenant(t.Context(), "acme"), &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme",
			Username: "editor", SessionID: "session", Authorities: []string{"*"}, Amr: auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(time.Now())})
		_, err := api.CreateLocalFrame(ctx, &dm.LocalFrameCreateRequest{Token: "site"})
		require.NoError(t, err)
		const doc = `{"schemaVersion":1,"frame":{"token":"site","id":"1","revision":1,"latitude":0,"longitude":0,"elevationMeters":0,"yawDegrees":0},
"floors":[{"key":"g","name":"Ground","short":"G","order":0,"z":0,"height":3,"backdrop":{"pictureToken":"pic","widthPx":100,"heightPx":100,"origin":[0,100],"metresPerPixel":0.1,"turnDegrees":0},
"rooms":[{"key":"a","name":"Lab","kind":"ROOM","polygon":[[0,0],[4,0],[4,4],[0,4]]}]}]}`
		b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
		require.NoError(t, err)
		require.NoError(t, api.RDB.DB(ctx).Create(&dm.BuildingPicture{BuildingId: b.ID, Token: "pic", WidthPx: 100, HeightPx: 100,
			Status: "READY", ObjectRef: new("file"), SHA256: strings.Repeat("a", 64), SizeBytes: 1, CreatedBy: "editor"}).Error)
		_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), 0, "editor")
		require.NoError(t, err)
		raw := `{"kind":"PRISM_3D","zone":{"frame":{"token":"site","revision":1},"points":[[0,0],[4,0],[4,4],[0,4]],"minZ":0,"maxZ":3}}`
		r, err := api.ReviewZone(ctx, "", &raw)
		require.NoError(t, err)
		f, err := api.BindRoomFence(ctx, dm.RoomFenceRequest{Building: "hq", Version: 1, RoomKey: "a", ZoneConfirmation: dm.ZoneConfirmation{
			GeometryDigest: r.GeometryDigest, FrameId: *r.FrameId, FrameToken: r.FrameToken, FrameRevision: r.FrameRevision}})
		require.NoError(t, err)
		run(t, ctx, api, f.Token, doc)
	})
}

func TestRoomFenceAlarmAcrossRename(t *testing.T) {
	withPublishedRoom(t, func(t *testing.T, ctx context.Context, api *dm.Api, token, doc string) {
		reg := occupancyRules(t, token, false)
		engine := core.NewEngine(reg.Cores(), 0)
		view := NewFenceSetView()
		for i, edge := range []core.EdgeKind{core.EdgeRaised, core.EdgeResolved} {
			if i == 1 {
				b, err := api.BuildingByToken(ctx, "hq")
				require.NoError(t, err)
				b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), strings.Replace(doc, "Lab", "Studio", 1))
				require.NoError(t, err)
				_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), 0, "editor")
				require.NoError(t, err)
				live, err := api.PublishedBuilding(ctx, "hq")
				require.NoError(t, err)
				require.Equal(t, token, live.RoomFences[0].Token)
			}
			set, err := api.CurrentGeoFenceSetSnapshot(ctx)
			require.NoError(t, err)
			view.Put("acme", roomSet(t, set))
			ev := roomFix(i+1, set.Version, []string{"1", "5"}[i])
			got := roomEdges(reg, view, engine, uint64(i+1), ev)
			require.Len(t, got, 1)
			require.Equal(t, edge, got[0].Edge)
		}
	})
}

func occupancyRules(t *testing.T, token string, outside bool) *RuleRegistry {
	t.Helper()
	expr := fmt.Sprintf("geo.inFence(%q)", token)
	if outside {
		expr = "!" + expr
	}
	rule := rules.Rule{ID: ComposeRuleID("acme", "occupancy"), Name: "Inside", Type: rules.TypeThreshold, Severity: rules.SeverityMajor,
		When: rules.Condition{CEL: expr}, Actions: []rules.Action{{Type: rules.ActionRaiseAlarm, RaiseAlarm: &rules.RaiseAlarmAction{AlarmKey: token}}}}
	return NewRuleRegistry([]ScopedRule{compileScoped(t, "acme", "p@1", rule)})
}

func roomSet(t *testing.T, set *dm.GeoFenceSetSnapshot) *geofence.FenceSet {
	t.Helper()
	require.Len(t, set.Fences, 1)
	f := set.Fences[0]
	return geofence.NewFenceSet(set.Version, []geofence.SnapshotFence{{Token: f.Token, Geometry: f.Geometry}})
}

func roomFix(second int, version int32, height string) *resolvedevent.ResolvedEvent {
	ev := located("tag", "p@1", version, geoBase.Add(time.Duration(second)*time.Second), [2]float64{0.00002, 0.00002})
	if height != "" {
		ev.Payload.(*resolvedevent.ResolvedLocationsPayload).Entries[0].Elevation = strptr(height)
	}
	return ev
}

func roomEdges(reg *RuleRegistry, view *FenceSetView, engine *core.Engine, seq uint64, ev *resolvedevent.ResolvedEvent) []core.Detection {
	plan := planThroughView(reg, view, seq, "acme", ev)
	engine.ProcessResolved(seq, ev.OccurredTime, plan.Events)
	return engine.Drain()
}

func TestRoomFenceRollingReplay(t *testing.T) {
	withPublishedRoom(t, func(t *testing.T, ctx context.Context, api *dm.Api, token, _ string) {
		set, err := api.CurrentGeoFenceSetSnapshot(ctx)
		require.NoError(t, err)
		// Stamp the events once. Both readers get those same fixes, then
		// restart with a cold archive read and a fresh engine.
		events := []*resolvedevent.ResolvedEvent{
			roomFix(1, set.Version, "1"),
			roomFix(2, set.Version, "5"),
			roomFix(3, set.Version, "1"),
		}
		archive, err := api.GeoFenceSetSnapshotAt(ctx, events[0].FenceSetVersion)
		require.NoError(t, err)
		for _, set := range []*dm.GeoFenceSetSnapshot{set, archive} {
			old, current := NewFenceSetView(), NewFenceSetView()
			old.Put("acme", v118RoomSet(t, set))
			current.Put("acme", roomSet(t, set))
			for _, outside := range []bool{false, true} {
				reg := occupancyRules(t, token, outside)
				legacy := core.NewEngine(reg.Cores(), 0)
				engine := core.NewEngine(reg.Cores(), 0)
				for i, ev := range events {
					seq := uint64(i + 1)
					plan := planThroughView(reg, old, seq, "acme", ev)
					legacy.ProcessResolved(seq, ev.OccurredTime, plan.Events)
					require.Empty(t, legacy.Drain())
					require.Equal(t, 1, plan.EvalErrors)
					require.Empty(t, plan.Events)
					got := roomEdges(reg, current, engine, seq, ev)
					if outside && i == 0 {
						require.Empty(t, got)
						continue
					}
					require.Len(t, got, 1)
					inside := i != 1
					if inside != outside {
						require.Equal(t, core.EdgeRaised, got[0].Edge)
					} else {
						require.Equal(t, core.EdgeResolved, got[0].Edge)
					}
				}
			}
		}
	})
}

// An alarm opened by a current pod survives a stretch on an earlier one, which cannot read the
// room, and is cleared once when the next current pod sees the device leave.
func TestRoomFenceHandoffKeepsAlarm(t *testing.T) {
	withPublishedRoom(t, func(t *testing.T, ctx context.Context, api *dm.Api, token, _ string) {
		set, err := api.CurrentGeoFenceSetSnapshot(ctx)
		require.NoError(t, err)
		old, current := NewFenceSetView(), NewFenceSetView()
		old.Put("acme", v118RoomSet(t, set))
		current.Put("acme", roomSet(t, set))
		for _, outside := range []bool{false, true} {
			reg := occupancyRules(t, token, outside)
			enter, leave := "1", "5"
			if outside {
				enter, leave = leave, enter
			}
			engine := core.NewEngine(reg.Cores(), 0)
			handOff := func() {
				checkpoint, err := engine.Snapshot()
				require.NoError(t, err)
				engine, err = core.Restore(reg.Cores(), 0, checkpoint)
				require.NoError(t, err)
			}
			got := roomEdges(reg, current, engine, 1, roomFix(1, set.Version, enter))
			require.Len(t, got, 1)
			require.Equal(t, core.EdgeRaised, got[0].Edge)
			handOff()
			require.Empty(t, roomEdges(reg, old, engine, 2, roomFix(2, set.Version, leave)))
			handOff()
			require.Empty(t, roomEdges(reg, current, engine, 3, roomFix(3, set.Version, enter)), "raised twice")
			got = roomEdges(reg, current, engine, 4, roomFix(4, set.Version, leave))
			require.Len(t, got, 1)
			require.Equal(t, core.EdgeResolved, got[0].Edge)
			require.Empty(t, roomEdges(reg, current, engine, 5, roomFix(5, set.Version, leave)), "cleared twice")
		}
	})
}

func TestRoomMissingHeightPreservesAlarm(t *testing.T) {
	withPublishedRoom(t, func(t *testing.T, ctx context.Context, api *dm.Api, token, _ string) {
		set, err := api.CurrentGeoFenceSetSnapshot(ctx)
		require.NoError(t, err)
		view := NewFenceSetView()
		view.Put("acme", roomSet(t, set))
		for _, outside := range []bool{false, true} {
			reg := occupancyRules(t, token, outside)
			engine := core.NewEngine(reg.Cores(), 0)
			enter, leave := "1", "5"
			if outside {
				enter, leave = leave, enter
			}
			// The repeated match after an unknown fix cannot raise again.
			// Only the known departure resolves. A final unknown stays quiet.
			for i, height := range []string{enter, "", enter, leave, ""} {
				seq := uint64(i + 1)
				ev := roomFix(i+1, set.Version, height)
				plan := planThroughView(reg, view, seq, "acme", ev)
				engine.ProcessResolved(seq, ev.OccurredTime, plan.Events)
				got := engine.Drain()
				switch i {
				case 0:
					require.Len(t, got, 1)
					require.Equal(t, core.EdgeRaised, got[0].Edge)
				case 3:
					require.Len(t, got, 1)
					require.Equal(t, core.EdgeResolved, got[0].Edge)
				default:
					require.Empty(t, got, "fix %d", seq)
				}
				if height == "" {
					require.Equal(t, 1, plan.NoHeight)
					require.Empty(t, plan.Events)
				}
			}
		}
	})
}

func TestRoomRetirementStampedReplay(t *testing.T) {
	withPublishedRoom(t, func(t *testing.T, ctx context.Context, api *dm.Api, token, _ string) {
		live, err := api.CurrentGeoFenceSetSnapshot(ctx)
		require.NoError(t, err)
		enter := roomFix(1, live.Version, "1")
		exit := roomFix(3, live.Version, "5")
		reg := occupancyRules(t, token, false)
		view := NewFenceSetView()
		view.Put("acme", roomSet(t, live))
		engine := core.NewEngine(reg.Cores(), 0)
		raised := roomEdges(reg, view, engine, 1, enter)
		require.Len(t, raised, 1)
		require.Equal(t, core.EdgeRaised, raised[0].Edge)
		checkpoint, err := engine.Snapshot()
		require.NoError(t, err)

		// Superseded profile versions remain available for stamped events.
		// Teardown of the old rule drops its state without a falling edge.
		engine.RemoveRule(raised[0].RuleID)
		require.True(t, reg.Remove(raised[0].RuleID))
		require.Empty(t, engine.Drain())
		review, err := api.ReviewZone(ctx, token, nil)
		require.NoError(t, err)
		require.NoError(t, api.RetireRoomFence(ctx, dm.RoomFenceRequest{Building: "hq", Version: 1, RoomKey: "a",
			ZoneConfirmation: dm.ZoneConfirmation{FenceToken: token, GeometryDigest: review.GeometryDigest, FrameToken: review.FrameToken,
				FrameRevision: review.FrameRevision, FenceSetVersion: review.FenceSetVersion}}))
		gone, err := api.CurrentGeoFenceSetSnapshot(ctx)
		require.NoError(t, err)
		require.Greater(t, gone.Version, live.Version)
		require.Empty(t, gone.Fences)
		require.Empty(t, roomEdges(reg, view, engine, 2, exit))

		// Cold replay fetches the archived bytes after deletion. Keep the old
		// rule for the old profile stamp and ask both versions at the same fix.
		archive, err := api.GeoFenceSetSnapshotAt(ctx, enter.FenceSetVersion)
		require.NoError(t, err)
		view = NewFenceSetView()
		view.Put("acme", roomSet(t, archive))
		view.Put("acme", geofence.EmptyFenceSet(gone.Version))
		reg = occupancyRules(t, token, false)
		replay := core.NewEngine(reg.Cores(), 0)
		require.Equal(t, raised, roomEdges(reg, view, replay, 1, enter))
		resumed, err := core.Restore(reg.Cores(), 0, checkpoint)
		require.NoError(t, err)
		for _, e := range []*core.Engine{replay, resumed} {
			missing := roomFix(2, gone.Version, "1")
			plan := planThroughView(reg, view, 2, "acme", missing)
			require.Equal(t, 1, plan.EvalErrors)
			require.Empty(t, plan.Events)
			e.ProcessResolved(2, missing.OccurredTime, plan.Events)
			require.Empty(t, e.Drain())
			got := roomEdges(reg, view, e, 3, exit)
			require.Len(t, got, 1)
			require.Equal(t, core.EdgeResolved, got[0].Edge)
		}
	})
}
