// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql/driver"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// sqlmock's default converter rejects pgx's typed column arrays.
type captureConverter struct{}

func (captureConverter) ConvertValue(v any) (driver.Value, error) {
	if _, ok := v.(sqlmock.Argument); ok {
		return v, nil
	}
	return fmt.Sprint(v), nil
}

func captureDB(t *testing.T) (*Api, sqlmock.Sqlmock) {
	t.Helper()
	pool, mock, err := sqlmock.New(sqlmock.ValueConverterOption(captureConverter{}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		DisableAutomaticPing: true,
		NamingStrategy:       schema.NamingStrategy{TablePrefix: "event-management."},
	})
	require.NoError(t, err)
	api := NewApi(&rdb.RdbManager{Database: db})
	api.ParquetExportEnabled = true
	return api, mock
}

func captureRow() *MeasurementEvent {
	return &MeasurementEvent{EventId: []byte{1}, PayloadId: []byte{2}, OccurredTime: time.Unix(100, 0)}
}

func TestParquetOffStatements(t *testing.T) {
	api, mock := captureDB(t)
	api.ParquetExportEnabled = false
	ctx := core.WithTenant(t.Context(), "alpha")
	db := api.RDB.DB(ctx)
	var statements []string
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:sql", func(q *gorm.DB) {
		statements = append(statements, q.Statement.SQL.String())
	}))
	write := func() {
		mock.ExpectBegin()
		mock.ExpectExec("INSERT INTO .*measurement_events").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			return api.CreateEventRows(ctx, tx, &EventRows{Measurements: []*MeasurementEvent{captureRow()}})
		}))
	}
	write()
	original := statements
	statements = nil
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO .*measurement_events").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	_, err := measurementColumns.Insert(db, []*MeasurementEvent{captureRow()})
	require.NoError(t, err)
	require.Len(t, original, 1)
	require.Equal(t, statements, original)
	require.NoError(t, mock.ExpectationsWereMet())
}

func expectExportLock(mock sqlmock.Sqlmock) {
	mock.ExpectExec("pg_advisory_xact_lock_shared").WithArgs([]int64{exportLockKey("alpha")}).WillReturnResult(sqlmock.NewResult(0, 1))
}

func TestParquetLockBeforeEnrollment(t *testing.T) {
	api, mock := captureDB(t)
	ctx := core.WithTenant(t.Context(), "alpha")
	mock.ExpectBegin()
	expectExportLock(mock)
	mock.ExpectQuery("FROM .*parquet_exports .*INSERT INTO .*measurement_events").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()
	require.NoError(t, api.CreateEventRows(ctx, api.RDB.DB(ctx), &EventRows{Measurements: []*MeasurementEvent{captureRow()}}))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestParquetDerivedCount(t *testing.T) {
	api, mock := captureDB(t)
	ctx := core.WithTenant(t.Context(), "alpha")
	mock.ExpectBegin()
	expectExportLock(mock)
	mock.ExpectQuery("export_batch_seq.*measurement_events.*parquet_markers").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectCommit()
	n, err := InsertDerivedMeasurementRows(api.RDB.DB(ctx), []*MeasurementEvent{captureRow()}, api.ParquetExportEnabled)
	require.NoError(t, err)
	require.Zero(t, n)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestParquetReturningCount(t *testing.T) {
	api, mock := captureDB(t)
	ctx := core.WithTenant(t.Context(), "alpha")
	mock.ExpectBegin()
	expectExportLock(mock)
	mock.ExpectQuery("DO NOTHING RETURNING tenant_id, batch_id, occurred_time" +
		`.*min\(occurred_time\), max\(occurred_time\), count\(\*\) FROM fresh`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()
	n, err := InsertDerivedMeasurementRows(api.RDB.DB(ctx), []*MeasurementEvent{captureRow(), captureRow()}, true)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestParquetAtomicRollback(t *testing.T) {
	api, mock := captureDB(t)
	ctx := core.WithTenant(t.Context(), "alpha")
	mock.ExpectBegin()
	expectExportLock(mock)
	mock.ExpectExec("SAVEPOINT").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("fresh AS .*INSERT INTO .*measurement_events.*RETURNING .*INSERT INTO .*parquet_markers.*FROM fresh").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec("ROLLBACK TO").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		tx, err := LockParquetTenants(tx, []string{"alpha"})
		require.NoError(t, err)
		require.NoError(t, tx.SavePoint("attempt").Error)
		err = api.CreateEventRows(rdb.WithPlainInsert(ctx), tx, &EventRows{Measurements: []*MeasurementEvent{captureRow()}})
		require.NoError(t, err)
		return tx.RollbackTo("attempt").Error
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestParquetTenantBinding(t *testing.T) {
	api, mock := captureDB(t)
	mock.ExpectBegin()
	mock.ExpectExec("pg_advisory_xact_lock_shared.*ORDER BY").WithArgs([]int64{exportLockKey("beta"), exportLockKey("alpha")}).
		WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, api.PersistInTx(t.Context(), func(tx *gorm.DB) error {
		tx, err := LockParquetTenants(tx, []string{"beta", "alpha", "beta"})
		require.NoError(t, err)
		for _, tenant := range []string{"beta", "alpha"} {
			ctx := core.WithTenant(t.Context(), tenant)
			mock.ExpectQuery(`WHERE tenant_id = \$1 AND enabled.*SELECT \$1::text, .*SELECT batch_id FROM batch.*JOIN batch USING \(tenant_id, batch_id\)`).
				WithArgs(tenant, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
					sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
			require.NoError(t, api.CreateEventRows(ctx, tx, &EventRows{Measurements: []*MeasurementEvent{captureRow()}}))
		}
		mock.ExpectCommit()
		return nil
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}
