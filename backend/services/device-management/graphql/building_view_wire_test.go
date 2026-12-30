// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

// The HTTP handler receives the same tenant, claims and API as the scope sweep.
func viewHTTP(t *testing.T) func(context.Context, string) string {
	t.Helper()
	t.Setenv(gql.EnvGraphQLDevTools, "true")
	h := gql.NewHttpHandler(gql.MustParseSchema(SchemaContent, &SchemaResolver{}), nil, nil)
	return func(ctx context.Context, query string) string {
		t.Helper()
		body, err := json.Marshal(map[string]string{"query": query})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodPost, "/graphql", bytes.NewReader(body)))
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
}

func (f scopeFixture) seedView(t *testing.T, token, area string) uint {
	t.Helper()
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	require.NoError(t, f.db.AutoMigrate(&model.Building{}, &model.BuildingSpace{}, &model.Placement{}))
	db := f.db.WithContext(f.operator())
	b := &model.Building{Token: token, Name: "HQ", Draft: []byte("{}"), PublishedVersion: new(int32(1))}
	require.NoError(t, db.Create(b).Error)
	var a model.Area
	require.NoError(t, db.Where("token = ?", area).First(&a).Error)
	room := &model.BuildingSpace{BuildingId: b.ID, Version: 1, FloorKey: "top", SpaceKey: "lab", AreaId: &a.ID,
		FloorOrder: new(int64(9)), OriginXMm: new(int64(5000)), OriginYMm: new(int64(2000)),
		OutlineMm: new("[[0,0],[4321,0],[0,4000]]")}
	require.NoError(t, db.Create(room).Error)
	for _, token := range []string{"acme-pump", "globex-pump"} {
		var d model.Device
		require.NoError(t, db.Where("token = ?", token).First(&d).Error)
		require.NoError(t, db.Create(&model.Placement{BuildingId: b.ID, DeviceId: d.ID, DeviceToken: token,
			FloorKey: room.FloorKey, SpaceKey: &room.SpaceKey, XMm: new(int32(6234)), YMm: new(int32(2500)), ZMm: new(int32(750))}).Error)
	}
	return b.ID
}

const viewQuery = `{v:buildingView(token:"hq"){token name positionWithheld floors{number rooms{key areaToken outline{x y}
	devices{token position{x y z} alias:position{x}}}}}}`

func TestBuildingViewPositions(t *testing.T) {
	f := newSweepScopeFixture(t)
	f.seedView(t, "hq", "floor-shared")
	post := viewHTTP(t)
	const visible = `{"data":{"v":{"token":"hq","name":"HQ","positionWithheld":false,"floors":[{"number":1,"rooms":[{
		"key":"lab","areaToken":"floor-shared","outline":[{"x":0,"y":0},{"x":4.321,"y":0},{"x":0,"y":4}],
		"devices":[{"token":"acme-pump","position":{"x":1.234,"y":0.5,"z":0.75},"alias":{"x":1.234}}]}]}]}}}`
	ctx := f.member("customer:acme")
	withheld := strings.NewReplacer("false", "true", `{"x":1.234,"y":0.5,"z":0.75}`, "null", `{"x":1.234}`, "null").Replace(visible)
	require.JSONEq(t, withheld, post(ctx, viewQuery))
	for _, right := range []auth.Authority{auth.LocationInstalledRead, auth.LocationRead} {
		c, _ := auth.ClaimsFromContext(ctx)
		reader := *c
		reader.Authorities = []string{string(auth.DeviceRead), string(right)}
		require.JSONEq(t, visible, post(auth.WithClaims(ctx, &reader), viewQuery))
	}
}

func TestBuildingViewVisibleFloors(t *testing.T) {
	f := newSweepScopeFixture(t)
	id := f.seedView(t, "hq", "floor-acme")
	db := f.db.WithContext(f.operator())
	require.NoError(t, db.Create(&model.BuildingSpace{BuildingId: id, Version: 1, FloorKey: "basement", SpaceKey: "store",
		FloorOrder: new(int64(-2)), OutlineMm: new("[[0,0],[1000,0],[0,1000]]")}).Error)
	const query = `{v:buildingView(token:"hq"){floors{number rooms{key areaToken devices{token}}}}}`
	post := viewHTTP(t)
	require.JSONEq(t, `{"data":{"v":{"floors":[
		{"number":1,"rooms":[{"key":"store","areaToken":null,"devices":[]}]},
		{"number":2,"rooms":[{"key":"lab","areaToken":"floor-acme","devices":[{"token":"acme-pump"},{"token":"globex-pump"}]}]}
	]}}}`, post(f.operator(), query))
	require.JSONEq(t, `{"data":{"v":{"floors":[
		{"number":1,"rooms":[{"key":"lab","areaToken":"floor-acme","devices":[{"token":"acme-pump"}]}]}
	]}}}`, post(f.member("customer:acme"), query))
}

func TestBuildingViewAuthority(t *testing.T) {
	f := newSweepScopeFixture(t)
	f.seedView(t, "hq", "floor-shared")
	post := viewHTTP(t)
	for _, ctx := range []context.Context{
		f.withClaims(&auth.Claims{Tenant: scopeTenant, TokenType: auth.TokenTypeAccess,
			Authorities: []string{string(auth.LocationRead)}, ScopeAnchors: []string{"customer:acme"}}),
		core.WithSystemContext(f.operator()),
	} {
		require.Contains(t, post(ctx, viewQuery), `"code":"FORBIDDEN"`)
	}
}

func TestBuildingViewMisses(t *testing.T) {
	f := newSweepScopeFixture(t)
	f.seedView(t, "hq", "floor-acme")
	post := viewHTTP(t)
	ctx := f.member("customer:acme")
	require.Contains(t, post(ctx, viewQuery), "acme-pump")
	miss := post(ctx, strings.Replace(viewQuery, "hq", "absent", 1))
	require.JSONEq(t, `{"data":{"v":null}}`, miss)
	require.Equal(t, miss, post(f.member("customer:globex"), viewQuery))
	require.Equal(t, miss, post(core.WithTenant(f.operator(), "elsewhere"), viewQuery))
	require.NoError(t, f.db.WithContext(f.operator()).Model(&model.Building{}).Where("token = ?", "hq").Update("published_version", nil).Error)
	require.Equal(t, miss, post(ctx, viewQuery))
}

func TestBuildingViewPreviewOff(t *testing.T) {
	f := newSweepScopeFixture(t)
	f.seedView(t, "hq", "floor-acme")
	post := viewHTTP(t)
	ctx := f.member("customer:acme")
	require.Contains(t, post(ctx, viewQuery), "acme-pump")
	miss := post(ctx, strings.Replace(viewQuery, "hq", "absent", 1))
	t.Setenv("DC_BUILDINGS_PREVIEW", "false")
	require.Equal(t, miss, post(ctx, viewQuery))
}

func TestBuildingViewDatabaseFailure(t *testing.T) {
	f := newSweepScopeFixture(t)
	f.seedView(t, "hq", "floor-acme")
	require.NoError(t, f.db.Migrator().DropTable("placements"))
	body := viewHTTP(t)(f.member("customer:acme"), viewQuery)
	require.JSONEq(t, `{"errors":[{"message":"building change failed","path":["v"]}],"data":{"v":null}}`, body)
}

func TestBuildingViewClosedDoors(t *testing.T) {
	f := newSweepScopeFixture(t)
	f.seedView(t, "hq", "floor-acme")
	post := viewHTTP(t)
	ctx := f.withClaims(&auth.Claims{Tenant: scopeTenant, TokenType: auth.TokenTypeAccess,
		Authorities: []string{"*"}, ScopeAnchors: []string{"customer:acme"}})
	// With Preview off, SCOPE_UNSUPPORTED must still come from GraphQL
	// before the preview gate or the store's independent refusal.
	for _, enabled := range []string{"true", "false"} {
		t.Setenv("DC_BUILDINGS_PREVIEW", enabled)
		for _, field := range []string{
			`buildings(criteria:{pageNumber:1,pageSize:1}){results{token}}`, `buildingsByToken(tokens:["hq"]){token}`,
			`publishedBuilding(token:"hq"){floor{picture{token}}}`, `buildingDraft(token:"hq"){document}`,
			`buildingVersions(token:"hq"){version}`, `buildingVersion(token:"hq",version:1)`,
		} {
			require.Contains(t, post(ctx, "{old:"+field+"}"), `"reason":"SCOPE_UNSUPPORTED"`, field)
		}
	}
}

func TestBuildingViewFields(t *testing.T) {
	post := viewHTTP(t)
	for typ, want := range map[string][]string{
		"BuildingView":         {"token", "name", "version", "positionWithheld", "floors"},
		"BuildingViewFloor":    {"number", "rooms"},
		"BuildingViewRoom":     {"key", "areaToken", "outline", "devices"},
		"BuildingViewDevice":   {"token", "position"},
		"BuildingViewCorner":   {"x", "y"},
		"BuildingViewPosition": {"x", "y", "z"},
	} {
		var response struct {
			Data struct {
				View struct{ Fields []struct{ Name string } }
			}
		}
		body := post(t.Context(), `{view:__type(name:"`+typ+`"){fields(includeDeprecated:true){name}}}`)
		require.NoError(t, json.Unmarshal([]byte(body), &response))
		var names []string
		for _, field := range response.Data.View.Fields {
			names = append(names, field.Name)
		}
		require.ElementsMatch(t, want, names, typ)
	}
}
