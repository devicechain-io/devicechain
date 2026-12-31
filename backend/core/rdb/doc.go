// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package rdb is the relational data layer every service shares: the tenant-scoped
// database handle, pagination, migrations and the guarded read and write helpers.
//
// Pattern: look up rows by a caller-supplied list of tokens or ids
// Use: FindByKeys, FindByIds
// Replaces: db.Where("token IN ?", tokens).Find(&rows) over a list the request controls, and db.Find(&rows, ids), which DROPS an empty id slice and answers with every row in scope
// Example: backend/services/command-delivery/model/api.go rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens)
// Not for: a set the service generates itself (a device fleet, every holder of a role), which can pass the ceiling and needs the chunked read below; both helpers refuse a list over MaxLookupKeys with LIMIT_EXCEEDED rather than splitting it
// Tags: sql in list, batch lookup, 65535 parameters, empty slice
//
// Pattern: read or lock an internally generated set of ids or tokens that may exceed the driver's 65,535-parameter limit
// Use: ForEachKeyBatch, LoadByKeyBatches, KeyBatchSize, MaxLookupKeys
// Replaces: one `WHERE id IN ?` over a slice built from a table scan or a join, which fails as a whole once the set passes 65,535 values and rolls back the transaction around it, and the hand-rolled slices.Sort plus slices.Chunk(ids, rdb.MaxLookupKeys) loop
// Example: backend/services/device-management/model/session_kick_pending.go deviceTokensOf
// Not for: a list the caller supplies (use FindByKeys, which refuses oversize input instead of batching it); not for inserts (use CreateChunked); the batches run in the caller's transaction on the handle the callback closes over, so wrap the loop in ReadSnapshot when the pieces must agree
// Tags: sql in list, chunk, batch, sorted ids, lock order, 65535 parameters
//
// Pattern: insert many rows in one transaction
// Use: CreateChunked, RowsPerInsert, IsStatementTooLarge
// Replaces: db.Create(&rows) of a slice that can pass 65,535 bound parameters, or a hand-picked batch size that goes stale when the model gains a column
// Example: backend/services/device-management/model/ownership_outbox.go rdb.CreateChunked(tx.Clauses(clause.OnConflict{...}), &rows)
// Not for: a model with a gorm.Valuer column or an UpdateAll upsert over an update-time column, which CreateChunked refuses with ErrRowWidthUnknown; chunk those by hand
// Tags: bulk insert, create in batches, bind parameters
//
// Pattern: wrap a PostgreSQL column-array insert in a counting CTE
// Use: ColumnTable.InsertReturningCount
// Replaces: rewriting SQL in a global callback or duplicating the tenant and fence checks around an array insert
// Example: backend/services/event-management/model/parquet_capture.go measurementColumns.InsertReturningCount
// Not for: upserts or SQLite. Use Insert for an ordinary affected count.
// Tags: insert returning, column arrays, atomic markers
//
// Pattern: read several statements that must agree, or a page together with its total
// Use: RdbManager.ReadSnapshot, ReadSnapshotDB, RdbManager.FindPage, SnapshotOptions, SnapshotTimeoutForCaller
// Replaces: db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}) built by hand, and a COUNT and a page run on separate connections, which can disagree
// Example: backend/services/device-management/model/api_agent_proposals.go api.RDB.FindPage(ctx, &AgentProposal{}, filters, criteria.Pagination, &results)
// Not for: a read that streams for a long time or writes (open the transaction yourself); user-management's iam.Store.ReadSnapshot predates this and keeps its own seam
// Tags: repeatable read, consistent read, pagination metadata, page total, count
//
// Pattern: page an in-memory result or apply a request's page to a query
// Use: Paginate, PageSlice, RdbManager.FindPage
// Replaces: hand-computed OFFSET and LIMIT, a clamped page size, and a hand-built PageStart, PageEnd and total
// Example: backend/services/command-delivery/model/agent_approval.go api.RDB.FindPage(...)
// Not for: a feed that must not skip or repeat rows while it is written to (use a keyset cursor)
// Tags: pagination, page size, page metadata
//
// Pattern: continue a tenant-scoped page from a saved row position
// Use: FindKeysetPage, KeysetPage
// Replaces: using OFFSET or looking the boundary row up again when inserts, moves, or deletions can shift it between reads
// Example: backend/services/device-management/model/api_alarm_state.go rdb.FindKeysetPage
// Not for: random access by page number or a consistent snapshot across requests; the caller supplies a unique, ordered tuple and a matching strict seek predicate
// Tags: keyset pagination, cursor, lookahead, live window
//
// Pattern: restrict the audit rows produced by a sensitive mutation
// Use: WithAuditReadAuthority, AuditEventSearchCriteria
// Replaces: inferring an audit row's visibility from an entity that retention may have deleted, or filtering after paging
// Example: backend/services/device-management/model/fleet_kinds.go rdb.WithAuditReadAuthority
// Not for: journals without a read_authority column; the service adds it in a migration and sets VisibleTo from verified grants
// Tags: audit, permissions, pagination, totals
//
// Pattern: discover tenants with rows matching a sweep's work filter
// Use: RdbManager.TenantsWithMatching, RdbManager.TenantsWith
// Replaces: hand-written system-scope distinct tenant queries, or scanning every tenant's historical rows when only a subset needs work
// Example: backend/services/device-management/model/tenant_row_sweep.go api.RDB.TenantsWithMatching(ctx, model, filter)
// Not for: reading work across tenants or writing rows under system authority; use ForEachTenant to visit the returned IDs
// Tags: tenant sweep, distinct tenant IDs, work discovery
//
// Pattern: hold a PostgreSQL session advisory lock across a job
// Use: RdbManager.WithAdvisoryLock, RdbManager.SingletonPass, RdbManager.SingletonPassSession, RdbManager.TryAdvisoryLock, RdbManager.TryAdvisoryLockSession
// Replaces: borrowing a connection and issuing session lock SQL without confirming release before pool reuse
// Example: backend/services/device-management/model/api_attribute_orphans.go api.RDB.TryAdvisoryLock(ctx, attributeOrphanSweepLockKey, fn)
// Not for: transaction locks. WithAdvisoryLock waits at startup and reports lock loss. Periodic passes skip contention. Use the Session variant when the work must stop with the lock connection. Prefer SingletonPass for named jobs and keep existing keys during upgrades.
// Tags: postgres, advisory lock, singleton, periodic pass
//
// Pattern: lock a row you read earlier, and refuse if it was replaced meanwhile
// Use: LockPinned
// Replaces: re-selecting the row by its token under FOR UPDATE and then comparing locked.ID != id, which lands on a replacement row that reused the token
// Example: backend/services/dashboard-management/model/api_shares.go rdb.LockPinned[Dashboard](tx, id, "UPDATE")
// Not for: the device incarnation or deletion-floor comparisons and purge-record locks (different invariants); it locks by primary key only, so the caller still checks tokens, versions and purge state on the returned row; keep the lock strength the old pods used
// Tags: row locking, lock order, for update, for share, replaced row, incarnation
//
// Pattern: decide or stamp something with the database's wall clock after a lock wait
// Use: WallNow, WallNowExpr
// Replaces: time.Now() on the application host, or SELECT now(), which is the transaction's start and not the moment after the lock was granted
// Example: backend/services/device-management/model/fleet_clock.go rdb.WallNow(db, fleetClock)
// Not for: timestamps nothing compares against the database's own rows; the caller owns time zone conversion and passes a fallback clock only for SQLite fixtures
// Tags: clock, now, clock_timestamp, lease, expiry
//
// Pattern: update a loaded row without clobbering a concurrent edit
// Use: UpdateIfUnmoved, UpdateLoaded, AdvancingFrom, RefuseIfMoved, NewStaleWriteError
// Replaces: db.Save(&row) of a whole stale copy, and a hand-written WHERE updated_at = ? guard
// Example: backend/services/dashboard-management/model/api.go rdb.UpdateIfUnmoved(api.RDB.DB(ctx), current, current.UpdatedAt, assignments, ErrConflict)
// Not for: inserts, bulk updates chosen by a predicate, and tables with no updated_at version
// Tags: optimistic concurrency, stale write, lost update, partial update
//
// Pattern: classify a Postgres error
// Use: SQLState, IsDeadlock, IsTransactionConflict, IsLockNotAvailable, IsStatementCanceled, IsLockTableFull, IsUniqueViolation, IsConnectionFailure, IsInvalidPassword
// Replaces: comparing a raw SQLSTATE string, a pgconn.PgError code, or strings.Contains(err.Error(), "deadlock"), which misses the sibling state (a 55P03-only check missed 40P01)
// Example: backend/services/device-state/processor/StateProcessor.go rdb.IsTransactionConflict(err)
// Not for: a decision that hangs on a constraint's name or a column; read pgconn.PgError directly for that
// Tags: deadlock, 40P01, 40001, 55P03, unique violation, retry
//
// Pattern: add a trigger or constraint to tables that live pods keep writing
// Use: AlterBusyTable, AlterBusyTables, WithMigrationLockBudget
// Replaces: one LOCK TABLE a, b, c, or CREATE TRIGGER on several tables in one transaction, which deadlocks with writers that use them in another order, and a short lock_timeout with a fixed number of tries, which sustained writes can exhaust
// Example: backend/services/device-management/schema/migration_control_writer_admission.go rdb.AlterBusyTable(ctx, db, table, change)
// Not for: row locks or a caller-owned transaction. Reserve AlterBusyTables for an atomic change in writer order or an ACCESS EXCLUSIVE change that must drain readers
// Tags: LOCK TABLE, SHARE ROW EXCLUSIVE, CREATE TRIGGER, lock_timeout, deadlock, migration, writer stall
//
// Pattern: verify a serving pool against the migration ledger and runtime grants
// Use: VerifyMigrationChain, VerifyRuntimePrivileges
// Replaces: checking only the last migration ID, pinging a pool, or testing access to one table
// Example: backend/fleet/provider/cmd/fleet-provider/provider_upgrade.go verifyConsoleDatabase
// Not for: owner migrations or a service already using ModeVerifyOnly, which also waits for the chain
// Tags: migration verification, schema, additive upgrades, runtime grants
package rdb
