// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// pgx binds the column arrays directly. sqlmock's default converter rejects them.
type arrayBinder struct{}

func (arrayBinder) ConvertValue(v any) (driver.Value, error) { return v, nil }

func exportWrite(t *testing.T, derived bool) {
	conn, mock, err := sqlmock.New(sqlmock.ValueConverterOption(arrayBinder{}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{
		DisableAutomaticPing: true,
		NamingStrategy:       schema.NamingStrategy{TablePrefix: "event-management."},
	})
	require.NoError(t, err)
	db = db.WithContext(core.WithTenant(context.Background(), "acme"))
	require.NoError(t, InstallExportCapture(db))
	ExportCostEnabled = true
	t.Cleanup(func() { ExportCostEnabled = false })

	mock.ExpectBegin()
	mock.ExpectExec("pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
	// Two attempts, one actual insert. Both the copy and the count must consume RETURNING.
	mock.ExpectQuery(`WITH fresh AS \(INSERT INTO "event-management"\."measurement_events".*DO NOTHING RETURNING \*\).*INSERT INTO export_queue .*FROM fresh f JOIN claimed .*SELECT count\(\*\) FROM fresh`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()
	req := derivedRequest(time.Now())
	_, rows, err := BuildMeasurementRows([]*MeasurementEventCreateRequest{req, req})
	require.NoError(t, err)
	var n int64
	if derived {
		n, err = InsertDerivedMeasurementRows(db, rows)
	} else {
		err = (&Api{}).CreateEventRows(db.Statement.Context, db, &EventRows{Measurements: rows})
	}
	require.NoError(t, err)
	if derived {
		require.Equal(t, int64(1), n)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExportInsertedOnly(t *testing.T) { exportWrite(t, false) }
func TestExportDerived(t *testing.T)      { exportWrite(t, true) }
