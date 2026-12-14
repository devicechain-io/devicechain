// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
)

// These run the event-scope version triggers on a real server (the migration chain, as
// newPostgresRdbManager runs it). DC_IT_PGHOST, DC_IT_PGPORT, DC_IT_PGUSER and
// DC_IT_PGPASSWORD select it (defaults localhost:5432, postgres/postgres).

func TestCurrentDeviceTokensReadsEachTenantsScopeVersionOnPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	prefix := fmt.Sprintf("scope-lookup-%d", time.Now().UnixNano())
	tenants := []struct {
		name, version string
		deviceID      uint
	}{
		{name: prefix + "-a", version: "version-a"},
		{name: prefix + "-b", version: "version-b"},
	}
	for i := range tenants {
		tenant := &tenants[i]
		ctx := core.WithTenant(t.Context(), tenant.name)
		_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "sensor"})
		require.NoError(t, err)
		device, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dev", DeviceTypeToken: "sensor"})
		require.NoError(t, err)
		tenant.deviceID = device.ID
		require.NoError(t, api.RDB.Database.Exec(`INSERT INTO "device-management".event_scope_versions
			(tenant_id, version) VALUES (?, ?)`, tenant.name, tenant.version).Error)
	}
	ids := []uint{tenants[0].deviceID, tenants[1].deviceID}
	for _, tenant := range tenants {
		ctx := core.WithTenant(t.Context(), tenant.name)
		tokens, err := api.CurrentDeviceTokens(ctx, tenant.name, ids)
		require.NoError(t, err, "lookup for %s", tenant.name)
		require.Equal(t, map[uint]CurrentDeviceToken{
			tenant.deviceID: {Token: "dev", ScopeVersion: tenant.version},
		}, tokens)
	}
}

type scopeGraph struct {
	tenant                      string
	trackedType, untrackedType  int64
	group, otherGroup, relation int64
}

// seedScopeGraph writes, as a previous-release writer would, a tracked and an untracked
// relationship type, two groups and one tracked edge from a device to the first group.
func seedScopeGraph(t *testing.T, db *sql.DB, name string) scopeGraph {
	t.Helper()
	g := scopeGraph{tenant: fmt.Sprintf("%s-%d", name, time.Now().UnixNano())}
	insert := func(query string, args ...any) int64 {
		var id int64
		require.NoError(t, db.QueryRow(query, args...).Scan(&id))
		return id
	}
	g.trackedType = insert(`INSERT INTO "device-management".entity_relationship_types (tenant_id, token, tracked)
		VALUES ($1, 'tracked', true) RETURNING id`, g.tenant)
	g.untrackedType = insert(`INSERT INTO "device-management".entity_relationship_types (tenant_id, token, tracked)
		VALUES ($1, 'untracked', false) RETURNING id`, g.tenant)
	for _, id := range []*int64{&g.group, &g.otherGroup} {
		*id = insert(`INSERT INTO "device-management".entity_groups (tenant_id, token, member_type, membership_mode)
			VALUES ($1, $2, 'device', 'static') RETURNING id`, g.tenant, fmt.Sprintf("g%d", time.Now().UnixNano()))
	}
	g.relation = insert(`INSERT INTO "device-management".entity_relationships
		(tenant_id, token, source_type, source_id, target_type, target_id, relationship_type_id)
		VALUES ($1, 'edge', 'device', 1, 'group', $2, $3) RETURNING id`, g.tenant, g.group, g.trackedType)
	return g
}

func scopeVersion(t *testing.T, db *sql.DB, tenant string) (string, bool) {
	t.Helper()
	var version string
	err := db.QueryRow(`SELECT version FROM "device-management".event_scope_versions WHERE tenant_id = $1`, tenant).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	require.NoError(t, err)
	return version, true
}

func rawPool(t *testing.T, db *gorm.DB) *sql.DB {
	t.Helper()
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(8)
	return pool
}

// The group-delete / publish interleaving. The delete removes an edge, then asks for the
// membership-family lock (an advisory transaction lock, as lockMembershipFamily takes it);
// the publish holds that lock, then updates a group row. With the version row taken at
// commit both finish. The negative control installs the same function as an ordinary
// (immediate) row trigger on a database of its own: the delete then holds the version row
// while it waits for the family lock, and the publish waits for the version row.
func TestEventScopeVersionIsTakenAtCommitAfterTheFamilyLock(t *testing.T) {
	for _, tc := range []struct {
		name, instance string
		immediate      bool
	}{
		{"deferred", "dcscopever", false},
		{"immediate control", "dcscopeverctl", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := rawPool(t, newScopeVersionDatabase(t, tc.instance))
			if tc.immediate {
				for _, table := range []string{"entity_relationships", "entity_groups"} {
					for _, ddl := range []string{
						`DROP TRIGGER IF EXISTS event_scope_version ON "device-management".` + table,
						`CREATE OR REPLACE TRIGGER event_scope_version_immediate AFTER INSERT OR UPDATE OR DELETE ON "device-management".` +
							table + ` FOR EACH ROW EXECUTE FUNCTION "device-management".bump_event_scope_version()`,
					} {
						_, err := db.Exec(ddl)
						require.NoError(t, err)
					}
				}
			}
			g := seedScopeGraph(t, db, "deadlock")
			before, ok := scopeVersion(t, db, g.tenant)
			require.True(t, ok, "a graph insert creates the tenant's version")

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			family := int64(time.Now().UnixNano())
			deletion, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer deletion.Rollback()
			publish, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer publish.Rollback()
			_, err = deletion.ExecContext(ctx, `SET LOCAL deadlock_timeout = '200ms'`)
			require.NoError(t, err)

			_, err = deletion.ExecContext(ctx, `DELETE FROM "device-management".entity_relationships WHERE id = $1`, g.relation)
			require.NoError(t, err)
			_, err = publish.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, family)
			require.NoError(t, err)

			published := make(chan error, 1)
			go func() {
				_, err := publish.ExecContext(ctx, `UPDATE "device-management".entity_groups SET active_version = 1 WHERE id = $1`, g.otherGroup)
				if err == nil {
					err = publish.Commit()
				}
				published <- err
			}()
			deleted := make(chan error, 1)
			go func() {
				_, err := deletion.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, family)
				if err == nil {
					err = deletion.Commit()
				}
				deleted <- err
			}()
			errs := []error{<-published, <-deleted}

			if tc.immediate {
				var pgErr *pgconn.PgError
				require.ErrorAs(t, errors.Join(errs...), &pgErr, "the control must deadlock: %v", errs)
				require.Equal(t, "40P01", pgErr.Code)
				return
			}
			require.NoError(t, errors.Join(errs...))
			after, ok := scopeVersion(t, db, g.tenant)
			require.True(t, ok)
			require.NotEqual(t, before, after, "both commits move the version")
		})
	}
}

// What moves the version, and what does not.
func TestEventScopeVersionTriggers(t *testing.T) {
	db := rawPool(t, newScopeVersionDatabase(t, "dcscopever"))

	t.Run("an untracked edge does not move it, a tracked one does", func(t *testing.T) {
		g := seedScopeGraph(t, db, "tracked")
		v0, _ := scopeVersion(t, db, g.tenant)
		_, err := db.Exec(`INSERT INTO "device-management".entity_relationships
			(tenant_id, token, source_type, source_id, target_type, target_id, relationship_type_id)
			VALUES ($1, 'untracked-edge', 'device', 1, 'group', $2, $3)`, g.tenant, g.group, g.untrackedType)
		require.NoError(t, err)
		v1, _ := scopeVersion(t, db, g.tenant)
		require.Equal(t, v0, v1, "an untracked edge cannot reach an event")
		_, err = db.Exec(`UPDATE "device-management".entity_relationships SET relationship_type_id = $1
			WHERE tenant_id = $2 AND token = 'untracked-edge'`, g.trackedType, g.tenant)
		require.NoError(t, err)
		v2, _ := scopeVersion(t, db, g.tenant)
		require.NotEqual(t, v1, v2, "an edge that becomes tracked moves it")
		_, err = db.Exec(`DELETE FROM "device-management".entity_relationships WHERE id = $1`, g.relation)
		require.NoError(t, err)
		v3, _ := scopeVersion(t, db, g.tenant)
		require.NotEqual(t, v2, v3, "removing a tracked edge moves it")
	})

	t.Run("every graph table moves it on insert, update and delete", func(t *testing.T) {
		g := seedScopeGraph(t, db, "tables")
		for _, stmt := range []struct {
			name, sql string
			args      []any
		}{
			{"membership insert", `INSERT INTO "device-management".entity_group_memberships
				(tenant_id, entity_type, entity_id, group_id, selector_version, group_token) VALUES ($1, 'device', 1, $2, 1, 'g')`, []any{g.tenant, g.group}},
			{"membership update", `UPDATE "device-management".entity_group_memberships SET selector_version = 2 WHERE tenant_id = $1`, []any{g.tenant}},
			{"membership delete", `DELETE FROM "device-management".entity_group_memberships WHERE tenant_id = $1`, []any{g.tenant}},
			{"facet ref insert", `INSERT INTO "device-management".entity_group_facet_refs
				(tenant_id, facet_key, member_type, group_id, selector_version, group_token) VALUES ($1, 'k', 'device', $2, 1, 'g')`, []any{g.tenant, g.group}},
			{"facet ref update", `UPDATE "device-management".entity_group_facet_refs SET selector_version = 2 WHERE tenant_id = $1`, []any{g.tenant}},
			{"facet ref delete", `DELETE FROM "device-management".entity_group_facet_refs WHERE tenant_id = $1`, []any{g.tenant}},
			{"group update", `UPDATE "device-management".entity_groups SET active_version = 2 WHERE id = $1`, []any{g.group}},
			{"group delete", `DELETE FROM "device-management".entity_groups WHERE id = $1`, []any{g.otherGroup}},
			{"type update", `UPDATE "device-management".entity_relationship_types SET tracked = true WHERE id = $1`, []any{g.untrackedType}},
			{"type delete", `DELETE FROM "device-management".entity_relationship_types WHERE id = $1`, []any{g.untrackedType}},
			{"tracked edge update", `UPDATE "device-management".entity_relationships SET metadata = '{}' WHERE id = $1`, []any{g.relation}},
		} {
			before, _ := scopeVersion(t, db, g.tenant)
			_, err := db.Exec(stmt.sql, stmt.args...)
			require.NoError(t, err, stmt.name)
			after, _ := scopeVersion(t, db, g.tenant)
			require.NotEqual(t, before, after, stmt.name)
		}
	})

	t.Run("a rolled-back write leaves it", func(t *testing.T) {
		g := seedScopeGraph(t, db, "rollback")
		before, _ := scopeVersion(t, db, g.tenant)
		tx, err := db.Begin()
		require.NoError(t, err)
		_, err = tx.Exec(`DELETE FROM "device-management".entity_relationships WHERE id = $1`, g.relation)
		require.NoError(t, err)
		require.NoError(t, tx.Rollback())
		after, _ := scopeVersion(t, db, g.tenant)
		require.Equal(t, before, after)
	})

	t.Run("a purge in one transaction leaves no version row", func(t *testing.T) {
		g := seedScopeGraph(t, db, "purge")
		tx, err := db.Begin()
		require.NoError(t, err)
		for _, table := range []string{"entity_relationships", "entity_groups", "entity_relationship_types", "event_scope_versions"} {
			_, err := tx.Exec(`DELETE FROM "device-management".`+table+` WHERE tenant_id = $1`, g.tenant)
			require.NoError(t, err, table)
		}
		require.NoError(t, tx.Commit())
		_, ok := scopeVersion(t, db, g.tenant)
		require.False(t, ok, "the deferred bump must not re-create a purged tenant's version")
	})

	t.Run("a multi-tenant statement moves each tenant once", func(t *testing.T) {
		a, b := seedScopeGraph(t, db, "multi-a"), seedScopeGraph(t, db, "multi-b")
		va, _ := scopeVersion(t, db, a.tenant)
		vb, _ := scopeVersion(t, db, b.tenant)
		_, err := db.Exec(`UPDATE "device-management".entity_groups SET active_version = 3 WHERE tenant_id IN ($1, $2)`, a.tenant, b.tenant)
		require.NoError(t, err)
		va2, _ := scopeVersion(t, db, a.tenant)
		vb2, _ := scopeVersion(t, db, b.tenant)
		require.NotEqual(t, va, va2)
		require.NotEqual(t, vb, vb2)
	})
}

// The migration seeds a version for a tenant whose graph rows predate it, keeps the one a
// tenant already has, and replays cleanly.
func TestEventScopeVersionMigrationSeedsAndReplays(t *testing.T) {
	gdb := newScopeVersionDatabase(t, "dcscopever")
	db := rawPool(t, gdb)
	seeded := seedScopeGraph(t, db, "seed")
	kept := seedScopeGraph(t, db, "kept")
	keptVersion, _ := scopeVersion(t, db, kept.tenant)
	_, err := db.Exec(`DELETE FROM "device-management".event_scope_versions WHERE tenant_id = $1`, seeded.tenant)
	require.NoError(t, err)

	migration := scopeVersionMigration(t)
	for range 2 {
		require.NoError(t, migration.Migrate(gdb))
	}
	_, ok := scopeVersion(t, db, seeded.tenant)
	require.True(t, ok, "a tenant with graph rows is seeded")
	again, _ := scopeVersion(t, db, kept.tenant)
	require.Equal(t, keptVersion, again, "the seed keeps an existing version")

	var triggers int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'device-management' AND tg.tgname = 'event_scope_version'
		  AND tg.tgdeferrable AND tg.tginitdeferred`).Scan(&triggers))
	require.Equal(t, 5, triggers, "one deferred trigger per graph table after a replay")
}

func scopeVersionMigration(t *testing.T) *gormigrate.Migration {
	t.Helper()
	for _, m := range schema.Migrations {
		if m.ID == "20270211000000" {
			return m
		}
	}
	t.Fatal("the event-scope version migration is not in the chain")
	return nil
}

func newScopeVersionDatabase(t *testing.T, instance string) *gorm.DB {
	t.Helper()
	return postgresRdbManagerWithMigrations(t, instance, schema.Migrations).Database
}
