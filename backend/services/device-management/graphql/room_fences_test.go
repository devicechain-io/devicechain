// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const roomList = `{publishedBuilding(token:"hq"){roomFences{roomKey roomName fenceToken}}}`
const bindRoom = `mutation($q:RoomFenceRequest!){bindRoomFence(request:$q){token}}`
const retireRoom = `mutation($q:RoomFenceRequest!){retireRoomFence(request:$q)}`
const previewRooms = `query($ts:String!){previewBuildingPublication(token:"hq",expectedUpdatedAt:$ts){
	roomKey geometry fenceToken geometryDigest frameId frameToken frameRevision fenceSetVersion}}`
const publishRooms = `mutation($ts:String!,$a:[ZoneConfirmation!]){
	publishBuilding(token:"hq",expectedUpdatedAt:$ts,expectedEpoch:"1",roomConfirmations:$a){version}}`

func roomWire(t *testing.T, run func(*testing.T, context.Context, *model.Api)) {
	t.Helper()
	ctx := upstairsWire(t)
	api := (&SchemaResolver{}).GetApi(ctx)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.GeoFenceGeometryBlob{}))
	api.Zones3D = true
	t.Setenv("DC_BUILDINGS_V3_WRITES", "true")
	t.Setenv("DC_BUILDINGS_ROOM_FENCES", "true")
	synctest.Test(t, func(t *testing.T) {
		pods := []model.SnapshotScalePod{{UID: "self", Image: "dm", ImageID: "dm@sha256:one", Buildings: true}}
		confirmBuildingPods(t, ctx, api, &pods)
		c, _ := auth.ClaimsFromContext(ctx)
		c.SessionID, c.Amr, c.MfaTime = "session", auth.AmrPasswordOTP(), jwt.NewNumericDate(time.Now())
		run(t, ctx, api)
	})
}

func roomRequest(t *testing.T, ctx context.Context, key, token string) map[string]any {
	t.Helper()
	vars := map[string]any{"token": token}
	if token == "" {
		height := map[string]string{"a": `"minZ":0,"maxZ":3`, "b": `"minZ":4.5,"maxZ":7.7`}
		vars["g"] = `{"kind":"PRISM_3D","zone":{"frame":{"token":"site","revision":1},"points":[[0,0],[4,0],[4,4],[0,4]],` + height[key] + `}}`
	}
	res := serve(t, ctx, `query($token:String!,$g:String){reviewZone(fenceToken:$token,geometry:$g){
		geometryDigest frameId frameToken frameRevision fenceSetVersion}}`, vars)
	requireServed(t, res, "review")
	a := res.data["reviewZone"].(map[string]any)
	a["fenceToken"] = token
	if a["frameId"] == nil {
		a["frameId"] = ""
	}
	return map[string]any{"q": map[string]any{"building": "hq", "version": 2, "roomKey": key, "zoneConfirmation": a}}
}

func TestRoomFenceListScope(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		req := roomRequest(t, ctx, "a", "")
		res := serve(t, ctx, bindRoom, req)
		requireServed(t, res, "bind")
		token := res.data["bindRoomFence"].(map[string]any)["token"].(string)
		reader := withAuthorities(ctx, auth.DeviceRead)
		view := serve(t, reader, roomList, nil)
		requireServed(t, view, "list")
		require.Equal(t, []any{map[string]any{"roomKey": "a", "roomName": "Lab", "fenceToken": token}}, view.data["publishedBuilding"].(map[string]any)["roomFences"])
		c, _ := auth.ClaimsFromContext(reader)
		plan, err := (&SchemaResolver{}).PublishedBuilding(reader, struct{ Token string }{"hq"})
		require.NoError(t, err)
		c.ScopeAnchors = []string{"customer:west"}
		// Exercise the field itself even though the parent also refuses scoped reads.
		fences, err := plan.RoomFences(reader)
		require.ErrorIs(t, err, auth.ErrScopeUnsupported)
		require.Empty(t, fences)
		denied := serve(t, reader, roomList, nil)
		require.Equal(t, "SCOPE_UNSUPPORTED", onlyError(t, denied.errs).Extensions["reason"])
		require.NotContains(t, fmt.Sprint(denied.data), token)
		retire := serve(t, ctx, retireRoom, roomRequest(t, ctx, "a", token))
		requireServed(t, retire, "retire")
		require.Equal(t, true, retire.data["retireRoomFence"])
		require.Empty(t, serve(t, ctx, roomList, nil).data["publishedBuilding"].(map[string]any)["roomFences"])
	})
}

func TestRoomRetireOff(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		res := serve(t, ctx, bindRoom, roomRequest(t, ctx, "a", ""))
		requireServed(t, res, "bind")
		token := res.data["bindRoomFence"].(map[string]any)["token"].(string)
		t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
		api.Zones3D = false
		view := serve(t, ctx, roomList, nil)
		requireServed(t, view, "list")
		require.Contains(t, fmt.Sprint(view.data), token)
		requireServed(t, serve(t, ctx, retireRoom, roomRequest(t, ctx, "a", token)), "retire")
		after := serve(t, ctx, ownerPage, nil)
		requireServed(t, after, "retired")
		require.Empty(t, after.data["geoFences"].(map[string]any)["results"])
		require.Equal(t, "FEATURE_SWITCHED_OFF", onlyError(t, execServed(t, ctx, roomList, nil)).Extensions["code"])
	})
}

const ownerPage = `{geoFences(criteria:{pageNumber:1,pageSize:10}){results{
	token roomOwner{buildingToken buildingName roomKey roomName floorName}}}}`

func TestRoomOwnerScoped(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		res := serve(t, ctx, bindRoom, roomRequest(t, ctx, "a", ""))
		requireServed(t, res, "bind")
		token := res.data["bindRoomFence"].(map[string]any)["token"].(string)
		reader := withAuthorities(ctx, auth.DeviceRead)
		rows, err := (&SchemaResolver{}).GeoFencesByToken(reader, struct{ Tokens []string }{[]string{token}})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		// Reach the field even though the root query also refuses scoped claims.
		scoped := withAuthorities(ctx, auth.DeviceRead)
		c, _ := auth.ClaimsFromContext(scoped)
		c.ScopeAnchors = []string{"customer:west"}
		owner, err := rows[0].RoomOwner(scoped)
		require.NoError(t, err)
		require.Nil(t, owner)
		owner, err = rows[0].RoomOwner(reader)
		require.NoError(t, err)
		require.NotNil(t, owner)
		t.Setenv("DC_BUILDINGS_PREVIEW", "false")
		owner, err = rows[0].RoomOwner(reader)
		require.NoError(t, err)
		require.Nil(t, owner)
	})
}

// The alarm key is the fence token, including when a different room has taken the old name.
func TestRoomAlarmAfterRename(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		res := serve(t, ctx, bindRoom, roomRequest(t, ctx, "b", ""))
		requireServed(t, res, "bind upstairs")
		key := res.data["bindRoomFence"].(map[string]any)["token"]
		b, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		doc := strings.NewReplacer("Study", "Library", "Lab", "Study").Replace(string(b.Draft))
		b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), doc)
		require.NoError(t, err)
		_, err = api.PublishBuilding(ctx, "hq", *gql.FormatTime(b.UpdatedAt), b.PlacementEpoch, "editor")
		require.NoError(t, err)

		const query = `query($keys:[String!]!){geoFencesByToken(tokens:$keys){
			token roomOwner{buildingToken roomKey roomName floorName}}}`
		page := serve(t, withAuthorities(ctx, auth.DeviceRead), query, map[string]any{"keys": []any{key}})
		requireServed(t, page, "owner")
		require.Equal(t, []any{map[string]any{"token": key, "roomOwner": map[string]any{
			"buildingToken": "hq", "roomKey": "b", "roomName": "Library", "floorName": "Office",
		}}}, page.data["geoFencesByToken"])
	})
}

func TestRoomAlarmHiddenOwner(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		res := serve(t, ctx, bindRoom, roomRequest(t, ctx, "a", ""))
		requireServed(t, res, "bind")
		token := res.data["bindRoomFence"].(map[string]any)["token"].(string)
		rows, err := (&SchemaResolver{}).GeoFencesByToken(ctx, struct{ Tokens []string }{[]string{token}})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		// Even a batch loaded under the author's rights must check the field's reader.
		visible, err := rows[0].RoomOwner(ctx)
		require.NoError(t, err)
		require.NotNil(t, visible)
		limited := withAuthorities(ctx, auth.AlarmRead)
		hidden, err := rows[0].RoomOwner(limited)
		require.NoError(t, err)
		require.Nil(t, hidden, "a reader without device access learned the building or room")
	})
}

func TestRoomOwnerBatch(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		var queries atomic.Int32
		q := api.RDB.DB(ctx).Callback().Query()
		require.NoError(t, q.Before("gorm:query").Register("test:owners", func(db *gorm.DB) {
			if db.Statement.Table == "room_fences" {
				queries.Add(1)
			}
		}))
		t.Cleanup(func() { _ = q.Remove("test:owners") })
		for _, key := range []string{"a", "b"} {
			requireServed(t, serve(t, ctx, bindRoom, roomRequest(t, ctx, key, "")), "bind")
		}
		t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
		api.Zones3D = false
		queries.Store(0)
		requireServed(t, serve(t, ctx, `{geoFences(criteria:{pageNumber:1,pageSize:10}){results{token}}}`, nil), "tokens")
		require.Zero(t, queries.Load())
		res := serve(t, withAuthorities(ctx, auth.DeviceRead), ownerPage, nil)
		requireServed(t, res, "owners")
		require.EqualValues(t, 1, queries.Load())
		rows := res.data["geoFences"].(map[string]any)["results"].([]any)
		require.Len(t, rows, 2)
		var owners []any
		for _, row := range rows {
			owners = append(owners, row.(map[string]any)["roomOwner"])
		}
		require.ElementsMatch(t, []any{
			map[string]any{"buildingToken": "hq", "buildingName": "Headquarters", "roomKey": "a", "roomName": "Lab", "floorName": "Ground"},
			map[string]any{"buildingToken": "hq", "buildingName": "Headquarters", "roomKey": "b", "roomName": "Study", "floorName": "Office"},
		}, owners)
	})
}

func TestRoomFenceOff(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		q := roomRequest(t, ctx, "a", "")
		q["ts"] = "draft"
		for _, key := range []string{"DC_BUILDINGS_ROOM_FENCES", "DC_BUILDINGS_PREVIEW", "DC_ZONES_3D_PREVIEW"} {
			t.Setenv(key, "")
			api.Zones3D = key != "DC_ZONES_3D_PREVIEW"
			for _, query := range []string{bindRoom, retireRoom, roomList, previewRooms} {
				e := onlyError(t, execServed(t, ctx, query, q))
				require.Equal(t, "FEATURE_SWITCHED_OFF", e.Extensions["code"], "%s: %v", key, e)
			}
			t.Setenv(key, "true")
		}
		version, err := api.CurrentFenceSetVersion(ctx)
		require.NoError(t, err)
		require.Zero(t, version)
	})
}

func TestRoomFenceStepUpWire(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		q := roomRequest(t, ctx, "a", "")
		c, _ := auth.ClaimsFromContext(ctx)
		c.MfaTime = nil
		require.Equal(t, "STEP_UP_REQUIRED", onlyError(t, execServed(t, ctx, bindRoom, q)).Extensions["code"])
	})
}

// The editor offers rooms for rules only where binding one is served.
func TestBuildingDraftRoomRules(t *testing.T) {
	const query = `{buildingDraft(token:"hq"){roomRules}}`
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		editor := withAuthorities(ctx, auth.DeviceWrite)
		for _, on := range []bool{true, false} {
			t.Setenv("DC_BUILDINGS_ROOM_FENCES", fmt.Sprint(on))
			res := serve(t, editor, query, nil)
			requireServed(t, res, "draft")
			require.Equal(t, map[string]any{"roomRules": on}, res.data["buildingDraft"])
		}
	})
}

const refreshFrame = `mutation($ts:String!){refreshBuildingFrame(token:"hq",expectedUpdatedAt:$ts){updatedAt}}`

func TestRefreshBuildingFrameScope(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		b, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		c, _ := auth.ClaimsFromContext(ctx)
		c.ScopeAnchors = []string{"customer:west"}
		e := onlyError(t, execServed(t, ctx, refreshFrame, map[string]any{"ts": *gql.FormatTime(b.UpdatedAt)}))
		require.Equal(t, "SCOPE_UNSUPPORTED", e.Extensions["reason"])
	})
}

func TestRefreshBuildingFrameWithoutFences(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
		b, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		_, err = api.UpdateLocalFrame(ctx, "site", &model.LocalFrameUpdateRequest{Latitude: gql.OptionalFloat64{Set: true, Value: new(48.0)}})
		require.NoError(t, err)
		vars := map[string]any{"ts": *gql.FormatTime(b.UpdatedAt)}
		writer := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: "editor", Tenant: "acme", Authorities: []string{"device:write"}})
		res := serve(t, writer, refreshFrame, vars)
		requireServed(t, res, "refresh")
		require.NotEqual(t, vars["ts"], res.data["refreshBuildingFrame"].(map[string]any)["updatedAt"])
		require.Equal(t, "STALE_WRITE", onlyError(t, execServed(t, writer, refreshFrame, vars)).Extensions["code"])
	})
}

// A room no rule uses yet: the way from the moved frame to the bound room.
func TestRoomFenceFrameMoved(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		_, err := api.UpdateLocalFrame(ctx, "site", &model.LocalFrameUpdateRequest{Latitude: gql.OptionalFloat64{Set: true, Value: new(48.0)}})
		require.NoError(t, err)
		review := `query($g:String){reviewZone(fenceToken:"",geometry:$g){geometryDigest frameId frameToken frameRevision fenceSetVersion}}`
		room := func(revision int) map[string]any {
			return map[string]any{"g": fmt.Sprintf(`{"kind":"PRISM_3D","zone":{"frame":{"token":"site","revision":%d},"points":[[0,0],[4,0],[4,4],[0,4]],"minZ":0,"maxZ":3}}`, revision)}
		}
		require.Equal(t, map[string]any{"code": "INVALID_VALUE", "reason": "FRAME_MOVED"}, onlyError(t, execServed(t, ctx, review, room(1))).Extensions)
		b, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		res := serve(t, ctx, refreshFrame, map[string]any{"ts": *gql.FormatTime(b.UpdatedAt)})
		requireServed(t, res, "refresh")
		vars := map[string]any{"ts": res.data["refreshBuildingFrame"].(map[string]any)["updatedAt"], "a": nil}
		res = serve(t, ctx, review, room(2))
		requireServed(t, res, "review")
		a := res.data["reviewZone"].(map[string]any)
		a["fenceToken"] = ""
		bind := map[string]any{"building": "hq", "version": 2, "roomKey": "a", "zoneConfirmation": a}
		require.Equal(t, map[string]any{"code": "INVALID_VALUE", "reason": "FRAME_NOT_PUBLISHED"}, onlyError(t, execServed(t, ctx, bindRoom, map[string]any{"q": bind})).Extensions)
		requireServed(t, serve(t, ctx, publishRooms, vars), "publish")
		bind["version"] = 3
		requireServed(t, serve(t, ctx, bindRoom, map[string]any{"q": bind}), "bind")
	})
}

func TestRoomFencePublication(t *testing.T) {
	roomWire(t, func(t *testing.T, ctx context.Context, api *model.Api) {
		keys := []string{"a", "b"}
		var tokens []any
		for _, key := range keys {
			res := serve(t, ctx, bindRoom, roomRequest(t, ctx, key, ""))
			requireServed(t, res, "bind")
			tokens = append(tokens, res.data["bindRoomFence"].(map[string]any)["token"])
		}
		b, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		b, err = api.SaveBuildingDraft(ctx, "hq", *gql.FormatTime(b.UpdatedAt), strings.ReplaceAll(string(b.Draft), "[4,4]", "[3,4]"))
		require.NoError(t, err)
		vars := map[string]any{"ts": *gql.FormatTime(b.UpdatedAt)}
		res := serve(t, ctx, previewRooms, vars)
		requireServed(t, res, "preview")
		rows := res.data["previewBuildingPublication"].([]any)
		require.Len(t, rows, 2)
		for i, row := range rows {
			a := row.(map[string]any)
			require.Equal(t, keys[i], a["roomKey"])
			require.Equal(t, tokens[i], a["fenceToken"])
			require.Equal(t, model.GeoFenceGeometryHash([]byte(a["geometry"].(string))), a["geometryDigest"])
			delete(a, "roomKey")
			delete(a, "geometry")
		}
		_, err = api.UpdateLocalFrame(ctx, "site", &model.LocalFrameUpdateRequest{Latitude: gql.OptionalFloat64{Set: true, Value: new(48.0)}})
		require.NoError(t, err)
		moved := onlyError(t, execServed(t, ctx, previewRooms, vars))
		require.Contains(t, moved.Message, "refreshBuildingFrame")
		require.Equal(t, map[string]any{"code": "INVALID_VALUE", "reason": "FRAME_MOVED"}, moved.Extensions)
		refreshed := serve(t, ctx, refreshFrame, vars)
		requireServed(t, refreshed, "refresh")
		vars["ts"] = refreshed.data["refreshBuildingFrame"].(map[string]any)["updatedAt"]
		vars["a"] = rows
		require.Contains(t, onlyError(t, execServed(t, ctx, publishRooms, vars)).Message, "previewBuildingPublication")
		res = serve(t, ctx, previewRooms, vars)
		requireServed(t, res, "review moved rooms")
		rows = res.data["previewBuildingPublication"].([]any)
		require.Len(t, rows, 2)
		for i, row := range rows {
			a := row.(map[string]any)
			require.Equal(t, tokens[i], a["fenceToken"])
			require.EqualValues(t, 2, a["frameRevision"])
			delete(a, "roomKey")
			delete(a, "geometry")
		}
		vars["a"] = rows
		t.Setenv("DC_BUILDINGS_ROOM_FENCES", "false")
		require.Equal(t, "FEATURE_SWITCHED_OFF", onlyError(t, execServed(t, ctx, publishRooms, vars)).Extensions["code"])
		t.Setenv("DC_BUILDINGS_ROOM_FENCES", "true")
		requireServed(t, serve(t, ctx, publishRooms, vars), "publish")
	})
}
