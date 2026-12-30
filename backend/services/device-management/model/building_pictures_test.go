// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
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

func TestPictureCleanupBeforeRepair(t *testing.T) {
	dst, store, db := pictureFixture(t)
	old := seedPicture(t, dst, 3, "READY")
	store.onStat = func(ref blob.Ref) (blob.Info, error) {
		_, err := dst.forgetPicture(db.Statement.Context, old)
		require.NoError(t, err)
		return blob.Info{}, blob.ErrNotFound
	}
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, ErrPictureBusy)
	require.Equal(t, []blob.Ref{dst.ref(old)}, store.deletes)
	require.Empty(t, store.writes)
}

func TestPictureCleanupDuringRepair(t *testing.T) {
	// Two connections must see the same database. SQLite blocks the competing
	// delete at commit while the repair transaction holds the picture open.
	db := sqlitetest.OpenDSN(t, filepath.Join(t.TempDir(), "repair.db")+"?_pragma=busy_timeout(0)", nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&Building{}, &BuildingPicture{}, &BuildingVersion{}, &buildingPictureDeletion{}, &rdb.PurgedTenant{}))
	ctx := core.WithTenant(t.Context(), "acme")
	db = db.WithContext(ctx)
	b := &Building{Token: "hq", Draft: []byte("{}")}
	require.NoError(t, db.Create(b).Error)
	store := &pictureStore{}
	dst := &PictureTarget{db: db, building: b, PictureStorage: PictureStorage{
		Store: store, Backend: "filesystem", Instance: "inst", Deleted: func(string) bool { return false },
	}}
	old := seedPicture(t, dst, 3, "READY")
	// SQLite leaves the losing transaction open on SQLITE_BUSY at commit.
	// Close its connection when it returns to the pool.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(0)
	store.onPut = func() {
		_, err := dst.forgetPicture(ctx, old)
		require.ErrorContains(t, err, "locked")
	}
	_, err = dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Empty(t, store.deletes)
	require.Len(t, store.writes, 1)
	_, _, err = dst.ReadyPicture(old.Token)
	require.NoError(t, err)
}

// A client that leaves during Put neither ends the repair nor frees the picture before Put returned.
func TestPictureRepairClientLeaves(t *testing.T) {
	dst, store, db := pictureFixture(t)
	old := seedPicture(t, dst, 3, "READY")
	request, leave := context.WithCancel(db.Statement.Context)
	dst.db = db.WithContext(request)
	store.onPut = leave
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.NoError(t, store.putCtx, "Put was told to stop")
	require.Equal(t, []blob.Ref{dst.ref(old)}, store.writes)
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

func TestPictureQuotaOlderVersion(t *testing.T) {
	dst, store, db := pictureFixture(t)
	b := dst.building
	p := seedPicture(t, dst, testPictureLimit-1, "READY")
	for i, token := range []string{p.Token, "pic"} {
		v := BuildingVersion{BuildingId: b.ID, Version: int32(i + 1), PublishedBy: "editor"}
		v.Document = []byte(strings.Replace(string(b.Draft), `"pic"`, `"`+token+`"`, 1))
		require.NoError(t, db.Create(&v).Error)
	}
	_, err := dst.Save(nextPicture(), []byte("x"))
	require.Empty(t, store.deletes)
	require.ErrorContains(t, err, "256 MiB")
}

func TestPictureQuotaReclaim(t *testing.T) {
	dst, store, db := pictureFixture(t)
	p := seedPicture(t, dst, testPictureLimit-1, "READY")
	require.NoError(t, db.Model(&p).Update("created_at", time.Now()).Error)
	_, err := dst.Save(nextPicture(), []byte("x"))
	require.ErrorContains(t, err, "256 MiB")
	require.Empty(t, store.deletes)
	require.NoError(t, db.Model(&p).Update("created_at", time.Now().Add(-25*time.Hour)).Error)
	original := string(dst.building.Draft)
	require.NoError(t, db.Model(dst.building).Update("draft", strings.Replace(original, `"pic"`, `"old"`, 1)).Error)
	_, err = dst.Save(nextPicture(), []byte("x"))
	require.ErrorContains(t, err, "256 MiB")
	require.Empty(t, store.deletes)
	require.NoError(t, db.Model(dst.building).Update("draft", original).Error)
	_, err = dst.Save(nextPicture(), []byte("x"))
	require.NoError(t, err)
	require.Equal(t, []blob.Ref{dst.ref(p)}, store.deletes)
}

func TestPictureInterruptedTakeover(t *testing.T) {
	dst, store, db := pictureFixture(t)
	old := seedPicture(t, dst, 3, "PENDING")
	store.onDelete = func() error { return errors.New("storage offline") }
	_, err := dst.Save(pictureInput(), []byte("png"))
	var retained buildingPictureDeletion
	require.NoError(t, db.Where("object_ref = ?", *old.ObjectRef).Take(&retained).Error)
	require.Error(t, err)
	require.Empty(t, store.writes)
	store.onDelete = nil
	fillPictures(t, db, dst.building.ID, testPictureLimit-4)
	_, err = dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, []blob.Ref{dst.ref(old), dst.ref(old)}, store.deletes)
}

func TestPictureMissingObject(t *testing.T) {
	dst, store, _ := pictureFixture(t)
	old := seedPicture(t, dst, 3, "PENDING")
	store.onDelete = func() error { return blob.ErrNotFound }
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, []blob.Ref{dst.ref(old)}, store.deletes)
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

func TestPictureReferencedPending(t *testing.T) {
	dst, store, db := pictureFixture(t)
	p := seedPicture(t, dst, 3, "PENDING")
	require.NoError(t, db.Model(dst.building).Update("draft", strings.Replace(string(dst.building.Draft), "\"pic\"", "\"old\"", 1)).Error)
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, ErrPictureBusy)
	require.NoError(t, db.First(&BuildingPicture{}, p.ID).Error)
	require.Empty(t, store.deletes)
}

func TestPictureConcurrentReceipt(t *testing.T) {
	dst, store, db := pictureFixture(t)
	p := seedPicture(t, dst, 3, "READY")
	store.onDelete = func() error {
		store.onDelete = nil
		// A second caller still has the same candidate after the first commits.
		_, _ = dst.forgetPicture(db.Statement.Context, p)
		return errors.New("offline")
	}
	_, _ = dst.forgetPicture(db.Statement.Context, p)
	var receipt buildingPictureDeletion
	require.NoError(t, db.Where("picture_id = ?", p.ID).Take(&receipt).Error)
	require.Len(t, store.deletes, 1)
	require.Equal(t, *p.ObjectRef, receipt.ObjectRef)
}

func TestPictureDeletedQuota(t *testing.T) {
	dst, store, db := pictureFixture(t)
	api := NewApi(&rdb.RdbManager{Database: db})
	api.BuildingPictureStorage = dst.PictureStorage
	fillPictures(t, db, dst.building.ID, testPictureLimit-4)
	_, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	other := Building{Token: "west", Draft: dst.building.Draft}
	require.NoError(t, db.Create(&other).Error)
	store.onDelete = func() error { return errors.New("offline") }
	_, err = api.DeleteBuilding(db.Statement.Context, "hq", buildingStamp(dst.building))
	require.NoError(t, err)
	dst.building = &other
	_, err = dst.Save(nextPicture(), []byte("x"))
	require.ErrorIs(t, err, ErrPictureQuota)
	store.onDelete = nil
	_, err = dst.Save(nextPicture(), []byte("x"))
	require.NoError(t, err)
}

func TestPictureDrainBeyondBatch(t *testing.T) {
	dst, store, db := pictureFixture(t)
	api := NewApi(&rdb.RdbManager{Database: db})
	api.BuildingPictureStorage = dst.PictureStorage
	for i := range 65 {
		p := pictureInput()
		p.SHA256 = fmt.Sprintf("%064x", i)
		_, err := dst.Save(p, []byte("x"))
		require.NoError(t, err)
	}
	store.onDelete = func() error { return errors.New("offline") }
	for range 2 {
		_, err := api.DeleteBuilding(db.Statement.Context, "hq", buildingStamp(dst.building))
		require.NoError(t, err)
	}
	require.Contains(t, store.deletes, store.writes[64])
}

func TestPictureCleanupProgress(t *testing.T) {
	dst, store, db := pictureFixture(t)
	bad := seedPicture(t, dst, testPictureLimit-4, "READY")
	good, err := dst.Save(nextPicture(), []byte("png"))
	require.NoError(t, err)
	require.NoError(t, db.Model(good).Update("created_at", bad.CreatedAt).Error)
	store.onDelete = func() error {
		if store.deletes[len(store.deletes)-1] == dst.ref(bad) {
			return errors.New("offline")
		}
		return nil
	}
	p := pictureInput()
	p.SHA256 = strings.Repeat("d", 64)
	_, err = dst.Save(p, []byte("x"))
	require.NoError(t, err)
	require.Contains(t, store.deletes, dst.ref(*good))
}

func TestPictureQuotaOtherBuilding(t *testing.T) {
	dst, store, db := pictureFixture(t)
	old := seedPicture(t, dst, testPictureLimit-1, "PENDING")
	require.NoError(t, db.Model(&old).Update("created_at", time.Now()).Error)
	b := Building{Token: "west", Draft: dst.building.Draft}
	require.NoError(t, db.Create(&b).Error)
	dst.building = &b
	_, err := dst.Save(nextPicture(), []byte("x"))
	require.NoError(t, err)
	require.Equal(t, []blob.Ref{dst.ref(old)}, store.deletes)
}

func TestPictureQuotaAfterHistory(t *testing.T) {
	dst, store, db := pictureFixture(t)
	checkPictureHistorySearch(t, dst, store, db)
}

func checkPictureHistorySearch(t *testing.T, dst *PictureTarget, store *pictureStore, db *gorm.DB) {
	t.Helper()
	for i := range 32 {
		p := pictureInput()
		p.SHA256, p.Token = fmt.Sprintf("%064x", i+100), fmt.Sprintf("kept%d", i)
		p.BuildingId, p.SizeBytes, p.Status = dst.building.ID, 1, "READY"
		p.ObjectRef, p.CreatedAt = new(dst.ref(p).String()), time.Now().Add(-48*time.Hour)
		require.NoError(t, db.Create(&p).Error)
		v := BuildingVersion{BuildingId: dst.building.ID, Version: int32(i + 2), PublishedBy: "editor"}
		v.Document = []byte(strings.Replace(string(dst.building.Draft), "\"pic\"", fmt.Sprintf("\"kept%d\"", i), 1))
		require.NoError(t, db.Create(&v).Error)
	}
	old := seedPicture(t, dst, testPictureLimit-33, "READY")
	_, err := dst.Save(nextPicture(), []byte("x"))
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
