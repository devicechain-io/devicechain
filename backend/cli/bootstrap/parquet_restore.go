// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

// A single DO statement commits the fences together. Older backups may
// predate any of these tables. Schema and data errors must reach bootstrap.
const parquetRestoreSQL = `DO $hold$
BEGIN
 IF EXISTS (SELECT FROM pg_catalog.pg_attribute
             WHERE attrelid = to_regclass('"event-management".parquet_exports')
               AND attname = 'delivery' AND NOT attisdropped) THEN
   UPDATE "event-management".parquet_exports
      SET enabled = false, delivery = 'RESTORE_HOLD', revision = revision + 1
    WHERE delivery <> 'CLOSED' AND (delivery <> 'RESTORE_HOLD' OR enabled);
 END IF;
 IF to_regclass('"event-management".parquet_runs') IS NOT NULL THEN
   UPDATE "event-management".parquet_runs
      SET epoch = epoch + 1, lease_owner = '', lease_until = timestamptz '1970-01-01 00:00:00+00'
    WHERE state = 'ACTIVE' AND (lease_owner <> '' OR lease_until > timestamptz '1970-01-01 00:00:00+00');
 END IF;
 IF to_regclass('"event-management".parquet_destinations') IS NOT NULL THEN
   -- Startup checks a live envelope before serving requests. Remove only
   -- the tenant handles pinned by these destinations, even on a replay.
   DELETE FROM "event-management".secrets AS s
    WHERE s.scope = 'tenant' AND EXISTS (
      SELECT 1 FROM "event-management".parquet_destinations AS d
       WHERE s.tenant_id = d.tenant_id AND s.name = d.credential_ref
         AND s.name LIKE 'parquet/%');
   -- Advance once, including untested credentials. Keep the stale handle
   -- so the next save can replace it without reusing its generation.
   UPDATE "event-management".parquet_destinations
      SET probed_generation = 0, generation = generation + 1
    WHERE probed_generation <> 0 OR credential_ref = 'parquet/' || destination_id || '/' || generation;
 END IF;
END
$hold$;`
