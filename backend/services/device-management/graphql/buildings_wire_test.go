// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const buildingDoc = `{"schemaVersion":1,"frame":{"token":"site","id":"1","revision":1,"latitude":0,"longitude":0,"elevationMeters":0,"yawDegrees":0},
"floors":[{"key":"g","name":"Ground","short":"G","order":0,"z":0,"height":3,"backdrop":{"pictureToken":"pic","widthPx":100,"heightPx":100,"origin":[0,100],"metresPerPixel":0.1,"turnDegrees":0},
"rooms":[{"key":"a","name":"Lab","kind":"ROOM","polygon":[[0,0],[4,0],[4,4],[0,4]]}]}]}`
const buildingPin = `mutation { placeDevice(request:{building:"hq",version:1,expectedEpoch:"0",deviceToken:"meter",roomKey:"a",point:{x:2.731,y:2,z:1}}) }`
const buildingQuery = `{ view:publishedBuilding(token:"hq"){positionWithheld floor{rooms{name devices{token name}}} placements{deviceToken roomKey p:point{x y z}}} }`

func buildingWire(t *testing.T) (context.Context, *model.Api) {
	t.Helper()
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	ctx := auth.WithClaims(newPartialUpdateWireCtx(t), &auth.Claims{TokenType: auth.TokenTypeAccess, Username: "editor", Tenant: "acme", Authorities: []string{"*"}})
	api := (&SchemaResolver{}).GetApi(ctx)
	db := api.RDB.DB(ctx)
	require.NoError(t, schema.NewBuildingsSchema().Migrate(db))
	require.NoError(t, schema.NewBuildingPictureDeletionsSchema().Migrate(db))
	require.NoError(t, schema.NewRoomIndexSchema().Migrate(db))
	require.NoError(t, schema.NewRoomFencesSchema().Migrate(db))
	require.NoError(t, schema.NewPlacementHistorySchema().Migrate(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	_, err := api.CreateLocalFrame(ctx, &model.LocalFrameCreateRequest{Token: "site"})
	require.NoError(t, err)
	b, err := api.CreateBuilding(ctx, "hq", "Headquarters", buildingDoc)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.BuildingPicture{BuildingId: b.ID, Token: "pic", WidthPx: 100, HeightPx: 100, Status: "READY",
		ObjectRef: new("file"), SHA256: strings.Repeat("a", 64), SizeBytes: 1, CreatedBy: "editor"}).Error)
	_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), 0, "editor")
	require.NoError(t, err)
	d := &model.Device{}
	d.Token, d.Name.String, d.Name.Valid = "meter", "Meter", true
	require.NoError(t, db.Create(d).Error)
	return ctx, api
}

func TestBuildingEquipmentAccess(t *testing.T) {
	ctx, api := buildingWire(t)
	t.Setenv("DC_BUILDINGS_V2_WRITES", "true")
	t.Setenv("DC_BUILDINGS_V3_WRITES", "true")
	writer := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: "editor", Tenant: "acme", Authorities: []string{"device:write"}})
	plain, equipped := equipmentWireDocs()
	const create = `mutation($doc:String!){createBuilding(request:{token:"annex",name:"Annex",document:$doc}){token}}`
	const save = `mutation($ts:String!, $doc:String!){saveBuildingDraft(token:"hq",expectedUpdatedAt:$ts,document:$doc){updatedAt}}`
	const rollback = `mutation($ts:String!){rollbackBuilding(token:"hq",version:2,expectedUpdatedAt:$ts){updatedAt}}`
	const draft = `{buildingDraft(token:"hq"){document}}`
	const version = `{buildingVersion(token:"hq",version:2)}`
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		stamp := func() string {
			b, err := api.BuildingByToken(ctx, "hq")
			require.NoError(t, err)
			return *gql.FormatTime(b.UpdatedAt)
		}
		vars := map[string]any{"doc": equipped, "ts": stamp()}
		deny := func(name, query string) {
			res := s.Exec(writer, query, "", vars)
			if len(res.Errors) != 1 || res.Errors[0].Extensions["code"] != "FORBIDDEN" || strings.Contains(string(res.Data), "meter") {
				t.Errorf("%s: expected FORBIDDEN without document, got %v", name, res.Errors)
			}
		}
		deny("create", create)
		deny("save", save)
		vars["ts"] = stamp()
		vars["doc"] = plain
		require.Empty(t, s.Exec(writer, save, "", vars).Errors)
		require.Empty(t, s.Exec(writer, draft, "", nil).Errors)
		b, err := api.SaveBuildingDraft(ctx, "hq", stamp(), equipped)
		require.NoError(t, err)
		_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), 0, "editor")
		require.NoError(t, err)
		vars["ts"] = stamp()
		deny("draft", draft)
		deny("replace", save)
		deny("rollbackOverEquipment", strings.Replace(rollback, "version:2", "version:1", 1))
		for _, right := range []auth.Authority{auth.LocationInstalledRead, auth.LocationRead} {
			full := withAuthorities(ctx, auth.DeviceWrite, right)
			require.Contains(t, string(s.Exec(full, draft, "", nil).Data), "meter")
			require.Contains(t, string(s.Exec(full, version, "", nil).Data), "meter")
		}
		reader := withAuthorities(ctx, auth.DeviceRead)
		projected, err := api.PublishedBuilding(reader, "hq")
		require.NoError(t, err)
		require.NotContains(t, string(projected.Version.Document), "meter")
		require.NotContains(t, string(projected.Version.Document), `"base"`)
		live := s.Exec(reader, buildingQuery, "", nil)
		require.Empty(t, live.Errors)
		require.JSONEq(t, `{"view":{"positionWithheld":true,"floor":{"rooms":[{"name":"Lab","devices":[]}]},"placements":[]}}`, string(live.Data))
		_, err = api.SaveBuildingDraft(ctx, "hq", stamp(), plain)
		require.NoError(t, err)
		vars["ts"] = stamp()
		deny("version", version)
		deny("rollback", rollback)
		t.Setenv("DC_BUILDINGS_V3_WRITES", "false")
		vars["doc"] = equipped
		deny("saveDisabled", save)
		deny("createDisabled", create)
	})
}

func equipmentWireDocs() (string, string) {
	plain := strings.Replace(buildingDoc, `"schemaVersion":1`, `"schemaVersion":3,"equipment":[]`, 1)
	equipped := strings.Replace(plain, `"equipment":[]`, `"equipment":[{"key":"p1","label":"Feed","kind":"pump","floorKey":"g","roomKey":"a",`+
		`"base":[1,2,1],"yawDegrees":90,"size":[1,1,1],"binding":{"device":{"id":"1","token":"meter"},"metricKey":"rpm","thresholds":[],"staleAfterSeconds":180}}]`, 1)
	return plain, equipped
}

func TestBuildingDeviceLockConflict(t *testing.T) {
	ctx, api := buildingWire(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	t.Setenv("DC_BUILDINGS_V2_WRITES", "true")
	t.Setenv("DC_BUILDINGS_V3_WRITES", "true")
	_, equipped := equipmentWireDocs()
	b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), equipped)
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), 0, "editor")
	require.NoError(t, err)
	b, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	q := api.RDB.DB(ctx).Callback().Query()
	require.NoError(t, q.Before("gorm:query").Register("test:building-lock", func(tx *gorm.DB) {
		if tx.Statement.Table == "devices" {
			tx.AddError(&pgconn.PgError{Code: "55P03"})
		}
	}))
	t.Cleanup(func() { require.NoError(t, q.Remove("test:building-lock")) })
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		const publish = `mutation($ts:String!){publishBuilding(token:"hq",expectedUpdatedAt:$ts,expectedEpoch:"0"){version}}`
		vars := map[string]any{"ts": *gql.FormatTime(b.UpdatedAt), "doc": equipped}
		for _, query := range []string{
			`mutation($doc:String!){createBuilding(request:{token:"annex",name:"Annex",document:$doc}){token}}`,
			`mutation($ts:String!, $doc:String!){saveBuildingDraft(token:"hq",expectedUpdatedAt:$ts,document:$doc){updatedAt}}`,
			publish,
			`mutation($ts:String!){rollbackBuilding(token:"hq",version:2,expectedUpdatedAt:$ts){updatedAt}}`,
		} {
			e := onlyError(t, execServed(t, ctx, query, vars))
			require.Equal(t, "STALE_WRITE", e.Extensions["code"], "%s: %s", query, e.Message)
		}
	})
}

// Reading the same plan again never helps, so this is not the stale-write refusal. It
// does not say where the device stands.
func TestBuildingPlacedElsewhere(t *testing.T) {
	ctx, api := buildingWire(t)
	b, err := api.CreateBuilding(ctx, "annex", "Annex", strings.Replace(buildingDoc, `"pic"`, `"annex-pic"`, 1))
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Create(&model.BuildingPicture{BuildingId: b.ID, Token: "annex-pic", WidthPx: 100, HeightPx: 100, Status: "READY",
		ObjectRef: new("file"), SHA256: strings.Repeat("b", 64), SizeBytes: 1, CreatedBy: "editor"}).Error)
	_, err = api.PublishBuilding(ctx, "annex", *gql.FormatTime(b.UpdatedAt), 0, "editor")
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		require.Empty(t, execServed(t, ctx, buildingPin, nil))
		e := onlyError(t, execServed(t, ctx, strings.Replace(buildingPin, `"hq"`, `"annex"`, 1), nil))
		require.Equal(t, "DEVICE_PLACED_ELSEWHERE", e.Extensions["code"], e.Message)
		require.NotContains(t, e.Message, "hq")
		require.NotContains(t, e.Message, "Headquarters")
	})
}

func TestBuildingRoomOnly(t *testing.T) {
	ctx, api := buildingWire(t)
	_, err := api.PlaceDevice(ctx, model.PlacementEdit{Target: model.PlacementRevision{BuildingId: 1, Version: 1}, DeviceId: 1, DeviceToken: "meter", UpdatedBy: "editor"},
		model.PlacementPoint{FloorKey: "g", SpaceKey: "a", XMm: 2731, YMm: 2000, ZMm: 1000})
	require.NoError(t, err)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	room := withAuthorities(ctx, auth.DeviceRead)
	resp := s.Exec(room, buildingQuery, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"view":{"positionWithheld":true,"floor":{"rooms":[{"name":"Lab","devices":[{"token":"meter","name":"Meter"}]}]},"placements":[{"deviceToken":"meter","roomKey":"a","p":null}]}}`, string(resp.Data))
	for _, right := range []auth.Authority{auth.LocationRead, auth.LocationInstalledRead} {
		full := s.Exec(withAuthorities(ctx, auth.DeviceRead, right), buildingQuery, "", nil)
		require.Empty(t, full.Errors)
		require.Contains(t, string(full.Data), "2.731")
		require.Contains(t, string(full.Data), `"positionWithheld":false`)
	}
	const bodies = `buildingDraft(token:"hq"){document updatedAt} buildingVersion(token:"hq",version:1)`
	denied := s.Exec(room, "{"+bodies+"}", "", nil)
	require.Len(t, denied.Errors, 2)
	for _, refusal := range denied.Errors {
		require.Equal(t, "FORBIDDEN", refusal.Extensions["code"])
	}
	history := s.Exec(withAuthorities(ctx, auth.DeviceWrite, auth.DeviceRead), "{"+bodies+` buildingVersions(token:"hq",criteria:{limit:1}){version publishedBy}}`, "", nil)
	require.Empty(t, history.Errors)
	require.Contains(t, string(history.Data), "editor")
	// Only the coordinate: updatedAt may hold 22.731 seconds.
	require.NotRegexp(t, `(^|[^0-9])2\.731`, string(history.Data))
}

// Everyone who may read the plan gets its outlines. The picture can name devices, so it
// goes only to a caller who may read positions.
func TestBuildingOutlineAndPicture(t *testing.T) {
	const shape = `{view:publishedBuilding(token:"hq"){floor{pic:picture{t:token widthPx heightPx originX originY metresPerPixel turnDegrees} again:picture{token} rooms{polygon{x y}}}}}`
	doc := strings.NewReplacer(`[4,4]`, `[4.0014,3.9996]`, `"origin":[0,100]`, `"origin":[2.5,97.25]`, `"turnDegrees":0`, `"turnDegrees":1.5`,
		`"metresPerPixel":0.1`, `"metresPerPixel":0.123456`, `[0,0],[4,0]`, `[1.001,1.002],[4,1]`, `[0,4]`, `[1,4]`).Replace(buildingDoc)
	ctx, api := buildingWire(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), doc)
	require.NoError(t, err)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	reader := withAuthorities(ctx, auth.DeviceRead)

	// The draft is not live yet.
	before := s.Exec(reader, shape, "", nil)
	require.Empty(t, before.Errors)
	require.NotContains(t, string(before.Data), "1.001")
	_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), b.PlacementEpoch, "editor")
	require.NoError(t, err)

	const polygon = `"rooms":[{"polygon":[{"x":1.001,"y":1.002},{"x":4,"y":1},{"x":4.001,"y":4},{"x":1,"y":4}]}]`
	room := s.Exec(reader, shape, "", nil)
	require.Empty(t, room.Errors)
	require.JSONEq(t, `{"view":{"floor":{"pic":null,"again":null,`+polygon+`}}}`, string(room.Data))
	for _, right := range []auth.Authority{auth.LocationRead, auth.LocationInstalledRead} {
		full := s.Exec(withAuthorities(ctx, auth.DeviceRead, right), shape, "", nil)
		require.Empty(t, full.Errors)
		require.JSONEq(t, `{"view":{"floor":{"pic":{"t":"pic","widthPx":100,"heightPx":100,"originX":2.5,"originY":97.25,"metresPerPixel":0.123456,"turnDegrees":1.5},"again":{"token":"pic"},`+polygon+`}}}`, string(full.Data))
	}
	scoped := s.Exec(auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}, ScopeAnchors: []string{"customer:west"}}), shape, "", nil)
	require.Len(t, scoped.Errors, 1)
	require.NotContains(t, string(scoped.Data), "polygon")
	require.NotContains(t, string(scoped.Data), "pic\"")
}

func TestBuildingScopeBeforeLookup(t *testing.T) {
	ctx, _ := buildingWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, anchor := range []string{"customer:west", "group:north"} {
		c := &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"*"}, ScopeAnchors: []string{anchor}}
		for _, base := range []context.Context{ctx, t.Context()} { // No API at all on the second pass.
			for _, q := range []string{buildingQuery, strings.Replace(buildingQuery, "hq", "missing", 1), buildingPin} {
				res := s.Exec(auth.WithClaims(base, c), q, "", nil)
				require.Len(t, res.Errors, 1)
				require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
				require.Equal(t, "SCOPE_UNSUPPORTED", res.Errors[0].Extensions["reason"])
			}
		}
	}
}

func TestBuildingTenantAlias(t *testing.T) {
	ctx, _ := buildingWire(t)
	other := withAuthorities(core.WithTenant(ctx, "other"), auth.DeviceRead)
	got := serve(t, other, buildingQuery, nil)
	require.Len(t, got.errs, 1)
	require.Equal(t, "NOT_FOUND", got.errs[0].Extensions["code"])
	list := serve(t, other, `{a:buildingsByToken(tokens:["hq"]){name} b:buildings(criteria:{pageNumber:1,pageSize:1}){pagination{totalRecords}}}`, nil)
	requireServed(t, list, "aliases")
	require.Empty(t, list.data["a"])
	require.Zero(t, list.data["b"].(map[string]any)["pagination"].(map[string]any)["totalRecords"])
}

// confirmBuildingPods lets the pod census confirm these pods. Call it inside synctest.
func confirmBuildingPods(t *testing.T, ctx context.Context, api *model.Api, pods *[]model.SnapshotScalePod) {
	api.EnableSnapshotScalePreview("self", func(context.Context) ([]model.SnapshotScalePod, error) { return *pods, nil })
	for range 8 {
		require.NoError(t, api.RunSnapshotScaleCensus(ctx))
		time.Sleep(model.SnapshotScaleCensusPeriod)
	}
}

func TestBuildingPinReply(t *testing.T) {
	ctx, api := buildingWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		for _, c := range []*auth.Claims{
			{TokenType: auth.TokenTypeAccess, Authorities: []string{"device:write"}},
			{TokenType: auth.TokenTypeService, Authorities: []string{"*"}},
			{TokenType: auth.TokenTypeAccess, ClientId: "agent", Authorities: []string{"*"}},
		} {
			c.Username = "editor"
			res := s.Exec(auth.WithClaims(ctx, c), buildingPin, "", nil)
			wire, err := json.Marshal(res)
			require.NoError(t, err)
			require.NotContains(t, string(wire), "2.731")
			require.Len(t, res.Errors, 1)
			require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
		}
		res := s.Exec(ctx, buildingPin, "", nil)
		require.Empty(t, res.Errors)
		require.JSONEq(t, `{"placeDevice":"1"}`, string(res.Data))
		unpin := `mutation {unplaceDevice(request:{building:"hq",version:1,expectedEpoch:"1",deviceToken:"meter"})}`
		res = s.Exec(ctx, unpin, "", nil)
		require.Empty(t, res.Errors)
		require.JSONEq(t, `{"unplaceDevice":"2"}`, string(res.Data))
		create := `mutation($doc:String!){createBuilding(request:{token:"annex",name:"Annex",document:$doc}){token updatedAt}}`
		vars := map[string]any{"doc": buildingDoc}
		res = s.Exec(ctx, create, "", vars)
		require.Empty(t, res.Errors)
		list := s.Exec(ctx, `{buildingsByToken(tokens:["hq"]){updatedAt placementEpoch} buildings(criteria:{pageNumber:1,pageSize:1}){pagination{totalRecords} results{token}}}`, "", nil)
		require.Empty(t, list.Errors)
		require.Contains(t, string(list.Data), `"totalRecords":2`)
		b, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		// A caller who may not read positions can draft but not publish: which pins a
		// smaller room loses would tell them where a device is.
		writer := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: "editor", Tenant: "acme", Authorities: []string{"device:write"}})
		for i, mutation := range []string{
			`mutation($ts:String!, $doc:String!){saveBuildingDraft(token:"hq",expectedUpdatedAt:$ts,document:$doc){updatedAt}}`,
			`mutation($ts:String!){rollbackBuilding(token:"hq",version:1,expectedUpdatedAt:$ts){updatedAt}}`,
			`mutation($ts:String!){publishBuilding(token:"hq",expectedUpdatedAt:$ts,expectedEpoch:"2"){version publishedBy}}`,
		} {
			vars["ts"] = *gql.FormatTime(b.UpdatedAt)
			res = s.Exec(writer, mutation, "", vars)
			if i == 2 {
				require.Len(t, res.Errors, 1)
				require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
				res = s.Exec(ctx, mutation, "", vars)
			}
			require.Empty(t, res.Errors)
			b, err = api.BuildingByToken(ctx, "hq")
			require.NoError(t, err)
		}
		require.JSONEq(t, `{"publishBuilding":{"version":2,"publishedBy":"editor"}}`, string(res.Data))
		pods = append(pods, model.SnapshotScalePod{UID: "old"})
		blocked := s.Exec(ctx, strings.Replace(create, "annex", "garage", 1), "", vars)
		require.Len(t, blocked.Errors, 1)
		require.Contains(t, blocked.Errors[0].Message, "inventory")
	})
}

func TestBuildingPreview(t *testing.T) {
	ctx, api := buildingWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	require.NotEmpty(t, s.Exec(ctx, buildingPin, "", nil).Errors)
	require.Empty(t, s.Exec(ctx, buildingQuery, "", nil).Errors)
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		require.Empty(t, s.Exec(ctx, buildingPin, "", nil).Errors)
		unpin := `mutation {unplaceDevice(request:{building:"hq",version:1,expectedEpoch:"1",deviceToken:"meter"})}`
		for _, value := range []string{"", "false", "invalid"} {
			t.Setenv("DC_BUILDINGS_PREVIEW", value)
			for _, request := range []string{buildingQuery, buildingPin, unpin} {
				off := s.Exec(ctx, request, "", nil)
				require.Len(t, off.Errors, 1, request)
				require.Equal(t, "FEATURE_SWITCHED_OFF", off.Errors[0].Extensions["code"], request)
			}
			// Without the rights the refusal is the same as when the feature is on.
			denied := s.Exec(auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme"}), buildingQuery, "", nil)
			require.Len(t, denied.Errors, 1)
			require.Equal(t, "FORBIDDEN", denied.Errors[0].Extensions["code"])
		}
		// Nothing moved while it was off, and the switch alone decided it.
		t.Setenv("DC_BUILDINGS_PREVIEW", "true")
		require.Empty(t, s.Exec(ctx, unpin, "", nil).Errors)
	})
}

func TestBuildingSingleFloorRefusal(t *testing.T) {
	ctx, api := buildingWire(t)
	t.Setenv("DC_BUILDINGS_V2_WRITES", "true")
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		doc := strings.Replace(buildingDoc, `"order":0`, `"order":2`, 1)
		resp := s.Exec(ctx, `mutation($doc:String!){createBuilding(request:{token:"annex",name:"Annex",document:$doc}){token}}`, "", map[string]any{"doc": doc})
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "INVALID_VALUE", resp.Errors[0].Extensions["code"])
		require.Contains(t, resp.Errors[0].Message, "one floor at order 0 and elevation 0")
	})
}

// A plan over a limit is answered with the limit, not only refused: the editor shows the message as it is.
func TestBuildingLimitRefusal(t *testing.T) {
	ctx, api := buildingWire(t)
	t.Setenv("DC_BUILDINGS_V2_WRITES", "")
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const room = `{"key":"a","name":"Lab","kind":"ROOM","polygon":[[0,0],[4,0],[4,4],[0,4]]}`
	two := strings.Replace(buildingDoc, `"schemaVersion":1`, `"schemaVersion":2`, 1)
	two = strings.Replace(two, `"floors":[`, `"floors":[{"key":"up","name":"Up","short":"1","order":1,"z":3,"height":3,"backdrop":{"pictureToken":"none","widthPx":1,"heightPx":1,"origin":[0,0],"metresPerPixel":1,"turnDegrees":0},"rooms":[]},`, 1)
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		for reason, doc := range map[string]string{
			"a building holds at most 2000":        strings.Replace(buildingDoc, room, room+strings.Repeat(","+room, 2000), 1),
			"plan exceeds 1 MiB":                   buildingDoc + strings.Repeat(" ", 1<<20),
			"writing building plan v2 is disabled": two,
		} {
			resp := s.Exec(ctx, `mutation($doc:String!){createBuilding(request:{token:"annex",name:"Annex",document:$doc}){token}}`, "", map[string]any{"doc": doc})
			require.Len(t, resp.Errors, 1, reason)
			require.Equal(t, "INVALID_VALUE", resp.Errors[0].Extensions["code"], reason)
			require.Contains(t, resp.Errors[0].Message, reason)
		}
	})
}

// A refused room is named with its reason, by save and by create.
func TestBuildingRoomRefusal(t *testing.T) {
	ctx, api := buildingWire(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const save = `mutation($at:String!,$doc:String!){saveBuildingDraft(token:"hq",expectedUpdatedAt:$at,document:$doc){token}}`
	const create = `mutation($doc:String!){createBuilding(request:{token:"annex",name:"Annex",document:$doc}){token}}`
	room := func(key, corners string) string {
		return `{"key":"` + key + `","name":"Lab","kind":"ROOM","polygon":[` + corners + `]}`
	}
	good := room("a", "[0,0],[4,0],[4,4],[0,4]")
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		for name, c := range map[string]struct{ rooms, key, reason string }{
			"two corners":        {room("b", "[0,0],[4,0]"), "b", "CORNERS"},
			"off the picture":    {good + "," + room("b", "[5,5],[11,5],[11,9]"), "b", "OUTSIDE"},
			"a bow tie":          {room("b", "[0,0],[4,4],[4,0],[0,4]"), "b", "CROSSES"},
			"doubles back":       {room("b", "[0,0],[4,0],[2,0],[2,3]"), "b", "CROSSES"},
			"over the first":     {good + "," + room("c", "[4,0],[8,0],[8,4],[4,4]") + "," + room("b", "[3,1],[5,1],[5,3],[3,3]") + "," + room("d", "[1,1],[2,1],[2,2]"), "b", "OVERLAPS"},
			"a deleted area":     {strings.Replace(room("b", "[0,0],[4,0],[4,4]"), `]]}`, `]],"area":{"id":"99","token":"gone"}}`, 1), "b", "AREA"},
			"around the earlier": {room("b", "[1,1],[2,1],[2,2]") + "," + good, "a", "OVERLAPS"},
		} {
			doc := strings.Replace(buildingDoc, good, c.rooms, 1)
			require.NotEqual(t, buildingDoc, doc)
			for _, mutation := range []string{save, create} {
				resp := s.Exec(ctx, mutation, "", map[string]any{"at": *gql.FormatTime(b.UpdatedAt), "doc": doc})
				require.Len(t, resp.Errors, 1, name)
				require.Equal(t, map[string]any{"code": "INVALID_ARGUMENT", "room": c.key, "reason": c.reason}, resp.Errors[0].Extensions, name)
			}
		}
		// A room that is wrong in another way, and a failing database, stay general.
		general := func(doc string) {
			resp := s.Exec(ctx, save, "", map[string]any{"at": *gql.FormatTime(b.UpdatedAt), "doc": doc})
			require.Len(t, resp.Errors, 1)
			require.Equal(t, "building change failed", resp.Errors[0].Message)
			require.NotContains(t, resp.Errors[0].Extensions, "room")
		}
		general(strings.Replace(buildingDoc, `"kind":"ROOM"`, `"kind":"HALL"`, 1))
		require.NoError(t, api.RDB.DB(ctx).Migrator().DropTable("buildings"))
		general(buildingDoc)
	})
}

func TestBuildingDraftSingleRead(t *testing.T) {
	ctx, api := buildingWire(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	reads := 0
	q := api.RDB.DB(ctx).Callback().Query()
	require.NoError(t, q.After("gorm:query").Register("test:draft_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "buildings" {
			reads++
		}
	}))
	t.Cleanup(func() { require.NoError(t, q.Remove("test:draft_reads")) })
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := s.Exec(ctx, `{buildingDraft(token:"hq"){document updatedAt}}`, "", nil)
	require.Empty(t, res.Errors)
	require.Equal(t, 1, reads)
	var reply struct {
		BuildingDraft struct{ Document, UpdatedAt string }
	}
	require.NoError(t, json.Unmarshal(res.Data, &reply))
	require.JSONEq(t, string(b.Draft), reply.BuildingDraft.Document)
	require.Equal(t, *gql.FormatTime(b.UpdatedAt), reply.BuildingDraft.UpdatedAt)
}

// PostgreSQL spaces jsonb out, which takes a plan just under 1 MiB over it. What a client reads,
// from the draft or from a version, must still be accepted when it is saved back unchanged.
func TestBuildingLargePlanRoundTrip(t *testing.T) {
	ctx, api := buildingWire(t)
	const room = `{"key":"a","name":"Lab","kind":"ROOM","polygon":[[0,0],[4,0],[4,4],[0,4]]}`
	rooms := make([]string, 2000)
	for i := range rooms {
		x, y := float64(i%50)+0.125, float64(i/50)+0.125
		rooms[i] = fmt.Sprintf(`{"key":"r%d","name":"%s","kind":"ROOM","polygon":[[%g,%g],[%g,%g],[%g,%g],[%g,%g],[%g,%g]]}`,
			i, strings.Repeat("界", 128), x, y, x+0.5, y, x+0.5, y+0.5, x+0.25, y+0.75, x, y+0.5)
	}
	doc := strings.Replace(buildingDoc, room, strings.Join(rooms, ","), 1)
	doc = strings.Replace(doc, `"metresPerPixel":0.1`, `"metresPerPixel":1`, 1)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), doc)
	require.NoError(t, err)
	compact := string(b.Draft)
	spaced := strings.NewReplacer(",", ", ", ":", ": ").Replace(compact)
	require.Less(t, len(compact), 1<<20)
	require.Greater(t, len(spaced), 1<<20)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(b).UpdateColumn("draft", datatypes.JSON(spaced)).Error)
	require.NoError(t, db.Model(&model.BuildingVersion{}).Where("building_id = ?", b.ID).UpdateColumn("document", datatypes.JSON(spaced)).Error)

	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := s.Exec(ctx, `{buildingDraft(token:"hq"){document updatedAt} buildingVersion(token:"hq",version:1)}`, "", nil)
	require.Empty(t, res.Errors)
	var reply struct {
		BuildingDraft   struct{ Document, UpdatedAt string }
		BuildingVersion string
	}
	require.NoError(t, json.Unmarshal(res.Data, &reply))
	at := reply.BuildingDraft.UpdatedAt
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		for name, read := range map[string]string{"draft": reply.BuildingDraft.Document, "version": reply.BuildingVersion} {
			res := s.Exec(ctx, `mutation($at:String!,$doc:String!){saveBuildingDraft(token:"hq",expectedUpdatedAt:$at,document:$doc){updatedAt}}`, "", map[string]any{"at": at, "doc": read})
			require.Empty(t, res.Errors, name)
			var saved struct {
				SaveBuildingDraft struct{ UpdatedAt string }
			}
			require.NoError(t, json.Unmarshal(res.Data, &saved))
			at = saved.SaveBuildingDraft.UpdatedAt
			b, err := api.BuildingByToken(ctx, "hq")
			require.NoError(t, err)
			require.Equal(t, compact, string(b.Draft), name)
		}
	})
}

// The editor offers further floors only where a save would be accepted.
func TestBuildingDraftSeveralFloors(t *testing.T) {
	ctx, _ := buildingWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for value, want := range map[string]string{"": "false", "false": "false", "true": "true"} {
		t.Setenv("DC_BUILDINGS_V2_WRITES", value)
		res := s.Exec(ctx, `{buildingDraft(token:"hq"){severalFloors}}`, "", nil)
		require.Empty(t, res.Errors)
		require.JSONEq(t, `{"buildingDraft":{"severalFloors":`+want+`}}`, string(res.Data))
	}
}

// The editor offers equipment only where a save would be accepted, here with the document it sends for a new body.
func TestBuildingDraftEquipmentWrites(t *testing.T) {
	ctx, api := buildingWire(t)
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, tc := range []struct {
		v2, v3 string
		want   bool
	}{{"", "", false}, {"true", "false", false}, {"false", "true", false}, {"true", "true", true}} {
		t.Setenv("DC_BUILDINGS_V2_WRITES", tc.v2)
		t.Setenv("DC_BUILDINGS_V3_WRITES", tc.v3)
		b, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		doc := strings.TrimSuffix(strings.Replace(string(b.Draft), `"schemaVersion":1`, `"schemaVersion":3`, 1), "}") +
			`,"equipment":[{"key":"equipment-1","label":"Tank 1","kind":"tank","floorKey":"g","roomKey":"a","base":[1,2,0],"yawDegrees":0,"size":[1.5,1.5,2],` +
			`"binding":{"metricKey":"","onAt":1,"thresholds":[],"staleAfterSeconds":180}}]}`
		saved, err := api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), doc)
		if tc.want {
			require.NoError(t, err)
			require.JSONEq(t, doc, string(saved.Draft))
		} else {
			require.ErrorContains(t, err, "writing building plan v3 is disabled")
		}
		res := s.Exec(ctx, `{buildingDraft(token:"hq"){equipmentWrites}}`, "", nil)
		require.Empty(t, res.Errors)
		require.JSONEq(t, fmt.Sprintf(`{"buildingDraft":{"equipmentWrites":%t}}`, tc.want), string(res.Data))
	}
}

func TestDeleteBuildingPreviewOff(t *testing.T) {
	ctx, api := buildingWire(t)
	b, err := api.CreateBuilding(ctx, "annex", "Annex", buildingDoc)
	require.NoError(t, err)
	t.Setenv("DC_BUILDINGS_PREVIEW", "false")
	s := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const remove = `mutation($at:String!){deleteBuilding(token:"annex",expectedUpdatedAt:$at)}`
	args := map[string]any{"at": *gql.FormatTime(b.UpdatedAt)}
	require.NotEmpty(t, s.Exec(ctx, remove, "", args).Errors)
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", OptedIn: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		require.NotEmpty(t, s.Exec(withAuthorities(ctx, auth.DeviceRead), remove, "", args).Errors)
		require.NotEmpty(t, s.Exec(ctx, buildingQuery, "", nil).Errors)
		res := s.Exec(ctx, remove, "", args)
		require.Empty(t, res.Errors)
		require.JSONEq(t, `{"deleteBuilding":true}`, string(res.Data))
	})
	_, err = api.BuildingByToken(ctx, "annex")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}
