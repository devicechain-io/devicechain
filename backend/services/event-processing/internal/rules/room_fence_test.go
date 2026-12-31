// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rules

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
	"github.com/devicechain-io/dc-event-processing/internal/detect/predicate"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/devicechain-io/dc-microservice/auth"
	dc "github.com/devicechain-io/dc-microservice/core"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestRoomFenceAlarmAcrossRename(t *testing.T) {
	for _, key := range []string{"DC_BUILDINGS_PREVIEW", "DC_BUILDINGS_V2_WRITES", "DC_BUILDINGS_V3_WRITES", "DC_BUILDINGS_ROOM_FENCES"} {
		t.Setenv(key, "true")
	}
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&dm.LocalFrame{}, &dm.LocalFrameRevision{}, &dm.Device{}, &dm.DeviceProfile{}, &dm.DeviceProfileVersion{},
		&dm.GeoFence{}, &dm.GeoFenceGeometryBlob{}, &dm.GeoFenceSetVersion{}))
	require.NoError(t, schema.NewBuildingsSchema().Migrate(db))
	require.NoError(t, schema.NewRoomIndexSchema().Migrate(db))
	require.NoError(t, schema.NewRoomFencesSchema().Migrate(db))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := dm.NewApi(&rdb.RdbManager{Database: db})
	api.Zones3D = true
	synctest.Test(t, func(t *testing.T) {
		api.EnableSnapshotScalePreview("self", func(context.Context) ([]dm.SnapshotScalePod, error) {
			return []dm.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}, nil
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
		d := newDriver(t, Rule{ID: "occupancy", Name: "Inside", Type: TypeThreshold, Severity: SeverityMajor,
			When: Condition{CEL: fmt.Sprintf("geo.inFence(%q)", f.Token)}, Actions: []Action{{Type: ActionRaiseAlarm, RaiseAlarm: &RaiseAlarmAction{AlarmKey: f.Token}}}})
		for i, edge := range []core.EdgeKind{core.EdgeRaised, core.EdgeResolved} {
			if i == 1 {
				b, err = api.BuildingByToken(ctx, "hq")
				require.NoError(t, err)
				b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), strings.Replace(doc, "Lab", "Studio", 1))
				require.NoError(t, err)
				_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), 0, "editor")
				require.NoError(t, err)
				live, err := api.PublishedBuilding(ctx, "hq")
				require.NoError(t, err)
				require.Equal(t, f.Token, live.RoomFences[0].Token)
			}
			set, err := api.CurrentGeoFenceSetSnapshot(ctx)
			require.NoError(t, err)
			s := set.Fences[0]
			ev, err := d.cr.BuildEvent(uint64(i+1), "tag", "tag", predicate.Input{Device: "tag", Occurred: at(i + 1),
				Fences:   geofence.NewFenceSet(set.Version, []geofence.SnapshotFence{{Token: s.Token, Geometry: s.Geometry}}),
				Position: &geofence.Position{Lat: 0.00002, Lon: 0.00002, Elevation: float64(1 + 4*i), HasElevation: true}})
			require.NoError(t, err)
			d.e.ProcessEvent(ev)
			got := d.e.Drain()
			require.Len(t, got, 1)
			require.Equal(t, edge, got[0].Edge)
		}
	})
}
