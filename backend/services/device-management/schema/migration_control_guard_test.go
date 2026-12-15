// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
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

func TestV118ArmSnapshot(t *testing.T) {
	guard := DeviceGuardV118()
	require.NotEqual(t, guard.DormantSource, guard.ArmedSource)
	require.Contains(t, deviceArmInstall, "$control$"+guard.ArmedSource+"$control$")
	require.Equal(t, 2, strings.Count(deviceArmLock, "LOCK TABLE"))
	require.Contains(t, deviceArmLock, "IN SHARE ROW EXCLUSIVE MODE;")
	require.NotContains(t, deviceArmInstall, "DROP CONSTRAINT")
	registered := false
	for _, m := range Migrations {
		if m.ID == deviceArmID {
			registered = true
		}
	}
	require.True(t, registered)
	require.Equal(t, "20270311000001", deviceArmID)
	require.Len(t, guard.Triggers, 1)
	require.Equal(t, 31, guard.Triggers[0].EventMask)
	require.Contains(t, deviceArmInstall, `ALTER TABLE "device-management".entity_attributes ENABLE ALWAYS TRIGGER dc_enforce_control_write;`)
	for _, check := range []string{
		"OLD.entity_type = 'device' AND OLD.scope = 'SHARED'",
		"NEW.entity_type = 'device' AND NEW.scope = 'SHARED'",
		"p.tenant_id IN (old_tenant, new_tenant) AND p.effective = 'ENFORCE'",
		"current_setting('devicechain.control_write', true)",
		"IS DISTINCT FROM format('%s:%s:%s', p.activation_epoch, p.revision, p.tenant_id)",
		"TG_OP <> 'DELETE' OR current_setting('devicechain.attr_purge_tenant', true) IS DISTINCT FROM p.tenant_id",
		"ERRCODE = 'DCC01'",
	} {
		require.Contains(t, guard.ArmedSource, check)
	}
}

// Run the actual refusal predicate in the ordinary gate. Supply PostgreSQL's
// two transaction settings as columns of the outer query.
func TestDeviceArmRefusesOnlyUnmarkedEnforcedSharedWrites(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(`ATTACH DATABASE ':memory:' AS "device-management"`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "device-management".control_admission_policies
(tenant_id varchar(128), effective text, activation_epoch bigint, revision bigint)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "device-management".control_admission_policies VALUES
('shadow','SHADOW',NULL,1), ('active','ENFORCE',17,3),
('noepoch','ENFORCE',NULL,3), ('zeroepoch','ENFORCE',0,3), ('negepoch','ENFORCE',-1,3),
('zerorev','ENFORCE',17,0), ('negrev','ENFORCE',17,-2)`).Error)
	_, tail, ok := strings.Cut(DeviceControlGuardArmSource, "IF EXISTS (")
	require.True(t, ok)
	predicate, _, ok := strings.Cut(tail, ") THEN")
	require.True(t, ok)
	predicate = strings.NewReplacer(
		"current_setting('devicechain.control_write', true)", "marker",
		"current_setting('devicechain.attr_purge_tenant', true)", "purge",
	).Replace(predicate)
	for _, tc := range []struct {
		op, old, next, marker, purge string
		refused                      bool
	}{
		{"INSERT", "", "unknown", "", "", false},
		{"INSERT", "", "shadow", "", "", false},
		{"INSERT", "", "active", "", "", true},
		{"INSERT", "", "active", "17:3:active", "", false},
		{"UPDATE", "active", "shadow", "17:2:active", "", true},
		{"UPDATE", "shadow", "active", "17:3:shadow", "", true},
		{"UPDATE", "active", "active", "", "active", true},
		{"DELETE", "active", "", "", "", true},
		{"DELETE", "active", "", "", "shadow", true},
		{"DELETE", "active", "", "", "active", false},
		{"DELETE", "active", "", "17:3:active", "", false},
		// An ENFORCE projection without a valid stamp refuses even the marker
		// that formats from it: no marker can name a missing activation.
		{"INSERT", "", "noepoch", ":3:noepoch", "", true},
		{"INSERT", "", "zeroepoch", "0:3:zeroepoch", "", true},
		{"INSERT", "", "negepoch", "-1:3:negepoch", "", true},
		{"INSERT", "", "zerorev", "17:0:zerorev", "", true},
		{"INSERT", "", "negrev", "17:-2:negrev", "", true},
	} {
		var refused bool
		require.NoError(t, db.Raw("SELECT EXISTS ("+predicate+") FROM "+
			"(SELECT ? AS TG_OP, ? AS old_tenant, ? AS new_tenant, ? AS marker, ? AS purge)",
			tc.op, tc.old, tc.next, tc.marker, tc.purge).Row().Scan(&refused))
		require.Equal(t, tc.refused, refused, "%+v", tc)
	}
}
