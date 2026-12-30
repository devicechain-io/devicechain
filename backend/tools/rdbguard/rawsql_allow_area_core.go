// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowCore = rawAreaAllowList{
	sql: []siteEntry{
		// Existing migration lock sites. Pin their counts
		// so a second statement cannot inherit a reviewed exception.
		{"backend/core/controljournal/migration_guard_arm_v118.go", "ArmGuardV118", 1, "frozen v1.18.0 trigger callback shared by both owners"},
		{
			Path: "backend/core/controljournal/readiness.go", Func: "ReadinessEvidence.ProveComponents", Count: 1,
			Why: "reads the generation of the owner's writer floor, one row for the whole instance. In both owners the table " +
				"has a singleton primary key and CHECK (tenant_id IS NULL), so no tenant row can exist. The schema name is " +
				"formatted in and is refused unless it is one of the two owner constants",
		},
		{
			Path: "backend/core/test/ownerqual/route.go", Func: "RaiseWriterFloor", Count: 1,
			Why: "a disposable owner database: registers the test server's logins and raises the instance floor, then undoes both. " +
				"Both tables carry CHECK (tenant_id IS NULL), so no tenant row can exist",
		},

		{
			Path: "backend/core/controljournal/deletion_drain.go", Func: "CloseDeliveryForDeletion", Count: 3,
			Why: "the tenant purge runs in the system context and names the two command-delivery tables by " +
				"schema. The hold upsert writes tenant_id from the bound tenant and conflicts on it alone, and " +
				"the end of stale ordinary sends and the open-send count filter tenant_id = ? with that same tenant",
		},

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
			Path: "backend/core/test/writeradmission/floor.go", Func: "FloorRaise", Count: 8,
			Why: "a disposable owner database: the schema name is formatted into statements that create and drop " +
				"one fixture login, read and clear the instance floor and registrations (always-NULL tenant marker), " +
				"and plant one never-firing guard inside a rollback-only transaction",
		},
		{
			Path: "backend/core/test/writeradmission/startup.go", Func: "NewStartupLogins", Count: 2,
			Why: "integration tests of the writer floor only: roles, grants and planted defects on a throwaway database, no tenant data",
		},
		{
			Path: "backend/core/test/writeradmission/startup.go", Func: "StartupLogins.exec", Count: 1,
			Why: "integration tests of the writer floor only: roles, grants and planted defects on a throwaway database, no tenant data",
		},
		{
			Path: "backend/core/test/writeradmission/startup.go", Func: "Startup", Count: 3,
			Why: "integration tests of the writer floor only: roles, grants and planted defects on a throwaway database, no tenant data",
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
			Path: "backend/core/rdb/busy_table.go", Func: "AlterBusyTables", Count: 3,
			Why: "reads PostgreSQL lock metadata, sets local timeouts and locks tables named in migration code, " +
				"first to drain vacuum and then in the requested mode. No tenant rows are accessed",
		},
		{
			Path: "backend/core/rdb/busy_table.go", Func: "readBusyTable", Count: 1,
			Why: "runs one of the two constant probe texts in the same file, which read pg_locks and pg_stat_activity " +
				"for a table named in migration code. No tenant rows are accessed",
		},
		{
			Path: "backend/core/rdb/purge_grants.go", Func: "grantTenantPurge", Count: 1,
			Why: "GRANT and REVOKE on the area's own schema for the tenant deletion login. The schema and the login are " +
				"quoted identifiers built from the area and the instance id. Privilege statements: they read and write no tenant row",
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
			Path: "backend/core/test/secretstest/postgres.go", Func: "Stores", Count: 2,
			Why: "integration-test helper only (build tag integration): CREATE SCHEMA and its cleanup's DROP SCHEMA " +
				"... CASCADE for a throwaway schema whose name is secrets_it_ plus a nanosecond timestamp, formatted " +
				"in because a schema name cannot be bound and must be unique per run. DDL on that test schema " +
				"alone; touches no row",
		},
		{
			Path: "backend/core/rdb/storage_growth.go", Func: "measureFromCatalog", Count: 1,
			Why: "reads relation sizes from the pg_class catalog for one table name; returns no tenant rows",
		},
		{
			Path: "backend/core/rdb/grants.go", Func: "applyRoleGrants", Count: 1,
			Why: "the owner's REVOKE / GRANT statements for a runtime or auxiliary role and the runtime-only schema comment, " +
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
			Path: "backend/core/rdb/privcheck.go", Func: "verifyRolePrivileges", Count: 2,
			Why: "check 7 reads only pg_class and pg_namespace for outside table, column and sequence rights. " +
				"The sole SQL fragment is empty or the literal 'SELECT', for the auxiliary login. " +
				"Schema and role OID are bound, and neither query reads a tenant row",
		},
		{
			Path: "backend/core/rdb/privcheck.go", Func: "dangerousDefaultPrivileges", Count: 1,
			Why: "reads only default ACLs and schema names. The auxiliary branch selects the actual " +
				"namespace and includes direct grants using fixed SQL and a bound login OID",
		},
		{
			Path: "backend/core/rdb/privcheck.go", Func: "heldLargeObjectPrivileges", Count: 1,
			Why: "reads only large object ACLs. The optional fragment includes SELECT for auxiliary logins",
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
			Path: "backend/core/controljournal/shadow_tenant.go", Func: "shadowTenant", Count: 1,
			Why: "one snapshot over an owner's policy, stage, identity, release and hold tables. Each of the five subqueries " +
				"binds the caller's tenant, and the answer is two scalars. The text is assembled from constants only: " +
				"the row lock, the hold clause and the isolation expression",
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
			Path: "backend/core/controljournal/writer_floor.go", Func: "WriterFloor.Generation", Count: 1,
			Why: "the area's writer-floor and registration tables and the role catalog: instance-wide rows with an always-NULL tenant marker, read and changed under the schema owner in one transaction; the schema name is the only formatted part and is rejected if it holds a quote",
		},
		{
			Path: "backend/core/controljournal/writer_floor.go", Func: "WriterFloor.Register", Count: 1,
			Why: "the area's writer-floor and registration tables and the role catalog: instance-wide rows with an always-NULL tenant marker, read and changed under the schema owner in one transaction; the schema name is the only formatted part and is rejected if it holds a quote",
		},
		{
			Path: "backend/core/controljournal/writer_floor.go", Func: "WriterFloor.raiseIn", Count: 4,
			Why: "the area's writer-floor and registration tables and the role catalog: instance-wide rows with an always-NULL tenant marker, read and changed under the schema owner in one transaction; the schema name is the only formatted part and is rejected if it holds a quote",
		},
		{
			Path: "backend/core/controljournal/writer_floor.go", Func: "WriterFloor.ensureIn", Count: 3,
			Why: "the area's writer-floor and registration tables and the role catalog: instance-wide rows with an always-NULL tenant marker, read and changed under the schema owner in one transaction; the schema name is the only formatted part and is rejected if it holds a quote",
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

		// --- erasure ---
		{
			Path: "backend/core/tenantpurge/hold.go", Func: "downloadHold", Count: 1,
			Why: "checks outstanding work and the erasure fence for one tenant; the tenant and purge epoch are bound parameters",
		},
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
			Path: "backend/core/attrprotocol/attrprotocol.go", Func: "RegisterPurge", Count: 5,
			Why: "the purge locks the bound tenant's alarm proposals and devices in id order, alarms in token " +
				"order, then cycle owners in alarm id order before deleting children. All five queries discard the ids and run " +
				"under the purge's system context",
		},
	},
}
