// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestBuildingStoredSpacingPostgres(t *testing.T) {
	f := newPgFixture(t)
	doc := buildingDocumentForTest(t, f.api, f.ctx)
	b := seedReadyBuilding(t, f.api, f.ctx, string(largeBuildingDraft(t, doc)))
	require.Greater(t, len(b.Draft), 1<<20)
	_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	current, err := f.api.BuildingByToken(f.ctx, "hq")
	require.NoError(t, err)
	saved, err := f.api.SaveBuildingDraft(f.ctx, "hq", buildingStamp(current), doc)
	require.NoError(t, err)
	_, err = f.api.RollbackBuilding(f.ctx, "hq", 1, buildingStamp(saved))
	require.NoError(t, err)
}

// Hold the real create transaction open after INSERT. Both deletes must
// wait, then see the newly committed reference in a fresh statement.
func TestBuildingCreateAgainstDeletesPostgres(t *testing.T) {
	f := newPgFixture(t)
	doc := buildingDocumentForTest(t, f.api, f.ctx)
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	creates := f.mgr.Database.Callback().Create()
	var results []chan error
	require.NoError(t, creates.After("gorm:create").Register("test:building_insert", func(tx *gorm.DB) {
		if tx.Statement.Table != "buildings" || tx.Error != nil {
			return
		}
		writer := backendPID(t, tx)
		for table, remove := range map[string]func() (bool, error){
			"local_frames": func() (bool, error) { return f.api.DeleteLocalFrame(f.ctx, "site") },
			"areas":        func() (bool, error) { return f.api.DeleteArea(f.ctx, "west") },
		} {
			done := make(chan error, 1)
			go func() {
				_, err := remove()
				done <- err
			}()
			waitForRowWaiter(t, sys, done, table, writer, "%"+table+"%FOR UPDATE%")
			results = append(results, done)
		}
	}))
	t.Cleanup(func() { _ = creates.Remove("test:building_insert") })
	_, err := f.api.CreateBuilding(f.ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	require.Len(t, results, 2)
	for _, done := range results {
		require.ErrorIs(t, <-done, ErrEntityInUse)
	}
}

// Pause a save before commit. Publish must compare the timestamp after
// waiting for the building row, before it can validate the new draft.
func TestBuildingPublishAgainstSavePostgres(t *testing.T) {
	f := newPgFixture(t)
	doc := buildingDocumentForTest(t, f.api, f.ctx)
	b, err := f.api.CreateBuilding(f.ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	updates := f.mgr.Database.Callback().Update()
	done := make(chan error, 1)
	require.NoError(t, updates.After("gorm:update").Register("test:building_save", func(tx *gorm.DB) {
		if tx.Statement.Table != "buildings" || tx.Error != nil {
			return
		}
		writer := backendPID(t, tx)
		go func() {
			_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "editor")
			done <- err
		}()
		waitForRowWaiter(t, sys, done, "publish", writer, "%buildings%FOR UPDATE%")
	}))
	t.Cleanup(func() { _ = updates.Remove("test:building_save") })
	_, err = f.api.SaveBuildingDraft(f.ctx, "hq", buildingStamp(b), doc)
	require.NoError(t, err)
	require.ErrorIs(t, <-done, ErrBuildingConflict)
}

func TestPlacementConcurrentPostgres(t *testing.T) {
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	d, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "meter", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	edit := PlacementEdit{Target: PlacementRevision{BuildingId: b.ID, Version: 1}, DeviceId: d.ID, DeviceToken: d.Token, UpdatedBy: "editor"}
	point := PlacementPoint{FloorKey: "g", SpaceKey: "a"}
	was := unitWaitLimit
	t.Cleanup(func() { unitWaitLimit = was })
	unitWaitLimit = "20s"
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	creates := f.mgr.Database.Callback().Create()
	done := make(chan error, 1)
	require.NoError(t, creates.After("gorm:create").Register("test:placement", func(tx *gorm.DB) {
		if tx.Statement.Table != "placements" || tx.Error != nil {
			return
		}
		writer := backendPID(t, tx)
		go func() {
			_, err := f.api.PlaceDevice(f.ctx, edit, point)
			done <- err
		}()
		waitForRowWaiter(t, sys, done, "place", writer, "%buildings%FOR UPDATE%")
	}))
	t.Cleanup(func() { _ = creates.Remove("test:placement") })
	_, err = f.api.PlaceDevice(f.ctx, edit, point)
	require.NoError(t, err)
	require.ErrorIs(t, <-done, ErrBuildingConflict)
}

func TestPlacementHistoryBoundaryPostgres(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	f, edit, point := placementPgFixture(t)
	checkPlacementBoundary(t, f.api, f.ctx, edit, point)
}

func TestPlacementHistoryRacesPostgres(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	for _, name := range []string{"move", "delete"} {
		t.Run(name, func(t *testing.T) {
			deleting := name == "delete"
			f, edit, point := placementPgFixture(t)
			was := unitWaitLimit
			t.Cleanup(func() { unitWaitLimit = was })
			unitWaitLimit = "20s"
			epoch, err := f.api.PlaceDevice(f.ctx, edit, point)
			require.NoError(t, err)
			edit.Target.Epoch = epoch
			sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
			creates := f.mgr.Database.Callback().Create()
			done := make(chan error, 1)
			ran := false
			require.NoError(t, creates.After("gorm:create").Register("test:moving", func(tx *gorm.DB) {
				if ran || tx.Statement.Table != "building_placement_history" || tx.Error != nil {
					return
				}
				ran = true
				writer := backendPID(t, tx)
				go func() {
					if deleting {
						_, err := f.api.DeleteDevice(f.ctx, edit.DeviceToken)
						done <- err
					} else {
						_, err := f.api.PlaceDevice(f.ctx, edit, point)
						done <- err
					}
				}()
				waitForRowWaiter(t, sys, done, "move", writer, "%buildings%FOR UPDATE%")
			}))
			point.XMm++
			_, err = f.api.PlaceDevice(f.ctx, edit, point)
			require.NoError(t, creates.Remove("test:moving"))
			require.NoError(t, err)
			require.True(t, ran)
			if deleting {
				require.NoError(t, <-done)
			} else {
				require.ErrorIs(t, <-done, ErrBuildingConflict)
			}
			rows := placementIntervals(t, f.api.RDB.DB(f.ctx), edit.DeviceId)
			require.Len(t, rows, map[bool]int{false: 2, true: 3}[deleting])
			require.Equal(t, deleting, rows[len(rows)-1].Removed)
			require.Equal(t, point.XMm, *rows[1].XMm)
			for i := 1; i < len(rows); i++ {
				require.Equal(t, rows[i].ValidFrom, *rows[i-1].ValidTo)
			}
		})
	}
}

func placementPgFixture(t *testing.T) (*pgFixture, PlacementEdit, PlacementPoint) {
	t.Helper()
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	d, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "meter", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	edit := PlacementEdit{Target: PlacementRevision{BuildingId: b.ID, Version: 1}, DeviceId: d.ID, DeviceToken: d.Token, UpdatedBy: "editor"}
	return f, edit, PlacementPoint{FloorKey: "g", SpaceKey: "a", XMm: 3000, YMm: 2000, ZMm: 1000}
}

func survey(f *pgFixture, token string) (*InstalledPosition, error) {
	source := InstalledSourceSurvey
	return f.api.SetInstalledPosition(f.ctx, PositionFamilyDevice, token,
		InstalledPositionInput{Latitude: 41, Longitude: -3, Source: &source})
}

// duringDeviceUpdate runs act once, inside the next transaction that updates a
// device row and before that transaction commits.
func duringDeviceUpdate(t *testing.T, f *pgFixture, act func(tx *gorm.DB)) {
	t.Helper()
	ran := false
	updates := f.mgr.Database.Callback().Update()
	require.NoError(t, updates.After("gorm:update").Register("test:device_update", func(tx *gorm.DB) {
		if ran || tx.Statement.Table != "devices" || tx.Error != nil {
			return
		}
		ran = true
		act(tx)
	}))
	t.Cleanup(func() {
		_ = updates.Remove("test:device_update")
		require.True(t, ran, "no device update was observed")
	})
}

// surveyBehind starts a survey while tx holds the device and returns once it waits.
func surveyBehind(t *testing.T, f *pgFixture, tx *gorm.DB, token string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	writer := backendPID(t, tx)
	go func() {
		_, err := survey(f, token)
		done <- err
	}()
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	waitForRowWaiter(t, sys, done, "survey", writer, "UPDATE%devices%")
	return done
}

// A survey that waits behind a placement is the later write and stays, also
// when the device is taken off the plan again.
func TestPlacementBeforeSurveyPostgres(t *testing.T) {
	f, edit, point := placementPgFixture(t)
	var done <-chan error
	duringDeviceUpdate(t, f, func(tx *gorm.DB) { done = surveyBehind(t, f, tx, edit.DeviceToken) })
	epoch, err := f.api.PlaceDevice(f.ctx, edit, point)
	require.NoError(t, err)
	require.NoError(t, <-done)
	got := storedInstallation(t, f.api, f.ctx, edit.DeviceId)
	require.Equal(t, InstalledSourceSurvey, derefString(got.InstalledSource))
	edit.Target.Epoch = epoch
	_, err = f.api.UnplaceDevice(f.ctx, edit)
	require.NoError(t, err)
	require.Equal(t, got, storedInstallation(t, f.api, f.ctx, edit.DeviceId))
}

// duringSurvey runs act while a survey of the device is written and not committed.
func duringSurvey(t *testing.T, f *pgFixture, id uint, act func()) {
	t.Helper()
	in := InstalledPositionInput{Latitude: 41, Longitude: -3}
	require.NoError(t, f.mgr.DB(f.ctx).Transaction(func(tx *gorm.DB) error {
		cols := in.installedColumns(InstalledSourceSurvey, time.Now().UTC().Truncate(time.Microsecond))
		if err := writeInstalledOnTx(tx, &Device{}, id, cols); err != nil {
			return err
		}
		act()
		return nil
	}))
}

// A placement that meets an uncommitted survey is refused whole; run again, it
// keeps the survey.
func TestPlacementDuringSurveyPostgres(t *testing.T) {
	f, edit, point := placementPgFixture(t)
	var refused error
	duringSurvey(t, f, edit.DeviceId, func() { _, refused = f.api.PlaceDevice(f.ctx, edit, point) })
	require.ErrorIs(t, refused, errDevicesBusy)
	require.Zero(t, f.count(&Placement{}))
	want := storedInstallation(t, f.api, f.ctx, edit.DeviceId)
	_, err := f.api.PlaceDevice(f.ctx, edit, point)
	require.NoError(t, err)
	require.Equal(t, want, storedInstallation(t, f.api, f.ctx, edit.DeviceId))
}

// Publishing a plan without the room clears the pin. While a survey holds the
// device it is refused whole; a survey that waits behind it stays.
func TestPlacementPublishAgainstSurveyPostgres(t *testing.T) {
	setup := func(t *testing.T) (*pgFixture, PlacementEdit, func() error) {
		f, edit, point := placementPgFixture(t)
		epoch, err := f.api.PlaceDevice(f.ctx, edit, point)
		require.NoError(t, err)
		b, err := f.api.BuildingByToken(f.ctx, "hq")
		require.NoError(t, err)
		saved, err := f.api.SaveBuildingDraft(f.ctx, "hq", buildingStamp(b), draftWithoutRoom(t, b))
		require.NoError(t, err)
		return f, edit, func() error {
			_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(saved), epoch, "editor")
			return err
		}
	}
	pins := func(t *testing.T, f *pgFixture) []Placement {
		live, err := f.api.PublishedBuilding(f.ctx, "hq")
		require.NoError(t, err)
		require.Len(t, live.Placements, 1)
		return live.Placements
	}
	t.Run("survey first", func(t *testing.T) {
		f, edit, publish := setup(t)
		var refused error
		duringSurvey(t, f, edit.DeviceId, func() { refused = publish() })
		require.ErrorIs(t, refused, ErrBuildingConflict)
		require.NotNil(t, pins(t, f)[0].SpaceKey)
		want := storedInstallation(t, f.api, f.ctx, edit.DeviceId)
		require.NoError(t, publish())
		require.Nil(t, pins(t, f)[0].SpaceKey)
		require.Equal(t, want, storedInstallation(t, f.api, f.ctx, edit.DeviceId))
	})
	t.Run("publish first", func(t *testing.T) {
		f, edit, publish := setup(t)
		var done <-chan error
		duringDeviceUpdate(t, f, func(tx *gorm.DB) { done = surveyBehind(t, f, tx, edit.DeviceToken) })
		require.NoError(t, publish())
		require.NoError(t, <-done)
		require.Nil(t, pins(t, f)[0].SpaceKey)
		got := storedInstallation(t, f.api, f.ctx, edit.DeviceId)
		require.Equal(t, InstalledSourceSurvey, derefString(got.InstalledSource))
	})
}

// The lease clock and the draft and history lookups have PostgreSQL text of
// their own. The loser of a takeover removes only its own object, and a
// picture the draft or a published version names is never removed.
func TestBuildingPicturePostgres(t *testing.T) {
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	require.NoError(t, f.mgr.Database.WithContext(core.WithSystemContext(f.ctx)).AutoMigrate(&rdb.PurgedTenant{}))
	db := f.api.RDB.DB(f.ctx)
	store := &pictureStore{}
	dst, err := f.api.PictureTarget(f.ctx, "hq", PictureStorage{Store: store, Backend: "filesystem", Instance: "inst", Deleted: func(string) bool { return false }})
	require.NoError(t, err)
	var winner *BuildingPicture
	store.onPut = func() {
		store.onPut = nil
		_, err := dst.Save(pictureInput(), []byte("png"))
		require.ErrorIs(t, err, ErrPictureBusy)
		require.NoError(t, db.Model(&BuildingPicture{}).Where("status = 'PENDING'").Update("lease_until", time.Now().Add(-time.Hour)).Error)
		winner, err = dst.Save(pictureInput(), []byte("png"))
		require.NoError(t, err)
	}
	_, err = dst.Save(pictureInput(), []byte("png"))
	require.ErrorIs(t, err, ErrPictureBusy)
	require.Len(t, store.writes, 2)
	require.Contains(t, store.deletes, store.writes[0])
	require.NotContains(t, store.deletes, store.writes[1])
	again, err := dst.Save(pictureInput(), []byte("png"))
	require.NoError(t, err)
	require.Equal(t, winner.Token, again.Token)

	_, err = f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "editor")
	require.NoError(t, err)
	unnamed := pictureInput()
	unnamed.Token, unnamed.BuildingId = "unnamed", b.ID
	named := unnamed
	named.Token = "pic"
	for _, clear := range []bool{false, true} {
		if clear { // only the published version still names it
			draft := strings.Replace(string(b.Draft), `"pic"`, `"other"`, 1)
			require.NotEqual(t, string(b.Draft), draft)
			require.NoError(t, db.Model(&Building{}).Where("id = ?", b.ID).Update("draft", draft).Error)
		}
		name := dst.ref(named).String()
		named.ObjectRef = &name
		dst.discard(named)
		require.NotContains(t, store.deletes, dst.ref(named))
	}
	name := dst.ref(unnamed).String()
	unnamed.ObjectRef = &name
	dst.discard(unnamed)
	require.Contains(t, store.deletes, dst.ref(unnamed))
}

func TestBuildingUpstairsReferencesPostgres(t *testing.T) {
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	db := f.api.RDB.DB(f.ctx)
	original := b.Draft
	plan := twoFloors(t, string(original))
	plan.Floors[0].Rooms[0].Area = nil
	require.NoError(t, db.Model(b).Update("draft", datatypes.JSON(planBytes(t, plan))).Error)
	_, err := f.api.DeleteArea(f.ctx, "west")
	require.ErrorIs(t, err, ErrEntityInUse)
	// The retention check builds its own floors from a one-floor draft.
	require.NoError(t, db.Model(b).Update("draft", original).Error)

	require.NoError(t, f.mgr.Database.WithContext(core.WithSystemContext(f.ctx)).AutoMigrate(&rdb.PurgedTenant{}))
	store := &pictureStore{}
	dst, err := f.api.PictureTarget(f.ctx, "hq", PictureStorage{Store: store, Backend: "filesystem", Instance: "inst", Deleted: func(string) bool { return false }})
	require.NoError(t, err)
	// The target leaves the draft out. The checks start from it.
	dst.building, err = f.api.BuildingByToken(f.ctx, "hq")
	require.NoError(t, err)
	checkUpstairsRetention(t, dst, store, db)
	store.deletes = nil
	checkPictureHistorySearch(t, dst, store, db)
}

// An upload waiting for its building must not hold the fence lock: another
// tenant's purge plants its fence meanwhile.
func TestBuildingPictureWaitLetsOtherPurgePostgres(t *testing.T) {
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	require.NoError(t, sys.AutoMigrate(&rdb.PurgedTenant{}))
	dst, err := f.api.PictureTarget(f.ctx, "hq", PictureStorage{Store: &pictureStore{}, Backend: "filesystem", Instance: "inst", Deleted: func(string) bool { return false }})
	require.NoError(t, err)
	done := make(chan error, 1)
	other := f.tenant + "-other"
	t.Cleanup(func() { _ = sys.Where("token = ?", other).Delete(&rdb.PurgedTenant{}).Error })
	require.NoError(t, f.api.RDB.DB(f.ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := rdb.LockPinned[Building](tx, b.ID, "UPDATE"); err != nil {
			return err
		}
		go func() {
			_, err := dst.Save(pictureInput(), []byte("png"))
			done <- err
		}()
		waitForRowWaiter(t, sys, done, "upload", backendPID(t, tx), "%buildings%FOR UPDATE%")
		now := time.Now()
		require.NoError(t, sys.Transaction(func(purge *gorm.DB) error {
			if err := purge.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
				return err
			}
			return purge.Create(&rdb.PurgedTenant{Token: other, Epoch: now, PlantedAt: now}).Error
		}))
		return nil
	}))
	require.NoError(t, <-done)
}

func TestBuildingFloorChangeAgainstSurveyPostgres(t *testing.T) {
	enableBuildingV2(t)
	for _, first := range []string{"survey", "publish"} {
		t.Run(first, func(t *testing.T) {
			f, edit, point := placementPgFixture(t)
			b, err := f.api.BuildingByToken(f.ctx, "hq")
			require.NoError(t, err)
			plan := twoFloors(t, string(b.Draft))
			publish := func(z float64) error {
				plan.Floors[1].Z = z
				stamp := storePlan(t, f.api, f.ctx, b, plan)
				v, err := f.api.PublishBuilding(f.ctx, "hq", stamp, edit.Target.Epoch, "author")
				if err == nil {
					edit.Target.Version = v.Version
				}
				return err
			}
			require.NoError(t, publish(3))
			point.FloorKey, point.SpaceKey = "upper", "b"
			edit.Target.Epoch, err = f.api.PlaceDevice(f.ctx, edit, point)
			require.NoError(t, err)
			if first == "survey" {
				var refused error
				duringSurvey(t, f, edit.DeviceId, func() { refused = publish(5) })
				require.ErrorIs(t, refused, ErrBuildingConflict)
				live, err := f.api.PublishedBuilding(f.ctx, "hq")
				require.NoError(t, err)
				require.EqualValues(t, 2, live.Version.Version)
				require.NoError(t, publish(5))
			} else {
				var done <-chan error
				duringDeviceUpdate(t, f, func(tx *gorm.DB) { done = surveyBehind(t, f, tx, edit.DeviceToken) })
				require.NoError(t, publish(5))
				require.NoError(t, <-done)
			}
			got := storedInstallation(t, f.api, f.ctx, edit.DeviceId)
			require.Equal(t, InstalledSourceSurvey, derefString(got.InstalledSource))
		})
	}
}

func TestRoomIndexPostgresAbort(t *testing.T) {
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	current, err := f.api.BuildingByToken(f.ctx, "hq")
	require.NoError(t, err)
	stamp := storePlan(t, f.api, f.ctx, current, twoFloors(t, string(b.Draft)))
	updates := f.mgr.Database.Callback().Update()
	stop := errors.New("abort before commit")
	require.NoError(t, updates.After("gorm:update").Register("test:index_abort", func(tx *gorm.DB) {
		if tx.Statement.Table == "buildings" && tx.Error == nil {
			var count int64
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&BuildingSpace{}).
				Where("building_id = ? AND version = 2 AND outline_mm IS NOT NULL", b.ID).Count(&count).Error)
			require.EqualValues(t, 2, count)
			live, err := f.api.PublishedBuilding(f.ctx, "hq")
			require.NoError(t, err)
			require.EqualValues(t, 1, live.Version.Version)
			require.Len(t, live.Rooms, 1)
			_ = tx.AddError(stop)
		}
	}))
	t.Cleanup(func() { _ = updates.Remove("test:index_abort") })
	_, err = f.api.PublishBuilding(f.ctx, "hq", stamp, 0, "author")
	require.ErrorIs(t, err, stop)
	var rows []indexedRoom
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&BuildingSpace{}).Where("building_id = ?", b.ID).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, rows[0].Version)
	require.NotEmpty(t, rows[0].OutlineMm)
}
