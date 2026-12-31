// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"crypto/sha256"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetfile"
	"github.com/devicechain-io/dc-event-management/internal/parquetmanifest"
	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type localStore struct {
	files     map[string][]byte
	fail      error
	interrupt bool
	latest    string
}

func (s *localStore) Get(_ context.Context, key string, _ int64) ([]byte, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	data, ok := s.files[key]
	if !ok {
		return nil, parquetstore.ErrNotFound
	}
	if s.interrupt && len(s.files) > 0 && key == s.latest {
		s.interrupt = false
		return nil, parquetstore.ErrUnreachable
	}
	return data, nil
}

func (s *localStore) PutNew(_ context.Context, key string, data []byte, _ [32]byte) (parquetstore.Outcome, error) {
	if _, exists := s.files[key]; exists {
		return parquetstore.Exists, parquetstore.ErrExists
	}
	s.files[key] = data
	s.latest = key
	return parquetstore.Stored, nil
}

func fixture(t *testing.T) *Worker {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Migrator().CreateTable(&rdb.PurgedTenant{}))
	require.NoError(t, db.AutoMigrate(&model.ParquetExport{}, &model.ParquetMarker{}))
	require.NoError(t, model.NewParquetRunsSchema().Migrate(db))
	require.NoError(t, model.NewParquetPartsSchema().Migrate(db))
	require.NoError(t, model.NewParquetGapsSchema().Migrate(db))
	require.NoError(t, model.NewParquetDestinationSchema().Migrate(db))
	require.NoError(t, model.NewParquetLifecycleSchema().Migrate(db))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:octets", func(tx *gorm.DB) {
		for i, col := range tx.Statement.Selects {
			tx.Statement.Selects[i] = strings.ReplaceAll(col, "octet_length", "length")
		}
	}))
	require.NoError(t, db.Exec(`CREATE TABLE measurement_events (tenant_id text, occurred_time datetime,
		payload_id blob, event_id blob, event_type integer, device_token text, name text, value text,
		text_value text, classifier integer, unit text, data_type text, batch_id integer)`).Error)
	require.NoError(t, db.Exec("ATTACH DATABASE ':memory:' AS timescaledb_information").Error)
	require.NoError(t, db.Exec("CREATE TABLE timescaledb_information.chunks (range_start datetime, range_end datetime, hypertable_schema text, hypertable_name text)").Error)
	require.NoError(t, db.Exec("INSERT INTO timescaledb_information.chunks VALUES (?, ?, 'event-management', 'measurement_events')", day, day.Add(48*time.Hour)).Error)
	return seed(t, model.NewApi(&rdb.RdbManager{Database: db}))
}

var day = time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

func seed(t *testing.T, api *model.Api) *Worker {
	t.Helper()
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	token := strings.Repeat("a", 32)
	require.NoError(t, db.Create(&model.ParquetExport{TenantId: "t", Enabled: true, Token: token, Revision: 1,
		Generation: 1, Delivery: model.ParquetActive}).Error)
	require.NoError(t, db.Create(&model.ParquetJob{TenantId: "t", ExportID: token, Revision: 1,
		Schedule: model.ParquetHourly, NextCycle: day, DestinationID: "dest"}).Error)
	require.NoError(t, db.Create(&model.ParquetDestination{TenantId: "t", DestinationID: "dest", Generation: 1}).Error)
	end := day.Add(24 * time.Hour)
	require.NoError(t, db.Create(&model.ParquetMarker{TenantId: "t", ExportID: token, BatchID: 1, Earliest: day, Latest: end, Count: 2}).Error)
	for i, at := range []time.Time{day, end} {
		id := append(make([]byte, 31), byte(i+1))
		require.NoError(t, db.Exec(`INSERT INTO measurement_events
			(tenant_id, occurred_time, payload_id, event_id, event_type, device_token, name, batch_id)
			VALUES ('t', ?, ?, ?, 1, 'd', 'x', 1)`, at, id, id).Error)
	}
	api.ParquetExportEnabled = true
	return &Worker{api: api, pod: NewPod(func() bool { return false }), store: &localStore{files: make(map[string][]byte)}}
}

func published(t *testing.T, w *Worker, files int, rows, missing int64) {
	t.Helper()
	require.NoError(t, w.RunOnce(t.Context()))
	var run model.ParquetRun
	db := w.api.RDB.DB(core.WithTenant(t.Context(), "t"))
	require.NoError(t, db.Take(&run).Error)
	require.Equal(t, model.ParquetRunPublished, run.State)
	var p model.ParquetProgress
	require.NoError(t, db.Take(&p).Error)
	root, err := parquetmanifest.Decode(w.store.(*localStore).files[run.ExportID+"/"+p.RootKey], nil)
	require.NoError(t, err)
	require.Len(t, root.Files, files)
	require.EqualValues(t, rows, root.New)
	require.EqualValues(t, missing, root.Missing)
}

func TestWorkerTwoDays(t *testing.T) { published(t, fixture(t), 2, 2, 0) }

func TestWorkerUnreachable(t *testing.T) {
	w := fixture(t)
	w.store.(*localStore).fail = parquetstore.ErrUnreachable
	require.Error(t, w.RunOnce(t.Context()))
	var run model.ParquetRun
	db := w.api.RDB.DB(core.WithTenant(t.Context(), "t"))
	require.NoError(t, db.Take(&run).Error)
	require.Equal(t, model.ParquetRunActive, run.State)
	require.Equal(t, "TRANSIENT", run.ErrorClass)
	require.NotNil(t, run.NextRetry)
	require.True(t, run.NextRetry.After(time.Now()))
	require.NoError(t, w.RunOnce(t.Context()))
	var again model.ParquetRun
	require.NoError(t, db.Take(&again).Error)
	require.Equal(t, run.Epoch, again.Epoch)
}

func TestWorkerFrozenRange(t *testing.T) {
	w := fixture(t)
	db := w.api.RDB.DB(core.WithTenant(t.Context(), "t"))
	// A successor must exclude the later reading at the same timestamp.
	require.NoError(t, db.Model(&model.ParquetMarker{}).Where("batch_id = 1").Update("count", 3).Error)
	id := append(make([]byte, 31), 3)
	require.NoError(t, db.Exec("INSERT INTO measurement_events VALUES ('t', ?, ?, ?, 1, 'd', 'x', NULL, NULL, NULL, NULL, NULL, 1)", day, id, id).Error)
	c := model.ParquetClaims{DB: db}
	pin, err := c.Claim("former")
	require.NoError(t, err)
	require.NotNil(t, pin)
	var marker model.ParquetMarker
	require.NoError(t, db.Take(&marker).Error)
	windows, err := model.PlanWindows([]model.ParquetMarker{marker}, []model.ChunkRange{{Start: day, End: day.Add(time.Hour)}})
	require.NoError(t, err)
	rows, err := w.api.ReadMeasurementPage(db.Statement.Context, windows[0], nil, 1, 1024)
	require.NoError(t, err)
	part, err := parquetfile.EncodePart(func(yield func([]model.ParquetMeasurement, error) bool) { yield(rows, nil) })
	require.NoError(t, err)
	frozen, err := c.FreezePart(*pin, model.PartInput{Window: windows[0].ChunkRange, First: part.First, Last: part.Last,
		EncoderVersion: "1", Length: int64(len(part.Data)), Digest: sha256.Sum256(part.Data), Counts: map[int64]int64{1: 1}})
	require.NoError(t, err)
	require.NoError(t, db.Model(pin).Update("lease_until", day).Error)
	published(t, w, 3, 3, 0)
	require.Equal(t, part.Data, w.store.(*localStore).files[pin.ExportID+"/"+frozen.ObjectKey])
}

func TestWorkerTakeover(t *testing.T) {
	w := fixture(t)
	db := w.api.RDB.DB(core.WithTenant(t.Context(), "t"))
	store := w.store.(*localStore)
	store.fail = parquetstore.ErrUnreachable
	require.Error(t, w.RunOnce(t.Context()))
	var part model.ParquetPart
	require.NoError(t, db.Take(&part).Error)
	require.Equal(t, "FROZEN", part.State)
	require.NoError(t, db.Model(&model.ParquetRun{}).Where("run_id = ?", part.RunID).Update("next_retry", day).Error)
	store.fail = nil
	require.NoError(t, db.Where("tenant_id = ? AND occurred_time = ?", "t", day).Delete(&model.MeasurementEvent{}).Error)
	published(t, w, 1, 1, 1)
	require.NoError(t, db.Take(&part).Error)
	require.Equal(t, "ABANDONED", part.State)
}

func TestWorkerLostCommitReplies(t *testing.T) {
	w := fixture(t)
	store := w.store.(*localStore)
	db := w.api.RDB.DB(core.WithTenant(t.Context(), "t"))
	for n := 1; n <= 3; n++ {
		// Lose the readback after each successful PUT. Each new owner must
		// verify its predecessor's key before considering any new intent.
		store.latest = ""
		store.interrupt = true
		require.Error(t, w.RunOnce(t.Context()))
		require.Len(t, store.files, n)
		require.NoError(t, db.Model(&model.ParquetRun{}).Where("tenant_id = ?", "t").Update("next_retry", day).Error)
	}
	published(t, w, 2, 2, 0)
	require.Len(t, store.files, 3)
}

// A large export needs many turns. The end of one is not a failure.
func TestWorkerYield(t *testing.T) {
	w := fixture(t)
	calls := 0
	w.pod = NewPod(func() bool { calls++; return calls == 12 })
	require.NoError(t, w.RunOnce(t.Context()))
	require.Equal(t, 12, calls)
	var run model.ParquetRun
	require.NoError(t, w.api.RDB.DB(core.WithTenant(t.Context(), "t")).Take(&run).Error)
	require.Equal(t, model.ParquetRunActive, run.State)
	require.Empty(t, run.ErrorClass)
	require.Nil(t, run.NextRetry)
	published(t, w, 2, 2, 0)
}

func TestWorkerConflict(t *testing.T) {
	w := fixture(t)
	store := w.store.(*localStore)
	store.fail = parquetstore.ErrTooLarge
	require.ErrorIs(t, w.RunOnce(t.Context()), ErrHold)
	var run model.ParquetRun
	require.NoError(t, w.api.RDB.DB(core.WithTenant(t.Context(), "t")).Take(&run).Error)
	require.Equal(t, model.ParquetRunHold, run.State)
	require.Nil(t, run.NextRetry)
}

func TestWorkerDisabled(t *testing.T) {
	require.Nil(t, NewWorker(&core.Microservice{FunctionalArea: "event-management"}, &model.Api{}, nil, nil, nil))
}

func TestWorkerStopJoins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		started := make(chan struct{})
		w := NewWorker(&core.Microservice{FunctionalArea: "event-management"}, &model.Api{RDB: &rdb.RdbManager{Database: sqlitetest.OpenMemory(t, nil)}, ParquetExportEnabled: true}, nil, nil, nil)
		w.pod = NewPod(func() bool {
			close(started)
			<-release
			return true
		})
		require.NoError(t, w.Initialize(t.Context()))
		require.NoError(t, w.Start(t.Context()))
		<-started
		done := make(chan struct{})
		go func() {
			w.StopAndJoin(t.Context())
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Error("stop returned during a turn")
		default:
		}
		close(release)
		<-done
	})
}
