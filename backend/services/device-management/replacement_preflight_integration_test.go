// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func preflightEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// The preflight, given device-management's reduced migrate document, applies the chain and
// leaves the veto armed on a real server; given the instance document (which carries every other
// shared credential), it refuses before connecting.
func TestTheReplacementPreflightRunsOnTheMigrateDocumentPostgres(t *testing.T) {
	host := preflightEnv("DC_IT_PGHOST", "localhost")
	port, err := strconv.Atoi(preflightEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	user, password := preflightEnv("DC_IT_PGUSER", "postgres"), preflightEnv("DC_IT_PGPASSWORD", "postgres")
	instance := fmt.Sprintf("dcpreflight%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), host, port, user, password, instance, ""))
	instanceDoc, err := json.Marshal(map[string]any{
		"infrastructure": map[string]any{"serviceAuth": map[string]any{"secret": "planted-service-secret"}},
		"persistence": map[string]any{"rdb": map[string]any{"type": "postgres95", "configuration": map[string]any{
			"hostname": host, "port": port, "username": user, "password": password,
		}}},
	})
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: instance, FunctionalArea: "device-management"}

	require.Error(t, applyReplacementPreflight(t.Context(), ms, instanceDoc), "the instance document was accepted")

	migrate, err := mscfg.AreaDocument(instanceDoc, "device-management", mscfg.PurposeMigrate)
	require.NoError(t, err)
	require.NotContains(t, string(migrate), "planted-service-secret")
	require.ErrorContains(t, applyReplacementPreflight(t.Context(), ms, migrate), "signs in to the relational store as its own login")
	// The Job's own login acts as the schema's owner, as dcctl creates the two.
	owner, login := instance+"_dm-migrate", instance+"_dm-serve"
	super, err := gorm.Open(postgres.Open(fmt.Sprintf("host=%s port=%d user=%s password='%s' dbname=%s sslmode=disable",
		host, port, user, password, instance)), &gorm.Config{})
	require.NoError(t, err)
	pool, err := super.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, role := range []string{login, owner} {
			super.Exec(`DROP OWNED BY "` + role + `" CASCADE`)
			super.Exec(`DROP ROLE "` + role + `"`)
		}
		_ = pool.Close()
	})
	for _, stmt := range []string{
		`CREATE ROLE "` + owner + `" NOLOGIN`,
		`CREATE ROLE "` + login + `" LOGIN NOINHERIT PASSWORD 'preflight-pw'`,
		`GRANT "` + owner + `" TO "` + login + `" WITH SET TRUE, INHERIT FALSE`,
		`ALTER ROLE "` + login + `" SET role = "` + owner + `"`,
		`CREATE SCHEMA "device-management" AUTHORIZATION "` + owner + `"`,
	} {
		require.NoError(t, super.Exec(stmt).Error, stmt)
	}
	t.Setenv(mscfg.EnvRdbUser, login)
	t.Setenv(mscfg.EnvRdbPassword, "preflight-pw")
	for range 2 { // a retried hook finds nothing left to apply
		require.NoError(t, applyReplacementPreflight(t.Context(), ms, migrate))
	}

	cfg, err := mscfg.AreaBoundInstanceConfiguration(migrate, "device-management", mscfg.PurposeMigrate)
	require.NoError(t, err)
	require.NoError(t, cfg.Persistence.Rdb.ApplyAreaDatabaseLogin(instance, "device-management", os.Getenv))
	mgr := replacementPreflightManager(ms, cfg.Persistence.Rdb)
	require.Equal(t, 240*time.Second, mgr.MigrationBudget)
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	t.Cleanup(func() { _ = mgr.ExecuteTerminate(context.Background()) })
	// A Job can lose the ledger insert after the guard committed. Repeat
	// the real two-connection hook while an old transaction is still writing.
	db := mgr.Database.WithContext(t.Context())
	res := db.Exec(`DELETE FROM "device-management".device_management_migrations WHERE id='20270405000105'`)
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
	writer := db.Begin()
	defer writer.Rollback()
	require.NoError(t, writer.Exec(`DELETE FROM "device-management".entity_attributes WHERE tenant_id='victim'`).Error)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	require.NoError(t, applyReplacementPreflight(ctx, ms, migrate))
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, schema.CheckUnitVeto(db))
}
