// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowEventManagement = rawAreaAllowList{
	sql: []siteEntry{
		{
			Path: "backend/services/event-management/processor/parquet/metrics.go", Func: "Metrics.sample", Count: 4,
			Why: "read-only instance totals under system context for delivery, settlement, backlog and marker storage. " +
				"Membership joins include tenant_id. Only aggregates by fixed delivery state leave the sampler.",
		},
		{
			Path: "backend/services/event-management/model/parquet_capture.go", Func: "requireParquetCapture", Count: 1,
			Why: "reads the trigger catalog of the measurements table; touches no rows of it",
		},
		{
			Path: "backend/services/event-management/model/parquet_capture.go", Func: "reconcileParquetCapture", Count: 1,
			Why: "DDL installing the three export capture triggers from constants in the same file; touches no rows. " +
				"The trigger bodies match each row by its own tenant_id",
		},
		{
			Path: "backend/services/event-management/model/parquet_read.go", Func: "Api.MeasurementChunks", Count: 1,
			Why: "reads the time ranges of the measurement chunks from the TimescaleDB catalog, which are the same for " +
				"every tenant; touches no rows",
		},
		{
			Path: "backend/services/event-management/model/analytics.go", Func: "ReconcileAnalyticsSurface", Count: 2,
			Why: "role catalog lookup and the grant/revoke statements that reconcile the analytics surface; " +
				"the analytics views enforce their own tenant filter in SQL, and these statements read no rows",
		},
		{
			Path: "backend/services/event-management/model/analytics.go", Func: "execAnalyticsFunction", Count: 1,
			Why: "DDL creating the analytics tenant-resolving function; touches no rows",
		},
		{
			Path: "backend/services/event-management/model/analytics.go", Func: "execAnalyticsSurface", Count: 1,
			Why: "DDL (re)creating the analytics views; issues no grants and touches no rows",
		},
		{
			Path: "backend/services/event-management/model/lifecycle.go", Func: "execLifecycleStep", Count: 1,
			Why: "installs INSTANCE-WIDE TimescaleDB chunk, compression and retention policies on the raw " +
				"hypertables and the measurement_rollups continuous aggregate, one call per policy statement " +
				"(applyOne, applyRetention and applyRollupRetention all route their best-effort statements " +
				"through it). The retention policy deletes every tenant's rows by age, by operator opt-in; " +
				"it is table-level configuration with no tenant predicate by design; it reads and writes no row itself",
		},
		{
			Path: "backend/services/event-management/model/lifecycle.go", Func: "applyRetention", Count: 1,
			Why: "the disable path's one direct Exec: removes the INSTANCE-WIDE retention policy and fails " +
				"closed when the removal fails. Table-level configuration with no tenant predicate by design",
		},
		{
			Path: "backend/services/event-management/model/rollup_hourly.go", Func: "Api.orderNames", Count: 1,
			Why: "sorts a list of measurement NAMES the read already returned, in the database's own collation: a " +
				"VALUES list of bound text values with no table in it, so it reads and writes no row of any tenant",
		},
		{
			Path: "backend/services/event-management/processor/backfill/hourly.go", Func: "hourlyDBProgress.bounds", Count: 1,
			Why: "the hour backfill finds the EARLIEST bucket any tenant still holds, under a system context, to " +
				"set the floor of a refresh that is itself instance-wide (a continuous aggregate refresh has no " +
				"tenant predicate): constant text returning one min() timestamp, no row of any tenant leaves it",
		},
		{
			Path: "backend/services/event-management/model/usage.go", Func: "rollupHour", Count: 4,
			Why: "the usage rollup reads EVERY tenant's events for one hour on purpose, under a system context, " +
				"and writes per-tenant rows: the hour statement GROUPs BY tenant_id and inserts the device set " +
				"keyed (tenant_id, day, device_token), the day derivation groups the hourly rows by tenant_id and " +
				"counts the device set through an explicit d.tenant_id = h.tenant_id, and the two clears delete " +
				"by hour or day (plus a tenant_id correlation) to replace what is recomputed. Each statement is " +
				"constant text with only the hour, day, floor and clock bound, and the hour statement skips any " +
				"tenant whose erasure fence stands. No count can mix two tenants; the two-tenant integration test " +
				"(usage_integration_test.go) reuses one device token across tenants to prove it",
		},
		{
			Path: "backend/services/event-management/model/parquet.go", Func: "Api.changeParquetPage", Count: 1,
			Why: "a fixed LOCK TABLE statement that reads and writes no rows. A first enrollment has no row to lock yet, " +
				"so the table lock makes the erasure sweep wait. The epoch read and the insert after it stay tenant scoped.",
		},
		{
			Path: "backend/services/event-management/model/usage.go", Func: "initUsageState", Count: 1,
			Why: "reads the TimescaleDB chunk catalog (timescaledb_information.chunks) for the newest compressed " +
				"chunk of the events hypertable; 'events' appears only as the catalog's hypertable_name literal, " +
				"and the statement reads no event row and no tenant's data",
		},
		{
			Path: "backend/services/event-management/model/usage.go", Func: "Api.PruneUsageWorkingTables", Count: 2,
			Why: "deletes the usage rollup's WORKING rows (tenant_usage_hourly, tenant_usage_devices) of every " +
				"tenant under a system context. A day must be behind the retention cutoff and the saved cursor " +
				"and have all hours final in the instance-wide ledger. The deletes leave the daily record intact",
		},
		{
			Path: "backend/services/event-management/model/usage_coverage.go", Func: "Api.usageCoverageWrite", Count: 1,
			Why: "a fixed LOCK TABLE statement that reads and writes no rows. Starting coverage can have no generation row " +
				"to lock yet, so the table lock makes the erasure sweep wait and the subsequent epoch read and insert stay tenant scoped.",
		},
		{
			Path: "backend/services/event-management/processor/backfill/statement_timeout.go", Func: "setStatementTimeout", Count: 1,
			Why: "ddl-catalog: a plain session SET statement_timeout that touches no table; the only formatted " +
				"part is an integer of milliseconds. It stays a plain SET because set_config with a parameter " +
				"needs a prepare round trip, which is what this helper avoids",
		},
	},
}
