// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func readyBuilding(t *testing.T) (*Api, context.Context, *Building) {
	t.Helper()
	api, ctx, doc := buildingFixture(t)
	return api, ctx, seedReadyBuilding(t, api, ctx, doc)
}

func seedReadyBuilding(t *testing.T, api *Api, ctx context.Context, doc string) *Building {
	t.Helper()
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	ref := "fixture"
	require.NoError(t, api.RDB.DB(ctx).Create(&BuildingPicture{
		BuildingId: b.ID, Token: "pic", Status: "READY", ObjectRef: &ref,
		WidthPx: 100, HeightPx: 100, SizeBytes: 1, SHA256: strings.Repeat("a", 64), CreatedBy: "author",
	}).Error)
	return b
}

func buildingStamp(b *Building) string {
	return b.UpdatedAt.Format(time.RFC3339Nano)
}

func TestBuildingPictureUnavailable(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b, err := api.CreateBuilding(ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.ErrorIs(t, err, ErrBuildingPictureUnavailable)
	_, err = api.PublishedBuilding(ctx, "hq")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestBuildingPictureDimensions(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	require.NoError(t, api.RDB.DB(ctx).Model(&BuildingPicture{}).Where("building_id = ?", b.ID).Update("width_px", 101).Error)
	_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.ErrorIs(t, err, ErrBuildingPictureUnavailable)
}

func TestBuildingPublishExpectedUpdatedAt(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	saved, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), strings.Replace(string(b.Draft), "Office", "Lab", 1))
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.ErrorIs(t, err, ErrBuildingConflict)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), 1, "author")
	require.ErrorIs(t, err, ErrBuildingConflict)
	_, err = api.RollbackBuilding(ctx, "hq", 1, buildingStamp(b))
	require.ErrorIs(t, err, ErrBuildingConflict)
	history, err := api.BuildingVersions(ctx, "hq", nil)
	require.NoError(t, err)
	require.Empty(t, history)
}

func TestBuildingPublishOrder(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec(`CREATE TRIGGER check_rooms BEFORE UPDATE OF published_version ON buildings
		WHEN NOT EXISTS (SELECT 1 FROM building_spaces WHERE building_id = NEW.id AND version = NEW.published_version)
		BEGIN SELECT RAISE(ABORT, 'pointer before rooms'); END`).Error)
	_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_room BEFORE INSERT ON building_spaces
		BEGIN SELECT RAISE(ABORT, 'room refused'); END`).Error)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(live.Building), 0, "author")
	require.ErrorContains(t, err, "room refused")
	after, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Equal(t, live, after)
	list, err := api.BuildingVersions(ctx, "hq", nil)
	require.NoError(t, err)
	require.Len(t, list, 1)
}

func TestBuildingVersionAfterRefusal(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	first, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	require.EqualValues(t, 1, first.Version)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.ErrorIs(t, err, ErrBuildingConflict)
	draft := string(b.Draft)
	empty := draft[:strings.Index(draft, `"rooms":[`)] + `"rooms":[]}]}`
	current, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	saved, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(current), empty)
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), 0, "author")
	require.ErrorContains(t, err, "requires a room")
	_, err = api.DeleteArea(ctx, "west")
	require.ErrorIs(t, err, ErrEntityInUse)
	room := secondRoom("[[0,0],[4,0],[4,4],[0,4]]")
	edited, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(saved), strings.Replace(empty, "[]", "["+room+"]", 1))
	require.NoError(t, err)
	second, err := api.PublishBuilding(ctx, "hq", buildingStamp(edited), 0, "editor")
	require.NoError(t, err)
	require.EqualValues(t, 2, second.Version)
	_, err = api.DeleteArea(ctx, "west")
	require.NoError(t, err)
	current, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	_, err = api.RollbackBuilding(ctx, "hq", 1, buildingStamp(current))
	require.Equal(t, &RoomRefusal{Room: "a", Reason: RoomArea}, err)
}

func TestBuildingImmutableHistory(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	current, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	edited, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(current), strings.Replace(string(b.Draft), "Office", "Lab", 1))
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(edited), 0, "editor")
	require.NoError(t, err)
	current, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	restored, err := api.RollbackBuilding(ctx, "hq", 1, buildingStamp(current))
	require.NoError(t, err)
	require.JSONEq(t, string(b.Draft), string(restored.Draft))
	require.True(t, restored.UpdatedAt.After(edited.UpdatedAt))
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.EqualValues(t, 2, live.Version.Version)
	require.JSONEq(t, string(edited.Draft), string(live.Version.Document))
	require.Len(t, live.Rooms, 1)
	require.EqualValues(t, 2, live.Rooms[0].Version)
	require.Equal(t, "a", live.Rooms[0].SpaceKey)
	history, err := api.BuildingVersions(ctx, "hq", nil)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, "editor", history[0].PublishedBy)
	require.Empty(t, history[0].Document)
	old, err := api.BuildingVersion(ctx, "hq", 1)
	require.NoError(t, err)
	require.JSONEq(t, string(b.Draft), string(old.Document))
	other := core.WithTenant(ctx, "other")
	_, err = api.BuildingVersion(other, "hq", 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	scoped := auth.WithClaims(ctx, &auth.Claims{ScopeAnchors: []string{"customer:x"}})
	_, err = api.PublishedBuilding(scoped, "hq")
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
}

func TestBuildingHistoryRetention(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	other, err := api.CreateBuilding(ctx, "annex", "Annex", string(b.Draft))
	require.NoError(t, err)
	versions := []BuildingVersion{{BuildingId: other.ID, Version: 1, Document: b.Draft}}
	for n := int32(1); n <= 1000; n++ {
		versions = append(versions, BuildingVersion{BuildingId: b.ID, Version: n, Document: b.Draft})
	}
	require.NoError(t, db.CreateInBatches(versions, 100).Error)
	require.NoError(t, db.Model(b).Update("published_version", 1000).Error)
	for _, next := range []int32{1001, 1002} {
		current, err := api.BuildingByToken(ctx, "hq")
		require.NoError(t, err)
		v, err := api.PublishBuilding(ctx, "hq", buildingStamp(current), 0, "editor")
		require.NoError(t, err)
		require.Equal(t, next, v.Version)
		var count int64
		require.NoError(t, db.Model(&BuildingVersion{}).Where("building_id = ?", b.ID).Count(&count).Error)
		require.EqualValues(t, 1000, count)
		live, err := api.PublishedBuilding(ctx, "hq")
		require.NoError(t, err)
		require.Equal(t, next, live.Version.Version)
		_, err = api.RollbackBuilding(ctx, "hq", next-1000, buildingStamp(live.Building))
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = api.RollbackBuilding(ctx, "hq", next-1, buildingStamp(live.Building))
		require.NoError(t, err)
		_, err = api.BuildingVersion(ctx, "annex", 1)
		require.NoError(t, err)
	}
}
