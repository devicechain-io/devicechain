// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

const heatQuery = `{ localDwellGrid(deviceTokens: ["a", "b"],
	startTime: "2026-09-01T12:00:00Z", endTime: "2026-09-01T12:00:20Z",
	frame: {latitude: 35, longitude: 8, elevationMeters: 400, yawDegrees: 90},
	minX: -15, maxX: 5, minY: -5, maxY: 5, cellSize: 10, band: {minZ: 1, maxZ: 3}) {
	cells { x y deviceSeconds } creditedSeconds coverage
	excluded { unsupported longGap invalidFix outsideXY outsideZ }
} }`

var heatStart = time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

func heatFix(device string, seconds int) model.LocationEvent {
	id := []byte{device[0], byte(seconds)}
	return model.LocationEvent{EventId: id, PayloadId: id, DeviceToken: device, EventType: eventtype.Location,
		OccurredTime: heatStart.Add(time.Duration(seconds) * time.Second),
		Latitude:     sql.NullFloat64{Float64: 35, Valid: true},
		Longitude:    sql.NullFloat64{Float64: 8, Valid: true},
		Elevation:    sql.NullFloat64{Float64: 402, Valid: true}}
}

func heatRead(t *testing.T, api *model.Api) *gql.Response {
	t.Helper()
	ctx := scopedCtx(api, "acme", nil, string(auth.LocationRead))
	return gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, heatQuery, "", nil)
}

func TestLocalDwellGridReportsDeviceSeconds(t *testing.T) {
	api := newLocationGateApi(t)
	db := api.RDB.DB(core.WithTenant(context.Background(), "acme"))
	rows := []model.LocationEvent{heatFix("a", 20), heatFix("a", 10), heatFix("a", 0), heatFix("b", 10), heatFix("b", 0)}
	rows[1].Latitude.Valid = false
	require.NoError(t, db.Create(&rows).Error)
	res := heatRead(t, api)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"localDwellGrid":{"cells":[{"x":1,"y":0,"deviceSeconds":10}],
		"creditedSeconds":10,"coverage":0.25,
		"excluded":{"invalidFix":20,"unsupported":10,"longGap":0,"outsideXY":0,"outsideZ":0}}}`, string(res.Data))
}

func TestDwellGridTenantWideLocationOnly(t *testing.T) {
	api := newLocationGateApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.EventAnchor{}))
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, anchor := range []string{"customer:acme", "group:north"} {
		ctx := scopedCtx(api, "acme", []string{anchor}, string(auth.LocationRead))
		res := schema.Exec(ctx, heatQuery, "", nil)
		require.NotEmpty(t, res.Errors, anchor)
		require.Equal(t, auth.ErrScopeUnsupported.Error(), res.Errors[0].Message)
	}
	res := schema.Exec(scopedCtx(api, "acme", nil, string(auth.EventRead)), heatQuery, "", nil)
	require.NotEmpty(t, res.Errors)
	require.Equal(t, auth.ErrForbidden.Error(), res.Errors[0].Message)
}

func TestDwellGridBounds(t *testing.T) {
	api := newLocationGateApi(t)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	ctx := scopedCtx(api, "acme", nil, string(auth.LocationRead))
	for _, tokens := range []string{`[]`, `["a","a"]`, `[""]`, `["a","b","c","d","e","f","g","h","i"]`} {
		require.NotEmpty(t, schema.Exec(ctx, strings.ReplaceAll(heatQuery, `["a", "b"]`, tokens), "", nil).Errors)
	}
	for _, end := range []string{"2026-09-02T12:00:00.001Z", "2026-09-01T11:00:00Z", "bad"} {
		require.NotEmpty(t, schema.Exec(ctx, strings.ReplaceAll(heatQuery, "2026-09-01T12:00:20Z", end), "", nil).Errors)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	require.NotEmpty(t, schema.Exec(cancelled, heatQuery, "", nil).Errors)
}
