// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package tenantpurge_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestProjectionAffinityPurgeOnPostgres(t *testing.T) {
	mgr := newMemoArea(t)
	ctx := core.WithSystemContext(context.Background())
	db := mgr.Database.WithContext(ctx).Begin()
	require.NoError(t, db.Error)
	t.Cleanup(func() { require.NoError(t, db.Rollback().Error) })
	owner := rdb.QuoteIdentifier(fmt.Sprintf("purge_owner_%d", time.Now().UnixNano()))
	legacyName := fmt.Sprintf("purge_legacy_%d", time.Now().UnixNano())
	legacy := rdb.QuoteIdentifier(legacyName)
	operatorOwner := rdb.QuoteIdentifier(fmt.Sprintf("purge_operator_%d", time.Now().UnixNano()))
	require.NoError(t, db.Exec("CREATE ROLE "+owner).Error)
	require.NoError(t, db.Exec("CREATE ROLE "+legacy).Error)
	require.NoError(t, db.Exec("CREATE ROLE "+operatorOwner).Error)
	require.NoError(t, db.Exec("GRANT CREATE ON DATABASE "+rdb.QuoteIdentifier(mgr.Microservice.InstanceId)+" TO "+owner).Error)
	require.NoError(t, db.Exec(`GRANT USAGE ON SCHEMA "fence-memo" TO `+legacy).Error)
	require.NoError(t, db.Exec(`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA "fence-memo" TO `+legacy).Error)
	require.NoError(t, db.Exec("SET LOCAL ROLE "+owner).Error)
	// Stand in for a future migration. Roll back the catalog changes along with
	// the fixture rows, since none of this DDL belongs in the v1.12 chain.
	require.NoError(t, db.Exec(`CREATE SCHEMA "device-state"`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "device-state".device_state_migrations (id text PRIMARY KEY)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "device-state".purged_tenants (
		token text, epoch timestamptz, planted_at timestamptz, completed_at timestamptz, PRIMARY KEY (token, epoch)
	)`).Error)
	shared := []string{"bootstrap", "worker_leases", "bucket_leases", "relay_leases", "relay_progress", "bucket_checkpoints"}
	ledgers := []string{"source_dedup", "source_dispositions"}
	projections := []string{"device_states", "latest_measurement_texts", "latest_measurements", "latest_locations", "dropped_measurements", "pending_ownerships"}
	for _, suffix := range shared {
		table := `"device-state".projection_affinity_` + suffix
		require.NoError(t, db.Exec(`CREATE TABLE `+table+` (id bigint PRIMARY KEY)`).Error)
		require.NoError(t, db.Exec(`INSERT INTO `+table+` VALUES (1)`).Error)
	}
	for _, suffix := range ledgers {
		table := `"device-state".projection_affinity_` + suffix
		require.NoError(t, db.Exec(`CREATE TABLE `+table+` (tenant_id varchar(128) PRIMARY KEY)`).Error)
		require.NoError(t, db.Exec(`INSERT INTO `+table+` VALUES ('affinity-purge'), ('affinity-keep')`).Error)
	}
	for _, projection := range projections {
		table := `"device-state".` + rdb.QuoteIdentifier(projection)
		require.NoError(t, db.Exec(`CREATE TABLE `+table+` (tenant_id text PRIMARY KEY)`).Error)
		require.NoError(t, db.Exec(`INSERT INTO `+table+` VALUES ('affinity-purge'), ('affinity-keep')`).Error)
	}
	require.NoError(t, db.Exec(`CREATE TABLE "device-state".audit_events
		(tenant_id text PRIMARY KEY, actor text, entity_label text, on_behalf_of text)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "device-state".audit_events VALUES
		('affinity-purge', 'erase me', 'entity', 'principal'), ('affinity-keep', 'keep me', 'entity', 'principal')`).Error)

	epoch := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	require.NoError(t, rdb.InstallAffinityPurge(db, legacyName))
	for _, suffix := range shared {
		require.NoError(t, db.Exec(`GRANT SELECT ON "device-state".projection_affinity_`+suffix+` TO `+legacy).Error)
	}
	// Use the ledger types so this overload is an exact match. The canary keeps
	// normal equality semantics and records whether the sweep invoked it.
	require.NoError(t, db.Exec(`GRANT USAGE, CREATE ON SCHEMA "device-state" TO `+operatorOwner).Error)
	require.NoError(t, db.Exec("SET LOCAL ROLE "+operatorOwner).Error)
	require.NoError(t, db.Exec(`CREATE FUNCTION "device-state".purge_test_equal(pg_catalog.varchar, pg_catalog.text)
		RETURNS pg_catalog.bool LANGUAGE plpgsql AS $canary$
		BEGIN
			PERFORM pg_catalog.set_config('devicechain.test_purge_operator', 'called', true);
			RETURN $1::pg_catalog.text OPERATOR(pg_catalog.=) $2;
		END;
		$canary$`).Error)
	require.NoError(t, db.Exec(`CREATE OPERATOR "device-state".= (
		FUNCTION = "device-state".purge_test_equal, LEFTARG = pg_catalog.varchar, RIGHTARG = pg_catalog.text
	)`).Error)
	require.NoError(t, db.Exec("SET LOCAL ROLE "+legacy).Error)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.PlantFence(ctx, db, plan, "affinity-purge", epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.PlantFence(ctx, db, plan, "affinity-keep", epoch, epoch, nil)
	require.NoError(t, err)
	// A re-plant of a standing fence writes no new row version through the routine either.
	// Each PlantFence is a savepoint of its own here, so an update would move both.
	standingKeep := readFenceVersion(t, db, "device-state", "affinity-keep")
	_, err = tenantpurge.PlantFence(ctx, db, plan, "affinity-keep", epoch, epoch, nil)
	require.NoError(t, err)
	replanted := readFenceVersion(t, db, "device-state", "affinity-keep")
	require.Equal(t, standingKeep.Xmin, replanted.Xmin, "the routine re-wrote a standing fence")
	require.Equal(t, standingKeep.Ctid, replanted.Ctid, "the routine re-wrote a standing fence")
	var writeable bool
	require.NoError(t, db.Raw(`SELECT has_table_privilege(current_user, '"device-state".purged_tenants', 'INSERT,UPDATE')
		OR has_table_privilege(current_user, '"device-state".device_states', 'DELETE')`).Scan(&writeable).Error)
	require.False(t, writeable)
	res, err := tenantpurge.Sweep(ctx, db, plan, "affinity-purge", epoch, nil)
	require.NoError(t, err)
	require.EqualValues(t, len(ledgers)+len(projections), res.Rows)
	require.EqualValues(t, 1, res.Retained())
	var operatorCalled bool
	require.NoError(t, db.Raw(`SELECT COALESCE(pg_catalog.current_setting('devicechain.test_purge_operator', true) = 'called', false)`).Scan(&operatorCalled).Error)
	require.False(t, operatorCalled, "the sweep resolved equality through the ledger schema")
	res, err = tenantpurge.Residue(ctx, db, plan, "affinity-purge", epoch)
	require.NoError(t, err)
	require.Zero(t, res.Rows)
	require.Zero(t, res.Retained())
	var retained []string
	require.NoError(t, db.Raw(`SELECT tenant_id FROM "device-state".audit_events WHERE actor = '' ORDER BY tenant_id`).Scan(&retained).Error)
	require.Equal(t, []string{tenantpurge.RetainedTenant("affinity-purge", epoch)}, retained)
	require.NoError(t, tenantpurge.LiftFence(ctx, db, plan, "affinity-purge", epoch.Add(time.Minute), nil))
	var standing []string
	require.NoError(t, db.Raw(`SELECT token FROM "device-state".purged_tenants WHERE completed_at IS NULL ORDER BY token`).Scan(&standing).Error)
	require.Equal(t, []string{"affinity-keep"}, standing)
	_, err = tenantpurge.PlantFence(ctx, db, plan, "affinity-purge", epoch, epoch, nil)
	require.NoError(t, err, "replanting the same epoch reopens its fence")
	require.NoError(t, db.Raw(`SELECT token FROM "device-state".purged_tenants WHERE completed_at IS NULL ORDER BY token`).Scan(&standing).Error)
	require.Equal(t, []string{"affinity-keep", "affinity-purge"}, standing)
	for _, suffix := range shared {
		var id []int64
		require.NoError(t, db.Raw(fmt.Sprintf(`SELECT id FROM "device-state".projection_affinity_%s`, suffix)).Scan(&id).Error)
		require.Equal(t, []int64{1}, id, suffix)
	}
	for _, suffix := range ledgers {
		var tenants []string
		require.NoError(t, db.Raw(fmt.Sprintf(`SELECT tenant_id FROM "device-state".projection_affinity_%s`, suffix)).Scan(&tenants).Error)
		require.Equal(t, []string{"affinity-keep"}, tenants, suffix)
	}

	require.NoError(t, db.Exec("SET LOCAL ROLE "+owner).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "device-state".projection_affinity_unplanned (id bigint)`).Error)
	require.NoError(t, db.Exec("SET LOCAL ROLE "+legacy).Error)
	plan, err = tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "affinity-keep", epoch, nil)
	var unclassified *tenantpurge.ErrUnclassified
	require.ErrorAs(t, err, &unclassified)
	require.ErrorContains(t, err, "device-state.projection_affinity_unplanned")
	_, err = tenantpurge.Residue(ctx, db, plan, "affinity-keep", epoch)
	require.ErrorAs(t, err, &unclassified)
}
