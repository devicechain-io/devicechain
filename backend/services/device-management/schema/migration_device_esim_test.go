// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestESIMMigrationOrdersBoundedExpansionAndIndexReplay(t *testing.T) {
	conn, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer conn.Close()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	migration := NewDeviceESIMSchema()
	require.Equal(t, migration.ID, Migrations[len(Migrations)-1].ID)
	require.Greater(t, migration.ID, "20270406000001")

	for _, eidValid := range []bool{false, true} {
		mock.ExpectBegin()
		mock.ExpectExec("SET LOCAL lock_timeout = '500ms'").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`ALTER TABLE "device-management"."devices"
			ADD COLUMN IF NOT EXISTS esim_eid text,
			ADD COLUMN IF NOT EXISTS esim_iccid text,
			ADD COLUMN IF NOT EXISTS esim_active_profile text,
			ADD COLUMN IF NOT EXISTS esim_connectivity_provider text,
			ADD COLUMN IF NOT EXISTS esim_source text,
			ADD COLUMN IF NOT EXISTS esim_observed_at timestamptz;`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(clearESIMAfterReplacement).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(installESIMReplacementTrigger).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		for _, column := range []string{"esim_eid", "esim_iccid"} {
			name := "uix_devices_tenant_" + column
			index := sqlmock.NewRows([]string{"indisvalid"})
			switch {
			case column == "esim_eid":
				index.AddRow(eidValid)
			case eidValid:
				index.AddRow(true)
			}
			mock.ExpectQuery(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = 'device-management' AND c.relname = $1`).WithArgs(name).WillReturnRows(index)
			if column == "esim_eid" && !eidValid {
				mock.ExpectExec(`DROP INDEX CONCURRENTLY IF EXISTS "device-management".` + name).
					WillReturnResult(sqlmock.NewResult(0, 0))
			}
			mock.ExpectExec(`CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ` + name +
				` ON "device-management"."devices" (tenant_id, ` + column + `) WHERE deleted_at IS NULL AND ` +
				column + " IS NOT NULL").WillReturnResult(sqlmock.NewResult(0, 0))
		}
		require.NoError(t, migration.Migrate(db))
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
