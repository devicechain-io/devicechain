// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type dispatchGuardDDLLog struct {
	logger.Interface
	statements []string
}

func (l *dispatchGuardDDLLog) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	statement, _ := sql()
	l.statements = append(l.statements, statement)
}

func TestDispatchGuardMigrationIsDormant(t *testing.T) {
	log := &dispatchGuardDDLLog{Interface: logger.Discard}
	db, err := gorm.Open(postgres.Open("host=localhost dbname=guard"), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true, Logger: log,
	})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	for _, migration := range Migrations {
		if migration.ID == "20270112161941" {
			require.NoError(t, migration.Migrate(db))
		}
	}
	ddl := strings.Join(log.statements, "\n")
	require.Contains(t, ddl, `CREATE OR REPLACE TRIGGER dc_enforce_dispatch_control
  BEFORE INSERT OR UPDATE ON "command-delivery".commands`)
	require.Contains(t, ddl, "CHECK (activation_epoch IS NULL)")
	require.Contains(t, ddl, `ALTER TABLE "command-delivery".commands DISABLE TRIGGER dc_enforce_dispatch_control`)
	require.Contains(t, ddl, "IF NOT FOUND THEN\n    RETURN NEW;")
	require.Contains(t, ddl, "IF OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce THEN")
	require.Contains(t, ddl, "v.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce")
	require.Contains(t, ddl, "  RETURN NULL;\nEND;")
}
