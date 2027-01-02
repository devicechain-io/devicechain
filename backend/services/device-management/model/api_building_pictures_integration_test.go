// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func pgPictureFixture(t *testing.T) (*pgFixture, *Building, PictureStorage, *pictureStore) {
	t.Helper()
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	require.NoError(t, f.mgr.Database.WithContext(core.WithSystemContext(f.ctx)).AutoMigrate(&rdb.PurgedTenant{}))
	store := &pictureStore{}
	return f, b, PictureStorage{Store: store, Backend: "filesystem", Instance: "inst", Deleted: func(string) bool { return false }}, store
}

// Two buildings upload at the same moment with room for one. The second must
// wait at the tenant lock, then count the first one's reservation.
func TestBuildingPictureLimitRacePostgres(t *testing.T) {
	f, b, storage, store := pgPictureFixture(t)
	db := f.api.RDB.DB(f.ctx)
	_, err := f.api.CreateBuilding(f.ctx, "annex", "Annex", string(b.Draft))
	require.NoError(t, err)
	var held int64
	require.NoError(t, pictureUsage(db, &held))
	fillPictures(t, db, b.ID, int32(testPictureLimit-4-held))
	first, err := f.api.PictureTarget(f.ctx, "hq", storage)
	require.NoError(t, err)
	peerStorage, peerStore := storage, &pictureStore{}
	peerStorage.Store = peerStore
	second, err := f.api.PictureTarget(f.ctx, "annex", peerStorage)
	require.NoError(t, err)

	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	creates := f.mgr.Database.Callback().Create()
	done := make(chan error, 1)
	started := false
	require.NoError(t, creates.After("gorm:create").Register("test:reservation", func(tx *gorm.DB) {
		if started || tx.Statement.Table != "building_pictures" || tx.Error != nil {
			return
		}
		started = true
		writer := backendPID(t, tx)
		go func() {
			_, err := second.Save(nextPicture(), []byte("png"))
			done <- err
		}()
		waitForRowWaiter(t, sys, done, "second upload", writer, "%pg_advisory_xact_lock%")
	}))
	t.Cleanup(func() { _ = creates.Remove("test:reservation") })

	_, err = first.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.True(t, started)
	require.ErrorIs(t, <-done, ErrPictureQuota)
	require.Len(t, store.writes, 1)
	require.Empty(t, peerStore.writes)
	require.NoError(t, pictureUsage(db, &held))
	require.EqualValues(t, testPictureLimit-1, held)
}

// The client leaves during the Put of a repair. PostgreSQL must keep the picture locked until Put returns.
func TestPictureRepairClientLeavesPostgres(t *testing.T) {
	f, _, storage, store := pgPictureFixture(t)
	request, leave := context.WithCancel(f.ctx)
	defer leave()
	dst, err := f.api.PictureTarget(request, "hq", storage)
	require.NoError(t, err)
	first, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	store.data = nil
	free := func() bool {
		tx := f.api.RDB.DB(f.ctx).Begin()
		defer tx.Rollback()
		var row BuildingPicture
		return tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Take(&row, first.ID).Error == nil
	}
	require.True(t, free())
	store.onPut = func() {
		leave()
		// One probe after the other: require.Never returns while a probe still runs, and that
		// one could then hold the picture itself when the last check below asks for it.
		for range 20 {
			require.False(t, free(), "a cleanup could take the picture while Put runs")
			time.Sleep(50 * time.Millisecond)
		}
	}
	again, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, first.Token, again.Token)
	require.True(t, free())
}

func TestBuildingDeleteDuringUploadPostgres(t *testing.T) {
	jobs := func(t *testing.T, db *gorm.DB, picture BuildingPicture) int64 {
		var n int64
		require.NoError(t, db.Model(&buildingPictureDeletion{}).Where("sha256 = ?", picture.SHA256).Count(&n).Error)
		return n
	}
	gone := func(t *testing.T, db *gorm.DB, id uint) {
		var n int64
		require.NoError(t, db.Model(&BuildingPicture{}).Where("building_id = ?", id).Count(&n).Error)
		require.Zero(t, n)
	}
	// The delete commits while Put runs. The upload must remove its own object.
	t.Run("during put", func(t *testing.T) {
		f, b, storage, store := pgPictureFixture(t)
		f.api.BuildingPictureStorage = storage
		db := f.api.RDB.DB(f.ctx)
		dst, err := f.api.PictureTarget(f.ctx, "hq", storage)
		require.NoError(t, err)
		store.onPut = func() {
			ok, err := f.api.DeleteBuilding(f.ctx, "hq", buildingStamp(b))
			require.NoError(t, err)
			require.True(t, ok)
			require.EqualValues(t, 1, jobs(t, db, pictureInput()), "the running Put keeps its receipt")
			require.NotContains(t, store.deletes, store.writes[0])
		}
		_, err = dst.Save(pictureInput(), []byte("png"))
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Contains(t, store.deletes, store.writes[0])
		require.Zero(t, jobs(t, db, pictureInput()))
		gone(t, db, b.ID)
	})
	// The delete starts while the upload commits READY. It waits, then releases.
	t.Run("during commit", func(t *testing.T) {
		f, b, storage, store := pgPictureFixture(t)
		f.api.BuildingPictureStorage = storage
		db := f.api.RDB.DB(f.ctx)
		dst, err := f.api.PictureTarget(f.ctx, "hq", storage)
		require.NoError(t, err)
		sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
		updates := f.mgr.Database.Callback().Update()
		done := make(chan error, 1)
		started := false
		require.NoError(t, updates.After("gorm:update").Register("test:ready", func(tx *gorm.DB) {
			if started || tx.Statement.Table != "building_pictures" || tx.Error != nil {
				return
			}
			started = true
			writer := backendPID(t, tx)
			go func() {
				_, err := f.api.DeleteBuilding(f.ctx, "hq", buildingStamp(b))
				done <- err
			}()
			waitForRowWaiter(t, sys, done, "delete", writer, "%buildings%FOR UPDATE%")
		}))
		t.Cleanup(func() { _ = updates.Remove("test:ready") })
		_, err = dst.Save(pictureInput(), []byte("png"))
		require.NoError(t, err)
		require.True(t, started)
		require.NoError(t, <-done)
		require.Contains(t, store.deletes, store.writes[0])
		require.Zero(t, jobs(t, db, pictureInput()))
		gone(t, db, b.ID)
	})
}

// The purge of the tenant runs while Put does: real fence, real sweep over the tables PostgreSQL
// reports. The upload must fail and remove its object, and a tenant whose name starts with the
// purged one keeps its building, its version and its picture.
func TestBuildingPicturePurgeDuringUploadPostgres(t *testing.T) {
	f, b, storage, store := pgPictureFixture(t)
	db := f.mgr.Database
	neighbour := core.WithTenant(context.Background(), f.tenant+"2")
	other := seedReadyBuilding(t, f.api, neighbour, buildingDocumentForTest(t, f.api, neighbour))
	for ctx, id := range map[context.Context]uint{f.ctx: b.ID, neighbour: other.ID} {
		require.NoError(t, db.WithContext(ctx).Create(&BuildingVersion{
			BuildingId: id, Version: 1, PublishedBy: "author", Document: datatypes.JSON(`{"floors":[]}`),
		}).Error)
	}
	rows := func(ctx context.Context) (n [3]int64) {
		for i, m := range []any{&Building{}, &BuildingVersion{}, &BuildingPicture{}} {
			require.NoError(t, db.WithContext(ctx).Model(m).Count(&n[i]).Error)
		}
		return n
	}
	sys := core.WithSystemContext(context.Background())
	var plan *tenantpurge.Plan
	epoch := time.Now().UTC()
	store.onPut = func() {
		require.Equal(t, [3]int64{1, 1, 2}, rows(f.ctx), "the reservation commits before Put")
		var err error
		plan, err = tenantpurge.Classify(sys, db)
		require.NoError(t, err)
		attrprotocol.RegisterPurge(plan)
		_, err = tenantpurge.PlantFence(sys, db, plan, f.tenant, epoch, epoch, nil)
		require.NoError(t, err)
		_, err = tenantpurge.Sweep(sys, db, plan, f.tenant, epoch, nil)
		require.NoError(t, err)
	}
	dst, err := f.api.PictureTarget(f.ctx, "hq", storage)
	require.NoError(t, err)
	_, err = dst.Save(pictureInput(), []byte("png"))
	require.Error(t, err)
	require.NotNil(t, plan, "the purge ran during Put")
	require.Equal(t, store.writes, store.deletes, "the upload removes its own object, and no other")
	left, err := tenantpurge.Residue(sys, db, plan, f.tenant, epoch)
	require.NoError(t, err)
	require.Zero(t, left.Rows)
	require.Equal(t, [3]int64{}, rows(f.ctx))
	require.Equal(t, [3]int64{1, 1, 1}, rows(neighbour), "the neighbour keeps its rows")
}

// The reclaiming query must see a picture that only an upper floor of an older
// version names.
func TestBuildingPictureUpperFloorOldVersionPostgres(t *testing.T) {
	f, b, storage, store := pgPictureFixture(t)
	db := f.api.RDB.DB(f.ctx)
	dst, err := f.api.PictureTarget(f.ctx, "hq", storage)
	require.NoError(t, err)
	old := seedPicture(t, dst, testPictureLimit-1, "READY")
	plan := twoFloors(t, string(b.Draft))
	plan.Floors[1].Backdrop.PictureToken = old.Token
	for i, doc := range []datatypes.JSON{datatypes.JSON(planBytes(t, plan)), b.Draft} {
		v := BuildingVersion{BuildingId: b.ID, Version: int32(i + 1), PublishedBy: "editor", Document: doc}
		require.NoError(t, db.Create(&v).Error)
	}
	_, err = dst.Save(nextPicture(), []byte("x"))
	require.ErrorIs(t, err, ErrPictureQuota)
	require.Empty(t, store.deletes)
	// Without that one reference the same upload reclaims it.
	require.NoError(t, db.Model(&BuildingVersion{}).Where("building_id = ? AND version = 1", b.ID).Update("document", b.Draft).Error)
	_, err = dst.Save(nextPicture(), []byte("x"))
	require.NoError(t, err)
	require.Contains(t, store.deletes, dst.ref(old))
}

// 1,000 pictures and 200 versions of five floors. All but the newest picture
// are named by some version, so an upload at the limit looks at every one.
// Logs the plan of the reclaiming query that Save ran.
func TestBuildingPictureReclaimPlanPostgres(t *testing.T) {
	for _, size := range []struct {
		name  string
		rooms int
	}{{"rooms10", 10}} {
		t.Run(size.name, func(t *testing.T) {
			f, b, storage, store := pgPictureFixture(t)
			db := f.api.RDB.DB(f.ctx)
			dst, err := f.api.PictureTarget(f.ctx, "hq", storage)
			require.NoError(t, err)
			base := twoFloors(t, string(b.Draft))
			ground := base.Floors[0]
			room := ground.Rooms[0]
			room.Area = nil
			var pictures []BuildingPicture
			for i := range 1000 {
				p := pictureInput()
				p.SHA256, p.Token = fmt.Sprintf("%064x", i+1000), fmt.Sprintf("plan%04d", i)
				p.BuildingId, p.SizeBytes, p.Status = b.ID, 1, "READY"
				p.ObjectRef, p.CreatedAt = new(dst.ref(p).String()), time.Now().Add(-48*time.Hour)
				pictures = append(pictures, p)
			}
			require.NoError(t, db.CreateInBatches(&pictures, 100).Error)
			bytes := 0
			for v := range 200 {
				plan := base
				plan.Floors = nil
				for floor := range 5 {
					fl := ground
					fl.Key, fl.Order, fl.Z = fmt.Sprint("level", floor), floor, float64(floor*3)
					// The last picture stays unnamed.
					fl.Backdrop.PictureToken = fmt.Sprintf("plan%04d", min(v*5+floor, 998))
					fl.Rooms = nil
					for r := range size.rooms {
						one := room
						one.Key, one.Name = fmt.Sprintf("r%d-%d", floor, r), fmt.Sprintf("Room %d-%d-%d", v, floor, r)
						fl.Rooms = append(fl.Rooms, one)
					}
					plan.Floors = append(plan.Floors, fl)
				}
				row := BuildingVersion{BuildingId: b.ID, Version: int32(v + 1), PublishedBy: "editor", Document: planBytes(t, plan)}
				bytes += len(row.Document)
				require.NoError(t, db.Create(&row).Error)
			}
			var held int64
			require.NoError(t, pictureUsage(db, &held))
			fillPictures(t, db, b.ID, int32(testPictureLimit-held))
			sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
			for _, table := range []string{"buildings", "building_versions", "building_pictures"} {
				require.NoError(t, sys.Exec(`ANALYZE "device-management".`+table).Error)
			}
			var query string
			var took time.Duration
			var started time.Time
			queries := f.mgr.Database.Callback().Query()
			require.NoError(t, queries.Before("gorm:query").Register("test:clock", func(*gorm.DB) { started = time.Now() }))
			require.NoError(t, queries.After("gorm:query").Register("test:reclaim", func(tx *gorm.DB) {
				if sql := tx.Statement.SQL.String(); !tx.DryRun && query == "" && strings.Contains(sql, "building_pictures.token") {
					took = time.Since(started)
					query = tx.Dialector.Explain(sql, tx.Statement.Vars...)
				}
			}))
			t.Cleanup(func() { _, _ = queries.Remove("test:reclaim"), queries.Remove("test:clock") })
			_, err = dst.Save(nextPicture(), []byte("x"))
			require.NoError(t, err)
			require.Contains(t, store.deletes, dst.ref(pictures[999]))
			require.Contains(t, query, f.tenant, "the tenant predicate is part of the plan")
			var lines []string
			require.NoError(t, sys.Raw("EXPLAIN (ANALYZE, BUFFERS) "+query).Scan(&lines).Error)
			scans := 0
			for _, line := range lines {
				if strings.Contains(line, " on buildings") || strings.Contains(line, " on building_versions") {
					scans++
					require.Contains(t, line, "loops=1)", "the plans are read once, not once for each picture")
				}
			}
			require.Equal(t, 2, scans, "one scan of the drafts and one of the versions:\n%s", strings.Join(lines, "\n"))
			t.Logf("mean document %d bytes, the query took %s\n%s\n%s", bytes/200, took, query, strings.Join(lines, "\n"))
		})
	}
}
