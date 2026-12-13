// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMinuteRollupChunkMigration(t *testing.T) {
	var migrate func(*gorm.DB) error
	for _, m := range Migrations {
		if m.ID == "20270218000000" {
			migrate = m.Migrate
		}
	}
	require.NotNil(t, migrate, "minute rollup chunk migration missing from the chain")

	db, mock := analyticsOwnershipDB(t)
	const lookup = `FROM timescaledb_information.continuous_aggregates WHERE view_schema = 'event-management' AND view_name = 'measurement_rollups'`
	const change = `SELECT set_chunk_time_interval($1::regclass, INTERVAL '7 days')`
	columns := []string{"materialization_hypertable_schema", "materialization_hypertable_name"}
	mock.ExpectQuery(regexp.QuoteMeta(lookup)).WillReturnRows(sqlmock.NewRows(columns))
	require.ErrorIs(t, migrate(db), sql.ErrNoRows)

	denied := errors.New("cannot set chunk interval")
	for _, want := range []error{denied, nil, nil} {
		mock.ExpectQuery(regexp.QuoteMeta(lookup)).WillReturnRows(sqlmock.NewRows(columns).AddRow("internal", "mat_42"))
		set := mock.ExpectExec(regexp.QuoteMeta(change)).WithArgs(`"internal"."mat_42"`)
		if want != nil {
			set.WillReturnError(want)
		} else {
			set.WillReturnResult(sqlmock.NewResult(0, 1))
		}
		require.ErrorIs(t, migrate(db), want)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
