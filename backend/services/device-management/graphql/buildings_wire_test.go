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
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const buildingDoc = `{"schemaVersion":1,"frame":{"token":"site","id":"1","revision":1,"latitude":0,"longitude":0,"elevationMeters":0,"yawDegrees":0},
"floors":[{"key":"g","name":"Ground","short":"G","order":0,"z":0,"height":3,"backdrop":{"pictureToken":"pic","widthPx":100,"heightPx":100,"origin":[0,100],"metresPerPixel":0.1,"turnDegrees":0},
"rooms":[{"key":"a","name":"Lab","kind":"ROOM","polygon":[[0,0],[4,0],[4,4],[0,4]]}]}]}`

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

// confirmBuildingPods lets the pod census confirm these pods. Call it inside synctest.
func confirmBuildingPods(t *testing.T, ctx context.Context, api *model.Api, pods *[]model.SnapshotScalePod) {
	api.EnableSnapshotScalePreview("self", func(context.Context) ([]model.SnapshotScalePod, error) { return *pods, nil })
	for range 8 {
		require.NoError(t, api.RunSnapshotScaleCensus(ctx))
		time.Sleep(model.SnapshotScaleCensusPeriod)
	}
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
