// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
)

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
 IF EXISTS (SELECT FROM parquet_exports WHERE delivery='RESTORE_HOLD')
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
CREATE TABLE parquet_destinations (generation bigint, probed_generation bigint, credential_ref text, destination_id text);
INSERT INTO parquet_destinations VALUES (42, 42, 'parquet/d/42', 'd'), (3, 0, 'parquet/e/3', 'e');`

const parquetRestoreEvidence = `
DO $check$
BEGIN
 IF (SELECT count(*) FROM parquet_exports WHERE delivery='RESTORE_HOLD' AND NOT enabled AND revision IN (2,6)) <> 2
 OR NOT EXISTS (SELECT FROM parquet_exports WHERE delivery='CLOSED' AND revision=3)
 OR NOT EXISTS (SELECT FROM parquet_runs WHERE state='ACTIVE' AND epoch=8 AND lease_owner='' AND lease_until < now())
 OR NOT EXISTS (SELECT FROM parquet_runs WHERE state='PUBLISHED' AND epoch=2)
 OR (SELECT count(*) FROM parquet_destinations WHERE probed_generation=0 AND generation IN (43,4)) <> 2
 THEN RAISE EXCEPTION 'incomplete Parquet restore hold'; END IF;
END
$check$;`
