// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// Seed a stored v2 draft as in the model publication tests. Authoring still refuses v2.
func upstairsWire(t *testing.T) context.Context {
	t.Helper()
	ctx, api := buildingWire(t)
	db := api.RDB.DB(ctx)
	_, tail, _ := strings.Cut(buildingDoc, `"floors":[`)
	ground := strings.TrimSuffix(tail, "]}")
	upper := strings.NewReplacer(`"g"`, `"up"`, `"Ground"`, `"Office"`, `"G"`, `"U"`, `"order":0`, `"order":2`,
		`"z":0`, `"z":4.5`, `"height":3`, `"height":3.2`, `"pic"`, `"map"`, `"a"`, `"b"`, `"Lab"`, `"Study"`).Replace(ground)
	doc := strings.Replace(strings.Replace(buildingDoc, `"schemaVersion":1`, `"schemaVersion":2`, 1), ground, upper+","+ground, 1)
	require.NoError(t, db.Create(&model.BuildingPicture{BuildingId: 1, Token: "map", WidthPx: 100, HeightPx: 100, Status: "READY",
		ObjectRef: new("upper"), SHA256: strings.Repeat("b", 64), SizeBytes: 1, CreatedBy: "editor"}).Error)
	require.NoError(t, db.Model(&model.Building{}).Where("id = ?", 1).Update("draft", datatypes.JSON(doc)).Error)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	v, err := api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), b.PlacementEpoch, "editor")
	require.NoError(t, err)
	_, err = api.PlaceDevice(ctx, model.PlacementEdit{Target: model.PlacementRevision{BuildingId: b.ID, Version: v.Version, Epoch: b.PlacementEpoch},
		DeviceId: 1, DeviceToken: "meter", UpdatedBy: "editor"},
		model.PlacementPoint{FloorKey: "up", SpaceKey: "b", XMm: 2731, YMm: 2000, ZMm: 1000})
	require.NoError(t, err)
	return ctx
}

func TestPublishedGroundByOrder(t *testing.T) {
	ctx := upstairsWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	resp := s.Exec(ctx, `{publishedBuilding(token:"hq"){
		floor{key rooms{key} picture{token}}
		floors{key order name short z height picture{token} rooms{key devices{token}}}
		placements{floorKey roomKey point{z}}
	}}`, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"publishedBuilding":{
		"floor":{"key":"g","rooms":[{"key":"a"}],"picture":{"token":"pic"}},
		"floors":[
			{"key":"up","order":2,"name":"Office","short":"U","z":4.5,"height":3.2,"picture":{"token":"map"},"rooms":[{"key":"b","devices":[{"token":"meter"}]}]},
			{"key":"g","order":0,"name":"Ground","short":"G","z":0,"height":3,"picture":{"token":"pic"},"rooms":[{"key":"a","devices":[]}]}
		],"placements":[{"floorKey":"up","roomKey":"b","point":{"z":1}}]}}`, string(resp.Data))
}

func TestPublishedFloorsScopedAliases(t *testing.T) {
	ctx := upstairsWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{v:publishedBuilding(token:"hq"){
		floor{key} levels:floors{r:rooms{name outline:polygon{x y} devices{token}} pic:picture{token}}
		pins:placements{floorKey roomKey pos:point{x}}
	}}`
	for _, anchor := range []string{"customer:west", "group:north"} {
		scoped := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}, ScopeAnchors: []string{anchor}})
		resp := s.Exec(scoped, query, "", nil)
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "SCOPE_UNSUPPORTED", resp.Errors[0].Extensions["reason"])
		require.JSONEq(t, `{"v":null}`, string(resp.Data))
	}
}

func TestPublishedFloorPictureAndPointAliases(t *testing.T) {
	ctx := upstairsWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{v:publishedBuilding(token:"hq"){
		levels:floors{key pic:picture{token} again:picture{originX} rooms{name devices{token} polygon{x}}}
		placements{floorKey roomKey p:point{x}}
	}}`
	room := s.Exec(withAuthorities(ctx, auth.DeviceRead), query, "", nil)
	require.Empty(t, room.Errors)
	require.JSONEq(t, `{"v":{"levels":[
		{"key":"up","pic":null,"again":null,"rooms":[{"name":"Study","devices":[{"token":"meter"}],"polygon":[{"x":0},{"x":4},{"x":4},{"x":0}]}]},
		{"key":"g","pic":null,"again":null,"rooms":[{"name":"Lab","devices":[],"polygon":[{"x":0},{"x":4},{"x":4},{"x":0}]}]}
	],"placements":[{"floorKey":"up","roomKey":"b","p":null}]}}`, string(room.Data))
	for _, right := range []auth.Authority{auth.LocationRead, auth.LocationInstalledRead} {
		full := s.Exec(withAuthorities(ctx, auth.DeviceRead, right), query, "", nil)
		require.Empty(t, full.Errors)
		require.Contains(t, string(full.Data), `"token":"map"`)
		require.Contains(t, string(full.Data), `"x":2.731`)
	}
}

func TestPublishedOneFloorLegacyQuery(t *testing.T) {
	ctx, api := buildingWire(t)
	_, err := api.PlaceDevice(ctx, model.PlacementEdit{Target: model.PlacementRevision{BuildingId: 1, Version: 1}, DeviceId: 1, DeviceToken: "meter", UpdatedBy: "editor"},
		model.PlacementPoint{FloorKey: "g", SpaceKey: "a", XMm: 2731, YMm: 2000, ZMm: 1000})
	require.NoError(t, err)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	resp := s.Exec(ctx, buildingQuery, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"view":{"positionWithheld":false,"floor":{"rooms":[{"name":"Lab","devices":[{"token":"meter","name":"Meter"}]}]},"placements":[{"deviceToken":"meter","roomKey":"a","p":{"x":2.731,"y":2,"z":1}}]}}`, string(resp.Data))
}

func TestPublishedOrderDoesNotWrap(t *testing.T) {
	if strconv.IntSize == 32 {
		t.Skip("all stored orders fit GraphQL Int on this platform")
	}
	order := int64(1) << 32
	f := buildingFloor{order: int(order)}
	_, err := f.Order()
	require.Error(t, err)
}
