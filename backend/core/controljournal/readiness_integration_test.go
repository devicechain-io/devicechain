// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package controljournal

import (
	"net"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestReadReadinessUsesReadOnlyTransaction(t *testing.T) {
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")),
		Host:     net.JoinHostPort(env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGPORT", "5432")),
		Path:     "/postgres",
		RawQuery: "sslmode=disable&connect_timeout=5",
	}
	db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })

	// Install an invoker-security dormant guard in a private schema. The journal
	// reads the actual PostgreSQL catalogs before calling the owner.
	schema := "readiness_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	const source = "BEGIN RETURN NEW; END;"
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET search_path TO "+schema).Error)
		defer func() { require.NoError(t, conn.Exec("RESET search_path").Error) }()
		require.NoError(t, conn.AutoMigrate(&Policy{}))
		for _, ddl := range []string{
			"ALTER TABLE control_admission_policies ADD COLUMN activation_epoch bigint",
			"ALTER TABLE control_admission_policies ADD CONSTRAINT control_guard_shadow_only CHECK (activation_epoch IS NULL)",
			"CREATE TABLE control_activation_stages (tenant_id varchar(128) PRIMARY KEY, prepared_epoch bigint NOT NULL, prepared_revision bigint NOT NULL)",
			"CREATE TABLE guarded_effect (tenant_id varchar(128) NOT NULL)",
			"CREATE FUNCTION require_guard() RETURNS trigger LANGUAGE plpgsql AS $$" + source + "$$",
			"CREATE TRIGGER guard_effect BEFORE UPDATE ON guarded_effect FOR EACH ROW EXECUTE FUNCTION require_guard()",
			"ALTER TABLE guarded_effect DISABLE TRIGGER guard_effect",
		} {
			require.NoError(t, conn.Exec(ddl).Error)
		}
		j := &Journal{db: &rdb.RdbManager{Database: conn}}
		ctx := core.WithTenant(t.Context(), "acme")
		guard := GuardContract{Schema: schema, Table: "guarded_effect", Trigger: "guard_effect",
			Function: "require_guard", Source: source, TriggerType: 19}
		var readOnly string
		evidence, err := j.ReadReadiness(ctx, "acme", guard, func(tx *gorm.DB, _ time.Time, _ *ReadinessEvidence) error {
			return tx.Raw("SHOW transaction_read_only").Row().Scan(&readOnly)
		})
		require.NoError(t, err)
		require.Equal(t, GuardDormant, evidence.Guard)
		require.Equal(t, "on", readOnly)

		// The prepared-stamp verdict comes from the real catalog: each departure from the
		// owning migration's table is named, and the correct table reads dormant again. Each
		// read uses a fresh journal, since one journal spaces its evidence reads apart.
		guardOf := func() string {
			t.Helper()
			fresh := &Journal{db: &rdb.RdbManager{Database: conn}}
			evidence, err := fresh.ReadReadiness(ctx, "acme", guard, func(*gorm.DB, time.Time, *ReadinessEvidence) error { return nil })
			require.NoError(t, err)
			return evidence.Guard
		}
		for _, tc := range []struct{ name, want, ddl string }{
			{"no stage table", GuardMissing, ""},
			{"missing revision", GuardMissing, "prepared_epoch bigint NOT NULL"},
			{"integer epoch", GuardIncorrect, "prepared_epoch integer NOT NULL, prepared_revision bigint NOT NULL"},
			{"nullable revision", GuardIncorrect, "prepared_epoch bigint NOT NULL, prepared_revision bigint"},
			{"defaulted epoch", GuardIncorrect, "prepared_epoch bigint NOT NULL DEFAULT 1, prepared_revision bigint NOT NULL"},
			{"owning shape", GuardDormant, "prepared_epoch bigint NOT NULL, prepared_revision bigint NOT NULL"},
		} {
			require.NoError(t, conn.Exec("DROP TABLE IF EXISTS "+controlActivationStages).Error)
			if tc.ddl != "" {
				require.NoError(t, conn.Exec("CREATE TABLE "+controlActivationStages+" (tenant_id varchar(128) PRIMARY KEY, "+tc.ddl+")").Error)
			}
			require.Equal(t, tc.want, guardOf(), tc.name)
		}
		return nil
	}))
}
