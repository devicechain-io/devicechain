// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

const (
	cdMigration   = "backend/services/command-delivery/model/migration_"
	dmMigration   = "backend/services/device-management/schema/migration_"
	umMigration   = "backend/services/user-management/schema/migration_"
	providerFence = "the provider holds the lease check and migration chain in one outer transaction, so the helper cannot own or retry it"
)

// rawSQLAllowList is the complete set of functions permitted to run raw SQL that names a
// tenant-scoped table or whose SQL is not statically readable. Every entry is one
// statement somebody read and judged; see siteEntry for the anchor and the counting rule.
//
// 🔴 AN ENTRY STEPS AROUND THE TENANT PREDICATE. Raw and Exec statements are invisible to
// the tenant-scope callback, so the reason beside each entry is the ONLY thing standing
// between the statement and every tenant's rows. Categories, as they stand:
//
//   - erasure: tenantpurge sweeps and fences span tenants on purpose and bind their own
//     tenant predicate, under a system context.
//   - ddl-catalog: DDL, grants, catalog and Timescale policy statements. They touch no
//     tenant row at all; the SQL is "dynamic" only because the identifier is formatted in.
//   - control-plane: user-management statements over instance-scoped rows (including a join
//     table that is tenant-bearing only through its parent).
//   - not-sql: an Exec that is not a database call (the GraphQL executor).
//   - tenant-write: the column-array insert, the one raw statement that WRITES tenant
//     rows. Its text is built from the model's schema, and its tenant is bound from the
//     context after the checks a gorm Create runs; see core/rdb/insert_columns.go.
//   - metering: the usage rollup, which aggregates every tenant's events into per-tenant rows
//     under a system context, grouping and keying by tenant_id at every step.
//   - candidates: the automation reconciler's one cross-tenant READ, which returns hints only.
//   - qualification: read-only, tenant-bound projections of the disposable handoff rig's owner databases.
var rawSQLAllowList = []siteEntry{
	// Existing migration lock sites. Pin their counts
	// so a second statement cannot inherit a reviewed exception.
	{"backend/core/controljournal/migration_guard_arm_v118.go", "ArmGuardV118", 1, "frozen v1.18.0 trigger callback shared by both owners"},
	{umMigration + "control_policy_v20.go", "NewControlPolicyV20", 1, providerFence},
	{umMigration + "control_policy_epoch.go", "NewControlPolicyEpochGuard", 1, providerFence},
	{dmMigration + "device_credential_prior_unit.go", "NewDeviceCredentialPriorUnitSchema", 1, "row wait in the separate three-attempt backfill"},
	{dmMigration + "control_writer_admission.go", "<package-level>", 3, "runtime writer and floor functions"},
	{cdMigration + "control_writer_admission.go", "<package-level>", 3, "runtime writer and floor functions"},
	{cdMigration + "unit_admission.go", "NewUnitAdmissionSchema", 1, "local timeout for creation of the new gates table"},
	{"backend/services/update-management/schema/migration_unit_admission.go", "NewUnitAdmissionSchema", 1, "local timeout for creation of the new gates table"},
	{cdMigration + "control_owner_v20.go", "commandMigrationV20", 1, "existing command catalog transaction timeout"},
	{cdMigration + "control_owner_v20.go", "NewCommandOwnerV20", 1, "verify both new owner tables together"},
	{dmMigration + "control_identity_v20.go", "ownerMigration", 1, "existing owner catalog transaction timeout"},
	{dmMigration + "control_identity_v20.go", "<package-level>", 1, "verify both new owner tables together"},
	{dmMigration + "control_configuration_guard.go", "NewControlConfigurationGuardSchema", 1, "existing configuration trigger install under ownerMigration"},
	{"backend/services/update-management/schema/migration_control_issuers.go", "NewIssuerSchema", 2, "create and verify four new tables under one lock, which no released pod writes"},
	{cdMigration + "control_external_history.go", "NewControlExternalHistorySchema", 1, "create, comment and verify a new table under one lock, which no released pod writes"},
	{cdMigration + "control_recovery.go", "NewControlRecoverySchema", 1, "verify the new recovery tables together"},
	{dmMigration + "control_recovery.go", "NewControlRecoverySchema", 1, "verify the new recovery tables together"},
	{cdMigration + "control_route_exclusions.go", "NewControlRouteExclusionSchema", 1, "verify the new route exclusion table"},
	{dmMigration + "control_route_exclusions.go", "NewControlRouteExclusionSchema", 1, "verify the new route exclusion table"},
	{umMigration + "control_catalog_v20.go", "journalMigrationV20", 1, "existing journal transaction timeout"},
	{umMigration + "control_catalog_v20.go", "installJournalTable", 1, "stabilize the existing journal on replay"},
	{umMigration + "control_abort_v20.go", "NewControlAbortV20", 1, "change the receipt constraint under journalMigrationV20"},
	{umMigration + "control_receipts_v20.go", "NewControlReceiptsV20", 1, "protect the parent during journal FK installation"},
	{umMigration + "control_placement_intervals.go", "NewControlPlacementIntervals", 1, "capture placement intervals under the existing journal transaction"},

	// --- isolated PostgreSQL writer admission fixtures (integration only) ---
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "Compatibility", Count: 4,
		Why: "the warm legacy upsert and purge witness name the two fixture tenants peer and victim " +
			"explicitly in a fresh owner database and check their projections after erasure. " +
			"The instance floor and registration rows carry an always-NULL tenant marker and are read whole",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "Catalog", Count: 1,
		Why: "the test plants fixed trigger and grant defects inside rollback-only transactions",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "Race", Count: 25,
		Why: "legacy upserts and readback bind the literal tenant peer in a disposable database. " +
			"Other probes change only the instance floor and login registrations, whose tenant marker " +
			"is always NULL, issue zero-row DELETEs on fixture tables to exercise the statement guard " +
			"before any row can be touched, refuse a registration TRUNCATE, or swap the guard routine " +
			"for a planted control and restore it",
	},

	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "revokeWhileWaiting", Count: 4,
		Why: "the READ COMMITTED revocation witness changes only this login's registration, whose tenant " +
			"marker is always NULL, and inserts one row for a literal fixture tenant bound as a parameter " +
			"in a disposable database",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "SnapshotBeforeInstall", Count: 10,
		Why: "strict snapshots opened before installation read and write literal fixture tenants in a " +
			"disposable database; the other statements raise the instance floor or swap the guard routine " +
			"for a planted control",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "tryRaise", Count: 1,
		Why: "the instance floor row only, whose tenant marker is always NULL, and rolled back",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "legacyRows", Count: 1,
		Why: "reads whole fixture tables, named by the test, in a fresh owner database",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "raiseNeedsTheLock", Count: 1,
		Why: "fixed attempts on the instance floor, whose tenant marker is always NULL, each rolled back",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "raiseMeetsReadersAndPurge", Count: 2,
		Why: "locks the instance floor and deletes for a literal tenant that has no row, in a disposable database",
	},
	{
		Path: "backend/core/test/writeradmission/postgres.go", Func: "onlyOwnerWrites", Count: 1,
		Why: "the control plants a PUBLIC insert grant on a fixture table inside a rolled-back " +
			"transaction; it reads and writes no row",
	},

	{
		Path: "backend/core/test/writeradmission/overlap.go", Func: "InstallOverlaps", Count: 1,
		Why: "the control locks fixed fixture tables in a disposable database and touches no row",
	},
	{
		Path: "backend/core/test/writeradmission/overlap.go", Func: "installResumes", Count: 2,
		Why: "locks a fixture table and upserts the literal fixture tenant peer in a disposable database",
	},
	{
		Path: "backend/core/test/writeradmission/overlap.go", Func: "overlap", Count: 2,
		Why: "the half-done transactions insert for the literal fixture tenant peer or delete for the literal " +
			"tenant victim, in a disposable database",
	},
	{
		Path: "backend/core/test/writeradmission/replay.go", Func: "HistoricalReplay", Count: 3,
		Why: "removes and rereads one migration marker, which belongs to no tenant, " +
			"and weakens one guard trigger of a disposable database as a control",
	},

	// --- ddl-catalog: the lock step of a migration ---
	{
		Path: "backend/core/rdb/busy_table.go", Func: "AlterBusyTables", Count: 4,
		Why: "reads PostgreSQL lock metadata, sets local timeouts and locks tables named in migration code, " +
			"first to drain vacuum and then in the requested mode. No tenant rows are accessed",
	},

	// --- qualification ---
	{
		Path: "backend/core/test/handoffqual/durable.go", Func: "readProjection", Count: 1,
		Why: "the offline and live handoff tests project owner-private rows independently of the serving code; " +
			"the fixture controls the SQL, binds its test tenant and runs it in a read-only Postgres snapshot. " +
			"The observer rejects projections with missing columns or rows belonging to another tenant",
	},

	// --- not-sql ---
	{
		Path: "backend/core/graphql/schema.go", Func: "Schema.Exec", Count: 1,
		Why: "the GraphQL executor's own Exec, not a database call: its first argument is a context " +
			"wrapped by execContext, which the context-first heuristic cannot see through",
	},
	{
		Path: "backend/core/test/isolationsweep/sweep.go", Func: "Run", Count: 1,
		Why: "cfg.Schema is a *graphql.Schema: this Exec runs a GraphQL document through the service's own " +
			"resolvers (the isolation sweep's negative control), not SQL",
	},
	{
		Path: "backend/core/test/isolationsweep/sweep.go", Func: "judge", Count: 2,
		Why: "cfg.Schema is a *graphql.Schema: these Execs run the probe and its missing twin as GraphQL " +
			"documents through the service's resolvers, not SQL",
	},
	{
		Path: "backend/core/test/isolationsweep/mutationwalk.go", Func: "MutationWalk", Count: 1,
		Why: "cfg.Schema is a *graphql.Schema: this Exec runs each mutation as a GraphQL document through the " +
			"service's resolvers (the write-surface walk), not SQL",
	},
	{
		Path: "backend/core/rdb/advisory_wait.go", Func: "discardConn", Count: 1,
		Why: "database/sql's Conn.Raw, not gorm's: it runs no SQL. The callback returns driver.ErrBadConn " +
			"so the pool closes the physical connection, ending a session that may still hold an advisory lock",
	},

	// --- ddl-catalog ---
	{
		Path: "backend/core/rdb/rdb.go", Func: "RdbManager.ExecuteInitialize", Count: 1,
		Why: "the fenced migration creates the functional area's schema inside the owner transaction. Only the quoted schema identifier varies and CREATE SCHEMA touches no tenant rows",
	},
	{
		Path: "backend/services/command-delivery/model/control_activation.go", Func: "legacyDispatchGuardDormant", Count: 1,
		Why: "readiness and activation inspect only PostgreSQL trigger and function metadata to verify the " +
			"v1.16 dispatch guard stays disabled with its frozen source. The command and verdict table names identify catalog entries",
	},
	{
		Path: "backend/services/command-delivery/model/control_activation.go", Func: "Api.CommandGrantsClear", Count: 1,
		Why: "the PostgreSQL SHARE lock on commands waits out in-flight claimers and reads no rows. " +
			"The subsequent SENT count uses Model(&Command{}) with the tenant predicate",
	},
	{
		Path: "backend/cli/bootstrap/provider_database.go", Func: "providerConnection.migrate", Count: 1,
		Why: "COMMENT ON DATABASE consumes the DBA's pending marker for an empty provider database. " +
			"The database name uses QuoteIdentifier and the public marker is literal-escaped. No tenant row is read or written.",
	},
	{
		Path: "backend/cli/bootstrap/disablearea_role.go", Func: "takeBackDropGrants", Count: 1,
		Why: "dcctl disable-area's take-back: REVOKE <area login> FROM <instance login>, two identifiers " +
			"quoted by pgx.Identifier.Sanitize and built only from the validated <instance>_<area> name. A " +
			"role-membership statement: it touches no table and no tenant row",
	},
	{
		Path: "backend/cli/bootstrap/disablearea_role.go", Func: "revokeAreaLoginPrivileges", Count: 1,
		Why: "dcctl disable-area's explicit revokes: REVOKE ALL PRIVILEGES ON <kind> <identity> FROM <area login>, " +
			"one per ACL row read from pg_shdepend via pg_identify_object, an unmapped kind refused by name. A " +
			"privilege statement on a catalog object: it reads and writes no tenant row",
	},
	{
		Path: "backend/core/test/secretstest/postgres.go", Func: "Stores", Count: 2,
		Why: "integration-test helper only (build tag integration): CREATE SCHEMA and its cleanup's DROP SCHEMA " +
			"... CASCADE for a throwaway schema whose name is secrets_it_ plus a nanosecond timestamp, formatted " +
			"in because a schema name cannot be bound and must be unique per run. DDL on that test schema " +
			"alone; touches no row",
	},
	{
		Path: "backend/services/ai-inference/internal/testpg/postgres.go", Func: "Open", Count: 2,
		Why: "integration-test helper only (build tag integration): CREATE SCHEMA and its cleanup's DROP SCHEMA " +
			"... CASCADE for a throwaway schema whose name is ai_resolution_ plus a nanosecond timestamp, formatted " +
			"in because a schema name cannot be bound and must be unique per run. DDL on that test schema " +
			"alone; touches no row",
	},
	{
		Path: "backend/core/rdb/storage_growth.go", Func: "measureFromCatalog", Count: 1,
		Why: "reads relation sizes from the pg_class catalog for one table name; returns no tenant rows",
	},
	{
		Path: "backend/core/rdb/grants.go", Func: "ApplyRuntimeGrants", Count: 1,
		Why: "the migration job's REVOKE / GRANT / COMMENT ON SCHEMA statements for an area's runtime role, " +
			"built from the area schema, the role and the manifest's table and column names, every one " +
			"quoted with QuoteIdentifier; privilege DDL that reads and writes no row",
	},
	{
		Path: "backend/core/rdb/grants.go", Func: "normalizeDefaultPrivileges", Count: 1,
		Why: "the migration job's ALTER DEFAULT PRIVILEGES ... REVOKE statements for an area's runtime role, " +
			"run before its chain, built from the area schema and the role, both quoted with " +
			"QuoteIdentifier; privilege DDL that reads and writes no row",
	},
	{
		Path: "backend/core/rdb/mode.go", Func: "chainMissing", Count: 1,
		Why: "reads the ids of the area's gormigrate bookkeeping table, whose schema-qualified name is " +
			"formatted in with QuoteIdentifier because an identifier cannot be bound; the table has no " +
			"tenant column",
	},
	{
		Path: "backend/core/rdb/token_index.go", Func: "CreatePartialUniqueIndex", Count: 1,
		Why: "CREATE UNIQUE INDEX DDL built from a caller-supplied table and index name; touches no rows",
	},
	{
		Path: "backend/core/rdb/token_index.go", Func: "CreateTenantExternalIdIndex", Count: 1,
		Why: "CREATE UNIQUE INDEX DDL built from a caller-supplied table and index name; touches no rows",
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

	// --- metering ---
	{
		Path: "backend/services/device-management/internal/usageinventory/usage_inventory.go", Func: "sealUsageInventory", Count: 1,
		Why: "one statement locks registry writers across the UTC cutoff and computes a grouped " +
			"registry balance under that lock. The balance is keyed by tenant_id and skips active erasures.",
	},
	{
		Path: "backend/services/command-delivery/model/usage_commands.go", Func: "sealUsageCommands", Count: 1,
		Why: "the instance-wide accepted-command seal: a table lock, taken only when the single coverage " +
			"row says a new day is due, drains in-flight admissions before that row is advanced. Its trigger folds " +
			"writer counts grouped by tenant and day. The report reads totals under tenant scope.",
	},
	{
		Path: "backend/services/command-delivery/model/usage_commands.go", Func: "foldUsageCommands", Count: 1,
		Why: "one bounded batch of the instance-wide seal, under a system context: it moves closed-day writer " +
			"stripes into the per-tenant totals, grouped and keyed by (tenant_id, day), and touches no day after " +
			"the drained boundary. Readers see totals only through the tenant-scoped report.",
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
		Path: "backend/services/event-management/model/usage.go", Func: "initUsageState", Count: 1,
		Why: "reads the TimescaleDB chunk catalog (timescaledb_information.chunks) for the newest compressed " +
			"chunk of the events hypertable; 'events' appears only as the catalog's hypertable_name literal, " +
			"and the statement reads no event row and no tenant's data",
	},
	{
		Path: "backend/services/event-management/model/usage.go", Func: "Api.PruneUsageWorkingTables", Count: 2,
		Why: "deletes the usage rollup's WORKING rows (tenant_usage_hourly, tenant_usage_devices) of every " +
			"tenant for days older than a cutoff, on purpose and under a system context: retention by time, " +
			"not a read or write of any one tenant's data. The predicate is the hour/day alone and is bound; " +
			"the per-tenant record (tenant_usage_daily) is never touched",
	},

	// --- candidates ---
	{
		Path: "backend/services/automation/model/api_tick.go", Func: "Api.intentTickCandidates", Count: 1,
		Why: "the reconciler's cross-tenant candidate read, under a system context declared in " +
			"core/test/systemcontext_repo_test.go: a row_number() OVER (PARTITION BY tenant_id) ranking " +
			"over intents LEFT JOIN intent_runtime that gorm cannot express. It selects only " +
			"(tenant_id, intent_id) and every table reference carries tenant_id in the join; it writes " +
			"nothing, and each acquire, renew and completion after it re-checks under that tenant's own context",
	},
	{
		Path: "backend/services/automation/model/api_tick.go", Func: "Api.intentPruneCandidates", Count: 1,
		Why: "the prune pass's cross-tenant candidate read, under a system context declared in " +
			"core/test/systemcontext_repo_test.go: a row_number() OVER (PARTITION BY tenant_id, intent_id) " +
			"ranking over intent_plans LEFT JOIN intent_runtime that gorm cannot express. It selects only " +
			"(tenant_id, intent_id), the join carries tenant_id, and it deletes nothing: every delete after " +
			"it is typed gorm under that tenant's own context with tenant_id in its predicate",
	},
	{
		Path: "backend/core/controljournal/journal.go", Func: "Journal.ControlFloorTenants", Count: 1,
		Why: "the claim floor sync's cross-tenant candidate read on one evidence shard, under the system " +
			"context declared in core/test/systemcontext_repo_test.go: a UNION of " +
			"the DISTINCT tenant_id values of commands and command_control_floors after a bound cursor. It " +
			"selects tenant IDs only and writes nothing; each tenant's floor is then read and recorded under " +
			"that tenant's own context",
	},

	{
		Path: "backend/core/controljournal/journal.go", Func: "Journal.EnforcingDispatchLocators", Count: 1,
		Why: "system discovery on one evidence shard returns only tenant and command IDs. Every join " +
			"equates tenant IDs and the worker reloads each command under its own tenant context",
	},
	{
		Path: "backend/services/command-delivery/model/control_floor_batch.go", Func: "Api.syncEnforcingFloors", Count: 2,
		Why: "orders the overdue enforcing tenant IDs of one shard's database, then rechecks a claimed page in a new snapshot. " +
			"The floor joins bind the tenant and the owner's placement and erasure epochs, and both return only tenant IDs",
	},
	{
		Path: "backend/services/command-delivery/model/control_floor_batch.go", Func: "Api.lockStoredFloors", Count: 1,
		Why: "locks the stored floors that one claimed page replaces. Both reads bind the same exact keys " +
			"(tenant_id, placement_epoch, incarnation), and it returns tenant IDs only",
	},

	// --- tenant-write ---
	{
		Path: "backend/services/command-delivery/model/control_dispatch_worker.go", Func: "Api.saveDispatchVerdict", Count: 1,
		Why: "the dispatch verdict upsert: one INSERT ... SELECT ... WHERE EXISTS ... ON CONFLICT that gorm " +
			"cannot express, run in Journal.WithCapture's transaction for one tenant. Every table it names " +
			"(command_control_verdicts, commands, command_control_floors) is constrained by a bound tenant_id " +
			"equal to the capture's tenant, and the conflict key leads with tenant_id",
	},

	// --- tenant-read ---
	{
		Path: "backend/services/device-management/model/api_control_coverage.go", Func: "Api.commandControlCoverage", Count: 1,
		Why: "the command coverage snapshot: one SELECT that LEFT JOINs a statement clock to two subqueries, " +
			"the tenant's claim head and its devices by token, so both are read in one snapshot. The raw text " +
			"names no table itself; both subqueries are gorm statements built through Model(&ControlClaimHead{}) " +
			"and Model(&Device{}) on the caller's tenant context, so the tenant-scope callback injects each " +
			"predicate",
	},

	{
		Path: "backend/services/automation/model/api_tick.go", Func: "Api.indexedTickCandidates", Count: 2,
		Why: "the Postgres arm of the reconciler's cross-tenant candidate read (see intentTickCandidates), " +
			"under the same system context declared in core/test/systemcontext_repo_test.go: a due-index " +
			"sample over intent_runtime and intents (the runtime row's intent is looked up by id AND " +
			"tenant_id) that gorm cannot express, once to count the backlog and once to rank for tenant " +
			"fairness. Both select only counts and (tenant_id, intent_id) hints and write nothing; every " +
			"acquire after it re-checks under that tenant's own context",
	},
	{
		Path: "backend/services/automation/model/api_tick.go", Func: "Api.AcquireIntent", Count: 1,
		Why: "clears intents.epoch_due_at for the one intent being claimed, inside the claim transaction " +
			"under the tenant's own context: the statement binds tenant_id and the intent id explicitly, " +
			"and is Postgres-only because the column's due index exists only there",
	},
	{
		Path: "backend/services/automation/model/prune.go", Func: "schedulePrune", Count: 1,
		Why: "queues one intent for pruning inside a transaction under the tenant's own context: the " +
			"INSERT binds tenant_id, and its conflict update is guarded by the stored tenant_id equalling " +
			"the inserted one, so one tenant can never move another's queue row",
	},
	{
		Path: "backend/services/automation/model/prune.go", Func: "Api.PruneIntentPlans", Count: 1,
		Why: "reschedules the one intent's prune queue row after a batch, inside the tenant's own " +
			"transaction: the UPDATE binds both tenant_id and intent_id",
	},
	{
		Path: "backend/services/automation/model/prune.go", Func: "pruneEvaluationJournal", Count: 1,
		Why: "records the journal's new coverage floor on the one intent's prune queue row, inside the " +
			"tenant's own transaction: the UPDATE binds both tenant_id and intent_id",
	},
	{
		Path: "backend/services/automation/model/api_shadow_report.go", Func: "Api.readShadowReport", Count: 2,
		Why: "the shadow report's two bounded reads of the intent's lifecycle and evaluation journals, under " +
			"the tenant's own context. The SQL is assembled by reportEventsSQL from constant fragments only " +
			"(the two table names are literals, the predicate and order are literals at the two call " +
			"sites) and every table's branch carries tenant_id = ? AND intent_id = ? bound to the " +
			"caller's tenant and the intent just read under it, which is why the guard cannot read it statically",
	},
	{
		Path: "backend/services/automation/model/api_journal.go", Func: "Api.ReadJournal", Count: 1,
		Why: "the intent journal page: one keyset-ordered UNION ALL over intent_events and " +
			"intent_evaluation_events, which the model's query builder cannot express. The text is the " +
			"constant journalProjectionSQL plus the constant seek predicate and order (assembled by " +
			"concatenation, which is why the guard cannot read it), and BOTH branches carry " +
			"tenant_id = ? AND intent_id = ? bound to the caller's tenant and the intent just read under it",
	},
	{
		Path: "backend/services/automation/model/api_feed.go", Func: "readFeedPage", Count: 2,
		Why: "the intent events feed's tail-head probe and its page read, both over the same constant " +
			"journalProjectionSQL as ReadJournal plus constant fragments: both table branches bind " +
			"tenant_id = ? AND intent_id = ? to the tenant the intent was just read under, inside the " +
			"tenant's own read-only transaction",
	},

	// --- tenant-write ---
	{
		Path: "backend/core/rdb/insert_columns.go", Func: "ColumnTable.exec", Count: 4,
		Why: "the column-array insert and upsert (one statement on Postgres, its VALUES rendering on sqlite), " +
			"plus UpsertFresh's two forms: on Postgres the same upsert wrapped in a CTE that RETURNs the key " +
			"and xmax = 0 (built in the plan from the schema alone), and on sqlite a read of the batch's " +
			"existing keys from the same table, tenant-bound and with the keys as bound parameters. " +
			"The text is built from the model's own gorm schema plus, for an upsert, caller-written SQL " +
			"FRAGMENTS (each SET expression and the WHERE guard): those are constants given once, when the " +
			"table is built, and are not computed. Three things make that so. rdb.Fragment is a named string " +
			"type, so only a constant converts to it implicitly; NewColumnUpsert accepts, at construction, " +
			"only an ALLOWLISTED grammar (t. and excluded. column references, numeric and plain string " +
			"literals, AND/OR/NOT/IS/NULL/CASE, COALESCE, NULLIF, operators, parentheses; commas only in " +
			"function arguments), so a fragment cannot name another table or call another function; and " +
			"this scan's " +
			"column-upsert rule (columnupsert.go) fails any construction site whose fragments are not string " +
			"literals or package constants, so a reviewer reads every one in place. The caller's guard is " +
			"rendered in parentheses ANDed with the statement's own tenant term, SET may not name the tenant " +
			"column, id or created_at, the conflict target must name the tenant column, and the tenant itself " +
			"is bound from the context after the tenant-mismatch check and the erasure fence have run " +
			"(ColumnTable.write)",
	},

	{
		Path: "backend/services/device-management/model/identity/x509_crl_stage.go", Func: "ApplyStagedEntries", Count: 4,
		Why: "the set-based write of one CRL's entries from the transaction's own staging table: two counts, a " +
			"DELETE and an INSERT...SELECT over device_revoked_certificates. Each statement is a constant text " +
			"whose WHERE names tenant_id, trust_anchor_id, revocation_list_id, kind, issuer_key and " +
			"issuer_name, all bound from the caller (the tenant from the request context, the rest from the " +
			"locked anchor and the list row just written), and the INSERT writes only the bound tenant. The " +
			"staging table is a TEMP table private to the transaction. Nothing is formatted into the text " +
			"but package constants. A gorm bulk Create of hundreds of thousands of rows is the cost this " +
			"replaces (see the memory and lock-hold test)",
	},

	{
		Path: "backend/services/device-management/model/identity/x509_crl_stage.go", Func: "KeepNewSerials", Count: 2,
		Why: "copies, into a TEMP table private to the transaction, the staged serials the list does not hold " +
			"yet (the live-session kick's input). The SELECT's NOT EXISTS over device_revoked_certificates is a " +
			"constant text whose WHERE binds tenant_id, trust_anchor_id, revocation_list_id, kind, issuer_key " +
			"and issuer_name from the caller; the two counts are the Postgres and the SQLite spelling of the " +
			"same statement, and only one runs. Only package constants are formatted into the text.",
	},
	{
		Path: "backend/services/device-management/model/api_x509_revocation_kicks.go", Func: "crlRevocationKickTargets", Count: 3,
		Why: "joins a CRL upload's durable set of newly revoked serials (pending_revocation_expansion_serials, one " +
			"generation) to device_credential_chain_links. Three statements, each constant text whose WHERE binds " +
			"tenant_id and trust_anchor_id explicitly on every table (plus the generation, and the issuer name and " +
			"key where it applies): the join of the serials to the links, the count of serials no link accounts " +
			"for, and the legacy depth-0 links of other issuers.",
	},
	{
		Path: "backend/services/device-management/model/api_x509_revocation_markers.go", Func: "stashCrlRevocationSerials", Count: 1,
		Why: "copies the transaction's TEMP table of newly revoked serials into pending_revocation_expansion_serials, " +
			"binding tenant_id and trust_anchor_id from the caller on every row it writes. The only formatted-in " +
			"name is a package constant naming the temp table.",
	},
	{
		Path: "backend/services/device-management/model/api_configuration_report_maintenance.go", Func: "Api.configurationReportTenants", Count: 1,
		Why: "the configuration-report maintenance's tenant listing, which spans tenants on purpose under a system " +
			"context: a loose index scan (recursive CTE) over device_configuration_reports' (tenant_id, created_at) " +
			"index that returns only the distinct tenant_id values and reads no row content. Every row it then " +
			"removes is removed through the model under that tenant's own core.WithTenant. The only formatted-in " +
			"text is the model's quoted table name.",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/seam.go", Func: "Seam.Run", Count: 1,
		Why: "SET LOCAL statement_timeout for the seam statement's own read-only transaction; the only " +
			"formatted-in value is the statement's timeout in milliseconds, a package constant. It reads and writes no table",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/execution.go", Func: "ExecutionRows", Count: 1,
		Why: "Read-only intent execution preview. The shared observationSQL builder scopes each live table and the frozen selector to the caller's tenant. The revision subquery and generation LEFT JOIN each bind tenant_id from tenantOf and device_id from that scoped cohort. Scope, key and limit are parameters.",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/counts.go", Func: "Seam.Counts", Count: 1,
		Why: "the intent observation seam's hand-written statement (internal/intentseam), read-only (a READ ONLY transaction). Every device-management table it names carries its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL); the counts tests check the built text and its binding and the cost fixtures run it on PostgreSQL 16 and 17. The reported/desired state count statement: the observation SQL plus LEFT JOINs to device_configuration_states and device_configuration_revisions, each with its own tenant_id = ? in ON. The member bound is a bound parameter.",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/counts.go", Func: "readCountEvidence", Count: 2,
		Why: "the intent observation seam's hand-written statement (internal/intentseam), read-only (a READ ONLY transaction). Every device-management table it names carries its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL); the counts tests check the built text and its binding and the cost fixtures run it on PostgreSQL 16 and 17. The size probe (octet_length, so a TOASTed body is never fetched) and the bounded body read over revision IDs this snapshot already selected, both WHERE tenant_id = ? AND id IN ?; the batch is capped so neither bind parameters nor resident bodies grow with the work budget.",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/target.go", Func: "resolveTarget", Count: 2,
		Why: "the two group lookups (entity_groups by token, entity_group_versions by group and version), package constants whose WHERE names tenant_id = ? and deleted_at IS NULL, bound to the caller's tenant; read-only, inside the seam's READ ONLY transaction",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/target.go", Func: "Seam.digest", Count: 1,
		Why: "the intent observation seam's hand-written statement (internal/intentseam). Every reference to a device-management table in it names its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL) and its own deleted_at IS NULL; the outer devices row is scoped in the text and the lowered selector fragment is AND-ed inside it; every other table is a LEFT JOIN with its predicates in ON. TestSeamSQLNamesItsTenantOnEveryTable checks those rules on the built text, binding included, and TestTheSeamSQLCheckCanFail plants each violation. Read-only (a READ ONLY transaction): the configuration-key digest over one frozen group version, reached by both Digest and DigestBounded (the bound is a bound parameter, never SQL text)",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/target.go", Func: "Seam.Page", Count: 1,
		Why: "the intent observation seam's hand-written statement (internal/intentseam). Every reference to a device-management table in it names its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL) and its own deleted_at IS NULL; the outer devices row is scoped in the text and the lowered selector fragment is AND-ed inside it; every other table is a LEFT JOIN with its predicates in ON. TestSeamSQLNamesItsTenantOnEveryTable checks those rules on the built text, binding included, and TestTheSeamSQLCheckCanFail plants each violation. Read-only (a READ ONLY transaction): one keyset page of the rows the digest covers, from the same builder",
	},
	{
		Path: "backend/services/device-management/internal/intentseam/target.go", Func: "intersectTargets", Count: 1,
		Why: "the intent observation seam's hand-written statement (internal/intentseam). Every reference to a device-management table in it names its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL) and its own deleted_at IS NULL; the outer devices row is scoped in the text and the lowered selector fragment is AND-ed inside it; every other table is a LEFT JOIN with its predicates in ON. TestSeamSQLNamesItsTenantOnEveryTable checks those rules on the built text, binding included, and TestTheSeamSQLCheckCanFail plants each violation. Read-only (a READ ONLY transaction): whether one live device satisfies two frozen selectors, and how many do up to MaxOverlapCount",
	},
	{
		Path: "backend/services/device-management/model/api_attribute_owner.go", Func: "lockDeviceAttributes", Count: 1,
		Why: "sets the transaction-local device attribute writer protocol marker (attrprotocol.MarkerSQL, " +
			"SELECT set_config('devicechain.attr_protocol', '1', true)). It reads and writes no table; the SQL is " +
			"\"dynamic\" only because the constant lives in core/attrprotocol, its one definition.",
	},
	{
		Path: "backend/services/device-management/model/api_attribute_owner.go", Func: "tryLockDeviceAttributes", Count: 1,
		Why: "sets the transaction-local device attribute writer protocol marker, exactly as lockDeviceAttributes does " +
			"(attrprotocol.MarkerSQL, SELECT set_config('devicechain.attr_protocol', '1', true)). It reads and writes " +
			"no table; the SQL is \"dynamic\" only because the constant lives in core/attrprotocol, its one definition.",
	},
	{
		Path: "backend/services/device-management/model/api_attribute_orphans.go", Func: "Api.attributeOrphanTenants", Count: 1,
		Why: "the attribute orphan sweep's tenant listing, which spans tenants on purpose under a system context: " +
			"a loose index scan (recursive CTE) over entity_attributes' and entity_attribute_generations' tenant_id " +
			"indexes that returns only the distinct tenant_id values and reads no row content. Every row the sweep " +
			"then removes is removed through the model under that tenant's own core.WithTenant. The only " +
			"formatted-in text is the model's quoted table name.",
	},
	{
		Path: "backend/services/device-management/model/api_fleet_operation_drive.go", Func: "Api.acquireFleetPermits", Count: 1,
		Why: "the bulk-change pacer: ONE statement that locks the operation's runtime row, reads the database clock " +
			"after the lock and grants permits from it, so replicas with skewed process clocks share one window. " +
			"The SQL is a constant that binds the tenant explicitly (tenant_id = @tenant, from core.TenantFromContext, " +
			"refusing core.ErrNoTenant before it runs); the UPDATE touches only the row that predicate locked.",
	},
	{
		Path: "backend/services/device-management/model/api_fleet_scale_pacing.go", Func: "Api.acquireFleetScalePermits", Count: 3,
		Why: "the dormant scale pacer's shared windows: it seeds, locks and charges exactly two rows, the caller's own " +
			"tenant window (tenant_id bound from core.TenantFromContext, refusing core.ErrNoTenant first) and the one " +
			"instance window, whose owner is the empty tenant id and which holds only a count and a window start, no " +
			"tenant data. The lock query is a constant with FOR UPDATE appended on PostgreSQL only.",
	},
	{
		Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "fleetSettlementReadUpTo", Count: 1,
		Why: "the bulk-change settlement candidate read: one statement so the report log, the state row's gap " +
			"marker and the deciding revision's document are read in one snapshot. It binds l.tenant_id (and, on the " +
			"fast path, the report window's tenant_id) from the caller, and every other table is joined on " +
			"tenant_id = the candidate line's tenant_id, including the correlated deciding-report subquery. The only " +
			"formatted-in text is the models' quoted table names and package constants; the optional upper id " +
			"bound is a bound parameter.",
	},
	{
		Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "fleetDeadlineHighWater", Count: 1,
		Why: "the deadline scan cycle's high-water mark: SELECT max(id) over the line table, answered from the " +
			"primary key. It returns one id and no row content, so it reads no tenant's data; a per-tenant max " +
			"would scan a large tenant's lines once per cycle. Only the model's quoted table name is formatted in.",
	},
	{
		Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "fleetDueTenants", Count: 1,
		Why: "the bulk-change deadline pass's tenant discovery, under the system context Api.settlementTenants " +
			"declares: a recursive walk of the deadline index that returns tenant ids only, never row content. Each " +
			"due probe and its operation lookup are bound to the walked tenant (d.tenant_id = walk.tenant_id, " +
			"o.tenant_id = d.tenant_id). Only the models' quoted table names and the protocol predicate constant are " +
			"formatted in.",
	},
	{
		Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "Api.FleetReportCaptureComplete", Count: 1,
		Why: "counts one operation's lines whose target's report capture is incomplete: binds l.tenant_id from the " +
			"request context and joins the configuration state on tenant_id = l.tenant_id. Only the models' quoted " +
			"table names are formatted in.",
	},
	{
		Path: "backend/services/device-management/model/fleet_reconciler_lag.go", Func: "Api.FleetReconcilerLag", Count: 1,
		Why: "the reconciler lag gauge's oldest undecided report, across the instance, under the system context " +
			"it declares: the gauge is an instance-wide aggregate with no tenant label. Each line joins its operation " +
			"on o.tenant_id = l.tenant_id and its reports on r.tenant_id = l.tenant_id; it returns one number (an age), " +
			"never row content. Only the models' quoted table names, the protocol predicate constant and a " +
			"dialect's age expression are formatted in.",
	},
	{
		Path: "backend/services/device-management/model/api_fleet_operation_readiness.go", Func: "fleetOperationEnforcementStates", Count: 1,
		Why: "a catalog read (pg_trigger, pg_class, pg_namespace, pg_proc) that names entity_attributes only as the " +
			"relation whose triggers it inspects, shared by readiness and the posting-time activation check. It reads " +
			"no row of entity_attributes or of any tenant table, so there is no tenant predicate to bypass.",
	},
	{
		Path: "backend/services/device-management/model/fleet_operation_activation.go", Func: "CheckFleetOperationActivation", Count: 2,
		Why: "two statements, neither touching a row of entity_attributes. (1) LOCK TABLE entity_attributes IN ROW " +
			"EXCLUSIVE MODE: a table-level lock taken before the guard's catalog is read, so that DISABLE or DROP " +
			"TRIGGER waits for the transaction. (2) the one facts SELECT over pg_catalog (pg_trigger, pg_class, " +
			"pg_proc, pg_db_role_setting) and current_setting; the name entity_attributes appears only as a " +
			"relname literal compared against pg_class, so it reads no tenant data. Both SQL texts are constants.",
	},
	{
		Path: "backend/services/device-management/model/position_classify.go", Func: "Api.ClassifyUnclassifiedAlarms", Count: 1,
		Why: "the alarm position classifier's periodic pass, which spans tenants on purpose: it classifies every " +
			"alarm whose position_derived is NULL (what a replica older than the column writes during a rolling " +
			"upgrade, or a stale false the alarm_position_stale trigger re-opened) for every tenant, under no caller. It writes only alarms.position_derived and the contributor version it judged (position_classified_version), only on NULL rows, " +
			"and reads device_profiles, detection_rules and device_profile_versions solely through joins that " +
			"equate p.tenant_id with the alarm's own tenant_id, so a rule is resolved only within its alarm's " +
			"tenant. The statement is one package constant (classifyAlarmsSQL), the same text the migration " +
			"runs (TestClassifierMatchesTheMigration).",
	},
	{
		Path: "backend/services/device-management/model/position_classify.go", Func: "Api.classifyAlarm", Count: 1,
		Why: "classifies the one alarm the integrator just folded from an edge with no position verdict: the " +
			"classifier constant plus a literal WHERE binding a.tenant_id from the request context and a.id. " +
			"It writes only that row's position_derived and position_classified_version, and its joins equate p.tenant_id with the alarm's " +
			"tenant_id, as for Api.ClassifyUnclassifiedAlarms.",
	},
	{
		Path: "backend/services/event-processing/model/rule_stat_store.go", Func: "RuleStatStore.SweepStranded", Count: 1,
		Why: "the stranded rule-stat sweep's DELETE for ONE tenant: both the outer statement and its bounding " +
			"subquery repeat ruleStatStrandedPredicate, whose first clause binds rule_stats.tenant to the " +
			"tenant the call names (the context carries the same tenant), and its profile_actives subqueries " +
			"equate pp.tenant and pa.tenant with the row's own tenant. It deletes only that tenant's rows, and only derived " +
			"health counters. Raw because the anti-join and the re-checked bounded subquery have no gorm form.",
	},
	{
		Path: "backend/services/event-management/model/usage_coverage.go", Func: "Api.usageCoverageWrite", Count: 1,
		Why: "a fixed LOCK TABLE statement that reads and writes no rows. Starting coverage can have no generation row " +
			"to lock yet, so the table lock makes the erasure sweep wait and the subsequent epoch read and insert stay tenant scoped.",
	},

	{
		Path: "backend/services/device-management/model/api_x509_renewal_revocation.go", Func: "invalidateDeletedX509Successors", Count: 1,
		Why: "a recursive CTE over device_certificate_renewals (the successor chain has no gorm form), used only as " +
			"a subquery of a gorm-built, tenant-scoped credential statement. Both the anchor term and the " +
			"recursive term bind tenant_id and device_id to the deleted credential's own tenant and device, " +
			"and it returns ids only.",
	},
	{
		Path: "backend/services/device-management/model/api_x509_renewal_revocation.go", Func: "x509Successors", Count: 1,
		Why: "a recursive CTE over device_certificate_renewals (the forward renewal chain has no gorm form), used " +
			"only as a subquery of a gorm-built, tenant-scoped credential statement. Both terms bind tenant_id " +
			"and trust_anchor_id to the revoked anchor's own tenant, and it returns ids only.",
	},
	{
		Path: "backend/services/device-management/model/identity/x509_crl_stage.go", Func: "ArchiveCrlSerials", Count: 1,
		Why: "INSERT ... SELECT copying serials from device_revoked_certificates into device_past_revoked_serials. " +
			"The SQL is dynamic only by an optional constant anti-join on the stage table's name; the " +
			"source is filtered by e.tenant_id = ? bound to the caller's tenant and the copied rows carry that " +
			"same tenant_id, so one tenant's list can never archive another's serials. The caller holds the " +
			"CRL-writer lock.",
	},
	// --- device-state affinity (projection.deviceAffinity, off by default) ---
	{
		Path: "backend/core/rdb/affinity_purge.go", Func: "InstallAffinityPurge", Count: 3,
		Why: "DDL and grants in the affinity bootstrap transaction, run as the device-state schema owner: " +
			"CREATE/REVOKE/GRANT on the three fixed purge routines, GRANT USAGE on the schema, and GRANT " +
			"SELECT on a fixed list of device-state tables to the instance login, every identifier a " +
			"package constant quoted by QuoteIdentifier. No statement reads or writes a tenant row",
	},
	{
		Path: "backend/core/tenantpurge/affinity.go", Func: "affinityPurgeEnabled", Count: 1,
		Why: "SELECT EXISTS over the instance-wide affinity bootstrap marker (classified ClassExempt: no " +
			"tenant bindings), named by the plan entry that matched the constant marker table and quoted " +
			"by Table.quoted. It reads no tenant row",
	},
	{
		Path: "backend/core/tenantpurge/affinity.go", Func: "sweepAffinity", Count: 1,
		Why: "the erasure sweep on an affinity instance: calls the owner-held sweep_tenant routine (a " +
			"constant name) with the purged tenant as its only, bound, argument; every DELETE in the " +
			"routine is WHERE tenant_id = $1 and the core purge checks the returned counts against its plan",
	},
	{
		Path: "backend/services/device-state/affinity/relay_store.go", Func: "sqlRelayTx.dispose", Count: 1,
		Why: "the affinity relay's poison-member record: INSERT ... ON CONFLICT DO NOTHING of one row whose " +
			"tenant_id is the tenant the relay read from that member's own envelope, bound as a parameter. " +
			"The relay serves every tenant on a source shard by design; it writes, never reads, tenant rows " +
			"here, and the tenant purge deletes them by tenant_id",
	},
	{
		Path: "backend/services/device-state/affinity/affinitytest/fixture.go", Func: "New", Count: 3,
		Why: "integration-test fixture only (imported by _test files): creates and drops a throwaway " +
			"database and its three roles, every identifier from a random it-dsaff-* instance id quoted by " +
			"QuoteIdentifier. Role and database DDL; no tenant row",
	},
	{
		Path: "backend/services/device-state/affinity/affinitytest/fixture.go", Func: "Fixture.Exec", Count: 1,
		Why: "integration-test fixture only: runs the setup statements its own tests pass in, failing the " +
			"test on the first error. It is the fixture's statement runner, not a data path",
	},

	// --- erasure ---
	{
		Path: "backend/core/tenantpurge/fence.go", Func: "PlantFence", Count: 2,
		Why: "writes the erasure fence row for the tenant being purged, under a system context; the " +
			"tenant is a bound parameter. The second site is the same write on a device-state affinity " +
			"instance, through the owner-held plant_tenant_fence routine, whose only argument is that " +
			"bound tenant token",
	},
	{
		Path: "backend/core/tenantpurge/fence.go", Func: "LiftFence", Count: 2,
		Why: "lifts the erasure fence for the tenant being purged, under a system context; the tenant " +
			"is a bound parameter. The second site is the same lift on a device-state affinity instance, " +
			"through the owner-held lift_tenant_fence routine, whose only argument is that bound tenant token",
	},
	{
		Path: "backend/core/tenantpurge/sweep.go", Func: "Sweep", Count: 2,
		Why: "the erasure sweep: a DELETE and a redacting UPDATE per catalog-classified table, each " +
			"binding its own tenant predicate, under a system context. Spanning tenants is its job",
	},
	{
		Path: "backend/core/tenantpurge/sweep.go", Func: "Residue", Count: 2,
		Why: "counts what the sweep left behind for the purged tenant, binding the tenant explicitly, " +
			"under a system context",
	},
	{
		Path: "backend/core/tenantpurge/fleet_locks.go", Func: "fleetPlannable", Count: 1,
		Why: "the tenant purge's list of the purged tenant's unplanned bulk changes, whose fences it then " +
			"tries: reads ids only, binds the tenant, under the purge's system context. The table is a " +
			"constant quoted by Table.quoted",
	},
	{
		Path: "backend/core/tenantpurge/fleet_locks.go", Func: "lockFleetRows", Count: 2,
		Why: "the tenant purge locks the purged tenant's bulk change headers, then its lines, FOR UPDATE in id " +
			"order before the sweep deletes them, so it cannot deadlock with settlement. Each binds the " +
			"tenant and returns no row content; the tables are constants quoted by Table.quoted",
	},
	{
		Path: "backend/core/attrprotocol/attrprotocol.go", Func: "lockTenantDevices", Count: 1,
		Why: "the tenant purge's BeforeDelete hook: locks the purged tenant's device rows FOR UPDATE in id " +
			"order before the sweep deletes them, so the purge and a device attribute writer take the device " +
			"row first and cannot deadlock. The tenant is a bound parameter; it reads only ids, under the " +
			"purge's system context",
	},

	// --- control-plane ---
	{
		Path: "backend/services/user-management/purge/detect.go", Func: "Detect.checkpointedPartitions", Count: 1,
		Why: "reads the partition-keyed detect snapshot table, which the purge catalog classes external " +
			"(the detect store erases it out of band) rather than tenant-scoped, through a query " +
			"constant owned by tenantpurge; system path",
	},
	{
		Path: "backend/services/user-management/identity/control_activation.go", Func: "ActivationSigner.writeKeyOnce", Count: 1,
		Why: "LOCK TABLE on the instance's activation key registry. It reads and writes no rows, and the table's tenant_id is always NULL.",
	},
	{
		Path: "backend/services/user-management/iam/control_admission_policy.go", Func: "lockControlPolicies", Count: 1,
		Why: "a fixed LOCK TABLE in SHARE ROW EXCLUSIVE mode reads and writes no rows. It serializes every reader of the revisions that goes on to append one, and waits out an append by an older pod, which takes no other lock.",
	},
	{
		Path: "backend/services/user-management/iam/store.go", Func: "Store.DeleteRole", Count: 3,
		Why: "deletes the identity-, membership- and service-account-to-role join rows of the ONE role being deleted, by its " +
			"primary key, under the system context; the caller has already resolved and authorised that role " +
			"for its own plane (a catalogue role on the admin plane, the caller's own tenant role on the tenant " +
			"plane), so the statements cannot reach another tenant's rows",
	},
	{
		Path: "backend/services/event-management/processor/backfill/statement_timeout.go", Func: "setStatementTimeout", Count: 1,
		Why: "ddl-catalog: a plain session SET statement_timeout that touches no table; the only formatted " +
			"part is an integer of milliseconds. It stays a plain SET because set_config with a parameter " +
			"needs a prepare round trip, which is what this helper avoids",
	},
}

// rawJoinAllowList is the complete set of functions permitted to join a tenant-scoped
// table without a tenant-column equality in the ON clause.
//
// 🔴 EVERY ENTRY BELOW IS SAFE BY PROVENANCE OF THE FOREIGN KEY, NOT BY THE QUERY: the
// joined row is reached through a key that a tenant-scoped write set. That holds as long
// as every writer of the key stays tenant-scoped — the property the guard cannot see, and
// the reason the preferred resolution is to add the equality to the ON clause and delete
// the entry.
var rawJoinAllowList = []siteEntry{
	{
		Path: "backend/services/device-management/model/api_delegated_alarm_proposals.go", Func: "visibleDelegatedAlarmChunk", Count: 1,
		Why: "joins a SUBQUERY over devices that the device scope callbacks have already filtered to the " +
			"calling tenant and the selected customer, and the ON clause also carries " +
			"d.tenant_id = alarms.tenant_id; the reader cannot parse a subquery join, so it fails closed here",
	},
	{
		Path: "backend/services/device-management/model/api_credentials.go", Func: "Api.credentialsWithDevice", Count: 1,
		Why: "association join to the credential's device, which the callback does not scope; the " +
			"function itself drops any row outside the calling tenant and clears any device that is " +
			"not the credential's own (id and tenant) before returning, as its comment explains",
	},
	{
		Path: "backend/services/device-management/model/api_group_members.go", Func: "Api.staticGroupMembers", Count: 1,
		Why: "joins entity_relationship_types by the relationship's type id, a key written under a " +
			"tenant-scoped write that resolves the type by token in the same tenant",
	},
	{
		Path: "backend/services/device-management/model/api_group_members.go", Func: "Api.IsGroupMember", Count: 1,
		Why: "joins entity_relationship_types by the relationship's type id, a key written under a " +
			"tenant-scoped write that resolves the type by token in the same tenant",
	},
	{
		Path: "backend/services/device-management/model/api_detect_reconcile.go", Func: "Api.DeviceThresholdAttributePage", Count: 1,
		Why: "joins devices through entity_attributes.entity_id, written by a tenant-scoped attribute " +
			"write that resolves the entity token under the same tenant",
	},
	{
		Path: "backend/services/user-management/iam/store.go", Func: "Store.ListTenants", Count: 1,
		Why: "control-plane: joins iam_tenant_tiers to iam_tenants by the tenant's tier id, under a system " +
			"context. Both tables are instance-scoped catalogue rows with no tenant column; the join reads " +
			"tenant and tier in one statement so a concurrent tier reassignment cannot be seen half-applied",
	},
	{
		Path: "backend/services/user-management/iam/store.go", Func: "Store.TenantByToken", Count: 1,
		Why: "control-plane: joins iam_tenant_tiers to iam_tenants by the tenant's tier id, under a system " +
			"context. Both tables are instance-scoped catalogue rows with no tenant column; the join reads " +
			"tenant and tier in one statement so a concurrent tier reassignment cannot be seen half-applied",
	},
	{
		Path: "backend/services/device-management/model/api_alarm_state.go", Func: "Api.AlarmCountsByDeviceType", Count: 1,
		Why: "joins a DERIVED table built through gorm (Model(&Device{}), alarmDevices), so the tenant " +
			"and scope callbacks filter it as its own statement; the ON clause also equates " +
			"d.tenant_id with alarms.tenant_id, which this guard cannot read through the subquery",
	},
}
