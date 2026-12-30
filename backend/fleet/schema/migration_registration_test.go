// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type fencedPostgres struct{ gorm.Dialector }

func (fencedPostgres) Name() string { return "postgres" }

// Run the migration on SQLite, substituting only the transaction settings.
func TestRegistrationRestoresLockTimeout(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	db.Dialector = fencedPostgres{db.Dialector}
	require.NoError(t, db.Exec("CREATE TABLE provider_clusters(id text PRIMARY KEY, registered_enrollment_uid text)").Error)
	timeout := "7s"
	var failReserve bool
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("read-timeout", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "current_setting('lock_timeout')") {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT '" + timeout + "'")
		}
	}))
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("write-timeout", func(tx *gorm.DB) {
		switch q := tx.Statement.SQL.String(); {
		case strings.HasPrefix(q, "CREATE UNIQUE INDEX IF NOT EXISTS ux_registered_enrollment"):
			require.Equal(t, "1s", timeout)
			if failReserve {
				tx.AddError(gorm.ErrInvalidData)
			}
			return
		case q == "SET LOCAL lock_timeout = '1s'":
			timeout = "1s"
		case strings.Contains(q, "set_config('lock_timeout'"):
			timeout = tx.Statement.Vars[0].(string)
		default:
			return
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1")
		tx.Statement.Vars = nil
	}))
	for _, step := range Migrations {
		if step.ID == "20270701000002" {
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return step.Migrate(tx) }))
			require.Equal(t, "7s", timeout)
			failReserve = true
			err := db.Transaction(func(tx *gorm.DB) error { return step.Migrate(tx) })
			require.ErrorIs(t, err, gorm.ErrInvalidData)
			require.Equal(t, "7s", timeout)
			return
		}
	}
	t.Fatal("missing registration migration")
}

func TestRegistrationUniqueActiveEnrollment(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TABLE provider_clusters(id text PRIMARY KEY, registered_enrollment_uid text)").Error)
	require.NoError(t, db.Exec("INSERT INTO provider_clusters VALUES ('east','one'),('west','one')").Error)
	for _, step := range Migrations {
		if step.ID == "20270701000002" {
			require.NoError(t, step.Migrate(db))
		}
	}
	require.NoError(t, db.Exec("UPDATE provider_clusters SET registration_state = 'active' WHERE id = 'east'").Error)
	require.Error(t, db.Exec("UPDATE provider_clusters SET registration_state = 'active' WHERE id = 'west'").Error)
}
