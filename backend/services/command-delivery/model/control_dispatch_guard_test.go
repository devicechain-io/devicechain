// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDispatchGuardUpgradeAtomic(t *testing.T) {
	// Run the service chain with real transactions, intercepting just the
	// PostgreSQL DDL. A failed writer must roll back the coverage replacement.
	db := newTestApi(t).RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec("CREATE TABLE guard_changes (body text)").Error)
	db.Dialector = admissionDialect{db.Dialector}
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		ddl := tx.Statement.SQL.String()
		switch {
		case strings.Contains(ddl, dispatchCoverageSource):
			_, err := tx.Statement.ConnPool.ExecContext(tx.Statement.Context, "INSERT INTO guard_changes VALUES ('coverage')")
			require.NoError(t, err)
		case strings.Contains(ddl, dispatchWriterSource):
			tx.AddError(context.Canceled)
		default:
			t.Fatalf("unexpected DDL %s", ddl)
		}
	}))
	for _, migration := range Migrations {
		if migration.ID == NewDispatchCoverageSchema().ID {
			err := migration.Migrate(db)
			var count int64
			require.NoError(t, db.Table("guard_changes").Count(&count).Error)
			require.Zero(t, count, "old pods can see the intermediate guard")
			require.ErrorIs(t, err, context.Canceled)
			return
		}
	}
	t.Fatal("missing coverage migration")
}

func TestDispatchVerdictLock(t *testing.T) {
	db := newTestApi(t).RDB.DB(core.WithSystemContext(t.Context()))
	db.Dialector = admissionDialect{db.Dialector}
	var ddl string
	require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
		ddl = tx.Statement.SQL.String()
	}))
	for _, migration := range Migrations {
		if migration.ID == NewDispatchWriterSchema().ID {
			require.NoError(t, migration.Migrate(db))
		}
	}
	require.True(t, strings.Contains(ddl, `IF TG_TABLE_NAME = 'command_control_verdicts' THEN
    PERFORM pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device));
    RETURN NEW;`), "the first verdict must lock its device independently of command transitions")
}
