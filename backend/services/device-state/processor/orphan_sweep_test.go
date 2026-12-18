// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOrphanRunFailsClosedWhenLockIsUnavailable(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	source := &countingOrphanSource{}
	sweep := OrphanSweep{Api: model.NewApi(&rdb.RdbManager{Database: db}), Source: source}
	require.ErrorContains(t, sweep.Run(t.Context()), "acquiring the device-state-orphan-sweep lock")
	require.Zero(t, source.lists)
}

type countingOrphanSource struct {
	lists, lookups int
}

func (s *countingOrphanSource) Tenants(context.Context) ([]string, error) {
	s.lists++
	return []string{"a"}, nil
}

func (s *countingOrphanSource) Devices(context.Context, string, []string) (map[string]LiveDevice, error) {
	s.lookups++
	return map[string]LiveDevice{}, nil
}

type orphanFake struct {
	live     map[string]map[string]LiveDevice
	failures map[string]bool
	calls    map[string]int
}

func (f *orphanFake) Tenants(context.Context) ([]string, error) { return []string{"bad", "good"}, nil }
func (f *orphanFake) Devices(ctx context.Context, tenant string, tokens []string) (map[string]LiveDevice, error) {
	actual, _ := core.TenantFromContext(ctx)
	if actual != tenant {
		return nil, errors.New("wrong tenant context")
	}
	f.calls[tenant]++
	if f.failures[tenant] {
		return nil, errors.New("lookup unavailable")
	}
	return f.live[tenant], nil
}

func TestOrphanSweepDeletesOldIdentitiesAndStampsCurrentOnes(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.PendingOwnership{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	base := time.Now().UTC().Add(-time.Hour)
	fake := &orphanFake{live: map[string]map[string]LiveDevice{}, failures: map[string]bool{"bad": true}, calls: map[string]int{}}
	for _, tenant := range []string{"bad", "good"} {
		ctx := core.WithTenant(context.Background(), tenant)
		fake.live[tenant] = map[string]LiveDevice{}
		for _, token := range []string{"missing", "mismatch", "older", "newer", "same", "equal"} {
			row := model.DeviceState{Model: gorm.Model{CreatedAt: base, UpdatedAt: base}, DeviceToken: token}
			switch token {
			case "mismatch":
				row.Incarnation = sql.NullInt64{Int64: 17, Valid: true}
			case "same":
				row.Incarnation = sql.NullInt64{Int64: 23, Valid: true}
			case "newer":
				row.CreatedAt = base.Add(2 * time.Minute)
			case "equal":
				row.CreatedAt = base.Add(time.Minute)
			}
			require.NoError(t, api.RDB.DB(ctx).Create(&row).Error)
			require.NoError(t, api.RDB.DB(ctx).Create(&model.LatestLocation{DeviceToken: token}).Error)
			if token != "missing" {
				fake.live[tenant][token] = LiveDevice{Token: token, ID: 23, CreatedAt: base.Add(time.Minute)}
			}
		}
	}
	sweep := &OrphanSweep{Api: api, Source: fake}
	require.ErrorIs(t, sweep.Sweep(context.Background()), core.ErrPassPartial)
	for _, tenant := range []string{"bad", "good"} {
		ctx := core.WithTenant(context.Background(), tenant)
		var rows []model.DeviceState
		require.NoError(t, api.RDB.DB(ctx).Unscoped().Order("device_token").Find(&rows).Error)
		if tenant == "bad" {
			require.Len(t, rows, 6)
			for _, row := range rows {
				if row.DeviceToken != "mismatch" && row.DeviceToken != "same" {
					require.False(t, row.Incarnation.Valid)
				}
			}
			var n int64
			require.NoError(t, api.RDB.DB(ctx).Model(&model.LatestLocation{}).Count(&n).Error)
			require.Equal(t, int64(6), n)
		} else {
			require.Len(t, rows, 3)
			require.Equal(t, []string{"equal", "newer", "same"}, []string{rows[0].DeviceToken, rows[1].DeviceToken, rows[2].DeviceToken})
			for _, row := range rows {
				require.Equal(t, sql.NullInt64{Int64: 23, Valid: true}, row.Incarnation)
			}
			var n int64
			require.NoError(t, api.RDB.DB(ctx).Model(&model.LatestLocation{}).Count(&n).Error)
			require.Equal(t, int64(3), n)
		}
	}
	require.Equal(t, 1, fake.calls["bad"])
	require.Equal(t, 1, fake.calls["good"])
}

func TestOrphanSweepMissingAnswerIsAnError(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.PendingOwnership{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "good")
	require.NoError(t, api.RDB.DB(ctx).Create(&model.DeviceState{DeviceToken: "truck-7"}).Error)
	fake := &orphanFake{live: map[string]map[string]LiveDevice{}, failures: map[string]bool{}, calls: map[string]int{}}
	d, st, err := (&OrphanSweep{Api: api, Source: fake}).sweepTenant(ctx, "good")
	require.Error(t, err)
	require.Zero(t, d)
	require.Zero(t, st)
	var row model.DeviceState
	require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
	require.False(t, row.Incarnation.Valid)
}

// v110DeviceDeletionSQL is SNAPSHOT v1.10.0 ApplyDeviceDeleted with the parent present
// (backend/services/device-state/model/deletion.go at tag v1.10.0): the parent and the
// three children that release knew of — not latest_measurement_texts. Never derive it
// from the live model code.
var v110DeviceDeletionSQL = []string{
	`DELETE FROM device_states WHERE device_token = ? AND tenant_id = ?`,
	`DELETE FROM latest_measurements WHERE device_token = ? AND tenant_id = ?`,
	`DELETE FROM latest_locations WHERE device_token = ? AND tenant_id = ?`,
	`DELETE FROM dropped_measurements WHERE device_token = ? AND tenant_id = ?`,
}

// During the rolling upgrade a new pod writes a device's long text (off-row, in the
// sibling), then a pod that predates the sibling handles the device's deletion. The sweep must find the sibling it left, although the
// device has no device_states row left to page.
func TestOrphanSweepRemovesTheSiblingAnOldPodsDeletionLeft(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.PendingOwnership{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "good")
	at := time.Now().UTC().Add(-time.Hour)
	text := strings.Repeat("long", 300)
	for _, token := range []string{"gone", "live"} {
		require.NoError(t, api.MergeProjectionBatch(ctx, []model.ProjectionUpdate{{Tenant: "good", DeviceToken: token, OccurredAt: at,
			Measurements: []model.LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: at}}}}))
	}
	siblings := func(token string) int64 {
		t.Helper()
		var n int64
		require.NoError(t, api.RDB.DB(ctx).Model(&model.LatestMeasurementText{}).Where("device_token = ?", token).Count(&n).Error)
		return n
	}
	require.EqualValues(t, 1, siblings("gone"))
	tx := db.Begin()
	for _, stmt := range v110DeviceDeletionSQL {
		require.NoError(t, tx.Exec(stmt, "gone", "good").Error, stmt)
	}
	require.NoError(t, tx.Commit().Error)
	require.EqualValues(t, 1, siblings("gone"), "the v1.10 deletion leaves the sibling")

	fake := &orphanFake{live: map[string]map[string]LiveDevice{"good": {"live": {Token: "live", ID: 23, CreatedAt: at.Add(-24 * time.Hour)}}},
		failures: map[string]bool{"bad": true}, calls: map[string]int{}}
	// "bad" has no device rows here, so its failing lookup is never asked.
	require.NoError(t, (&OrphanSweep{Api: api, Source: fake}).Sweep(context.Background()))
	require.Zero(t, siblings("gone"))
	require.EqualValues(t, 1, siblings("live"))
	rows, err := api.LatestMeasurementsByDeviceToken(ctx, "live")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, text, *rows[0].TextValue)
}

// A pending ownership fact whose device was deleted before it ever reported has no live view
// for the row pages to find; the sweep asks about it separately and deletes it when the device
// is gone or is another incarnation, and keeps the fact of a live device that has not reported.
func TestOrphanSweepDropsThePendingFactOfADeviceThatNeverReported(t *testing.T) {
	api, ctx := newPendingSweepApi(t)
	at := time.Now().UTC().Add(-time.Hour)
	for token, inc := range map[string]uint64{"gone": 5, "replaced": 5, "waiting": 23} {
		_, err := api.ApplyDeviceOwnership(ctx, token, []string{"customer:a"}, at, inc)
		require.NoError(t, err)
	}
	fake := &orphanFake{live: map[string]map[string]LiveDevice{"good": {
		"replaced": {Token: "replaced", ID: 9, CreatedAt: at},
		"waiting":  {Token: "waiting", ID: 23, CreatedAt: at},
	}}, failures: map[string]bool{"bad": true}, calls: map[string]int{}}
	sweep := &OrphanSweep{Api: api, Source: fake}
	require.NoError(t, sweep.Sweep(context.Background()))
	require.Equal(t, 1, fake.calls["good"])
	var left []model.PendingOwnership
	require.NoError(t, api.RDB.DB(ctx).Order("device_token").Find(&left).Error)
	tokens := make([]string, len(left))
	for i := range left {
		tokens[i] = left[i].DeviceToken
	}
	require.Equal(t, []string{"waiting"}, tokens)
	var states int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceState{}).Count(&states).Error)
	require.Zero(t, states)
}

// A pending fact for an incarnation that is not the device's (sequence IDs are not commit-ordered,
// so a deleted higher ID can follow the live lower one) sits beside the live view forever unless
// the sweep asks the authority about it too.
func TestOrphanSweepDropsAPendingFactBesideAnotherIncarnationsView(t *testing.T) {
	api, ctx := newPendingSweepApi(t)
	at := time.Now().UTC().Add(-time.Hour)
	row := model.DeviceState{Model: gorm.Model{CreatedAt: at, UpdatedAt: at}, DeviceToken: "d",
		Incarnation: sql.NullInt64{Int64: 17, Valid: true}}
	require.NoError(t, api.RDB.DB(ctx).Create(&row).Error)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:a"}, at, 23)
	require.NoError(t, err)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.PendingOwnership{}).Count(&n).Error)
	require.EqualValues(t, 1, n, "the fact waits beside incarnation 17's view")
	fake := &orphanFake{live: map[string]map[string]LiveDevice{"good": {"d": {Token: "d", ID: 17, CreatedAt: at}}},
		failures: map[string]bool{}, calls: map[string]int{}}
	require.NoError(t, (&OrphanSweep{Api: api, Source: fake}).Sweep(context.Background()))
	require.NoError(t, api.RDB.DB(ctx).Model(&model.PendingOwnership{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceState{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
}

// With affinity on, a pending fact belongs to its device's bucket: a pod that does not own the
// bucket leaves the fact to the owner and finishes its pass, and the owner deletes it inside
// its fenced transaction.
func TestOrphanSweepDropsAPendingFactOnlyThroughTheBucketOwner(t *testing.T) {
	api, ctx := newPendingSweepApi(t)
	for _, token := range []string{"mine", "theirs"} {
		_, err := api.ApplyDeviceOwnership(ctx, token, []string{"customer:a"}, time.Now().UTC(), 5)
		require.NoError(t, err)
	}
	api.SetAffinityMutation(func(ctx context.Context, device string, run func(*gorm.DB) error) error {
		if device != "mine" {
			return model.ErrAffinityBucketUnowned
		}
		return api.RDB.DB(ctx).Transaction(run)
	})
	fake := &orphanFake{live: map[string]map[string]LiveDevice{"good": {}}, calls: map[string]int{}}
	require.NoError(t, (&OrphanSweep{Api: api, Source: fake}).Sweep(context.Background()))
	var left []string
	require.NoError(t, api.RDB.DB(ctx).Model(&model.PendingOwnership{}).Pluck("device_token", &left).Error)
	require.Equal(t, []string{"theirs"}, left)
}

func newPendingSweepApi(t *testing.T) (*model.Api, context.Context) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.PendingOwnership{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "good")
	return api, ctx
}

// lookupHook answers as orphanFake does, after running during: what another pod commits
// between the sweep's scan and its answer.
type lookupHook struct {
	orphanFake
	during func()
}

func (h *lookupHook) Devices(ctx context.Context, tenant string, tokens []string) (map[string]LiveDevice, error) {
	h.during()
	return h.orphanFake.Devices(ctx, tenant, tokens)
}

// The sweep deletes a fact only as it scanned it: one a later fact replaced while the authority
// was being asked is left, and the next pass asks about it again.
func TestOrphanSweepKeepsAFactReplacedDuringItsLookup(t *testing.T) {
	api, ctx := newPendingSweepApi(t)
	at := time.Now().UTC().Add(-time.Hour)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:a"}, at, 5)
	require.NoError(t, err)
	source := &lookupHook{orphanFake: orphanFake{live: map[string]map[string]LiveDevice{"good": {}}, calls: map[string]int{}}}
	source.during = func() {
		_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:b"}, at.Add(time.Minute), 5)
		require.NoError(t, err)
	}
	sweep := &OrphanSweep{Api: api, Source: source}
	require.NoError(t, sweep.Sweep(context.Background()))
	var left []model.PendingOwnership
	require.NoError(t, api.RDB.DB(ctx).Find(&left).Error)
	require.Len(t, left, 1)
	require.Equal(t, rdb.Anchors{"customer:b"}, left[0].ScopeAnchors)

	source.during = func() {}
	require.NoError(t, sweep.Sweep(context.Background()))
	require.NoError(t, api.RDB.DB(ctx).Find(&left).Error)
	require.Empty(t, left)
}

// A live view a writer of the previous release created never took over its pending fact. The
// sweep hands it over, with no help from the authority's own owners (the source gives none).
func TestOrphanSweepSettlesAPendingFactBesideItsLiveView(t *testing.T) {
	api, ctx := newPendingSweepApi(t)
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Create(&model.DeviceState{Model: gorm.Model{CreatedAt: at, UpdatedAt: at}, DeviceToken: "d",
		Incarnation: sql.NullInt64{Int64: 23, Valid: true}, ScopeAnchors: rdb.Anchors{"customer:old"},
		ScopeAnchorsAt: sql.NullTime{Time: at, Valid: true}}).Error)
	source := &orphanFake{live: map[string]map[string]LiveDevice{"good": {"d": {Token: "d", ID: 23, CreatedAt: at}}}, calls: map[string]int{}}
	require.NoError(t, (&OrphanSweep{Api: api, Source: source}).Sweep(context.Background()))
	var row model.DeviceState
	require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
	require.Equal(t, rdb.Anchors{"customer:new"}, row.ScopeAnchors)
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.PendingOwnership{}).Count(&n).Error)
	require.Zero(t, n)
}

// A fact can arrive after its device's deletion and is kept again. It never reaches the device
// that takes the token next, whichever way their numbers compare, and the sweep removes it.
func TestAFactStagedAfterItsDevicesDeletionNeverReachesTheNextDevice(t *testing.T) {
	for _, next := range []uint64{3, 9} {
		api, ctx := newPendingSweepApi(t)
		at := time.Now().UTC().Add(-time.Hour)
		_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:deleted"}, at, 5)
		require.NoError(t, err)
		_, err = api.ApplyDeviceDeleted(ctx, "d", 5, at)
		require.NoError(t, err)
		pending := func() (n int64) {
			require.NoError(t, api.RDB.DB(ctx).Model(&model.PendingOwnership{}).Count(&n).Error)
			return n
		}
		require.Zero(t, pending())
		_, err = api.ApplyDeviceOwnership(ctx, "d", []string{"customer:deleted"}, at, 5)
		require.NoError(t, err)
		require.EqualValues(t, 1, pending(), "the late fact is kept again")

		owners := func() rdb.Anchors {
			var row model.DeviceState
			require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
			return row.ScopeAnchors
		}
		// The next device's report was received before the late fact's own time.
		u := raceUpdate("d", next, at.Add(-time.Minute), 1)
		u.Tenant = "good"
		u.Identity.Owners = model.Owners{Anchors: []string{"customer:live"}, At: at.Add(-time.Minute)}
		require.NoError(t, api.MergeProjectionBatch(ctx, []model.ProjectionUpdate{u}))
		require.Equal(t, rdb.Anchors{"customer:live"}, owners())
		source := &orphanFake{live: map[string]map[string]LiveDevice{"good": {"d": {Token: "d", ID: int64(next), CreatedAt: at}}}, calls: map[string]int{}}
		require.NoError(t, (&OrphanSweep{Api: api, Source: source}).Sweep(context.Background()))
		require.Equal(t, rdb.Anchors{"customer:live"}, owners())
		require.Zero(t, pending())
	}
}
