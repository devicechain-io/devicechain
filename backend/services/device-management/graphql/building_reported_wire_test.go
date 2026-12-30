// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/stretchr/testify/require"
)

const devicesQuery = `{v:buildingReportedPositions(token:"hq",deviceTokens:["acme-pump","globex-pump"]){
	token version status floor room position{x y z} accuracy fixTime}}`

const devicesPlan = `{"schemaVersion":1,"frame":{"id":"1","token":"site","revision":1,"latitude":47,"longitude":8,
	"elevationMeters":0,"yawDegrees":0},"floors":[{"key":"top","name":"Top","short":"T","order":0,"z":0,"height":3,
	"backdrop":{"pictureToken":"pic","widthPx":100,"heightPx":100,"origin":[0,100],"metresPerPixel":0.1,"turnDegrees":0},
	"rooms":[{"key":"lab","name":"Lab","kind":"ROOM","polygon":[[5,2],[9.321,2],[9.321,6],[5,6]]}]}]}`

type sameFix struct{ fix model.ReportedPosition }

func (s sameFix) ReportedPositions(_ context.Context, tokens []string) (map[string]model.ReportedPosition, error) {
	out := map[string]model.ReportedPosition{}
	for _, token := range tokens {
		out[token] = s.fix
	}
	return out, nil
}

// Both pumps report from the lab, which only acme sees.
func seedDevices(t *testing.T) (scopeFixture, model.ReportedPosition) {
	t.Helper()
	f := newSweepScopeFixture(t)
	id := f.seedView(t, "hq", "floor-acme")
	require.NoError(t, f.db.AutoMigrate(&model.BuildingVersion{}))
	require.NoError(t, f.db.WithContext(f.operator()).Create(&model.BuildingVersion{BuildingId: id, Version: 1, Document: []byte(devicesPlan)}).Error)
	lat, lon, z := geo.Frame{OriginLat: 47, OriginLon: 8}.ToGeodetic(geo.Local{X: 6, Y: 3, Z: 1})
	fix := model.ReportedPosition{Latitude: &lat, Longitude: &lon, Elevation: &z, Accuracy: new(0.25),
		VerticalAccuracy: new(0.1), OccurredAt: time.Now().Add(-time.Minute).UTC()}
	f.api.ReportedPositions = sameFix{fix}
	return f, fix
}

func TestBuildingDevicesWire(t *testing.T) {
	f, fix := seedDevices(t)
	post := viewHTTP(t)
	body := post(f.sweepMember("customer:acme"), strings.Replace(devicesQuery, "position{x y z}", "position{__typename}", 1))
	view := post(f.sweepMember("customer:acme"), `{buildingView(token:"hq"){version}}`)
	version := regexp.MustCompile(`"version":"[0-9a-f]{64}"`).FindString(view)
	require.NotEmpty(t, version, view)
	require.JSONEq(t, `{"data":{"v":[{"token":"acme-pump",`+version+`,"status":"PLACED","floor":1,"room":"lab",
		"position":{"__typename":"BuildingViewPosition"},"accuracy":0.25,"fixTime":"`+fix.OccurredAt.Format(time.RFC3339Nano)+`"}]}}`, body)
	require.JSONEq(t, `{"data":{"v":null}}`, post(f.sweepMember("customer:globex"), devicesQuery))
	t.Setenv("DC_BUILDINGS_PREVIEW", "false")
	require.JSONEq(t, `{"data":{"v":null}}`, post(f.operator(), devicesQuery))
}

// A stored plan that no longer passes validation must not name the room at fault.
func TestBuildingDevicesUnreadablePlan(t *testing.T) {
	f, _ := seedDevices(t)
	bad := strings.Replace(devicesPlan, `"rooms":[`, `"rooms":[{"key":"vault","name":"Vault","kind":"ROOM","polygon":[[50,2],[59,2],[59,6]]},`, 1)
	require.NoError(t, f.db.WithContext(f.operator()).Model(&model.BuildingVersion{}).Where("version = 1").Update("document", []byte(bad)).Error)
	require.JSONEq(t, `{"errors":[{"message":"building change failed","path":["v"]}],"data":{"v":null}}`,
		viewHTTP(t)(f.sweepMember("customer:acme"), devicesQuery))
}

func TestBuildingDevicesRefusals(t *testing.T) {
	f, _ := seedDevices(t)
	post := viewHTTP(t)
	only := func(rights ...auth.Authority) context.Context {
		names := make([]string, len(rights))
		for i, r := range rights {
			names[i] = string(r)
		}
		return f.withClaimsScoped("customer:acme", names...)
	}
	for _, ctx := range []context.Context{only(auth.DeviceRead), only(auth.DeviceRead, auth.LocationInstalledRead),
		only(auth.LocationRead), core.WithSystemContext(f.operator())} {
		require.Contains(t, post(ctx, devicesQuery), `"code":"FORBIDDEN"`)
	}
	member := f.sweepMember("customer:acme")
	many := strings.Replace(devicesQuery, `["acme-pump"`, `["acme-pump"`+strings.Repeat(`,"x"`, model.MaxBuildingDevices), 1)
	require.Contains(t, post(member, many), `"code":"LIMIT_EXCEEDED"`)
	f.api.ReportedPositions = nil
	require.JSONEq(t, `{"errors":[{"message":"reported positions are unavailable","path":["v"]}],"data":{"v":null}}`, post(member, devicesQuery))
}
