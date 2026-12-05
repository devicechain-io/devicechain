// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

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

type controlGuardDDLLog struct {
	logger.Interface
	statements []string
}

func (l *controlGuardDDLLog) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	statement, _ := sql()
	l.statements = append(l.statements, statement)
}

func TestControlGuardMigrationIsDormant(t *testing.T) {
	log := &controlGuardDDLLog{Interface: logger.Discard}
	db, err := gorm.Open(postgres.Open("host=localhost dbname=guard"), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true, Logger: log,
	})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	for _, migration := range Migrations {
		if migration.ID == "20270120000004" {
			require.NoError(t, migration.Migrate(db))
		}
	}
	ddl := strings.Join(log.statements, "\n")
	require.Contains(t, ddl, `CREATE OR REPLACE TRIGGER dc_enforce_control_write
  BEFORE INSERT OR UPDATE OR DELETE ON "device-management".entity_attributes`)
	require.Contains(t, ddl, `p.effective = 'ENFORCE' AND p.activation_epoch > 0`)
	require.Contains(t, ddl, `CHECK (activation_epoch IS NULL)`)
	require.Contains(t, ddl, `ALTER TABLE "device-management".entity_attributes DISABLE TRIGGER dc_enforce_control_write`)
	require.Contains(t, ddl, `current_setting('devicechain.control_write', true)`)
	require.NotContains(t, ddl, "dc_require_attr_protocol")
}
