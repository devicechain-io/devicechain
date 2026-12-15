// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const previousSweepKey int64 = 8878990436903378730

// Exercise Run even in the untagged suite. A busy historical key must skip
// the whole pass, including the initial budget prune.
func TestShareSweepSkipsWhenPreviousReplicaHoldsLock(t *testing.T) {
	conn, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer conn.Close()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{})
	require.NoError(t, err)
	mock.ExpectQuery("SELECT pg_try_advisory_lock").WithArgs(previousSweepKey).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(false))
	s := &ShareSweep{API: model.NewApi(&rdb.RdbManager{Database: db})}
	require.ErrorIs(t, s.Run(t.Context()), core.ErrPassSkipped)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Lock bytes are a rolling-upgrade contract between old and new replicas.
func TestSingletonLockKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int64
	}{
		{shareSweepLockName, previousSweepKey},
	} {
		if got := rdb.AdvisoryLockKey(tc.name); got != tc.want {
			t.Errorf("%s: key %d, want %d", tc.name, got, tc.want)
		}
	}
}
