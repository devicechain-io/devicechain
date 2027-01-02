// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"strings"
	"testing"
	"time"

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
	for range 2 {
		require.NoError(t, model.NewParquetReplaySchema().Migrate(db))
	}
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
