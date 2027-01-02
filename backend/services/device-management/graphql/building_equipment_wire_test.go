// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

func equipmentWire(t *testing.T) context.Context {
	t.Helper()
	ctx := upstairsWire(t)
	t.Setenv("DC_BUILDINGS_V3_WRITES", "true")
	api := (&SchemaResolver{}).GetApi(ctx)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	motor := &model.Device{}
	motor.Token = "motor"
	require.NoError(t, api.RDB.DB(ctx).Create(motor).Error)
	doc := strings.TrimSuffix(strings.Replace(string(b.Draft), `"schemaVersion":2`, `"schemaVersion":3`, 1), "}") + fmt.Sprintf(`,
	"equipment":[
		{"key":"pump","label":"Feed","kind":"pump","floorKey":"g","roomKey":"a","base":[1.247,2,1],"yawDegrees":90,"size":[1,2,0.5],
		 "binding":{"device":{"id":"%d","token":"motor"},"metricKey":"rpm","onAt":0,"thresholds":[{"value":2,"level":"warning"}],"staleAfterSeconds":60}},
		{"key":"tank","label":"Water","kind":"tank","floorKey":"g","roomKey":"a","base":[3,3,0],"yawDegrees":0,"size":[1,1,2],
		 "binding":{"device":{"id":"1","token":"meter"},"metricKey":"level","min":0,"max":50,"thresholds":[],"staleAfterSeconds":90}}],
	"pipes":[{"key":"line","label":"Fill","floorKey":"g","diameter":0.1,"from":{"equipmentKey":"pump","port":"out"},"to":{"equipmentKey":"tank","port":"in"},
		"bends":[[2.456,2,1]],"binding":{"device":{"id":"%d","token":"motor"},"metricKey":"flow","thresholds":[],"staleAfterSeconds":120}}]}`, motor.ID, motor.ID)
	b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), doc)
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), b.PlacementEpoch, "editor")
	require.NoError(t, err)
	t.Setenv("DC_BUILDINGS_V3_WRITES", "false")
	return ctx
}

func TestPublishedEquipmentAndPipes(t *testing.T) {
	ctx := equipmentWire(t)
	const query = `{publishedBuilding(token:"hq"){
		equipment{key label kind floorKey roomKey base{x y z} yawDegrees size{width depth height}
			binding{device{token} metricKey onAt thresholds{value level} staleAfterSeconds min max}}
		pipes{key label floorKey diameter from{equipmentKey port} to{equipmentKey port} bends{x y z} binding{metricKey device{token}}}
	}}`
	resp := gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(withAuthorities(ctx, auth.DeviceRead, auth.LocationInstalledRead), query, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"publishedBuilding":{"equipment":[
		{"key":"pump","label":"Feed","kind":"pump","floorKey":"g","roomKey":"a","base":{"x":1.247,"y":2,"z":1},"yawDegrees":90,"size":{"width":1,"depth":2,"height":0.5},
		 "binding":{"device":{"token":"motor"},"metricKey":"rpm","onAt":0,"thresholds":[{"value":2,"level":"warning"}],"staleAfterSeconds":60,"min":null,"max":null}},
		{"key":"tank","label":"Water","kind":"tank","floorKey":"g","roomKey":"a","base":{"x":3,"y":3,"z":0},"yawDegrees":0,"size":{"width":1,"depth":1,"height":2},
		 "binding":{"device":{"token":"meter"},"metricKey":"level","onAt":1,"thresholds":[],"staleAfterSeconds":90,"min":0,"max":50}}],
		"pipes":[{"key":"line","label":"Fill","floorKey":"g","diameter":0.1,"from":{"equipmentKey":"pump","port":"out"},"to":{"equipmentKey":"tank","port":"in"},
		 "bends":[{"x":2.456,"y":2,"z":1}],"binding":{"metricKey":"flow","device":{"token":"motor"}}}]}}`, string(resp.Data))
}

// The ends identify both the connected equipment and its port. Ask twice, also
// under aliases, so a second field selection cannot bypass the position check.
func TestPublishedPipeEndsByReader(t *testing.T) {
	ctx := equipmentWire(t)
	const query = `{publishedBuilding(token:"hq"){
		positionWithheld
		pipes{key label diameter from{equipmentKey port} to{equipmentKey port} bends{x y z}
			binding{metricKey device{token}}}
		again:pipes{start:from{body:equipmentKey outlet:port} finish:to{body:equipmentKey inlet:port}}
	}}`
	t.Run("installed positions", func(t *testing.T) {
		reader := withAuthorities(ctx, auth.DeviceRead, auth.LocationInstalledRead)
		res := serve(t, reader, query, nil)
		require.Empty(t, res.errs)
		data, err := json.Marshal(res.data)
		require.NoError(t, err)
		require.JSONEq(t, `{"publishedBuilding":{"positionWithheld":false,
			"pipes":[{"key":"line","label":"Fill","diameter":0.1,
				"from":{"equipmentKey":"pump","port":"out"},"to":{"equipmentKey":"tank","port":"in"},
				"bends":[{"x":2.456,"y":2,"z":1}],"binding":{"metricKey":"flow","device":{"token":"motor"}}}],
			"again":[{"start":{"body":"pump","outlet":"out"},"finish":{"body":"tank","inlet":"in"}}]}}`, string(data))
	})
	t.Run("without installed positions", func(t *testing.T) {
		res := serve(t, withAuthorities(ctx, auth.DeviceRead), query, nil)
		require.Empty(t, res.errs)
		data, err := json.Marshal(res.data)
		require.NoError(t, err)
		require.JSONEq(t, `{"publishedBuilding":{"positionWithheld":true,
			"pipes":[{"key":"line","label":"Fill","diameter":0.1,"from":null,"to":null,"bends":null,
				"binding":{"metricKey":"flow","device":{"token":"motor"}}}],
			"again":[{"start":null,"finish":null}]}}`, string(data))
	})
	t.Run("customer scope", func(t *testing.T) {
		scoped := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}, ScopeAnchors: []string{"customer:west"}})
		res := serve(t, scoped, query, nil)
		requireScopeRefusal(t, res, "pipe ends")
		require.Nil(t, res.data["publishedBuilding"])
	})
}

func TestPublishedEquipmentWithheld(t *testing.T) {
	ctx := withAuthorities(equipmentWire(t), auth.DeviceRead)
	const query = `{v:publishedBuilding(token:"hq"){
		equipment{base{x y z} yawDegrees size{width depth height}} again:equipment{p:base{x}}
		pipes{bends{x y z}} repeat:pipes{route:bends{y}}
	}}`
	resp := gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, query, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"v":{"equipment":[
		{"base":null,"yawDegrees":90,"size":{"width":1,"depth":2,"height":0.5}},
		{"base":null,"yawDegrees":0,"size":{"width":1,"depth":1,"height":2}}],
		"again":[{"p":null},{"p":null}],"pipes":[{"bends":null}],"repeat":[{"route":null}]}}`, string(resp.Data))
}

// Every reader that knows the equipment, asked by a caller who may not know where things stand.
func TestNoEquipmentCoordinateLeaves(t *testing.T) {
	all := equipmentWire(t)
	b, err := (&SchemaResolver{}).GetApi(all).BuildingByToken(all, "hq")
	require.NoError(t, err)
	version := fmt.Sprintf(`{one:buildingVersion(token:"hq",version:%[1]d) two:buildingVersion(token:"hq",version:%[1]d)}`, *b.PublishedVersion)
	queries := map[string]struct {
		query   string
		refused bool
	}{
		"published": {query: `{one:publishedBuilding(token:"hq"){...plan} two:publishedBuilding(token:"hq"){...plan ...plan}}
			fragment plan on BuildingPlan{positionWithheld floors{key rooms{key}} placements{deviceToken point{x y z}}
				equipment{key base{x y z} p:base{x} base{z}} again:equipment{key base{y}}
				pipes{key bends{x y z} b:bends{x} bends{z}} repeat:pipes{key bends{y}}}`},
		"draft":    {query: `{one:buildingDraft(token:"hq"){document} two:buildingDraft(token:"hq"){d:document}}`, refused: true},
		"version":  {query: version, refused: true},
		"versions": {query: `{buildingVersions(token:"hq"){version publishedAt}}`},
	}
	places := []string{"1.247", "2.456"}
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	reader := withAuthorities(all, auth.DeviceRead, auth.DeviceWrite)
	for name, c := range queries {
		resp := s.Exec(reader, c.query, "", nil)
		raw, err := json.Marshal(resp)
		require.NoError(t, err)
		for _, place := range places {
			require.NotContains(t, string(raw), place, name)
		}
		if !c.refused {
			require.Empty(t, resp.Errors, name)
			continue
		}
		require.NotEmpty(t, resp.Errors, name)
		for _, e := range resp.Errors {
			require.Equal(t, "FORBIDDEN", e.Extensions["code"], name)
		}
	}
	// The same questions do carry them for a caller with the right, so the check above can fail.
	full := withAuthorities(all, auth.DeviceRead, auth.DeviceWrite, auth.LocationInstalledRead)
	for _, name := range []string{"published", "draft", "version"} {
		raw, err := json.Marshal(s.Exec(full, queries[name].query, "", nil))
		require.NoError(t, err)
		for _, place := range places {
			require.Contains(t, string(raw), place, name)
		}
	}
	// The document handed on with the plan has neither, also for later callers in the service.
	live, err := (&SchemaResolver{}).GetApi(reader).PublishedBuilding(reader, "hq")
	require.NoError(t, err)
	require.Len(t, live.Equipment, 2)
	for _, hidden := range append(places, `"base"`, `"bends"`) {
		require.NotContains(t, string(live.Version.Document), hidden)
	}
}

const bindingQuery = `{v:publishedBuilding(token:"hq"){equipment{binding{device{token}}} pipes{binding{device{token}}}}}`

func TestPublishedBindingIdentity(t *testing.T) {
	ctx := equipmentWire(t)
	db := (&SchemaResolver{}).GetApi(ctx).RDB.DB(ctx)
	require.NoError(t, db.Where("token = ?", "motor").Delete(&model.Device{}).Error)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, reused := range []bool{false, true} {
		if reused {
			replacement := &model.Device{}
			replacement.Token = "motor"
			require.NoError(t, db.Create(replacement).Error)
		}
		for _, reader := range []context.Context{ctx, withAuthorities(ctx, auth.DeviceRead)} {
			resp := s.Exec(reader, bindingQuery, "", nil)
			require.Empty(t, resp.Errors)
			require.JSONEq(t, `{"v":{"equipment":[{"binding":{"device":null}},{"binding":{"device":{"token":"meter"}}}],"pipes":[{"binding":{"device":null}}]}}`, string(resp.Data))
		}
	}
}

func TestPublishedBindingCustomerScope(t *testing.T) {
	ctx := equipmentWire(t)
	scoped := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}, ScopeAnchors: []string{"customer:west"}})
	res := serve(t, scoped, bindingQuery, nil)
	requireScopeRefusal(t, res, "published equipment")
}

func TestPublishedBindingBatch(t *testing.T) {
	ctx := equipmentWire(t)
	db := (&SchemaResolver{}).GetApi(ctx).RDB.Database
	reads := rdbtest.NewStatementCounter("FROM `devices`")
	db.Logger = reads
	resp := gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, bindingQuery, "", nil)
	require.Empty(t, resp.Errors)
	// The placement query also checks devices in its subquery.
	_, count := reads.Counts()
	require.Equal(t, int64(3), count, "placement check, room occupants and one binding batch")
}

func TestOlderPlansHaveEmptyEquipmentAndPipes(t *testing.T) {
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	ctx, _ := buildingWire(t)
	for _, reader := range []context.Context{ctx, upstairsWire(t)} {
		resp := s.Exec(reader, `{v:publishedBuilding(token:"hq"){equipment{key} pipes{key}}}`, "", nil)
		require.Empty(t, resp.Errors)
		require.JSONEq(t, `{"v":{"equipment":[],"pipes":[]}}`, string(resp.Data))
	}
}
