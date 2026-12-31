// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

const verticalPlan = `{"schemaVersion":1,"frame":{"id":"1","token":"site","revision":1,"latitude":47,"longitude":8,
	"elevationMeters":0,"yawDegrees":0},"floors":[{"key":"g","name":"Ground","short":"G","order":0,"z":0,"height":3,
	"backdrop":{"pictureToken":"pic","widthPx":100,"heightPx":100,"origin":[0,100],"metresPerPixel":0.1,"turnDegrees":0},
	"rooms":[{"key":"lab","name":"Lab","kind":"ROOM","polygon":[[5,2],[9,2],[9,6],[5,6]]}]}]}`

// device-state's answer, through the reader, to a room: only a fix that states both of its
// errors is placed.
func TestReportedFixIsPlacedByItsVerticalAccuracyPostgres(t *testing.T) {
	host := preflightEnv("DC_IT_PGHOST", "localhost")
	port, err := strconv.Atoi(preflightEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	user, password := preflightEnv("DC_IT_PGUSER", "postgres"), preflightEnv("DC_IT_PGPASSWORD", "postgres")
	instance := fmt.Sprintf("dcvertical%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), host, port, user, password, instance, ""))
	mgr := replacementPreflightManager(&core.Microservice{InstanceId: instance, FunctionalArea: "device-management"},
		mscfg.DatastoreConfiguration{Type: "postgres95", Configuration: map[string]any{
			"hostname": host, "port": port, "username": user, "password": password}})
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	t.Cleanup(func() { _ = mgr.ExecuteTerminate(context.Background()) })

	ctx := core.WithTenant(t.Context(), "acme")
	db := mgr.DB(ctx)
	b := &model.Building{Token: "hq", Name: "HQ", FrameId: 1, Draft: []byte("{}"), PublishedVersion: new(int32(1))}
	require.NoError(t, db.Create(b).Error)
	require.NoError(t, db.Create(&model.BuildingVersion{BuildingId: b.ID, Version: 1, Document: []byte(verticalPlan)}).Error)
	require.NoError(t, db.Create(&model.BuildingSpace{BuildingId: b.ID, Version: 1, FloorKey: "g", SpaceKey: "lab",
		FloorOrder: new(int64(0)), OriginXMm: new(int64(5000)), OriginYMm: new(int64(2000)), OutlineMm: new("[[0,0],[4000,0],[4000,4000],[0,4000]]")}).Error)
	cart := &model.Device{}
	cart.Token = "cart"
	require.NoError(t, db.Omit("DeviceTypeId").Create(cart).Error)

	lat, lon, z := geo.Frame{OriginLat: 47, OriginLon: 8}.ToGeodetic(geo.Local{X: 7, Y: 4, Z: 1.5})
	vertical := "null"
	api := positionsApi(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"data":{"latestLocations":[{"deviceToken":"cart","latitude":%.8f,"longitude":%.8f,"elevation":%.4f,
			"accuracy":0.5,"verticalAccuracy":%s,"occurredTime":%q}]}}`, lat, lon, z, vertical, time.Now().UTC().Format(time.RFC3339Nano))
	})
	placed := model.NewApi(mgr)
	placed.ReportedPositions = api.ReportedPositions
	reader := auth.WithBearer(auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess}), "t")
	for _, tc := range []struct {
		vertical string
		want     model.BuildingDeviceStatus
	}{
		{"0.25", model.BuildingDevicePlaced}, {"null", model.BuildingDeviceFloorUnknown}, {"50", model.BuildingDeviceFloorUnknown},
	} {
		vertical = tc.vertical
		got, err := placed.BuildingDevices(reader, "hq", []string{"cart"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, tc.want, got[0].Status, "vertical accuracy %s", tc.vertical)
		require.Equal(t, tc.want == model.BuildingDevicePlaced, got[0].Point != nil)
	}
}
