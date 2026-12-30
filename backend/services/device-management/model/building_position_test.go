// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/stretchr/testify/require"
)

func storedInstallation(t *testing.T, api *Api, ctx context.Context, id uint) InstalledPosition {
	t.Helper()
	var d Device
	require.NoError(t, api.RDB.DB(ctx).First(&d, id).Error)
	return d.InstalledPosition
}

func TestPlacementFrozenPosition(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	_, err := api.UpdateLocalFrame(ctx, "site", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	frame := geo.Frame{OriginLat: 47, OriginLon: 8}
	for i := range 2 {
		point.XMm += int32(i * 250)
		edit.Target.Epoch, err = api.PlaceDevice(ctx, edit, point)
		require.NoError(t, err)
		got := storedInstallation(t, api, ctx, edit.DeviceId)
		require.Equal(t, InstalledSourceInferred, derefString(got.InstalledSource))
		lat, lon, elev := frame.ToGeodetic(geo.Local{X: float64(point.XMm) / 1000, Y: 2, Z: 1})
		want := InstalledPositionInput{Latitude: lat, Longitude: lon, Elevation: &elev}
		live, err := api.PublishedBuilding(ctx, "hq")
		require.NoError(t, err)
		stamp := live.Placements[0].InferredAt
		require.NotNil(t, stamp)
		require.Equal(t, *want.written(InstalledSourceInferred, *stamp), got)
	}
	_, err = api.UnplaceDevice(ctx, edit)
	require.NoError(t, err)
	require.Empty(t, storedInstallation(t, api, ctx, edit.DeviceId))
}

func TestRefreshBuildingFrameProjection(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	epoch, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	before := storedInstallation(t, api, ctx, edit.DeviceId)
	_, err = api.UpdateLocalFrame(ctx, "site", &LocalFrameUpdateRequest{Latitude: setTo(48)})
	require.NoError(t, err)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	b, err = api.RefreshBuildingFrame(ctx, "hq", buildingStamp(b))
	require.NoError(t, err)
	require.Equal(t, before, storedInstallation(t, api, ctx, edit.DeviceId))
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), epoch, "editor")
	require.NoError(t, err)
	require.NotEqual(t, before.InstalledLat, storedInstallation(t, api, ctx, edit.DeviceId).InstalledLat)
}

func TestPlacementPreservesSurvey(t *testing.T) {
	for _, source := range []string{InstalledSourceSurvey, InstalledSourceManual, InstalledSourceImport, InstalledSourceInferred} {
		t.Run(source, func(t *testing.T) {
			api, ctx, edit, point := placementFixture(t)
			other, err := api.SetInstalledPosition(ctx, PositionFamilyDevice, edit.DeviceToken,
				InstalledPositionInput{Latitude: 41, Longitude: -3, Source: &source})
			require.NoError(t, err)
			_, err = api.PlaceDevice(ctx, edit, point)
			require.NoError(t, err)
			require.Equal(t, *other, storedInstallation(t, api, ctx, edit.DeviceId))
			live, err := api.PublishedBuilding(ctx, "hq")
			require.NoError(t, err)
			require.Nil(t, live.Placements[0].InferredAt)
		})
	}
}

func draftWithoutRoom(t *testing.T, b *Building) string {
	t.Helper()
	var doc bytes.Buffer // PostgreSQL spaces its JSON
	require.NoError(t, json.Compact(&doc, b.Draft))
	out := strings.Replace(doc.String(), `"key":"a"`, `"key":"c"`, 1)
	require.NotEqual(t, doc.String(), out)
	return out
}

func publishWithoutRoom(t *testing.T, api *Api, ctx context.Context, epoch int64) {
	t.Helper()
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	saved, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), draftWithoutRoom(t, b))
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), epoch, "editor")
	require.NoError(t, err)
}

func TestPlacementPreservesLaterWriter(t *testing.T) {
	for _, action := range []string{"unplace", "publish", "move"} {
		t.Run(action, func(t *testing.T) {
			api, ctx, edit, point := placementFixture(t)
			epoch, err := api.PlaceDevice(ctx, edit, point)
			require.NoError(t, err)
			edit.Target.Epoch = epoch
			// A different tool also infers positions. Source alone cannot identify our write.
			source := InstalledSourceInferred
			other, err := api.SetInstalledPosition(ctx, PositionFamilyDevice, edit.DeviceToken,
				InstalledPositionInput{Latitude: 33, Longitude: 22, Source: &source})
			require.NoError(t, err)
			switch action {
			case "unplace":
				_, err = api.UnplaceDevice(ctx, edit)
			case "publish":
				publishWithoutRoom(t, api, ctx, epoch)
			case "move":
				point.ZMm++
				_, err = api.PlaceDevice(ctx, edit, point)
			}
			require.NoError(t, err)
			require.Equal(t, *other, storedInstallation(t, api, ctx, edit.DeviceId))
			live, err := api.PublishedBuilding(ctx, "hq")
			require.NoError(t, err)
			for _, p := range live.Placements {
				require.Nil(t, p.InferredAt)
			}
		})
	}
}

type placementEvictor struct {
	captureEvictor
	t  *testing.T
	db *sql.DB
}

func (e *placementEvictor) EvictDeviceCredentials(ctx context.Context, tenant string, ids []uint) {
	require.Zero(e.t, e.db.Stats().InUse, "credentials evicted before commit")
	e.captureEvictor.EvictDeviceCredentials(ctx, tenant, ids)
}

func (e *placementEvictor) EvictDeviceByToken(ctx context.Context, token string) {
	require.Zero(e.t, e.db.Stats().InUse, "token evicted before commit")
	e.captureEvictor.EvictDeviceByToken(ctx, token)
}

func TestPlacementEvictsAfterCommit(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	db, err := api.RDB.Database.DB()
	require.NoError(t, err)
	evictions := &placementEvictor{t: t, db: db}
	api.CacheEvictor = evictions
	epoch, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	require.Equal(t, []string{"meter"}, evictions.deviceTokenEvicts)
	require.Equal(t, []credentialEvict{{"acme", []uint{edit.DeviceId}}}, evictions.credentialEvicts)
	publishWithoutRoom(t, api, ctx, epoch)
	require.Empty(t, storedInstallation(t, api, ctx, edit.DeviceId))
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Nil(t, live.Placements[0].InferredAt)
	require.Equal(t, []string{"meter", "meter"}, evictions.deviceTokenEvicts)
	require.Len(t, evictions.credentialEvicts, 2)
}

func TestPlacementPositionRollback(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	evictions := &captureEvictor{}
	api.CacheEvictor = evictions
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec(`CREATE TRIGGER stop_epoch BEFORE UPDATE OF placement_epoch ON buildings
		BEGIN SELECT RAISE(ABORT, 'epoch refused'); END`).Error)
	_, err := api.PlaceDevice(ctx, edit, point)
	require.ErrorContains(t, err, "epoch refused")
	require.Empty(t, storedInstallation(t, api, ctx, edit.DeviceId))
	require.Empty(t, evictions.credentialEvicts)
	require.Empty(t, evictions.deviceTokenEvicts)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Empty(t, live.Placements)
}

// Two inference writers can stamp the same microsecond, especially on
// different clocks. A matching timestamp alone cannot authorize a clear.
func TestPlacementRepeatedStamp(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	epoch, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	edit.Target.Epoch = epoch
	first := storedInstallation(t, api, ctx, edit.DeviceId)
	require.NotNil(t, first.InstalledUpdatedAt)
	other := InstalledPositionInput{Latitude: 30, Longitude: 31, Elevation: new(7.25)}
	stamp := *first.InstalledUpdatedAt
	require.NoError(t, writeInstalledOnTx(api.RDB.DB(ctx), &Device{}, edit.DeviceId, other.installedColumns(InstalledSourceInferred, stamp)))
	_, err = api.UnplaceDevice(ctx, edit)
	require.NoError(t, err)
	require.Equal(t, *other.written(InstalledSourceInferred, stamp), storedInstallation(t, api, ctx, edit.DeviceId))
}

func TestPlacementSurveyRace(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	db, err := api.RDB.Database.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	start := make(chan struct{})
	placed := make(chan error, 1)
	go func() {
		<-start
		_, err := api.PlaceDevice(ctx, edit, point)
		placed <- err
	}()
	source := InstalledSourceSurvey
	close(start)
	survey, err := api.SetInstalledPosition(ctx, PositionFamilyDevice, edit.DeviceToken,
		InstalledPositionInput{Latitude: 41, Longitude: -3, Source: &source})
	placeErr := <-placed
	require.NoError(t, err)
	require.NoError(t, placeErr)
	require.Equal(t, *survey, storedInstallation(t, api, ctx, edit.DeviceId))
	edit.Target.Epoch = 1
	_, err = api.UnplaceDevice(ctx, edit)
	require.NoError(t, err)
	require.Equal(t, *survey, storedInstallation(t, api, ctx, edit.DeviceId))
}
