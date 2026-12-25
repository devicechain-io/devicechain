// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/writerbatch"
	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// ownedConnectTimeoutSeconds bounds a single connection attempt on the connections
// this service OWNS, and it is the twin of guestConnectTimeoutSeconds (guest.go).
//
// It is here for the reason stated there and for one more that applies only to these:
// the bootstrap connections are made INSIDE RetryInfraConnect, whose whole contract is
// that it gives up when the caller's context is cancelled and after a bounded number
// of attempts. Neither promise can be kept while one attempt can block forever, and a
// blackholing host — a dropped packet rather than a refused connection — is exactly
// the case where a dial does. The retry loop's budget was ~1 minute on paper and
// unbounded in practice.
//
// Five seconds is generous for a same-cluster hop.
const ownedConnectTimeoutSeconds = "5"

// Compute connection URL for the instance database, used to create the
// functional-area schema.
//
// This builder was the one missed when sslMode was introduced — found by a
// vacuity audit, not by reading the diff. Every builder now resolves the same
// configured value, which is the whole point: a TLS posture that applies to some
// connections and not others is not a posture, it is a coin toss whose outcome
// depends on which function ran.
func (rdb *RdbManager) computePostgresInstanceDatabaseUrl(pg *PostgresConfig) (string, error) {
	sslMode, err := resolveSslMode(pg.SslMode)
	if err != nil {
		return "", err
	}
	return postgresURL(pg.Username, pg.Password, pg.Hostname, pg.Port,
		rdb.Microservice.InstanceId, sslMode,
		rdb.poolParameters("maint", map[string]string{"connect_timeout": ownedConnectTimeoutSeconds})), nil
}

// Assure that functional area schema is created before connecting to it.
func (rdb *RdbManager) assurePostgresSchema(ctx context.Context, pgconfig *PostgresConfig) error {
	log.Info().Str("schema", rdb.Microservice.FunctionalArea).Msg("Verifying that schema exists.")
	url, err := rdb.computePostgresInstanceDatabaseUrl(pgconfig)
	if err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())

	// List all databases
	found := false
	result := conn.PgConn().ExecParams(ctx, "SELECT schema_name FROM information_schema.schemata", [][]byte{}, nil, nil, nil)
	for result.NextRow() {
		currsch := string(result.Values()[0])
		if rdb.Microservice.FunctionalArea == currsch {
			log.Info().Msg("Found existing schema for functional area.")
			found = true
		}
	}
	_, err = result.Close()
	if err != nil {
		return err
	}

	if !found {
		// Create functional area schema.
		log.Info().Msg("Schema was not found. Creating...")
		result := conn.PgConn().ExecParams(ctx, fmt.Sprintf("CREATE SCHEMA \"%s\"", rdb.Microservice.FunctionalArea),
			[][]byte{}, nil, nil, nil)
		_, err := result.Close()
		if err != nil {
			return err
		}
		log.Info().Str("schema", rdb.Microservice.FunctionalArea).Msg("Successfully created schema.")
	}

	return nil
}

// Compute DSN for connecting to database. Returns an error rather than a
// best-effort DSN when sslMode is unusable: a bad TLS posture must stop the
// service at startup, not be silently downgraded into one that happens to
// connect.
func (rdb *RdbManager) computePostgresDsn(pg *PostgresConfig) (string, error) {
	return rdb.computePostgresPoolDsn(pg, "main")
}

func (rdb *RdbManager) computePostgresPoolDsn(pg *PostgresConfig, kind string) (string, error) {
	sslMode, err := resolveSslMode(pg.SslMode)
	if err != nil {
		return "", err
	}
	// Pin search_path to this service's functional-area schema (then public) so
	// that EVERY statement on the connection — not just GORM model operations,
	// which are schema-qualified by the NamingStrategy TablePrefix — resolves into
	// the right schema. Without this, gormigrate's bookkeeping table and any
	// raw-SQL migration (e.g. an `ALTER TABLE roles`) fall back to the default
	// search_path and land in / look up `public`, where the service's tables do
	// not exist — so a migration against a fresh database fails with
	// "relation does not exist". `public` stays on the path so extension functions
	// installed there (TimescaleDB's create_hypertable, etc.) remain resolvable.
	//
	// A verify-only area's path is its schema ALONE: its role can create nothing anywhere, so
	// there is no extension function it needs from public and no reason to resolve an
	// unqualified name outside its own schema.
	searchPath := rdb.Microservice.FunctionalArea + ",public"
	if rdb.Mode == ModeVerifyOnly {
		searchPath = rdb.Microservice.FunctionalArea
	}
	dsn := postgresKeywordDSN(pg.Username, pg.Password, pg.Hostname, pg.Port,
		rdb.Microservice.InstanceId, sslMode,
		rdb.poolParameters(kind, map[string]string{
			"search_path": searchPath,
			// gorm.Open dials as part of opening — it probes the server version — and
			// takes no context, so this is the ONLY thing bounding that dial. Without it
			// the retry wrapper around it can spend an unbounded time in one attempt.
			"connect_timeout": ownedConnectTimeoutSeconds,
		}))
	// Never log the password (C1): emit only the non-sensitive connection
	// coordinates. PostgresConfig.Password is treated as redacted everywhere.
	// sslMode is logged deliberately: "is this link encrypted" is the kind of
	// question that should be answerable from a pod's logs.
	log.Info().Str("username", pg.Username).Str("hostname", pg.Hostname).
		Int32("port", pg.Port).Str("ssl_mode", sslMode).
		Dur("idle_in_transaction_timeout", IdleInTransactionTimeout).Msg("Initializing database connectivity")
	return dsn, nil
}

// Boostrap a postgres database/schema.
//
// ctx reaches every round trip below, which is what makes the RetryInfraConnect
// wrapper around this function mean what it says. That wrapper checks the context
// BETWEEN attempts; a bootstrap that ran on context.Background() could not be
// interrupted DURING one, so a cancellation arriving mid-dial was not observed until
// the dial ended on its own — which against a host that is dropping packets rather
// than refusing connections is not a bounded wait at all.
//
// 🔴 IT DOES NOT CREATE THE DATABASE, and must not start to. The instance database
// exists before any service starts: on the relational store dcctl creates it, owned by
// this instance's own login, and on the event store initdb creates it. The login a
// service holds has no CREATEDB — that is what keeps one instance out of another's
// database — so a missing database is reported by the connection itself ("database
// ... does not exist"), which is the loud failure it should be rather than something
// to repair from inside a pod.
func (rdb *RdbManager) bootstrapPostgres(ctx context.Context, pgconf *PostgresConfig) error {
	return rdb.assurePostgresSchema(ctx, pgconf)
}

// Initialize a postgres database.
func (rdb *RdbManager) initializePostgres(ctx context.Context) error {
	pgconf, err := convertToPostgresConfig(rdb.InstanceConfig)
	if err != nil {
		return err
	}

	// Sharded verify-only is not implemented, and a verify-only area that silently opened
	// shards as an owner would be the opposite of the mode. Refused before any connection.
	if rdb.Mode == ModeVerifyOnly && len(pgconf.Shards) > 0 {
		return fmt.Errorf("%s: shard groups are configured, and a verify-only area cannot use "+
			"them: sharded verify-only is not implemented", rdb.Microservice.FunctionalArea)
	}

	// Bootstrap the postgres database/schema if needed, retrying so a few seconds
	// of Postgres lag on a cluster restart degrades into a retry rather than a
	// crash-loop (A6). bootstrapPostgres only creates what is missing, so a
	// re-attempt after a partial failure is safe.
	//
	// Not in verify-only mode: it is DDL (CREATE SCHEMA), and its existence check reads
	// information_schema.schemata, which hides schemas the caller has no privilege on — a
	// role that owns nothing would read its own area's schema as absent and try to create it.
	// The verify-only start finds the schema in pg_namespace instead.
	// A fenced migration creates the schema inside its transaction.
	if rdb.Mode != ModeVerifyOnly && rdb.BeforeMigrationCommit == nil {
		if err := core.RetryInfraConnect(ctx, "postgres", func(ctx context.Context) error {
			return rdb.postgresConnectError(pgconf.Username, rdb.bootstrapPostgres(ctx, pgconf))
		}); err != nil {
			return err
		}
	}

	// Connect to database using params from instance configuration (also retried).
	// Note this is deliberately NOT inside the retry: an invalid sslMode is a
	// config verdict, and retrying it just turns a clear startup error into a
	// crash-loop that reads like the database is unreachable.
	//
	// Everything gorm logs on this connection goes through gormLogger (ownedGormConfig),
	// so it lands in the service's JSON log under the configured level.
	dsn, err := rdb.computePostgresDsn(pgconf)
	if err != nil {
		return err
	}
	var db *gorm.DB
	if err := core.RetryInfraConnect(ctx, "postgres", func(context.Context) error {
		// newPostgresDialector, not postgres.New: see pgx_classic_scan.go.
		dialector, oerr := newPostgresDialector(postgres.Config{DSN: dsn})
		if oerr != nil {
			return oerr
		}
		db, oerr = gorm.Open(dialector, ownedGormConfig(rdb.Microservice.FunctionalArea))
		return rdb.postgresConnectError(pgconf.Username, oerr)
	}); err != nil {
		return err
	}

	rdb.Database = db
	if rdb.MicroserviceConfig.SqlDebug {
		rdb.Database = rdb.Database.Debug()
	}

	// The callback chain every service's handle carries: see registerCallbacks.
	if err := registerCallbacks(rdb.Database); err != nil {
		return err
	}

	if err := applyPoolSizing(rdb.Database, rdb.MicroserviceConfig, log.Info()); err != nil {
		return err
	}

	// Shard databases, when configured (shard_handles.go). Unconfigured, this is a no-op
	// and nothing above changed.
	shards, err := rdb.openShards(ctx, pgconf)
	if err != nil {
		// Do not leave the home pool open behind a startup that is about to fail.
		_ = closeHandle(rdb.Database)
		return err
	}
	rdb.shardHandles = shards

	// Every pool now exists, so report them (pool_metrics.go). After the shards, not before:
	// the collector reads shardHandles without a lock because nothing writes it after this.
	rdb.registerPoolMetrics()
	return nil
}

// postgresConnectError makes a refused login of an area's own actionable even in the retry log.
// Only authentication failures qualify: an unavailable store is not a missing login.
func (rdb *RdbManager) postgresConnectError(username string, err error) error {
	var pgerr *pgconn.PgError
	own := rdb.Mode == ModeVerifyOnly || config.HasOwnDatabaseLogin(rdb.Microservice.FunctionalArea)
	if own && errors.As(err, &pgerr) &&
		(pgerr.Code == "28P01" || pgerr.Code == "28000") {
		return fmt.Errorf("the database login %q was refused (absent, disabled or wrong password); "+
			"`dcctl upgrade` recreates it: %w", username, err)
	}
	return err
}

// registerCallbacks installs, on a service's root handle, every global callback chain the
// rdb package enforces: tenant scoping, token grammar, the audit journal and the erasure
// fence, in that order. It is the ONE list — the column-array insert's callback test
// (TestColumnarInsertAccountsForEveryCreateCallback) registers through it too, so a chain
// added here is a chain that test sees.
func registerCallbacks(db *gorm.DB) error {
	// Register tenant-scoping callbacks so row-level isolation is enforced for
	// every tenant-scoped model, un-skippable at the call site.
	if err := RegisterTenantScoping(db); err != nil {
		return err
	}

	// Register the token-grammar callbacks so every entity token is validated
	// fail-closed at create/update (ADR-042 P2): a token carrying a NATS/MQTT
	// metacharacter can never reach storage, and thus never a subject/topic.
	if err := RegisterTokenGrammar(db); err != nil {
		return err
	}

	// Register the audit-journal callbacks so every entity mutation in this service
	// is recorded by construction (ADR-019).
	//
	// Registering the writer before its table exists is deliberate and safe, but the
	// reason is not "nothing writes a row until a seed does" — every chain writes one
	// even with no seeds, because gormigrate records each applied migration with an
	// ordinary gorm Create, which fires these callbacks and INSERTs into the journal.
	// The invariant that actually holds is narrower and stronger: no gorm
	// Create/Update/Delete runs between this line and the AutoMigrate in
	// ExecuteInitialize. What is in that gap is applyPoolSizing, gormigrate.New, and a
	// raw pg_advisory_lock — no row operations at all.
	//
	// The table is created there rather than here because it is DDL, and every DDL
	// statement this service issues must be serialized behind the migration advisory
	// lock — see ExecuteInitialize.
	if err := RegisterAuditJournal(db); err != nil {
		return err
	}

	// Register the erasure fence (ADR-077) so a write for a tenant this area has
	// already reclaimed is refused inside the writing transaction.
	//
	// Registering it also installs the connection pool whose transactions remember a
	// clear fence read (tenant_fence_memo.go), which is why it is called on db
	// itself, before any session is derived from it, and before applyPoolSizing, whose
	// db.DB() goes through that pool.
	//
	// It goes here, beside the other three, for the same reason they are here: the
	// six areas that write tenant rows without any lifecycle gate — device-state,
	// event-processing, event-management, dashboard-management, ai-inference and
	// user-management — do not gain one by being remembered, they gain one by there
	// being nowhere to put a write that does not pass through this callback chain.
	// Two of those six are the consumer paths carrying the create-on-miss and
	// ON CONFLICT upserts that ADR-077 verified as resurrection vectors, and neither
	// has a call site anyone could have wired a gate onto.
	//
	// Same table-before-writer note as the journal above: purged_tenants is created by
	// the AutoMigrate in ExecuteInitialize, behind the migration advisory lock, and no
	// gorm row operation runs in the gap. The fence FAILS CLOSED on an unreadable
	// table, so getting that order wrong would wedge startup loudly rather than
	// silently disarming the fence — which is the direction this check should fail in.
	if err := RegisterTenantFence(db); err != nil {
		return err
	}
	return nil
}

// ownedGormConfig is the gorm configuration of every connection a service opens on its
// OWN storage. Its logger is gormLogger, never gorm's default: that one writes coloured,
// unstructured text to stdout, outside the service's JSON log and its configured level,
// with every bound value filled into the statement it prints.
func ownedGormConfig(functionalArea string) *gorm.Config {
	return &gorm.Config{
		Logger: newGormLogger(),
		NamingStrategy: schema.NamingStrategy{
			TablePrefix:   fmt.Sprintf("%s.", functionalArea),
			SingularTable: false,
		},
	}
}

// applyPoolSizing configures a connection pool from the per-microservice datastore
// config, and is the ONE place that policy lives — an owned connection and a guest
// connection (guest.go) both come through here, so a change to it cannot be made for one
// and forgotten for the other.
//
// The sizing (ADR-022 review E4): the pool must comfortably exceed the owning service's
// writer count plus the GraphQL server's request concurrency, otherwise writers and
// GraphQL contend for the same handles and per-pod throughput is capped. The writer
// counts are configurable per service (event-management's persistence.writers,
// device-state's projection.writers), so each service's own Validate bounds its count
// against EffectiveMaxOpenConnections — the value this function applies — rather than
// this shared package knowing about any service's workers.
//
// Every connection the pool opens is kept open between uses, up to the pool size, unless
// an idle count is configured below it; see poolSizing.
//
// Values come from the per-microservice config (MaxOpen/MaxIdle). The legacy
// instance-level PostgresConfig.MaxConnections (default 5) is subsumed by this and no
// longer drives the pool; it is left on the struct for any other reader.
//
// event carries the caller's own log fields (a guest names which connection it is), so
// the two do not have to agree on a message format to share the policy.
func applyPoolSizing(db *gorm.DB, cfg config.MicroserviceDatastoreConfiguration,
	event *zerolog.Event) error {
	if cfg.MaxOpenConnections < 0 {
		return fmt.Errorf("maxOpenConnections must be non-negative, got %d", cfg.MaxOpenConnections)
	}
	if cfg.MaxIdleConnections < 0 {
		return fmt.Errorf("maxIdleConnections must be non-negative, got %d", cfg.MaxIdleConnections)
	}
	sqldb, err := db.DB()
	if err != nil {
		return err
	}
	maxOpen, maxIdle := poolSizing(cfg.MaxOpenConnections, cfg.MaxIdleConnections)
	sqldb.SetMaxOpenConns(maxOpen)
	sqldb.SetMaxIdleConns(maxIdle)
	sqldb.SetConnMaxLifetime(connMaxLifetime)
	event.Int("max_open_connections", maxOpen).
		Int("max_idle_connections", maxIdle).
		Msg("Created connection pool.")
	return nil
}

const (
	// defaultMaxOpenConnections is the per-pod cap on open database connections
	// when the service does not configure one. It is intentionally larger than
	// the historical value (5) so a service's writers (event-management's
	// DefaultPersistenceWriters and device-state's DefaultProjectionWriters, each below this
	// pool) and the GraphQL server do not contend for the same handles.
	defaultMaxOpenConnections = 20

	// connMaxLifetime closes a connection this long after it was opened, at its next
	// release or, when it sits idle, by database/sql's connection cleaner. It is what
	// returns the connections a burst opened, now that the pool keeps every connection it
	// is allowed (see poolSizing).
	connMaxLifetime = time.Hour
)

// EffectiveMaxOpenConnections is the pool size a service actually gets for cfg: the
// configured value, or the default when it is unset — the same poolSizing call
// applyPoolSizing makes, so the two cannot disagree.
func EffectiveMaxOpenConnections(cfg config.MicroserviceDatastoreConfiguration) int {
	open, _ := poolSizing(cfg.MaxOpenConnections, cfg.MaxIdleConnections)
	return open
}

// CheckWriterCount is the ONE bound on a service's parallel database writers: every writer
// holds a pooled connection for the whole of its transaction, so key (the setting's name,
// for the operator) must be at least 1 and BELOW the pool cfg sizes. A service calls it
// from its configuration's Validate, so an out-of-range count stops it at startup naming
// the setting.
//
// Below the pool, not at most half of it. At the pool size the writers can hold every
// connection and a read then waits for a whole transaction to commit, which is wrong at any
// load. More than half the pool is allowed and logged, because reads then compete with the
// writers for what is left, but it runs.
//
// It fails closed, including for a count nobody wrote: a pool set without setting the
// writers is checked against the service's DEFAULT writer count, so raising a default can
// stop an upgraded service whose pool used to start (event-management's persistence.writers
// going from 5 to 10 refuses pools of 10 or fewer, as device-management's resolution.workers
// of 10 did before it). The release notes of any release that raises one say so; this check
// does not guess a smaller count from the pool.
//
// It names no way to raise the bound, deliberately: the platform's connection budgets —
// the relational role limit dcctl computes and the event store's reserved connections —
// are sized from the default pool, so a bigger pool is a change to those budgets, not to
// this setting.
func CheckWriterCount(key string, writers int, cfg config.MicroserviceDatastoreConfiguration) error {
	pool := EffectiveMaxOpenConnections(cfg)
	if writers < 1 {
		return fmt.Errorf("%s must be at least 1, got %d", key, writers)
	}
	if writers >= pool {
		return fmt.Errorf("%s is %d, but the connection pool holds %d; keep it below %d so reads are not starved",
			key, writers, pool, pool)
	}
	if writers > pool/2 {
		log.Warn().Str("setting", key).Int("writers", writers).Int("pool", pool).
			Msg("More than half the connection pool is given to writers, so reads compete with them for the rest")
	}
	return nil
}

// CheckWriterBatch is the ONE bound on a batching writer's batch size and linger, shared by
// every service whose writers batch. prefix is the settings' parent key ("persistence",
// "projection"), so the error names the setting as the operator wrote it. The bounds
// themselves are writerbatch.MaxSize and writerbatch.MaxLingerMillis.
func CheckWriterBatch(prefix string, maxBatch, lingerMillis int) error {
	if maxBatch < 1 || maxBatch > writerbatch.MaxSize {
		return fmt.Errorf("%s.maxBatch must be between 1 and %d, got %d", prefix, writerbatch.MaxSize, maxBatch)
	}
	if lingerMillis < 0 || lingerMillis > writerbatch.MaxLingerMillis {
		return fmt.Errorf("%s.lingerMillis must be between 0 and %d, got %d", prefix, writerbatch.MaxLingerMillis, lingerMillis)
	}
	return nil
}

// poolSizing resolves the configured open/idle connection counts into the values
// actually applied to the pool. applyPoolSizing rejects negative values before calling
// this helper. An unset (zero) value is never passed to database/sql, where 0 open means
// unlimited and 0 idle means none.
//
// Unset idle is the open count: a pool allowed N connections keeps all N open between
// uses. database/sql CLOSES a released connection when its idle pool is already full, and
// the next query opens a new one, which costs a TLS handshake and a SCRAM login on both
// the service and the database. A pool that kept half its connections therefore
// reconnected on every query that found more than half in use: at 16 device-management
// resolvers on the default pool of 20 that was about 15% of the service's CPU in a
// profile. Idle connections are still returned, after connMaxLifetime, by the
// connection cleaner.
//
// An explicit idle count is honoured, up to the open count.
func poolSizing(cfgOpen, cfgIdle int) (open, idle int) {
	open = cfgOpen
	if open <= 0 {
		open = defaultMaxOpenConnections
	}
	idle = cfgIdle
	if idle <= 0 || idle > open {
		idle = open
	}
	return open, idle
}
