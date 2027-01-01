// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"fmt"
	"testing"

	"gorm.io/gorm"
)

func seedTenantEventManagement(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "event-management".parquet_exports
		(tenant_id, token, enabled, coverage_start, revision, incarnation)
		VALUES (?, 'drill', true, now(), 1, '0001-01-01 UTC')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".parquet_markers
		(tenant_id, export_id, batch_id, earliest, latest, count)
		VALUES (?, 'drill', ?, now(), now(), 1)`, tenant, base+1)
	mustExec(t, db, `INSERT INTO "event-management".parquet_jobs
		(tenant_id, incarnation, export_id, revision, destination_id, schedule, next_cycle)
		VALUES (?, '0001-01-01 UTC', 'drill', 1, 'dest', 'HOURLY', now())`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".parquet_runs
		(tenant_id, run_id, incarnation, export_id, revision, destination_id, cycle, part, state,
		 lease_owner, epoch, lease_until, error_class, created_at, replay)
		VALUES (?, 'run', '0001-01-01 UTC', 'drill', 1, 'dest', now(), 0, 'ACTIVE', 'pod', 1, now(), '', now(), '{}'::bytea)`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".parquet_destinations
		(tenant_id, incarnation, destination_id, endpoint, region, bucket, prefix, generation, credential_ref, probed_generation)
		VALUES (?, '0001-01-01 UTC', 'dest', 'https://drill.invalid', 'r', 'b', 'exports/dest/', 1, 'parquet/dest/1', 0)`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".secrets
		(created_at, updated_at, tenant_id, scope, name, ciphertext, nonce, wrapped_dek, kek_version, alg)
		VALUES (now(), now(), ?, 'tenant', 'parquet/dest/1', '\x01', '\x01', '\x01', 1, 'drill')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".parquet_parts
		(tenant_id, run_id, kind, ordinal, state, day, window_start, window_end, first_occurred_time, first_payload_id,
		 last_occurred_time, last_payload_id, encoder_version, object_key, length, sha256, row_count)
		VALUES (?, 'run', 'DATA', 1, 'FROZEN', now(), now(), now(), now(), '\x01', now(), '\x01', '1', 'k', 1, '\x01', 1),
		       (?, 'run', 'DATA', 2, 'VERIFIED', now(), now(), now(), now(), '\x01', now(), '\x01', '1', 'k', 1, '\x01', 1)`, tenant, tenant)
	mustExec(t, db, `INSERT INTO "event-management".parquet_run_markers
		(tenant_id, export_id, batch_id, run_id) VALUES (?, 'drill', ?, 'run')`, tenant, base+1)
	mustExec(t, db, `INSERT INTO "event-management".parquet_gaps
		(tenant_id, run_id, batch_id, earliest, latest, expected, new_rows, already_published, missing, reason)
		VALUES (?, 'run', ?, now(), now(), 1, 0, 0, 1, 'SOURCE_MISSING')`, tenant, base+1)
	mustExec(t, db, `INSERT INTO "event-management".tenant_usage_dimensions (tenant_id, day, kind, epoch, count)
		VALUES (?, '2026-11-01', 'registered_devices', now(), 7),
		       (?, '2026-11-01', 'commands_accepted', now(), 11)`, tenant, tenant)
	// Telemetry, which is the shape nothing else here has: a hypertable whose rows are
	// ALSO copied into a continuous aggregate's materialization. Three buckets a minute
	// apart, so the aggregate has something to group.
	for i := 0; i < 3; i++ {
		mustExec(t, db, `INSERT INTO "event-management".measurement_events
		               (tenant_id, event_id, payload_id, device_token, event_type,
		                occurred_time, name, value)
		             VALUES (?, ?, ?, ?, 1, now() - make_interval(mins => ?), 'temp', 20.5)`,
			tenant, []byte(fmt.Sprintf("%s-evt-%d", tenant, i)),
			[]byte(fmt.Sprintf("%s-pay-%d", tenant, i)), tenant+"-dev", 10+i)
	}
	// The failed-events index: a hypertable of its own with no continuous aggregate behind it,
	// holding what the platform refused for the tenant. A deleted tenant leaves ZERO of these
	// rows, and the purge reaches the table by its tenant column rather than by being named
	// anywhere, which is the claim this seed exists to make concrete.
	for i := 0; i < 2; i++ {
		mustExec(t, db, `INSERT INTO "event-management".failed_event_records
		               (tenant_id, row_id, occurred_time, record_seq, source_area, reason, device_token, error, payload_retained)
		             VALUES (?, ?, now() - make_interval(mins => ?), ?, 'device-management', 3, ?, 'no such device', true)`,
			tenant, fmt.Sprintf("%s-row-%d", tenant, i), 10+i, base+i, tenant+"-ghost")
	}
	mustExec(t, db, `INSERT INTO "event-management".tenant_usage_coverage_generations
		(tenant_id, epoch, generation, first_hour, sources)
		VALUES (?, '0001-01-01 UTC', 'drill', '2026-12-11 00:00 UTC', '{}')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".tenant_usage_coverage_hours
		(tenant_id, epoch, generation, hour, sources)
		VALUES (?, '0001-01-01 UTC', 'drill', '2026-12-11 00:00 UTC', '{}')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".tenant_usage_coverage_receipts
		(tenant_id, epoch, generation, source, receipt, hour, outcome, device_token)
		VALUES (?, '0001-01-01 UTC', 'drill', 'http', 'event-1', '2026-12-11 00:00 UTC', 'stored', 'device-1')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_budgets (tenant_id) VALUES (?)`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_jobs
		(tenant_id, id, request_id, selectors, actor, truncated, created_at)
		VALUES (?, ?, 'request', '{}', 'actor@example.test', false, now())`, tenant, tenant+"-job")
	mustExec(t, db, `INSERT INTO "event-management".replay_items
		(tenant_id, job_id, "position", failure_id, status, detail_code, generation, claim_until)
		VALUES (?, ?, 0, 'failure', 'REPLAYED', 'COMMITTED', 1, now())`, tenant, tenant+"-job")
	mustExec(t, db, `INSERT INTO "event-management".replay_receipts
		(tenant_id, incarnation, source, created_at) VALUES (?, 12, 'inbound-events:1:2:0', now())`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_quota_accounts
		(tenant_id, generation, rate_per_second, burst, free, reserved, refill_at)
		VALUES (?, 1, 100, 100, 90, 10, now())`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_quota_registrations
		(tenant_id, holder, scope) VALUES (?, 'pod/1', 'mqtt')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_quota_reservations
		(tenant_id, id, request_id, holder, scope, generation, tokens, state, created_at)
		VALUES (?, 'reservation', 'request', 'pod/1', 'mqtt', 1, 10, 'OPEN', now())`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_coverage_inventories
		(tenant_id, revision, updated_at) VALUES (?, 2, now())`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_coverage_owners
		(tenant_id, owner, revision, taken_at) VALUES (?, 'event-sources', 1, now())`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_coverage_routes
		(tenant_id, owner, route_key, class, bypassable, declared_at)
		VALUES (?, 'event-sources', 'mqtt', 'device-mqtt', false, now())`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_coverage_proofs
		(tenant_id, owner, route_key, stream, stream_generation, accounting_generation, source_holder,
		 first_sequence, revision, attested_at, expires_at)
		VALUES (?, 'event-sources', 'mqtt', 'inbound-events', 1, 1, 'pod/1', 1, 2, now(), now() + interval '1 hour')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_coverage_replicas
		(tenant_id, owner, replica, incarnation, revision, taken_at, expires_at)
		VALUES (?, 'event-sources', 'event-sources-0', 1, 2, now(), now() + interval '15 minutes')`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_coverage_replica_routes
		(tenant_id, owner, replica, route_key, class, bypassable)
		VALUES (?, 'event-sources', 'event-sources-0', 'mqtt', 'device-mqtt', false)`, tenant)
	mustExec(t, db, `INSERT INTO "event-management".replay_coverage_replica_routes
		(tenant_id, owner, replica, route_key, class, bypassable, hooked)
		VALUES (?, 'event-sources', 'event-sources-0', 'mqtt', 'unbound-http', false, true)`, tenant)
}
