// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDevicePathReadsInOrderAndInTheFrame(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.Event{}, &model.EventAnchor{}, &model.LocationEvent{}, &model.EntityDeletionWatermark{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})

	frame := geo.Frame{OriginLat: 35.25, OriginLon: -115.75, OriginElevation: 800, YawDegrees: 30}
	t0 := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	seed := func(tenant, device string, n int, elevation bool, customer string) {
		lat, lon, height := frame.ToGeodetic(geo.Local{X: float64(n), Y: 10, Z: 5})
		at := t0.Add(time.Duration(n) * 100 * time.Millisecond)
		id := []byte(fmt.Sprintf("%s-%s-%03d", tenant, device, n))
		write := db.WithContext(core.WithTenant(context.Background(), tenant))
		row := &model.LocationEvent{EventId: id, PayloadId: id, DeviceToken: device, EventType: eventtype.Location, OccurredTime: at,
			Latitude: sql.NullFloat64{Float64: lat, Valid: true}, Longitude: sql.NullFloat64{Float64: lon, Valid: true}}
		if elevation {
			row.Elevation = sql.NullFloat64{Float64: height, Valid: true}
		}
		require.NoError(t, write.Create(row).Error)
		require.NoError(t, write.Create(&model.EventAnchor{EventId: id, DeviceToken: device, EventType: eventtype.Location,
			OccurredTime: at, AnchorType: "customer", AnchorToken: customer}).Error)
	}
	for _, n := range []int{4, 2, 0, 3, 1} { // stored out of order
		seed("tenant1", "drone", n, n != 2, map[bool]string{true: "acme", false: "globex"}[n < 2])
	}
	seed("tenant1", "other", 1, true, "acme")
	seed("tenant2", "drone", 1, true, "acme")
	require.NoError(t, db.WithContext(core.WithTenant(context.Background(), "tenant1")).Create(&model.LocationEvent{
		EventId: []byte("blind"), PayloadId: []byte("blind"), DeviceToken: "drone", EventType: eventtype.Location, OccurredTime: t0}).Error)

	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	type answer struct {
		DevicePath struct {
			Points []struct {
				X, Y, Z  *float64
				Location struct{ OccurredTime string }
			}
			HasMore   bool
			EndCursor *string
		}
	}
	read := func(ctx context.Context, args string) answer {
		t.Helper()
		res := schema.Exec(ctx, `{ devicePath(deviceToken: "drone", `+args+`) {
			points { x y z location { occurredTime } } hasMore endCursor } }`, "", nil)
		require.Empty(t, res.Errors)
		var out answer
		require.NoError(t, json.Unmarshal(res.Data, &out))
		return out
	}
	span := `startTime: "2026-09-01T12:00:00Z", endTime: "2026-09-01T12:00:00.4Z"`
	inFrame := span + `, frame: {latitude: 35.25, longitude: -115.75, elevationMeters: 800, yawDegrees: 30}`
	ctx := scopedCtx(api, "tenant1", nil, string(auth.LocationRead))

	var x []float64
	after := ""
	for pages := 1; ; pages++ {
		got := read(ctx, inFrame+`, pageSize: 2, after: "`+after+`"`).DevicePath
		for _, p := range got.Points {
			x = append(x, *p.X)
			assert.InDelta(t, 10, *p.Y, 0.01)
			if len(x)-1 == 2 {
				assert.Nil(t, p.Z, "a fix without an elevation has no height in the frame")
			} else {
				assert.InDelta(t, 5, *p.Z, 0.01)
			}
		}
		if !got.HasMore {
			require.Equal(t, 3, pages)
			break
		}
		after = *got.EndCursor
	}
	assert.InDeltaSlice(t, []float64{0, 1, 2, 3, 4}, x, 0.01)

	bare := read(ctx, `startTime: "2026-09-01T12:00:00.1Z", endTime: "2026-09-01T12:00:00.2Z"`).DevicePath
	require.Len(t, bare.Points, 2)
	assert.Nil(t, bare.Points[0].X)
	assert.Equal(t, "2026-09-01T12:00:00.1Z", bare.Points[0].Location.OccurredTime)

	assert.Len(t, read(scopedCtx(api, "tenant1", []string{"customer:acme"}, string(auth.LocationRead)), span).DevicePath.Points, 2,
		"a scoped member sees only the part of the path flown for their customer")

	for name, query := range map[string]string{
		"no location:read":        span,
		"a span that runs back":   `startTime: "2026-09-02T00:00:00Z", endTime: "2026-09-01T00:00:00Z"`,
		"a frame out of range":    span + `, frame: {latitude: 95, longitude: 0, elevationMeters: 0}`,
		"another span's cursor":   `startTime: "2026-09-01T11:00:00Z", endTime: "2026-09-01T12:00:01Z", after: "` + after + `"`,
		"a time without its zone": `startTime: "2026-09-01T12:00:00", endTime: "2026-09-01T12:00:01Z"`,
	} {
		caller := ctx
		if name == "no location:read" {
			caller = scopedCtx(api, "tenant1", nil, string(auth.EventRead))
		}
		res := schema.Exec(caller, `{ devicePath(deviceToken: "drone", `+query+`) { hasMore } }`, "", nil)
		assert.NotEmpty(t, res.Errors, name)
	}
}
