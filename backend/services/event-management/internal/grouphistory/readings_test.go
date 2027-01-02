// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package grouphistory

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func readingStore(t *testing.T) *rdb.RdbManager {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &model.EntityDeletionWatermark{}, &model.DeviceTokenHolder{}))
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX holder_key ON device_token_holders (tenant_id, device_token)").Error)
	require.NoError(t, db.Exec(`CREATE TABLE events (
		tenant_id text, event_id blob, device_token text, device_incarnation bigint,
		occurred_time datetime, event_type integer, processed_time datetime)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE measurement_events (
		tenant_id text, event_id blob, device_token text, payload_id blob, occurred_time datetime,
		event_type integer, name text, unit text, data_type text, value real, text_value text)`).Error)
	return &rdb.RdbManager{Database: db}
}

func historyGrid() fleetseries.Grid {
	// Thursday midnight is a default weekly chunk boundary.
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return fleetseries.Grid{From: at, To: at.Add(5 * time.Minute), Interval: 5 * time.Minute,
		MaxAge: 10 * time.Minute, Name: "power", Unit: "kW"}
}

func parent(t *testing.T, db *gorm.DB, tenant, token string, id byte, incarnation int64) {
	t.Helper()
	at := historyGrid().To.Add(14 * 24 * time.Hour)
	require.NoError(t, db.Exec(`INSERT INTO events
		(tenant_id, device_token, event_id, device_incarnation, occurred_time, event_type, processed_time)
		VALUES (?, ?, ?, ?, ?, 1, ?)`, tenant, token, []byte{id}, incarnation, at, at).Error)
}

func payload(t *testing.T, db *gorm.DB, tenant, token string, event, id byte, at time.Time, value any) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO measurement_events
		(tenant_id, device_token, event_id, payload_id, occurred_time, event_type, name, unit, data_type, value)
		VALUES (?, ?, ?, ?, ?, 1, 'power', 'kW', 'DOUBLE', ?)`, tenant, token, []byte{event}, []byte{id}, at, value).Error)
}

func deletion(t *testing.T, manager *rdb.RdbManager, tenant, token string, at time.Time) {
	t.Helper()
	ctx := core.WithTenant(t.Context(), tenant)
	require.NoError(t, manager.DB(ctx).Create(&model.EntityDeletionWatermark{
		EntityType: "device", EntityToken: token, DeletedTime: at,
	}).Error)
}

func reuseMeter(t *testing.T, manager *rdb.RdbManager) {
	t.Helper()
	at := historyGrid().From
	deletion(t, manager, "sample", "meter", at)
	require.NoError(t, model.NewApi(manager).RecordDeviceTokenHeld(core.WithTenant(t.Context(), "sample"), "meter", at))
}

func TestReadingsTenantJoin(t *testing.T) {
	checkTenantJoin(t, readingStore(t))
}

func checkTenantJoin(t *testing.T, manager *rdb.RdbManager) {
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	g := historyGrid()
	reuseMeter(t, manager)
	// The other tenant can prove an orphan in ours if the parent join
	// loses tenant equality. Its own measurement must also stay out.
	parent(t, db, "other", "meter", 1, 7)
	payload(t, db, "sample", "meter", 1, 1, g.To, 80)
	payload(t, db, "other", "meter", 1, 2, g.To, 90)
	parent(t, db, "sample", "meter", 2, 7)
	payload(t, db, "sample", "meter", 2, 3, g.To, 10)
	payload(t, db, "other", "meter", 2, 4, g.To, 99)
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, g)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, []byte{3}, got[0].PayloadID)
}

func TestReadingsRecreatedDevice(t *testing.T) {
	checkRecreatedDevice(t, readingStore(t))
}

func checkRecreatedDevice(t *testing.T, manager *rdb.RdbManager) {
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	g := historyGrid()
	reuseMeter(t, manager)
	// Live writes carry zero. Reject conflicting replay IDs on the same probe.
	for i, id := range []int64{0, 6, 7, 8} {
		parent(t, db, "sample", "meter", byte(i), id)
		payload(t, db, "sample", "meter", byte(i), byte(i), g.To, i)
	}
	parent(t, db, "sample", "other-device", 4, 7)
	payload(t, db, "sample", "meter", 4, 4, g.To, 4)
	payload(t, db, "sample", "meter", 5, 5, g.To, 5) // expired parent
	payload(t, db, "sample", "idle", 6, 6, g.To, 6)  // no bound
	// The same parent again, in another chunk.
	require.NoError(t, db.Exec(`INSERT INTO events
		(tenant_id, device_token, event_id, device_incarnation, occurred_time, event_type, processed_time)
		VALUES ('sample', 'meter', ?, 0, ?, 1, ?)`, []byte{0}, g.To.Add(28*24*time.Hour), g.To.Add(28*24*time.Hour)).Error)
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7, "idle": 8}, g)
	require.NoError(t, err)
	var ids []byte
	for _, row := range got {
		ids = append(ids, row.PayloadID[0])
	}
	require.ElementsMatch(t, []byte{0, 2, 6}, ids)
}

func TestReadingsStoredReceipt(t *testing.T) {
	manager := readingStore(t)
	db := manager.Database
	g := historyGrid()
	reuseMeter(t, manager)
	for i, offset := range []time.Duration{-time.Minute, 0, time.Minute} {
		occurred := g.From.Add(-offset)
		require.NoError(t, db.Exec(`INSERT INTO events
			(tenant_id, device_token, event_id, device_incarnation, occurred_time, processed_time)
			VALUES ('sample', 'meter', ?, 0, ?, ?)`, []byte{byte(i)}, occurred, g.From.Add(offset)).Error)
		payload(t, db, "sample", "meter", byte(i), byte(i), occurred, i)
	}
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, g)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.ElementsMatch(t, []byte{1, 2}, []byte{got[0].PayloadID[0], got[1].PayloadID[0]})
}

// A device that reports late can date the parent before or after the readings
// it carries, so both sides of the scan's first moment have to be looked at.
func TestReadingsParentOutsideTheScan(t *testing.T) {
	manager := readingStore(t)
	db := manager.Database
	g := historyGrid()
	reuseMeter(t, manager)
	for i, at := range []time.Time{g.From.Add(-48 * time.Hour), g.To, g.To.Add(48 * time.Hour)} {
		require.NoError(t, db.Exec(`INSERT INTO events
			(tenant_id, device_token, event_id, device_incarnation, occurred_time, processed_time)
			VALUES ('sample', 'meter', ?, 7, ?, ?)`, []byte{byte(i)}, at, g.To).Error)
		payload(t, db, "sample", "meter", byte(i), byte(i), g.To.Add(-time.Duration(i)*time.Second), i)
		payload(t, db, "sample", "meter", byte(i), byte(i+10), g.To.Add(-time.Duration(i)*time.Minute), i)
	}
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, g)
	require.NoError(t, err)
	var ids []byte
	for _, row := range got {
		ids = append(ids, row.PayloadID[0])
	}
	require.ElementsMatch(t, []byte{0, 1, 2, 10, 11, 12}, ids)
}

func TestReadingsLiveRosterWithoutCurrentHolder(t *testing.T) {
	manager := readingStore(t)
	db := manager.Database
	g := historyGrid()
	// The meter's holder still describes the second device when it too is
	// deleted. The idle token's holder update never arrived.
	reuseMeter(t, manager)
	ctx := core.WithTenant(t.Context(), "sample")
	require.NoError(t, manager.DB(ctx).Model(&model.EntityDeletionWatermark{}).
		Where("entity_token = ?", "meter").Update("deleted_time", g.To).Error)
	deletion(t, manager, "sample", "idle", g.To)
	for i, token := range []string{"meter", "idle"} {
		// A live write has incarnation zero, so only receipt time excludes it.
		require.NoError(t, db.Exec(`INSERT INTO events
			(tenant_id, device_token, event_id, device_incarnation, occurred_time, processed_time)
			VALUES ('sample', ?, ?, 0, ?, ?)`, token, []byte{byte(i)}, g.To, g.To.Add(-time.Minute)).Error)
		payload(t, db, "sample", token, byte(i), byte(i), g.To, 10)
	}
	parent(t, db, "sample", "meter", 3, 0)
	payload(t, db, "sample", "meter", 3, 3, g.To, 20)
	lookups := rdbtest.NewStatementCounter("device_token_holders")
	manager.Database = db.Session(&gorm.Session{Logger: lookups})
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7, "idle": 8}, g)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, []byte{3}, got[0].PayloadID)
	_, holders := lookups.Counts()
	require.Zero(t, holders)
}

func TestReadingsBoundLookupFailure(t *testing.T) {
	manager := readingStore(t)
	reuseMeter(t, manager)
	payload(t, manager.Database, "sample", "meter", 1, 1, historyGrid().To, 10)
	require.NoError(t, manager.Database.Exec("DROP TABLE entity_deletion_watermarks").Error)
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, historyGrid())
	require.Error(t, err)
	require.Nil(t, got)
}

func TestHistoryRetentionMargin(t *testing.T) {
	service := &Service{RetentionDays: 1}
	grid := historyGrid()
	// The lookback starts five minutes before From. At the boundary the
	// entire scan still has the request budget plus one minute left.
	oldest := grid.From.Add(-5 * time.Minute)
	now := oldest.Add(24*time.Hour - budget - time.Minute)
	require.NoError(t, service.checkWindow(grid, now))
	require.Error(t, service.checkWindow(grid, now.Add(time.Microsecond)))
	service.RetentionDays = 2
	require.NoError(t, service.checkWindow(grid, now.Add(time.Microsecond)))
}

func TestReadingsExpiryAndTies(t *testing.T) {
	checkHistoryGrid(t, readingStore(t))
}

func checkHistoryGrid(t *testing.T, manager *rdb.RdbManager) {
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	g := historyGrid()
	start := g.To.Add(-g.MaxAge)
	payload(t, db, "sample", "left", 1, 1, start.Add(-time.Microsecond), 99)
	payload(t, db, "sample", "left", 1, 2, start, 12)
	payload(t, db, "sample", "right", 2, 3, start.Add(time.Microsecond), 5)
	payload(t, db, "sample", "right", 2, 5, g.To, 7.5)
	payload(t, db, "sample", "right", 2, 4, g.To, 6)
	payload(t, db, "sample", "right", 2, 7, g.To.Add(time.Microsecond), 99)
	payload(t, db, "sample", "right", 2, 8, g.To, 99)
	require.NoError(t, db.Exec("UPDATE measurement_events SET name = 'other' WHERE payload_id = ?", []byte{8}).Error)

	got, err := Readings(viewer(t), manager, map[string]uint64{"left": 7, "right": 8}, g)
	require.NoError(t, err)
	require.Len(t, got, 4)
	want := map[byte]float64{2: 12, 3: 5, 4: 6, 5: 7.5}
	for _, r := range got {
		require.Equal(t, want[r.PayloadID[0]], *r.Value)
		delete(want, r.PayloadID[0])
	}
	require.Empty(t, want)
	points, err := fleetseries.Calculate([]uint64{7, 8}, got, g)
	require.NoError(t, err)
	require.Equal(t, 1, points[0].Stale)
	require.Equal(t, 1, points[0].Count)
	require.Equal(t, 7.5, points[0].Stats.Sum)
}

func TestReadingsIncompatibleValues(t *testing.T) {
	manager := readingStore(t)
	db := manager.Database
	g := historyGrid()
	parent(t, db, "sample", "meter", 1, 7)
	payload(t, db, "sample", "meter", 1, 1, g.To, 5)
	for _, update := range []string{"text_value = 'five'", "value = NULL", "unit = NULL", "data_type = NULL"} {
		require.NoError(t, db.Exec("UPDATE measurement_events SET "+update).Error)
		got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, g)
		require.NoError(t, err)
		require.Len(t, got, 1)
		_, err = fleetseries.Calculate([]uint64{7}, got, g)
		require.Error(t, err, update)
		require.NoError(t, db.Exec("UPDATE measurement_events SET value = 5, text_value = NULL, unit = ?, data_type = 'DOUBLE'", g.Unit).Error)
	}
}

func TestReadingsCandidateLimit(t *testing.T) {
	manager := readingStore(t)
	db := manager.Database
	g := historyGrid()
	reuseMeter(t, manager)
	// Even orphaned rows count. Only one row in this scan is verifiable.
	parent(t, db, "sample", "meter", 1, 7)
	payload(t, db, "sample", "meter", 1, 1, g.To, 5)
	require.NoError(t, db.Exec(`WITH RECURSIVE n(i) AS (VALUES (1) UNION ALL SELECT i+1 FROM n WHERE i < ?)
		INSERT INTO measurement_events (tenant_id, device_token, event_id, payload_id, occurred_time, name)
		SELECT 'sample', 'meter', x'02', CAST(i AS blob), ?, 'power' FROM n`, fleetseries.MaxReadings, g.To).Error)
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, g)
	refusal, ok := limit.As(err)
	require.True(t, ok, "expected candidate refusal, got %v", err)
	require.Equal(t, fleetseries.MaxReadings+1, refusal.Got)
	require.Nil(t, got)
}

func TestReadingsRefuseBeforeScan(t *testing.T) {
	manager := readingStore(t)
	ctx := viewer(t)
	members := map[string]uint64{"meter": 7}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := Readings(cancelled, manager, members, historyGrid())
	require.ErrorIs(t, err, context.Canceled)
	_, err = Readings(t.Context(), manager, members, historyGrid())
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
	for _, invalid := range []context.Context{core.WithSystemContext(ctx), core.WithTenant(ctx, "other")} {
		_, err := Readings(invalid, manager, members, historyGrid())
		require.ErrorIs(t, err, auth.ErrForbidden)
	}
	for _, roster := range []map[string]uint64{nil, {"meter": 0}, {"meter": 1, "second": 1}} {
		_, err := Readings(ctx, manager, roster, historyGrid())
		require.ErrorIs(t, err, ErrUnverified)
	}
}
