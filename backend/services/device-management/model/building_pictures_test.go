// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type pictureStore struct {
	blob.Store
	onPut   func()
	writes  []blob.Ref
	deletes []blob.Ref
}

func (s *pictureStore) Put(_ context.Context, k blob.Key, _ io.Reader, _ blob.PutOptions) (blob.Ref, error) {
	ref := blob.Ref{Backend: "filesystem", Key: "inst/" + k.Tenant + "/" + k.Purpose + "/" + k.ID}
	s.writes = append(s.writes, ref)
	if s.onPut != nil {
		s.onPut()
	}
	return ref, nil
}

func (s *pictureStore) Delete(ctx context.Context, ref blob.Ref) error {
	s.deletes = append(s.deletes, ref)
	return ctx.Err()
}

func pictureFixture(t *testing.T) (*PictureTarget, *pictureStore, *gorm.DB) {
	t.Helper()
	api, ctx, _ := readyBuilding(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	store := &pictureStore{}
	dst, err := api.PictureTarget(ctx, "hq", PictureStorage{Store: store, Backend: "filesystem", Instance: "inst", Deleted: func(string) bool { return false }})
	require.NoError(t, err)
	return dst, store, db
}

func pictureInput() BuildingPicture {
	return BuildingPicture{SHA256: strings.Repeat("b", 64), WidthPx: 1, HeightPx: 1, CreatedBy: "user"}
}

func TestReadyPictureOtherBuilding(t *testing.T) {
	dst, _, db := pictureFixture(t)
	p, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	other := Building{Token: "west", Draft: dst.building.Draft}
	require.NoError(t, db.Create(&other).Error)
	dst.building = &other
	_, _, err = dst.ReadyPicture(p.Token)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestReadyPicturePending(t *testing.T) {
	dst, store, db := pictureFixture(t)
	store.onPut = func() {
		var p BuildingPicture
		require.NoError(t, db.Where("status = 'PENDING'").Take(&p).Error)
		_, _, err := dst.ReadyPicture(p.Token)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
}

func TestPictureExpiredLease(t *testing.T) {
	dst, store, db := pictureFixture(t)
	store.onPut = func() {
		require.NoError(t, db.Model(&BuildingPicture{}).Where("status = 'PENDING'").Update("lease_until", time.Now().Add(-time.Hour)).Error)
	}
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, ErrPictureBusy)
	require.Equal(t, store.writes, store.deletes)
}

func TestPictureTakeoverKeepsWinner(t *testing.T) {
	dst, store, db := pictureFixture(t)
	var winner *BuildingPicture
	store.onPut = func() {
		store.onPut = nil
		_, err := dst.Save(pictureInput(), []byte("png"))
		require.ErrorIs(t, err, ErrPictureBusy)
		require.NoError(t, db.Model(&BuildingPicture{}).Where("status = 'PENDING'").Update("lease_until", time.Now().Add(-time.Hour)).Error)
		winner, err = dst.Save(pictureInput(), []byte("png"))
		require.NoError(t, err)
	}
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, ErrPictureBusy)
	require.Len(t, store.writes, 2)
	require.NotEqual(t, store.writes[0], store.writes[1])
	require.Contains(t, store.deletes, store.writes[0])
	require.NotContains(t, store.deletes, store.writes[1])
	retry, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, winner.Token, retry.Token)
	require.Len(t, store.writes, 2)
}

func TestPictureExpiredSharedRef(t *testing.T) {
	dst, store, db := pictureFixture(t)
	p := pictureInput()
	p.Token, p.BuildingId, p.SizeBytes = "old", dst.building.ID, 3
	ref := dst.ref(p).String()
	p.ObjectRef, p.Status = &ref, "PENDING"
	past := time.Now().Add(-time.Hour)
	p.LeaseUntil = &past
	require.NoError(t, db.Create(&p).Error)
	// A restored READY row used by the draft points at the very same object.
	require.NoError(t, db.Model(&BuildingPicture{}).Where("token = ?", "pic").Update("object_ref", ref).Error)
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Empty(t, store.deletes)
}

func TestPictureDraftAndHistory(t *testing.T) {
	dst, store, db := pictureFixture(t)
	b := dst.building
	original := string(b.Draft)
	for _, token := range []string{"draft", "published"} {
		p := pictureInput()
		p.Token, p.BuildingId = token, b.ID
		name := dst.ref(p).String()
		p.ObjectRef = &name
		doc := strings.Replace(original, `"pic"`, `"`+token+`"`, 1)
		require.NotEqual(t, original, doc)
		if token == "draft" {
			require.NoError(t, db.Model(b).Update("draft", doc).Error)
		} else {
			v := BuildingVersion{BuildingId: b.ID, Version: 1, PublishedBy: "editor"}
			v.Document = []byte(doc)
			require.NoError(t, db.Create(&v).Error)
		}
		dst.discard(p)
		require.Empty(t, store.deletes)
	}
}

func TestPictureTenantRecreated(t *testing.T) {
	dst, store, db := pictureFixture(t)
	store.onPut = func() {
		now := time.Now()
		require.NoError(t, db.Create(&rdb.PurgedTenant{Token: "acme", Epoch: now, PlantedAt: now, CompletedAt: &now}).Error)
	}
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	require.Equal(t, store.writes, store.deletes)
}

func TestPictureLostCommitReply(t *testing.T) {
	dst, store, db := pictureFixture(t)
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("lose_reply", func(tx *gorm.DB) {
		if tx.Statement.Table == "building_pictures" {
			// The ready update landed, but the caller only sees an error.
			require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
			tx.AddError(errors.New("reply lost"))
		}
	}))
	p, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, "READY", p.Status)
	require.Empty(t, store.deletes)
}

func TestDeleteBuildingPublished(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "editor")
	require.NoError(t, err)
	live, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	ok, err := api.DeleteBuilding(ctx, "hq", buildingStamp(live))
	require.ErrorIs(t, err, ErrEntityInUse)
	require.False(t, ok)
	_, err = api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
}

func TestDeleteBuildingStale(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	_, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), string(b.Draft))
	require.NoError(t, err)
	ok, err := api.DeleteBuilding(ctx, "hq", buildingStamp(b))
	require.ErrorIs(t, err, ErrBuildingConflict)
	require.False(t, ok)
	_, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
}

func TestDeleteBuildingPictures(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	store := &pictureStore{}
	storage := PictureStorage{Store: store, Backend: "filesystem", Instance: "inst", Deleted: func(string) bool { return false }}
	dst, err := api.PictureTarget(ctx, "hq", storage)
	require.NoError(t, err)
	_, err = dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	other, err := api.CreateBuilding(ctx, "annex", "Annex", string(b.Draft))
	require.NoError(t, err)
	require.NoError(t, db.Create(&BuildingPicture{BuildingId: other.ID, Token: "other", Status: "READY",
		ObjectRef: new("another"), SHA256: strings.Repeat("c", 64), CreatedBy: "editor", SizeBytes: 1, WidthPx: 1, HeightPx: 1}).Error)
	ok, err := api.DeleteBuilding(ctx, "hq", buildingStamp(b))
	require.NoError(t, err)
	require.True(t, ok)
	var pictures []BuildingPicture
	require.NoError(t, db.Find(&pictures).Error)
	require.Len(t, pictures, 1)
	require.Equal(t, other.ID, pictures[0].BuildingId)

	// No store at commit. A retry after restart must still find the minted key.
	require.Empty(t, store.deletes)
	api.BuildingPictureStorage = storage
	ok, err = api.DeleteBuilding(ctx, "hq", buildingStamp(b))
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, store.writes, store.deletes)
}
