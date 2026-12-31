// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

// A single DO statement commits the fences together. Older backups may
// predate any of these tables. Schema and data errors must reach bootstrap.
const parquetRestoreSQL = `DO $hold$
BEGIN
 IF to_regclass('"event-management".parquet_exports') IS NOT NULL THEN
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
   -- Leave the old reference for SaveDestination to retire. Bump once,
   -- even for untested credentials. A new probe alone cannot renew it.
   UPDATE "event-management".parquet_destinations
      SET probed_generation = 0, generation = generation + 1
    WHERE probed_generation <> 0 OR credential_ref = 'parquet/' || destination_id || '/' || generation;
 END IF;
END
$hold$;`
