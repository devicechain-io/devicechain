// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package grouphistory

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func historyReplica(t *testing.T, manager *rdb.RdbManager) (*Service, fleetseries.Grid) {
	t.Helper()
	pool, err := manager.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pool.Stats().InUse != 0 {
			t.Error("held an event connection during a roster call")
		}
		fmt.Fprint(w, `{"data":{"fleetMeasurementRoster":{"groupId":"1","epoch":"0001-01-01T00:00:00Z","version":1,"members":[{"token":"meter","id":"7"}]}}}`)
	}))
	t.Cleanup(peer.Close)
	grid := historyGrid()
	grid.To = time.Now().UTC().Truncate(grid.Interval).Add(-grid.Interval)
	grid.From = grid.To.Add(-grid.Interval)
	return &Service{Reader: newReader(peer.URL), Database: manager, Tenants: []string{"sample", "other"}}, grid
}

func mockReplica(t *testing.T, admitted bool) (*Service, fleetseries.Grid, sqlmock.Sqlmock) {
	t.Helper()
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}))
	require.NoError(t, err)
	service, grid := historyReplica(t, &rdb.RdbManager{Database: db})
	mock.ExpectQuery("SELECT pg_try_advisory_lock").
		WithArgs(rdb.AdvisoryLockKey("event-management/group-history/sample")).
		WillReturnRows(sqlmock.NewRows([]string{"locked", "timeout"}).AddRow(admitted, "0"))
	return service, grid, mock
}

// A different process owns the PostgreSQL slot. This process has no local
// work, so any decision made solely in memory would admit the scan.
func TestHistoryReplicaBusy(t *testing.T) {
	service, grid, mock := mockReplica(t, false)
	got, err := service.Series(viewer(t), "room", grid)
	require.Nil(t, got)
	require.ErrorIs(t, err, fleetBusy{})
	require.Equal(t, "FLEET_BUSY", err.(fleetBusy).Extensions()["code"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestHistorySingleSession(t *testing.T) {
	service, grid, mock := mockReplica(t, true)
	mock.ExpectBegin()
	mock.ExpectExec("SELECT set_config").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT clock_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
	mock.ExpectQuery("FROM .*purged_tenants").WillReturnRows(sqlmock.NewRows([]string{"token"}))
	mock.ExpectQuery("FROM .*entity_deletion_watermarks").WillReturnRows(sqlmock.NewRows([]string{"entity_token"}))
	mock.ExpectQuery("WITH roster").WillReturnRows(sqlmock.NewRows([]string{"registry_id"}))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT pg_advisory_unlock").WillReturnRows(sqlmock.NewRows([]string{"released", "timeout"}).AddRow(true, "0"))
	got, err := service.Series(viewer(t), "room", grid)
	require.NoError(t, err)
	require.Equal(t, 1, got.Points[0].Missing)
	require.NoError(t, mock.ExpectationsWereMet())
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
