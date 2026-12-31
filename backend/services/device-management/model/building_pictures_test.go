// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type pictureStore struct {
	blob.Store
	onStat   func(blob.Ref) (blob.Info, error)
	onPut    func()
	putErr   error
	putCtx   error // The state of its context once onPut ran.
	data     []byte
	onDelete func() error
	writes   []blob.Ref
	deletes  []blob.Ref
}

func (s *pictureStore) Put(ctx context.Context, k blob.Key, r io.Reader, _ blob.PutOptions) (blob.Ref, error) {
	ref := blob.Ref{Backend: "filesystem", Key: "inst/" + k.Tenant + "/" + k.Purpose + "/" + k.ID}
	s.writes = append(s.writes, ref)
	if s.onPut != nil {
		s.onPut()
	}
	s.putCtx = ctx.Err()
	if s.putErr != nil {
		return blob.Ref{}, s.putErr
	}
	var err error
	s.data, err = io.ReadAll(r)
	return ref, err
}

func (s *pictureStore) Stat(_ context.Context, ref blob.Ref) (blob.Info, error) {
	if s.onStat != nil {
		return s.onStat(ref)
	}
	if len(s.data) == 0 {
		return blob.Info{}, blob.ErrNotFound
	}
	return blob.Info{Key: ref.Key, Size: int64(len(s.data))}, nil
}

func (s *pictureStore) Delete(ctx context.Context, ref blob.Ref) error {
	s.deletes = append(s.deletes, ref)
	if s.onDelete != nil {
		return s.onDelete()
	}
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
	// The target leaves the draft out. The tests below start from it.
	dst.building, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	return dst, store, db
}

func pictureInput() BuildingPicture {
	return BuildingPicture{SHA256: strings.Repeat("b", 64), WidthPx: 1, HeightPx: 1, CreatedBy: "user"}
}

func TestPictureRetryRestoresOriginal(t *testing.T) {
	dst, store, _ := pictureFixture(t)
	old := seedPicture(t, dst, 3, "READY")
	p, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, []byte("png"), store.data)
	require.Equal(t, []blob.Ref{dst.ref(old)}, store.writes)
	require.Equal(t, old.Token, p.Token)
	ready, ref, err := dst.ReadyPicture(old.Token)
	require.NoError(t, err)
	require.Equal(t, old.ID, ready.ID)
	require.Equal(t, dst.ref(old), ref)

	_, err = dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Len(t, store.writes, 1)
}

func TestPictureRetryWrongSize(t *testing.T) {
	dst, store, _ := pictureFixture(t)
	old := seedPicture(t, dst, 3, "READY")
	store.data = []byte("p")
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, []byte("png"), store.data)
	require.Equal(t, []blob.Ref{dst.ref(old)}, store.writes)
}

func TestPictureRetryStoreError(t *testing.T) {
	dst, store, _ := pictureFixture(t)
	old := seedPicture(t, dst, 3, "READY")
	offline := errors.New("offline")
	store.onStat = func(ref blob.Ref) (blob.Info, error) {
		require.Equal(t, dst.ref(old), ref)
		return blob.Info{}, offline
	}
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, offline)
	require.Empty(t, store.writes)
	store.onStat, store.putErr = nil, offline
	_, err = dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, offline)
	require.Empty(t, store.deletes)
	_, _, err = dst.ReadyPicture(old.Token)
	require.NoError(t, err)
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

const testPictureLimit = 256 << 20

// The schema caps each row at 20 MB. Fill the rest with fresh reservations.
func fillPictures(t *testing.T, db *gorm.DB, building uint, total int32) {
	t.Helper()
	for i := 0; total > 0; i++ {
		p := pictureInput()
		p.SHA256, p.Token = fmt.Sprintf("%064x", i), fmt.Sprintf("fill%d", i)
		p.BuildingId, p.SizeBytes, p.Status = building, min(total, 16<<20), "READY"
		p.ObjectRef = &p.Token
		require.NoError(t, db.Create(&p).Error)
		total -= p.SizeBytes
	}
}

func seedPicture(t *testing.T, dst *PictureTarget, size int32, status string) BuildingPicture {
	t.Helper()
	p := pictureInput()
	if size > 16<<20 {
		fillPictures(t, dst.db, dst.building.ID, size-(16<<20))
		size = 16 << 20
	}
	p.Token, p.BuildingId, p.SizeBytes = "old", dst.building.ID, size
	name := dst.ref(p).String()
	p.ObjectRef, p.Status = &name, status
	p.CreatedAt = time.Now().Add(-25 * time.Hour)
	if status == "PENDING" {
		p.LeaseUntil = &p.CreatedAt
	}
	require.NoError(t, dst.db.Create(&p).Error)
	return p
}

func nextPicture() BuildingPicture {
	p := pictureInput()
	p.SHA256 = strings.Repeat("c", 64)
	return p
}

func TestPictureQuotaConcurrentBuildings(t *testing.T) {
	dst, store, db := pictureFixture(t)
	fillPictures(t, db, dst.building.ID, testPictureLimit-4)
	other := Building{Token: "west", Draft: dst.building.Draft}
	require.NoError(t, db.Create(&other).Error)
	peer := *dst
	peer.building = &other
	// If the count runs outside the transaction, let the other building
	// spend the last three bytes between the read and the insert. Otherwise
	// let it compete as soon as the reservation commits, during Put.
	store.onPut = func() {
		store.onPut = nil
		_, err := peer.Save(nextPicture(), []byte("png"))
		require.ErrorContains(t, err, "256 MiB")
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:usage", func(tx *gorm.DB) {
		if _, locked := tx.Statement.ConnPool.(gorm.TxCommitter); !locked && store.onPut != nil &&
			strings.Contains(strings.ToLower(tx.Statement.SQL.String()), "sum(size_bytes)") {
			store.onPut = nil
			_, err := peer.Save(nextPicture(), []byte("png"))
			require.NoError(t, err)
		}
	}))
	p, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	_, err = dst.Save(nextPicture(), []byte("x"))
	require.ErrorContains(t, err, "256 MiB")
	retry, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, p.Token, retry.Token)
	require.Len(t, store.writes, 1)
}

func TestPictureQuotaPending(t *testing.T) {
	dst, store, _ := pictureFixture(t)
	p := seedPicture(t, dst, testPictureLimit-1, "PENDING")
	require.NoError(t, dst.db.Model(&p).Updates(map[string]any{"created_at": time.Now(), "lease_until": time.Now().Add(time.Hour)}).Error)
	_, err := dst.Save(nextPicture(), []byte("x"))
	require.ErrorContains(t, err, "256 MiB")
	require.Empty(t, store.writes)
}

func TestPictureQuotaTenantIsolation(t *testing.T) {
	dst, _, db := pictureFixture(t)
	other := *dst
	other.db = db.WithContext(core.WithTenant(db.Statement.Context, "other"))
	b := Building{Token: "west", Draft: dst.building.Draft}
	require.NoError(t, other.db.Create(&b).Error)
	other.building = &b
	old := seedPicture(t, &other, testPictureLimit-1, "READY")
	fillPictures(t, db, dst.building.ID, testPictureLimit-1)
	_, err := dst.Save(nextPicture(), []byte("x"))
	require.ErrorIs(t, err, ErrPictureQuota)
	require.NoError(t, other.db.First(&BuildingPicture{}, old.ID).Error)
}

func TestPictureMissingObject(t *testing.T) {
	dst, store, _ := pictureFixture(t)
	old := seedPicture(t, dst, 3, "PENDING")
	store.onDelete = func() error { return blob.ErrNotFound }
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, []blob.Ref{dst.ref(old)}, store.deletes)
}

func TestPictureDigestBeforeSpace(t *testing.T) {
	dst, store, db := pictureFixture(t)
	low := seedPicture(t, dst, testPictureLimit-4, "READY")
	high := nextPicture()
	high.BuildingId, high.Token, high.Status, high.SizeBytes = dst.building.ID, "expired", "PENDING", 3
	high.LeaseUntil, high.ObjectRef = &low.CreatedAt, new(dst.ref(high).String())
	require.NoError(t, db.Create(&high).Error)
	store.onDelete = func() error {
		store.onDelete = nil
		require.NoError(t, db.Model(&BuildingPicture{}).Where("token = ?", "pic").Update("size_bytes", 2).Error)
		return nil
	}
	_, err := dst.Save(nextPicture(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, []blob.Ref{dst.ref(high), dst.ref(low)}, store.deletes)
}
