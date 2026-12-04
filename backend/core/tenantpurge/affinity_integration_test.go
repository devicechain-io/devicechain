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
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestProjectionAffinityPurgeOnPostgres(t *testing.T) {
	mgr := newMemoArea(t)
	ctx := core.WithSystemContext(context.Background())
	db := mgr.Database.WithContext(ctx).Begin()
	require.NoError(t, db.Error)
	t.Cleanup(func() { require.NoError(t, db.Rollback().Error) })
	// Stand in for a future migration. Roll back the catalog changes along with
	// the fixture rows, since none of this DDL belongs in the v1.12 chain.
	require.NoError(t, db.Exec(`CREATE SCHEMA "device-state"`).Error)
	shared := []string{"bootstrap", "worker_leases", "bucket_leases", "relay_leases", "relay_progress", "bucket_checkpoints"}
	ledgers := []string{"source_dedup", "source_dispositions"}
	for _, suffix := range shared {
		table := `"device-state".projection_affinity_` + suffix
		require.NoError(t, db.Exec(`CREATE TABLE `+table+` (id bigint PRIMARY KEY)`).Error)
		require.NoError(t, db.Exec(`INSERT INTO `+table+` VALUES (1)`).Error)
	}
	for _, suffix := range ledgers {
		table := `"device-state".projection_affinity_` + suffix
		require.NoError(t, db.Exec(`CREATE TABLE `+table+` (tenant_id text PRIMARY KEY)`).Error)
		require.NoError(t, db.Exec(`INSERT INTO `+table+` VALUES ('affinity-purge'), ('affinity-keep')`).Error)
	}

	epoch := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	res, err := tenantpurge.Sweep(ctx, db, plan, "affinity-purge", epoch, nil)
	require.NoError(t, err)
	require.EqualValues(t, len(ledgers), res.Rows)
	res, err = tenantpurge.Residue(ctx, db, plan, "affinity-purge", epoch)
	require.NoError(t, err)
	require.Zero(t, res.Rows)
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

	require.NoError(t, db.Exec(`CREATE TABLE "device-state".projection_affinity_unplanned (id bigint)`).Error)
	plan, err = tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "affinity-keep", epoch, nil)
	var unclassified *tenantpurge.ErrUnclassified
	require.ErrorAs(t, err, &unclassified)
	require.ErrorContains(t, err, "device-state.projection_affinity_unplanned")
	_, err = tenantpurge.Residue(ctx, db, plan, "affinity-keep", epoch)
	require.ErrorAs(t, err, &unclassified)
}
