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
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// pgx binds the column arrays directly. sqlmock's default converter rejects them.
type arrayBinder struct{}

func (arrayBinder) ConvertValue(v any) (driver.Value, error) { return v, nil }

func exportWrite(t *testing.T, mode, path string) {
	conn, mock, err := sqlmock.New(sqlmock.ValueConverterOption(arrayBinder{}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{
		DisableAutomaticPing: true,
		NamingStrategy:       schema.NamingStrategy{TablePrefix: "event-management."},
	})
	require.NoError(t, err)
	db = db.WithContext(core.WithTenant(context.Background(), "acme"))
	require.NoError(t, configureExportCost(db, mode))
	t.Cleanup(func() { ExportCostEnabled = false })

	if path == "plain" {
		db = db.WithContext(rdb.WithPlainInsert(db.Statement.Context))
	}
	if path == "fallback" {
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO "event-management"."events" `).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
	}
	if mode == "off" {
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO "event-management"."measurement_events" .* DO NOTHING$`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
	} else {
		mock.ExpectBegin()
		mock.ExpectExec("pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
		// Two attempts, one insert. Both the marker and the Go result count only RETURNING.
		query := `WITH fresh AS \(INSERT INTO "event-management"\."measurement_events".*DO NOTHING RETURNING \*\).*INSERT INTO export_queue .*FROM fresh f JOIN claimed .*SELECT count\(\*\) FROM fresh`
		if mode == "marker" {
			tail := ` ON CONFLICT .*DO NOTHING`
			if path == "plain" {
				tail = ""
			}
			query = `WITH batch AS .*nextval\(.*INSERT INTO "event-management"\."measurement_events" .*"batch_id"\) SELECT .*` +
				`unnest.*\(SELECT batch_id FROM batch\)` + tail + ` RETURNING batch_id, occurred_time\), ` +
				`totals AS \(SELECT min\(batch_id\).*min\(occurred_time\).*max\(occurred_time\).*count\(\*\)::int AS n FROM fresh\).*` +
				`INSERT INTO export_markers .*FROM totals JOIN batch USING \(batch_id\).*SELECT n FROM totals`
		}
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectCommit()
	}
	req := derivedRequest(time.Now())
	_, rows, err := BuildMeasurementRows([]*MeasurementEventCreateRequest{req, req})
	require.NoError(t, err)
	var n int64
	if path == "derived" {
		n, err = InsertDerivedMeasurementRows(db, rows)
	} else if path == "fallback" {
		_, err = (&Api{}).CreateMeasurementEvents(db.Statement.Context, db, []*MeasurementEventCreateRequest{req, req})
	} else {
		err = (&Api{}).CreateEventRows(db.Statement.Context, db, &EventRows{Measurements: rows})
	}
	require.NoError(t, err)
	if path == "derived" {
		require.Equal(t, int64(1), n)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExportInsertedOnly(t *testing.T) { exportWrite(t, "on", "grouped") }
func TestExportDerived(t *testing.T)      { exportWrite(t, "on", "derived") }

func TestMarkerInsertedOnly(t *testing.T) { exportWrite(t, "marker", "grouped") }
func TestMarkerBackfill(t *testing.T)     { exportWrite(t, "marker", "derived") }
func TestMarkerFallback(t *testing.T)     { exportWrite(t, "marker", "fallback") }
func TestMarkerOff(t *testing.T)          { exportWrite(t, "off", "grouped") }
func TestMarkerPlain(t *testing.T)        { exportWrite(t, "marker", "plain") }
