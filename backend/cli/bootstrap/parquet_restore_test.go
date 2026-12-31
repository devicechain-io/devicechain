// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

// Exercise the actual DELETE even on builders without PostgreSQL.
func TestParquetRestoreSecretIsolation(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil).Begin()
	require.NoError(t, db.Error)
	defer db.Rollback()
	require.NoError(t, db.Exec(`ATTACH DATABASE ':memory:' AS "event-management"`).Error)
	require.NoError(t, db.Exec(parquetCredentials).Error)
	_, tail, found := strings.Cut(parquetRestoreSQL, "DELETE FROM ")
	require.True(t, found)
	statement, _, _ := strings.Cut(tail, ";")
	require.NoError(t, db.Exec("DELETE FROM " + statement).Error)
	var survivors []string
	require.NoError(t, db.Raw(`SELECT tenant_id || ':' || name FROM "event-management".secrets ORDER BY 1`).Scan(&survivors).Error)
	require.Equal(t, []string{":parquet/d/42", "a:other", "b:parquet/d/42"}, survivors)
}

func TestParquetRestoreBeforeDelivery(t *testing.T) {
	ctx := t.Context()
	db, _ := superuserConn(t)
	tx, err := db.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `CREATE SCHEMA "event-management";
		CREATE TABLE "event-management".parquet_exports (enabled boolean);
		INSERT INTO "event-management".parquet_exports VALUES (true)`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, parquetRestoreSQL)
	require.NoError(t, err)
}

func TestParquetRestoreSQL(t *testing.T) {
	ctx := t.Context()
	db, _ := superuserConn(t)
	tx, err := db.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, parquetRestoreFixture)
	require.NoError(t, err)
	// A failure at the destination must roll back both earlier updates.
	_, err = tx.Exec(ctx, `ALTER TABLE "event-management".parquet_destinations
		ADD CONSTRAINT fail_hold CHECK (probed_generation > 0) NOT VALID`)
	require.NoError(t, err)
	save, err := tx.Begin(ctx)
	require.NoError(t, err)
	_, err = save.Exec(ctx, parquetRestoreSQL)
	require.Error(t, err)
	require.NoError(t, save.Rollback(ctx))
	_, err = tx.Exec(ctx, `ALTER TABLE "event-management".parquet_destinations DROP CONSTRAINT fail_hold`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `DO $check$ BEGIN
 IF (SELECT count(*) FROM secrets) <> 5
 OR EXISTS (SELECT FROM parquet_exports WHERE delivery='RESTORE_HOLD')
 OR NOT EXISTS (SELECT FROM parquet_runs WHERE lease_owner='old' AND epoch=7)
 THEN RAISE EXCEPTION 'partial Parquet hold'; END IF;
END $check$;`)
	require.NoError(t, err)
	for range 2 {
		_, err = tx.Exec(ctx, parquetRestoreSQL)
		require.NoError(t, err)
	}
	_, err = tx.Exec(ctx, parquetRestoreEvidence)
	require.NoError(t, err)
}

const parquetRestoreFixture = `
CREATE SCHEMA "event-management";
SET LOCAL search_path = "event-management", pg_catalog;
CREATE TABLE parquet_exports (delivery text, enabled boolean, revision bigint);
INSERT INTO parquet_exports VALUES ('ACTIVE', true, 1), ('CLOSED', false, 3), ('DRAINING', false, 5);
CREATE TABLE parquet_runs (state text, epoch bigint, lease_owner text, lease_until timestamptz);
INSERT INTO parquet_runs VALUES ('ACTIVE', 7, 'old', now() + interval '1 day'), ('PUBLISHED', 2, '', now());
` + parquetCredentials

const parquetCredentials = `
CREATE TABLE "event-management".parquet_destinations (tenant_id varchar, generation bigint, probed_generation bigint, credential_ref text, destination_id text);
INSERT INTO "event-management".parquet_destinations VALUES ('a',42,42,'parquet/d/42','d'), ('b',3,0,'parquet/e/3','e');
CREATE TABLE "event-management".secrets (tenant_id varchar, scope text, name text);
INSERT INTO "event-management".secrets VALUES ('a','tenant','parquet/d/42'), ('b','tenant','parquet/e/3'),
 ('b','tenant','parquet/d/42'), ('a','tenant','other'), ('','instance','parquet/d/42');`

const parquetRestoreEvidence = `
DO $check$
BEGIN
 IF (SELECT count(*) FROM secrets) <> 3
 OR NOT EXISTS (SELECT FROM secrets WHERE tenant_id='b' AND name='parquet/d/42')
 OR NOT EXISTS (SELECT FROM secrets WHERE scope='instance')
 OR NOT EXISTS (SELECT FROM secrets WHERE name='other')
 OR (SELECT count(*) FROM parquet_exports WHERE delivery='RESTORE_HOLD' AND NOT enabled AND revision IN (2,6)) <> 2
 OR NOT EXISTS (SELECT FROM parquet_exports WHERE delivery='CLOSED' AND revision=3)
 OR NOT EXISTS (SELECT FROM parquet_runs WHERE state='ACTIVE' AND epoch=8 AND lease_owner='' AND lease_until < now())
 OR NOT EXISTS (SELECT FROM parquet_runs WHERE state='PUBLISHED' AND epoch=2)
 OR (SELECT count(*) FROM parquet_destinations WHERE probed_generation=0 AND generation IN (43,4)) <> 2
 THEN RAISE EXCEPTION 'incomplete Parquet restore hold'; END IF;
END
$check$;`
