// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// startupLockBudget is what a starting pod may spend on waiting for migration locks. It
// has room for two of AlterBusyTable's longest waits on one table.
const startupLockBudget = 75 * time.Second

// Manages lifecycle of relational database interactions.
type RdbManager struct {
	Microservice       *core.Microservice
	Database           *gorm.DB
	Migrations         []*gormigrate.Migration
	InstanceConfig     config.DatastoreConfiguration
	MicroserviceConfig config.MicroserviceDatastoreConfiguration

	lifecycle core.LifecycleManager

	// shards is nil unless EnableSharding was called (see shard.go).
	shards atomic.Pointer[shardSet]

	// shardHandles are the shard databases opened from configuration (shard_handles.go),
	// keyed by group. Nil when sharding is unconfigured. Written once during initialization.
	shardHandles map[int]*gorm.DB
	// openShard opens one shard database; nil means Postgres. A test seam.
	openShard openShardFunc

	// Mode is what this manager may do to its database (mode.go). The zero value is ModeOwner,
	// every area's mode before verify-only existed.
	Mode Mode
	// RuntimeGrants is the area's runtime grants manifest (grants.go): what its serving role may
	// do, table by table. Required in ModeVerifyOnly and by RunMigrate; unused otherwise.
	RuntimeGrants []Grant
	// BeforeMigrationCommit opts a transaction-safe chain into a single
	// transaction under the migration lock, including schema creation and
	// grants. Returning an error rolls it all back. Leave nil for chains
	// requiring autocommit (including Timescale and concurrent indexes).
	BeforeMigrationCommit func(context.Context) error
	// AfterMigrations runs under the migration lock, after the chain and the grants, on every
	// owner-mode start. It cannot stop the service: it reports what it could not do itself.
	AfterMigrations func(context.Context, *gorm.DB)
	// ChainWait bounds a verify-only start's wait for the migration chain; zero means
	// DefaultChainWait.
	ChainWait time.Duration

	// MigrationBudget overrides the table lock wait budget for an owner chain run
	// separately before rollout. An earlier caller deadline always wins.
	MigrationBudget time.Duration

	// applyGrantsTo is the runtime role RunMigrate brings to RuntimeGrants inside the migration
	// lock. Empty on every other path, so an ordinary owner-mode start grants nothing.
	applyGrantsTo string
	// grantReport is what a verify-only start's privilege check found.
	grantReport *PrivilegeReport
}

// Create a new rdb manager.
func NewRdbManager(ms *core.Microservice, callbacks core.LifecycleCallbacks,
	migrations []*gormigrate.Migration, icfg config.DatastoreConfiguration,
	cfg config.MicroserviceDatastoreConfiguration) *RdbManager {
	rdb := &RdbManager{
		Microservice:       ms,
		Migrations:         migrations,
		InstanceConfig:     icfg,
		MicroserviceConfig: cfg,
	}
	// Create lifecycle manager.
	rdbname := fmt.Sprintf("%s-%s", ms.FunctionalArea, "rdb")
	rdb.lifecycle = core.NewLifecycleManager(rdbname, rdb, callbacks)
	return rdb
}

// DB returns a *gorm.DB bound to the given context so that the tenant-scope
// callbacks (see tenant_scope.go) can read the per-request/per-message tenant
// from context. All tenant-scoped data access must go through this.
func (rdb *RdbManager) DB(ctx context.Context) *gorm.DB {
	base := rdb.routed(ctx)
	if s := snapshotFrom(ctx); s != nil {
		if s.manager != rdb || !s.matches(ctx, base) {
			return failedDB(base, errSnapshotMismatch)
		}
		return s.tx.WithContext(ctx)
	}
	return base.WithContext(ctx)
}

// clampTotal leaves nonnegative values under 2^31 unchanged. Above that, the
// served Int cannot carry them, so it saturates rather than wrapping.
// Negative values are defensively clamped to zero.
func clampTotal(n int64) int32 {
	if n < 0 {
		return 0
	}
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n)
}

// countAndOrder builds the COUNT and the ordered data query that ListOf and ListAllOf
// share, returning the data query and the total number of matching rows.
//
// Splitting it out is what lets the two entry points differ in exactly one thing:
// whether a LIMIT is applied. While the all-rows read was a branch INSIDE ListOf,
// everything above that branch was shared by accident of layout rather than by
// construction, and the ordering note below had to claim the sharing in prose.
func (rdb *RdbManager) countAndOrder(base *gorm.DB, mdl Sortable,
	filters func(db *gorm.DB) *gorm.DB) (*gorm.DB, int64) {
	// Reuse the supplied session (including its context and transaction) for
	// both queries; each Model(...) clones a fresh statement.

	// Execute count query.
	count := int64(0)
	result := base.Model(mdl)
	if filters != nil {
		result = filters(result)
	}
	result = result.Count(&count)
	if result.Error != nil {
		// Keep the failed handle so callers' existing Error checks see the cause.
		// A failed COUNT cannot supply a total or authorize a data SELECT.
		return result, 0
	}

	return rdb.orderedDataQuery(base, mdl, filters), count
}

// orderedDataQuery shares filters and ordering across counted and count-free reads.
func (rdb *RdbManager) orderedDataQuery(base *gorm.DB, mdl Sortable,
	filters func(db *gorm.DB) *gorm.DB) *gorm.DB {
	// Execute data query.
	result := base.Model(mdl)
	if filters != nil {
		result = filters(result)
	}

	// Apply the model's declared order, on the DATA query only — the count above
	// neither needs it nor wants it (gorm strips ORDER BY from a COUNT when there is
	// no GROUP BY, so it would be dead weight at best).
	//
	// It is applied AFTER the filters closure deliberately. gorm merges ORDER BY by
	// APPENDING, so a closure that set its own order keeps it as the leading key and
	// this becomes the trailing tiebreak — which is what makes the closure the
	// sanctioned per-query override. Ordering these two the other way round would
	// silently demote every caller's order to a tiebreak behind the default.
	//
	// All list entry points order, and an unbounded read needs it every bit as much as a
	// paged one: it has consumers that care which row they see first, and one of them
	// picks a provisioning credential off the front of the set.
	return result.Order(mdl.DefaultOrder())
}

// Query for one PAGE of models based on filter and pagination criteria.
//
// The model is a Sortable, not an interface{}, because LIMIT/OFFSET without an
// ORDER BY returns rows in an unspecified order that may differ between two calls —
// so a paged read can repeat a row on one page and skip another. Every model
// therefore declares the order its lists are read in, and this applies it. See
// sortable.go for why that is a compile-time requirement rather than a convention.
//
// 🔴 THERE IS NO ARGUMENT THAT TURNS THIS INTO A FULL SCAN. A LIMIT is always applied.
// The flag that used to lift it lived on Pagination, where thirty-five criteria types
// inherited it; it is gone, and a caller that needs every row calls ListAllOf instead
// and is legible as having done so.
func (rdb *RdbManager) ListOf(ctx context.Context, mdl Sortable, filters func(db *gorm.DB) *gorm.DB, pag Pagination) (*gorm.DB, SearchResultsPagination) {
	return rdb.ListOfDB(rdb.DB(ctx), mdl, filters, pag)
}

// ListOfDB is ListOf on a caller-supplied session, allowing COUNT and the page
// query to share a transaction. Obtain base through DB(ctx) so tenant callbacks
// retain the caller's context, and execute the returned query before closing it.
func (rdb *RdbManager) ListOfDB(base *gorm.DB, mdl Sortable, filters func(db *gorm.DB) *gorm.DB, pag Pagination) (*gorm.DB, SearchResultsPagination) {
	// Sanity check page number.
	if pag.PageNumber < 1 {
		pag.PageNumber = 1
	}

	result, total := rdb.countAndOrder(base, mdl, filters)
	result.Scopes(Paginate(pag))

	// Use the effective (defaulted/clamped) page size so the reported span matches
	// the LIMIT/OFFSET Paginate actually applied (ADR-029).
	size := pag.EffectivePageSize()
	last := int64(pag.PageNumber) * int64(size)
	if total < last {
		last = total
	}

	srpag := SearchResultsPagination{
		PageStart:    clampTotal((int64(pag.PageNumber)-1)*int64(size) + 1),
		PageEnd:      clampTotal(last),
		TotalRecords: clampTotal(total),
	}
	return result, srpag
}

// PageWindow describes a page read without a total.
type PageWindow struct {
	PageStart, PageEnd int32
	HasMore            bool
	size               int
}

// ListPageOf reads one extra row to detect a following page, without running COUNT.
// Call TrimPage after executing the returned query.
func (rdb *RdbManager) ListPageOf(ctx context.Context, mdl Sortable, filters func(db *gorm.DB) *gorm.DB, pag Pagination) (*gorm.DB, PageWindow) {
	if pag.PageNumber < 1 {
		pag.PageNumber = 1
	}
	size := int(pag.EffectivePageSize())
	start := (int64(pag.PageNumber)-1)*int64(size) + 1
	return rdb.orderedDataQuery(rdb.DB(ctx), mdl, filters).Scopes(func(db *gorm.DB) *gorm.DB {
		return Paginate(pag)(db).Limit(size + 1)
	}), PageWindow{PageStart: clampTotal(start), size: size}
}

// TrimPage removes the lookahead row and describes the returned rows.
// An empty page has PageEnd = PageStart - 1 and HasMore false. ListOf instead
// reports the exact total as PageEnd past the end; that value cannot be known
// without a count. PageStart remains the requested 1-based position in both APIs.
func TrimPage[T any](rows []T, w PageWindow) ([]T, PageWindow) {
	w.HasMore = len(rows) > w.size
	if w.HasMore {
		rows = rows[:w.size]
	}
	w.PageEnd = clampTotal(int64(w.PageStart) + int64(len(rows)) - 1)
	return rows, w
}

// ListAllOf queries EVERY row matching the filters, with no LIMIT.
//
// 🔴 IT TAKES NO Pagination, AND THAT ABSENT PARAMETER IS THE DESIGN. The all-rows read
// used to be a bool on the Pagination that every criteria type embeds, so thirty-five
// criteria types could ask for one and three stores wrote a line forcing it back off.
// Here the capability is reachable only by naming this function: a store that must never
// scan its table simply never calls it, and a grep for ListAllOf enumerates every
// unbounded read THROUGH THIS API without a ledger to maintain, since the capability can
// no longer be acquired by embedding a struct.
//
// 🔴 THAT SCOPE IS NOT THE WHOLE TREE, AND SAYING OTHERWISE WOULD BE THE MORE COMFORTABLE
// LIE. A raw gorm read — tx.Where(...).Find(...) — never touches this API and is bounded
// by nothing here; device replacement does exactly that inside its own transaction, and
// has to, because ListAllOf binds the manager's connection rather than a caller's tx. So
// this is the complete list of unbounded reads that go through rdb's list API, which is a
// narrower claim than the one a reader wants it to be making.
//
// Since there is no page, the returned SearchResultsPagination spans the whole set:
// PageStart 1 through the total. Use it only where the full set is genuinely required
// AND is bounded by something other than a LIMIT — a device's tracked relationships, a
// device's live credentials of one type. It is not a shortcut around paging a table
// that grows with the tenant.
func (rdb *RdbManager) ListAllOf(ctx context.Context, mdl Sortable,
	filters func(db *gorm.DB) *gorm.DB) (*gorm.DB, SearchResultsPagination) {
	result, total := rdb.countAndOrder(rdb.DB(ctx), mdl, filters)
	return result, SearchResultsPagination{
		PageStart:    1,
		PageEnd:      clampTotal(total),
		TotalRecords: clampTotal(total),
	}
}

// Initialize component.
func (rdb *RdbManager) Initialize(ctx context.Context) error {
	return rdb.lifecycle.Initialize(ctx)
}

// Lifecycle callback that runs initialization logic.
func (rdb *RdbManager) ExecuteInitialize(ctx context.Context) error {
	// The datastore type is checked first: an unsupported one is refused before anything
	// else, which is how a caller learns it named the wrong store.
	dbtype := rdb.InstanceConfig.Type
	if !strings.HasPrefix(dbtype, "postgres") && !strings.HasPrefix(dbtype, "timescaledb") {
		return fmt.Errorf("relational database %s not currently supported", dbtype)
	}

	// Refuse a chain gormigrate would refuse BEFORE touching the database: the verdict
	// depends on nothing but the IDs, so connecting first would only delay it, and checking
	// first is what lets a unit test (no Postgres) prove the startup path runs the check.
	if err := CheckMigrationIDs(rdb.Migrations); err != nil {
		return fmt.Errorf("%s migration chain: %w", rdb.Microservice.FunctionalArea, err)
	}

	// A verify-only area issues no DDL: no schema, no core tables, no chain, no lock. Its
	// whole start is in initializeVerifyOnly.
	switch rdb.Mode {
	case ModeOwner:
		// The migration advisory lock pins one connection for the whole chain, so a
		// pool of one leaves the chain waiting forever for a second. A negative value
		// falls through to the pool sizing's own refusal.
		if c := rdb.MicroserviceConfig.MaxOpenConnections; c >= 0 && EffectiveMaxOpenConnections(rdb.MicroserviceConfig) < 2 {
			return fmt.Errorf("%s: maxOpenConnections must be at least 2 for migrations "+
				"(one connection for the advisory lock and one for the migration chain), or 0 for the default",
				rdb.Microservice.FunctionalArea)
		}
	case ModeVerifyOnly:
		return rdb.initializeVerifyOnly(ctx)
	default:
		return fmt.Errorf("%s: unknown relational mode %v", rdb.Microservice.FunctionalArea, rdb.Mode)
	}

	// Serving pods share 150 s with configuration, tracing and up to
	// 60 s of NATS startup. Grant jobs supply their own lock budget.
	if rdb.applyGrantsTo == "" && rdb.BeforeMigrationCommit == nil {
		budget := rdb.MigrationBudget
		if budget == 0 {
			budget = startupLockBudget
		}
		ctx = WithMigrationLockBudget(ctx, budget)
	}

	// Make sure database exists before interacting with it.
	if err := rdb.initializePostgres(ctx); err != nil {
		return err
	}

	// Run migrations in a database independent manner.
	mtable := MigrationTableName(rdb.Microservice.FunctionalArea)
	options := MigrationOptions(rdb.Microservice.FunctionalArea)
	// Migrations are system-level bootstrap operations that run before any tenant
	// exists. Bind a system context so the tenant-scoping Create callback (ADR-015
	// fail-closed) does not reject gormigrate's own bookkeeping INSERTs into the
	// migrations table — without this, the first row written after a tenant-scoped
	// model is migrated fails with ErrNoTenant. DDL inside the migrations is
	// unaffected (the callbacks act on row operations, not schema changes). That handle,
	// migrateDB, is built inside the lock below, on the context the lock guards.

	// Serialize this area's schema DDL across concurrently-rolling pods with a
	// Postgres session-level advisory lock (methodology §10.3). During a rolling
	// update old and new pods run side by side and each calls Migrate() at startup;
	// without a lock they would race on DDL. The lock is keyed by this service's
	// migration table, so different services never block each other — only replicas
	// of the same service serialize. Whichever pod loses the race waits, then finds
	// the migrations already recorded by gormigrate and no-ops. (This pairs with the
	// expand/contract discipline that keeps old and new schema mutually readable
	// for the rollout window.)
	//
	// The lock covers EVERY DDL statement this service issues at startup, not just the
	// migration chain: the core-owned audit journal is auto-migrated inside it too. That
	// table used to be created outside any lock, which left one unguarded concurrent-DDL
	// path. The widest racing statement is the CREATE TABLE: AutoMigrate's table path is
	// HasTable followed by a plain CREATE TABLE (no IF NOT EXISTS), so two pods arriving
	// together on a FRESH schema can both see no table and the loser fails startup with
	// `relation "audit_events" already exists`.
	//
	// The index path is narrower but not safe on its own, and it is worth being precise
	// because the opposite is the natural reading: gorm's Postgres driver does emit
	// CREATE INDEX IF NOT EXISTS, and IF NOT EXISTS is NOT a concurrency primitive. Two
	// sessions can both pass the existence check and the loser still fails on the unique
	// index over pg_class. It is a second, narrower race — table present, index not yet —
	// rather than no race.
	//
	// Both need a tie and are self-healing on restart. But a lock that covers all the DDL
	// but one is not a serialized migration, it is a smaller race.
	if err := rdb.WithAdvisoryLock(ctx, AdvisoryLockKey(mtable), func(ctx context.Context) error {
		// Every DDL statement below runs on the lock-guarded context, so losing the lock
		// cancels the chain rather than letting it run beside the peer that takes it.
		migrateDB := rdb.Database.WithContext(core.WithSystemContext(ctx))
		if check := rdb.BeforeMigrationCommit; check != nil {
			return migrateDB.Transaction(func(tx *gorm.DB) error {
				if err := check(ctx); err != nil {
					return err
				}
				if err := tx.Exec("CREATE SCHEMA IF NOT EXISTS " + QuoteIdentifier(rdb.Microservice.FunctionalArea)).Error; err != nil {
					return err
				}
				if err := rdb.migrateLocked(ctx, tx, options); err != nil {
					return err
				}
				return check(ctx)
			})
		}
		return rdb.migrateLocked(ctx, migrateDB, options)
	}); err != nil {
		return err
	}
	return nil
}

func (rdb *RdbManager) migrateLocked(ctx context.Context, migrateDB *gorm.DB, options *gormigrate.Options) error {
	m := gormigrate.New(migrateDB, options, rdb.Migrations)
	// The migration job only (RunMigrate): reset the owner's default privileges first, so
	// no table or routine the core tables or the chain create is born granting the runtime
	// role or PUBLIC anything while pods already serve (ApplyRuntimeGrants repeats it after).
	if rdb.applyGrantsTo != "" {
		if err := normalizeDefaultPrivileges(ctx, migrateDB, rdb.Microservice.FunctionalArea,
			rdb.applyGrantsTo); err != nil {
			return err
		}
	}
	// The audit journal (ADR-019) is core-owned and migrated here rather than via
	// each service's migration list, so no per-service wiring is required. It must
	// exist BEFORE the chain runs: a baseline that seeds rows fires the audit
	// callbacks registered in initializePostgres, and those INSERT into it.
	// The erasure fence (ADR-077) is core-owned for the same reason: it must exist
	// in EVERY area's schema, and an area that forgot to create it would be an area
	// with no fence and no error. It is migrated ahead of the chain because the
	// fence callback registered in initializePostgres reads it on every tenant-scoped
	// write, and a baseline that seeds tenant rows is such a write.
	if err := migrateDB.AutoMigrate(&AuditEvent{}, &PurgedTenant{}); err != nil {
		return err
	}
	if err := m.Migrate(); err != nil {
		return err
	}
	if err := grantTenantPurge(ctx, migrateDB, rdb.Microservice); err != nil {
		return err
	}
	// The migration job only (RunMigrate): bring the runtime role to the manifest under the
	// same lock, after the chain, so the tables it names exist.
	if rdb.applyGrantsTo != "" {
		return ApplyRuntimeGrants(ctx, migrateDB, rdb.Microservice.FunctionalArea,
			rdb.applyGrantsTo, rdb.RuntimeGrants)
	}
	if rdb.AfterMigrations != nil {
		rdb.AfterMigrations(ctx, migrateDB)
	}
	return nil
}

// MigrationTableName returns the gormigrate bookkeeping table name for a functional
// area (dashes → underscores, e.g. "device-management" → "device_management_migrations").
func MigrationTableName(area string) string {
	return strings.ReplaceAll(fmt.Sprintf("%s_%s", area, "migrations"), "-", "_")
}

// MigrationOptions returns the gormigrate options every service's migration chain
// runs with. Exported so an out-of-process equivalence harness (the migration-flatten
// check) drives the chain identically to production — same table, same
// UseTransaction:false (Timescale DDL can't run in a txn), same lenient
// ValidateUnknownMigrations (migrations may be pruned from the slice once their shape
// is dead) — so a squashed baseline is diffed against the real thing, not a lookalike.
func MigrationOptions(area string) *gormigrate.Options {
	return &gormigrate.Options{
		TableName:                 MigrationTableName(area),
		IDColumnName:              "id",
		IDColumnSize:              255,
		UseTransaction:            false,
		ValidateUnknownMigrations: false,
	}
}

// AdvisoryLockKey derives a stable bigint key for pg_advisory_lock from a name,
// so the lock namespace is deterministic across pods and restarts. The
// uint64→int64 conversion may yield a negative key; pg_advisory_lock takes the
// full signed bigint range, so that is fine and every distinct hash still maps to
// a distinct lock. Callers should namespace the name per concern (e.g. the
// migration table name, or a per-service policy-reconcile key) so unrelated
// startup work never serializes on the same lock.
func AdvisoryLockKey(name string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return int64(h.Sum64())
}

// WithAdvisoryLock holds a Postgres session-level advisory lock for the duration
// of fn, so only one pod runs it at a time (used to serialize migrations and
// startup policy reconciliation across concurrently-rolling replicas). It pins a
// single pooled connection for the lock's lifetime (a session lock is bound to the
// connection that took it) and always releases it, even though fn's own statements
// run on other pooled connections — advisory locks are instance-global, so they
// still serialize.
//
// 🔴 THE WAIT HOLDS NO STATEMENT OPEN. A pod waiting for the lock polls
// pg_try_advisory_lock and sleeps between attempts (acquireAdvisoryLock); it never
// sits in a blocking pg_advisory_lock. That is what keeps a CONCURRENTLY migration
// (CREATE/DROP/REINDEX INDEX CONCURRENTLY) from deadlocking: the holder runs it on
// another pooled connection, and it waits for every transaction in the database with
// an older snapshot, which a blocked pg_advisory_lock is — a running statement. The
// waiter waits for the holder, the holder's index build waits for the waiter, and
// the cycle closes in the application, where Postgres's deadlock detector cannot see
// it. Both pods then hang until their startup probes kill them, and they start
// together again.
//
// A pod from a release before this one still waits the blocking way. While fn runs,
// the holder breaks that cycle from its own side (guardAdvisoryLock), and a waiter of
// this release does the same while it polls: a session waiting for THIS key that is
// holding up a snapshot wait is cancelled. Older startup migrators retry after
// restart, and older background reconcilers leave the new pod to reconcile.
//
// 🔴 fn MUST DO ITS WORK ON THE CONTEXT IT IS HANDED. The lock lives on one session and
// fn's statements on others, so the lock can end (a terminated backend, a failover) while
// fn still writes, and a peer can then take it. The guard checks ownership every
// advisorySweepInterval; when the lock is gone it cancels fn's context, and the call
// returns ErrAdvisoryLockLost whatever fn returned. Work fn does on any other context is
// not stopped.
func (rdb *RdbManager) WithAdvisoryLock(ctx context.Context, key int64, fn func(ctx context.Context) error) (err error) {
	sqldb, err := rdb.Database.DB()
	if err != nil {
		return err
	}
	conn, err := sqldb.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	// The acquire waits until the lock is free, but on ctx (the startup context),
	// so a SIGTERM mid-wait cancels it and unwinds startup rather than hanging — a
	// peer that crashes while holding the lock drops its session, which Postgres
	// releases automatically. Each poll has a deadline, while the wait across
	// successful polls can last as long as the peer's migration takes.
	if err := acquireAdvisoryLock(ctx, conn, key); err != nil {
		// A cancel can land after the server granted the lock and before the answer was
		// read, so this session may hold it. Discard the connection: its session ends, and so
		// does any lock it holds.
		discardConn(conn)
		return fmt.Errorf("acquire advisory lock: %w", err)
	}
	// Release on the same session before the connection returns to the pool, so a reused
	// connection does not carry a stale lock. The unlock runs on its own short context — not
	// ctx — so it still runs when ctx was cancelled during fn (e.g. a SIGTERM mid-migration).
	// When the server does not confirm the release, the connection is discarded instead: a
	// pooled session that may still hold the lock would block every later caller. And an
	// unconfirmed release means fn may have finished WITHOUT the lock (the session ended
	// between two guard checks). Report lock loss even when fn also failed.
	defer func() {
		if uerr := releaseOrDiscard(conn, key); uerr != nil {
			err = errors.Join(err, fmt.Errorf("%w (key %d): %w", ErrAdvisoryLockLost, key, uerr))
		}
	}()

	// fn runs on a context the guard cancels if this session loses the lock while fn runs.
	guarded, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// The guard shares the lock's connection, so it must be stopped before the unlock above
	// runs. Deferred after it, this runs first — on a panic in fn as well as on a return.
	stop := guardAdvisoryLock(guarded, conn, key, cancel)
	defer func() {
		if stop() && err == nil {
			err = fmt.Errorf("%w (key %d): %w", ErrAdvisoryLockLost, key, context.Cause(guarded))
		} else if err != nil && errors.Is(context.Cause(guarded), ErrAdvisoryLockLost) {
			err = fmt.Errorf("%w (key %d): %w", ErrAdvisoryLockLost, key, err)
		}
	}()
	return fn(guarded)
}

// TryAdvisoryLock runs fn while holding a Postgres advisory lock, and reports
// whether fn ran. Unlike WithAdvisoryLock it does NOT wait: when a peer holds the
// lock it returns (false, nil) immediately.
//
// This is the primitive for a PERIODIC job; WithAdvisoryLock is the one for a
// startup step. The distinction is not a preference. A blocking acquire on a ticker
// does not prevent concurrent work, it QUEUES it — every replica still runs the job,
// just one after another. For a job whose effect is idempotent that is merely
// wasteful; for one that publishes commands to physical devices it is the difference
// between one actuation and N.
//
// Skipping is the correct behavior for a job that will run again shortly: the pod
// holding the lock is already doing the work, so a peer has nothing to add. A caller
// that must know whether the work happened gets that from the bool rather than
// having to infer it.
func (rdb *RdbManager) TryAdvisoryLock(ctx context.Context, key int64, fn func() error) (bool, error) {
	sqldb, err := rdb.Database.DB()
	if err != nil {
		return false, err
	}
	conn, err := sqldb.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	acquired, err := tryAdvisoryLock(ctx, conn, key, nil)
	if err != nil || !acquired {
		return false, err
	}
	defer releaseOrDiscard(conn, key)

	return true, fn()
}

// TryAdvisoryLockSession is TryAdvisoryLock for work that must live and die with the lock: it
// hands fn a gorm handle whose EVERY statement, and every transaction begun on it, runs on the
// one pinned connection that holds the lock.
//
// 🔴 THAT IS THE POINT AND THE COST. A session lock is released when its connection ends. Work
// run on OTHER pooled connections outlives it: after a failover or a terminated backend a
// replica can take the lock while the old holder, still writing on a fresh pool connection,
// carries on, and two workers then run one job. Work on the lock's own connection fails when
// the lock does. The cost is that fn is serial — one statement at a time on one connection —
// and that the pool gives up that connection for as long as fn runs.
//
// The handle keeps every callback the manager's database has (tenant scope, erasure fence,
// audit), so it enforces what any handle does. What it does not have is the fence read's
// per-transaction memo, which wraps the pool and not a bare connection; a transaction on this
// handle reads the fence on each write instead of once, which is slower and never wrong.
//
// fn must not use the handle after it returns. Cleanup attempts an explicit unlock before it
// discards anything, so the next holder does not wait on a discarded session's teardown when the
// unlock runs; when it cannot (a server statement timeout, the 5 s cleanup deadline), release is
// still left to that teardown. The session is discarded if its statement_timeout changed or if
// cleanup cannot confirm that the lock was released. A cleanup failure is logged and counted in
// devicechain_rdb_advisory_session_cleanup_failures_total, and never changes what fn returned.
// fn must undo any other session settings it changes.
func (rdb *RdbManager) TryAdvisoryLockSession(ctx context.Context, key int64, fn func(db *gorm.DB) error) (bool, error) {
	sqldb, err := rdb.Database.DB()
	if err != nil {
		return false, err
	}
	conn, err := sqldb.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	var statementTimeout string
	acquired, err := tryAdvisoryLock(ctx, conn, key, &statementTimeout)
	if err != nil || !acquired {
		return false, err
	}
	// cancelled is set when the pass failed with its context done. The driver may then have
	// broken the pinned session itself, and a session that is already gone has released its
	// lock on the server, so a cleanup that finds it gone is not a lost lock.
	var cancelled bool
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Release the lock even if the session must be discarded. Closing the
		// connection does not wait for Postgres to release its locks, so the next
		// window could otherwise contend with the session that just finished.
		var released bool
		var currentTimeout string
		err := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock($1), current_setting('statement_timeout')", key).
			Scan(&released, &currentTimeout)
		if err != nil || !released || currentTimeout != statementTimeout {
			discardConn(conn)
		}
		switch {
		case err != nil && cancelled && (errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone)):
			// The cancellation ended the session; the lock went with it.
		case err != nil:
			advisorySessionCleanupFailures.WithLabelValues(advisoryCleanupError).Inc()
			log.Warn().Err(err).Msg("Could not confirm advisory session cleanup. Discarded the connection.")
		case !released:
			advisorySessionCleanupFailures.WithLabelValues(advisoryCleanupNotHeld).Inc()
			log.Warn().Int64("key", key).Msg("The advisory session no longer held its lock at cleanup. Discarded the connection.")
		}
	}()

	pinned := rdb.Database.Session(&gorm.Session{NewDB: true, Context: ctx})
	pinned.Statement.ConnPool = conn
	err = fn(pinned)
	if err != nil && ctx.Err() != nil {
		// With the context done, the driver reports a statement it never sent as a bad
		// connection, and database/sql closes the pinned session instead of retrying on
		// another one. Say it was a cancellation, and keep what the driver said.
		cancelled = true
		if !errors.Is(err, ctx.Err()) {
			err = fmt.Errorf("%w: %w", ctx.Err(), err)
		}
	}
	return true, err
}

// Start component.
func (rdb *RdbManager) Start(ctx context.Context) error {
	return rdb.lifecycle.Start(ctx)
}

// Lifecycle callback that runs startup logic.
func (rdb *RdbManager) ExecuteStart(context.Context) error {
	return nil
}

// Stop component.
func (rdb *RdbManager) Stop(ctx context.Context) error {
	return rdb.lifecycle.Stop(ctx)
}

// Lifecycle callback that runs shutdown logic.
func (rdb *RdbManager) ExecuteStop(context.Context) error {
	return nil
}

// Terminate component.
func (rdb *RdbManager) Terminate(ctx context.Context) error {
	return rdb.lifecycle.Terminate(ctx)
}

// Lifecycle callback that runs termination logic.
func (rdb *RdbManager) ExecuteTerminate(context.Context) error {
	sqldb, err := rdb.Database.DB()
	if err != nil {
		return err
	}
	sqldb.Close()
	// Shard handles close after home, and a failure to close one is logged rather than
	// returned: termination is best effort and must reach every handle.
	if err := closeHandles(rdb.shardHandles); err != nil {
		log.Warn().Err(err).Msg("Failed to close a shard database cleanly.")
	}
	return nil
}

// PageSlice applies the ListOf pagination contract to a collection that is ALREADY in
// memory, returning the requested page and the SearchResultsPagination that describes it.
//
// 🔴 IT LIVES HERE, BESIDE ListOf, BECAUSE THE TWO MUST AGREE. A paginated GraphQL field
// whose page arithmetic is spelled out at its own call site is one refactor away from
// reporting a different pageStart/pageEnd than every SQL-backed list on the same schema —
// and a client that pages until pageEnd == totalRecords would then either stop early or
// spin. The clamp (EffectivePageSize), the 1-based page floor, and the past-the-end
// behaviour are all read from the same place ListOf reads them.
//
// Its caller is a field whose whole collection is a bounded document already held in
// memory — the frozen geofence-set snapshot — where paging is about what crosses the WIRE,
// not about what is read from the database. It is not a licence to load a table and slice
// it; an unbounded row set still belongs behind ListOf's LIMIT.
func PageSlice[T any](items []T, pag Pagination) ([]T, SearchResultsPagination) {
	total := int64(len(items))
	if pag.PageNumber < 1 {
		pag.PageNumber = 1
	}
	size := pag.EffectivePageSize()
	// int64 so a large PageNumber (up to the GraphQL Int max) cannot overflow the offset
	// and wrap back to an early page — the same guard Paginate applies to the SQL OFFSET.
	offset := (int64(pag.PageNumber) - 1) * int64(size)
	if offset < 0 {
		offset = 0
	}
	last := int64(pag.PageNumber) * int64(size)
	if total < last {
		last = total
	}
	srpag := SearchResultsPagination{
		PageStart:    clampTotal((int64(pag.PageNumber)-1)*int64(size) + 1),
		PageEnd:      clampTotal(last),
		TotalRecords: clampTotal(total),
	}
	if offset >= int64(total) {
		// Past the end: an empty page, exactly as an OFFSET beyond the last row yields.
		return []T{}, srpag
	}
	end := offset + int64(size)
	if end > int64(total) {
		end = int64(total)
	}
	return items[offset:end], srpag
}
