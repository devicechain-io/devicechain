// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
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

// SHA-256 of the raw dispatchGuardFunctionSource string in v1.16.0's
// model/migration_control_guard.go, including both boundary newlines.
func requireLegacyGuardSource(t *testing.T, source string) {
	t.Helper()
	require.Equal(t, "4b506181c42e5982cd8ac1cc9a659b0adb86338c1bcf163e484985abbf4a5cd7",
		fmt.Sprintf("%x", sha256.Sum256([]byte(source))), "an overlapping v1.16 pod compares the function body byte for byte")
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

	// Inspect the frozen coverage DDL alone. The assembled pair needs a
	// real transaction and is exercised by TestDispatchGuardUpgradeAtomic.
	log.statements = nil
	require.NoError(t, NewDispatchCoverageSchema().Migrate(db))
	upgrade := strings.Join(log.statements, "\n")
	require.Contains(t, upgrade, `IF EXISTS (SELECT 1 FROM "command-delivery".control_activation_stages`)
	require.Contains(t, upgrade, "peer.device = v.device")
	require.Contains(t, upgrade, "peer.decision::jsonb -> 'DeviceCoverage' IS DISTINCT FROM v.decision::jsonb -> 'DeviceCoverage'")
	require.Contains(t, upgrade, "peer.decision::jsonb ->> 'CoverageEpoch' IS DISTINCT FROM v.decision::jsonb ->> 'CoverageEpoch'")
	require.Contains(t, upgrade, "pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device))")
	require.Contains(t, upgrade, "pg_advisory_xact_lock(hashtext(OLD.tenant_id), hashtext(OLD.device_token))")
	require.Contains(t, upgrade, `BEFORE INSERT OR UPDATE ON "command-delivery".command_control_verdicts`)
	require.Contains(t, upgrade, "DISABLE TRIGGER dc_lock_dispatch_coverage")
	require.NotContains(t, upgrade, "ENABLE TRIGGER")
}

// TestDispatchWriterGuardContract exercises the actual registered DDL even
// on the default gate. The integration suite runs these paths on PostgreSQL.
func TestDispatchWriterGuardContract(t *testing.T) {
	log := &dispatchGuardDDLLog{Interface: logger.Discard}
	db, err := gorm.Open(postgres.Open("host=localhost dbname=guard"), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true, Logger: log,
	})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	for _, migration := range Migrations {
		if migration.ID == "20270305000000" {
			require.NoError(t, migration.Migrate(db))
		}
	}
	ddl := strings.Join(log.statements, "\n")
	t.Run("overlap", func(t *testing.T) {
		requireLegacyGuardSource(t, dispatchGuardFunctionSource)
		require.Contains(t, ddl, `dc_require_dispatch_control() RETURNS trigger
LANGUAGE plpgsql AS $control$`+dispatchGuardFunctionSource+`$control$`)
		require.Contains(t, ddl, "DISABLE TRIGGER dc_enforce_dispatch_control_v2")
		require.NotContains(t, ddl, "ENABLE TRIGGER")
	})
	t.Run("legacy claim", func(t *testing.T) {
		require.Contains(t, ddl, "current_setting('dc.dispatch_nonce', true) IS DISTINCT FROM NEW.dispatch_nonce")
	})
	t.Run("retry confirmation", func(t *testing.T) {
		require.Contains(t, ddl, "IF OLD.status = 'SENT' THEN\n      RAISE EXCEPTION 'dispatch confirmation requires admission'")
	})
	t.Run("evidence", func(t *testing.T) {
		for _, check := range []string{
			"f.synced_at <= checked_at + interval '250 milliseconds'",
			"f.observed_at <= checked_at + interval '250 milliseconds'",
			"v.read_at <= checked_at + interval '250 milliseconds'",
			"v.read_at > checked_at - interval '2 seconds'",
			"observed = v.read_at", "expires > checked_at", "expires > observed",
			"decision::jsonb -> 'Generation' = to_jsonb(f.generation)",
			"decision::jsonb -> 'FloorCoverageEpoch' = to_jsonb(f.coverage_epoch)",
		} {
			assert.Contains(t, ddl, check)
		}
	})
}

func TestV118ArmSnapshot(t *testing.T) {
	guard := dispatchGuardV118()
	require.NotEqual(t, guard.DormantSource, guard.ArmedSource)
	require.NotNil(t, guard.Companion, "the v1.16 guard must stay registered beside the armed one")
	require.Contains(t, dispatchArmInstall, "$control$"+guard.ArmedSource+"$control$")
	require.Equal(t, 2, strings.Count(dispatchArmLock, "LOCK TABLE"))
	require.Contains(t, dispatchArmLock, "IN SHARE ROW EXCLUSIVE MODE;")
	require.NotContains(t, dispatchArmInstall, "DROP CONSTRAINT")
	registered := false
	for _, m := range Migrations {
		if m.ID == dispatchArmID {
			registered = true
		}
	}
	require.True(t, registered)
	require.Equal(t, "20270311000002", dispatchArmID)
	require.Len(t, guard.Triggers, 2)
	require.True(t, guard.DispatchStamps)
	for _, trigger := range guard.Triggers {
		require.Equal(t, 23, trigger.EventMask)
		require.Contains(t, dispatchArmInstall, `ALTER TABLE "command-delivery".`+trigger.Table+" ENABLE ALWAYS TRIGGER "+trigger.Trigger+";")
	}
	require.Contains(t, dispatchArmInstall, "ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2;")
	require.Contains(t, dispatchArmInstall, "FUNCTION \"command-delivery\".dc_require_dispatch_control_v2()")
	// The v1.16 function and trigger stay exactly as overlapping v1.16 probes expect.
	require.NotContains(t, dispatchArmInstall, "dc_require_dispatch_control()")
	require.NotContains(t, dispatchArmInstall, "dc_enforce_dispatch_control;")
	require.Contains(t, dispatchArmInstall, "ENABLE ALWAYS TRIGGER dc_lock_dispatch_coverage;")
	require.NotContains(t, guard.ArmedSource, "advisory")
	require.Contains(t, guard.ArmedSource, "BEGIN\n  IF TG_TABLE_NAME = 'command_control_verdicts' THEN\n    RETURN NEW;")
	require.Contains(t, guard.ArmedSource, "IF NEW.status IS DISTINCT FROM 'SENT' THEN\n    RETURN NEW;")
	require.Contains(t, guard.ArmedSource, "OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce")
	require.Contains(t, guard.ArmedSource, `IF EXISTS (SELECT 1 FROM "command-delivery".control_activation_stages`)
	require.Contains(t, guard.ArmedSource, "WHERE tenant_id IN (previous_tenant, NEW.tenant_id) AND effective = 'ENFORCE') THEN\n    IF OLD.status = 'SENT' THEN\n      RAISE EXCEPTION 'dispatch confirmation requires admission' USING ERRCODE = '40001';\n    END IF;\n    RETURN NULL;")
}

// Exercise the tenant predicate independently of PL/pgSQL in the ordinary
// gate. The integration suite also checks the actual winners and lock waits.
func TestDispatchArmFencesOnlyStagedOrEnforcingClaims(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	for _, ddl := range []string{
		`ATTACH DATABASE ':memory:' AS "command-delivery"`,
		`CREATE TABLE "command-delivery".control_activation_stages (tenant_id varchar(128))`,
		`INSERT INTO "command-delivery".control_activation_stages VALUES ('staged')`,
		`CREATE TABLE "command-delivery".control_admission_policies (tenant_id varchar(128), effective text)`,
		`INSERT INTO "command-delivery".control_admission_policies VALUES ('active','ENFORCE'), ('shadow','SHADOW')`,
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	_, tail, ok := strings.Cut(dispatchArmSourceV118, "IF EXISTS")
	require.True(t, ok)
	predicate, _, ok := strings.Cut(tail, " THEN")
	require.True(t, ok)
	for _, old := range []string{"", "shadow", "active", "staged"} {
		for _, next := range []string{"unknown", "shadow", "active", "staged"} {
			var blocked bool
			require.NoError(t, db.Raw("SELECT EXISTS"+predicate+" FROM (SELECT ? AS previous_tenant, ? AS tenant_id) AS NEW",
				old, next).Row().Scan(&blocked))
			require.Equal(t, old == "active" || next == "active" || old == "staged" || next == "staged", blocked, "%s -> %s", old, next)
		}
	}
}
