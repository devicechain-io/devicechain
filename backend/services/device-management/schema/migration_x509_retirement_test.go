// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestX509RetirementMigrationPreservesRenewalsOnDelete(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=localhost"}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true,
	})
	require.NoError(t, err)
	var statements []string
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:capture-retirement-ddl", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
	}))

	var found bool
	for _, migration := range Migrations {
		if migration.ID == "20270116000000" {
			found = true
			// The concurrent index step reads pg_index first, which a dry run cannot answer;
			// every statement before it has been captured by then.
			require.ErrorContains(t, migration.Migrate(db), "dry run mode unsupported")
			break
		}
	}
	require.True(t, found, "the retirement migration must run on upgrade")
	ddl := strings.Join(statements, "\n")
	require.Contains(t, ddl, "ALTER COLUMN device_id DROP NOT NULL")
	require.Contains(t, ddl, "ON DELETE SET NULL")
	require.Less(t, strings.Index(ddl, `LOCK TABLE "device-management".devices`), strings.Index(ddl, "LOCK TABLE \"device-management\".device_certificate_renewals"),
		"devices is locked before renewals, the order a cascading delete takes")
}
