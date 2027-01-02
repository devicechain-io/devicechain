// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func buildingFixture(t *testing.T) (*Api, context.Context, string) {
	t.Helper()
	api := newDeleteEmitTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	ctx = auth.WithClaims(ctx, &auth.Claims{Authorities: []string{string(auth.LocationInstalledRead)}})
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&LocalFrame{}, &LocalFrameRevision{}, &AreaType{}, &Area{}))
	require.NoError(t, schema.NewBuildingsSchema().Migrate(db))
	require.NoError(t, schema.NewBuildingPictureDeletionsSchema().Migrate(db))
	require.NoError(t, schema.NewRoomIndexSchema().Migrate(db))
	require.NoError(t, schema.NewRoomFencesSchema().Migrate(db))
	require.NoError(t, schema.NewPlacementHistorySchema().Migrate(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	return api, ctx, buildingDocumentForTest(t, api, ctx)
}

func buildingDocumentForTest(t *testing.T, api *Api, ctx context.Context) string {
	t.Helper()
	frame, err := api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "site", Latitude: 47, Longitude: 8})
	require.NoError(t, err)
	kind, err := api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: "wing"})
	require.NoError(t, err)
	area := &Area{AreaTypeId: kind.ID}
	area.Token = "west"
	require.NoError(t, api.RDB.DB(ctx).Create(area).Error)
	var plan buildingPlan
	require.NoError(t, json.Unmarshal([]byte(planWith(squareRoom)), &plan))
	plan.Frame.ID = strconv.Itoa(int(frame.ID))
	plan.Frame.Revision = frame.Revision
	plan.Floors[0].Rooms[0].Area.ID = strconv.Itoa(int(area.ID))
	doc, err := json.Marshal(plan)
	require.NoError(t, err)
	return string(doc)
}

func TestBuildingPinnedFrame(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "Office", doc)
	require.NoError(t, err)
	var original buildingPlan
	require.NoError(t, json.Unmarshal(b.Draft, &original))
	require.Equal(t, 47.0, float64(original.Frame.Latitude))
	require.Equal(t, 0.0, float64(original.Frame.YawDegrees))
	require.Equal(t, "Office", original.Floors[0].Rooms[0].Name)

	_, err = api.UpdateLocalFrame(ctx, "site", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	_, err = api.CreateBuilding(ctx, "stale", "Old", doc)
	require.Error(t, err)
	// A client can edit the plan but cannot supply new frame numbers.
	edit := strings.Replace(doc, "Office", "Lab", 1)
	saved, err := api.SaveBuildingDraft(ctx, "hq", b.UpdatedAt.Format(time.RFC3339Nano), edit)
	require.NoError(t, err)
	read, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	require.Equal(t, saved.UpdatedAt, read.UpdatedAt)
	var plan buildingPlan
	require.NoError(t, json.Unmarshal(read.Draft, &plan))
	require.Equal(t, original.Frame, plan.Frame)
	require.Equal(t, "Lab", plan.Floors[0].Rooms[0].Name)
	plan.Frame.Revision++
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(saved), string(planBytes(t, plan)))
	require.ErrorContains(t, err, "refreshBuildingFrame")
}

func TestBuildingExpectedUpdatedAt(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	old := b.UpdatedAt.Format(time.RFC3339Nano)
	_, err = api.SaveBuildingDraft(ctx, "hq", old, strings.Replace(doc, "site", "other", 1))
	require.Error(t, err, "frame identity changed")
	_, err = api.SaveBuildingDraft(ctx, "hq", old, doc+"{}")
	require.Error(t, err)
	saved, err := api.SaveBuildingDraft(ctx, "hq", old, strings.Replace(doc, "Office", "Lab", 1))
	require.NoError(t, err)
	require.True(t, saved.UpdatedAt.After(b.UpdatedAt))
	for _, version := range []string{old, ""} {
		_, err = api.SaveBuildingDraft(ctx, "hq", version, doc)
		require.ErrorIs(t, err, ErrBuildingConflict)
	}
	read, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	require.JSONEq(t, string(saved.Draft), string(read.Draft))
}

func TestBuildingTenantIsolation(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	other := core.WithTenant(t.Context(), "globex")
	_, err = api.BuildingByToken(other, "hq")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = api.SaveBuildingDraft(other, "hq", b.UpdatedAt.Format(time.RFC3339Nano), doc)
	require.Error(t, err)
	_, err = api.CreateBuilding(other, "hq", "HQ", doc)
	require.Error(t, err)
	deleted, err := api.DeleteBuilding(other, "hq", buildingStamp(b))
	require.NoError(t, err)
	require.False(t, deleted)
	scoped := auth.WithClaims(ctx, &auth.Claims{ScopeAnchors: []string{"customer:x"}})
	_, err = api.BuildingByToken(scoped, "hq")
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
	_, err = api.CreateBuilding(scoped, "copy", "HQ", doc)
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
	_, err = api.SaveBuildingDraft(scoped, "hq", b.UpdatedAt.Format(time.RFC3339Nano), doc)
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
	_, err = api.DeleteBuilding(scoped, "hq", buildingStamp(b))
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
}

func TestBuildingFrameInUse(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	deleted, err := api.DeleteLocalFrame(ctx, "site")
	require.ErrorIs(t, err, ErrEntityInUse)
	require.False(t, deleted)
	deleted, err = api.DeleteBuilding(ctx, "hq", buildingStamp(b))
	require.NoError(t, err)
	require.True(t, deleted)
	_, err = api.BuildingByToken(ctx, "hq")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	deleted, err = api.DeleteLocalFrame(ctx, "site")
	require.NoError(t, err)
	require.True(t, deleted)
	_, err = api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "site"})
	require.NoError(t, err)
	_, err = api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.Error(t, err, "a replacement frame inherited a draft")
}

func TestBuildingAreaInUse(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	deleted, err := api.DeleteArea(ctx, "west")
	require.ErrorIs(t, err, ErrEntityInUse)
	require.False(t, deleted)
	_, err = api.SaveBuildingDraft(ctx, "hq", b.UpdatedAt.Format(time.RFC3339Nano), strings.Replace(doc, "west", "east", 1))
	require.Error(t, err)
	empty := doc[:strings.Index(doc, `"rooms":[`)] + `"rooms":[]}]}`
	_, err = api.SaveBuildingDraft(ctx, "hq", b.UpdatedAt.Format(time.RFC3339Nano), empty)
	require.NoError(t, err)
	deleted, err = api.DeleteArea(ctx, "west")
	require.NoError(t, err)
	require.True(t, deleted)
	_, err = api.CreateBuilding(ctx, "other", "HQ", doc)
	require.Error(t, err)
}

// SQLite omits FOR clauses from SQL. Observe the actual lock requests
// inside the transaction, including the order of deletion checks.
func TestBuildingReferenceLocks(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	var steps []string
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:building_locks", func(tx *gorm.DB) {
		switch tx.Statement.Table {
		case "local_frames", "areas", "buildings":
			if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); ok {
				lock, _ := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
				steps = append(steps, tx.Statement.Table+" "+lock.Strength)
			}
		}
	}))
	_, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	require.Subset(t, steps, []string{"local_frames SHARE", "areas SHARE"})
	steps = nil
	_, err = api.DeleteLocalFrame(ctx, "site")
	require.ErrorIs(t, err, ErrEntityInUse)
	require.Equal(t, []string{"local_frames UPDATE", "buildings "}, steps)
	steps = nil
	_, err = api.DeleteArea(ctx, "west")
	require.ErrorIs(t, err, ErrEntityInUse)
	require.Contains(t, strings.Join(steps, ","), "areas UPDATE,buildings ")
}

func TestRefreshBuildingFrameOnlySnapshot(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b := seedReadyBuilding(t, api, ctx, doc)
	_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "editor")
	require.NoError(t, err)
	stamp := roomDraft(t, api, ctx, "a")
	before, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	_, err = api.UpdateLocalFrame(ctx, "site", &LocalFrameUpdateRequest{
		Latitude: setTo(48), Longitude: setTo(10), ElevationMeters: setTo(234), YawDegrees: setTo(35),
	})
	require.NoError(t, err)
	after, err := api.RefreshBuildingFrame(ctx, "hq", stamp)
	require.NoError(t, err)
	require.True(t, after.UpdatedAt.After(before.UpdatedAt))
	want, _, err := readBuildingDocument(before.Draft, false)
	require.NoError(t, err)
	want.Frame = planFrame{ID: want.Frame.ID, Token: "site", Revision: 2, Latitude: 48, Longitude: 10, ElevationMeters: 234, YawDegrees: 35}
	got, _, err := readBuildingDocument(after.Draft, false)
	require.NoError(t, err)
	require.Equal(t, want, got)
	before.Draft, before.UpdatedAt = after.Draft, after.UpdatedAt
	require.Equal(t, before, after)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.JSONEq(t, string(b.Draft), string(live.Version.Document))
}

func TestRefreshBuildingFrameScopedWriter(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	scoped := auth.WithClaims(ctx, &auth.Claims{ScopeAnchors: []string{"customer:west"}})
	_, err = api.RefreshBuildingFrame(scoped, "hq", buildingStamp(b))
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
}

func TestRefreshBuildingFrameReplacement(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Unscoped().Delete(&LocalFrame{}, b.FrameId).Error)
	_, err = api.RefreshBuildingFrame(ctx, "hq", buildingStamp(b))
	require.Error(t, err)
	other, err := api.CreateLocalFrame(ctx, &LocalFrameCreateRequest{Token: "site", Latitude: 48})
	require.NoError(t, err)
	require.NotEqual(t, b.FrameId, other.ID)
	_, err = api.RefreshBuildingFrame(ctx, "hq", buildingStamp(b))
	require.Error(t, err)
}
