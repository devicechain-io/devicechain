// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// Mode says what a manager may do to the database it connects to.
//
// 🔑 IT IS A PROPERTY OF THE BUILD, NOT OF CONFIGURATION. A service states its mode in its
// service.Spec, a Go literal, so nothing in a mounted document can switch a verify-only area
// back to migrating itself. There is deliberately no configuration key for it.
type Mode int

const (
	// ModeOwner is every area's mode today: the service connects as the instance role, which
	// owns its schema, and creates the schema, the core-owned tables and its migration chain
	// at startup, under the migration advisory lock.
	ModeOwner Mode = iota

	// ModeVerifyOnly is for an area whose serving pods hold a role that owns nothing and may
	// only read and write rows. The manager issues no DDL at all: it does not create the
	// schema, does not migrate the core tables, does not run the chain and takes no migration
	// lock. It finds the schema through pg_namespace, verifies from the catalog that its login
	// can do no more than its manifest (VerifyRuntimePrivileges), and waits, bounded, for the
	// chain this build declares to have been applied by the area's migration job.
	//
	// search_path is the area's schema alone, without public: a role that may create nothing
	// has no reason to resolve names anywhere else.
	ModeVerifyOnly
)

// String renders a mode for logs and errors.
func (m Mode) String() string {
	switch m {
	case ModeOwner:
		return "owner"
	case ModeVerifyOnly:
		return "verify-only"
	default:
		return fmt.Sprintf("Mode(%d)", int(m))
	}
}

func (m Mode) valid() bool { return m == ModeOwner || m == ModeVerifyOnly }

// DefaultChainWait bounds how long a verify-only start waits for its migration chain to be
// applied before it gives up and exits, naming what was missing or what it could not read.
//
// 🔑 THE POD NEVER SERVES WHILE IT WAITS, AND THE WAIT IS BOUNDED ON PURPOSE. Readiness cannot
// express "not yet": the probe listener of a service with a GraphQL plane starts after the
// relational manager is initialized, and a manager that reported itself initialized against a
// missing schema would start resolvers against it. So the wait happens here, before any
// listener, and when it runs out the process exits and the kubelet restarts it — a restart
// count and a log line with the reason, rather than a pod that is up and wrong.
const DefaultChainWait = 5 * time.Minute

// chainPollInterval is how often a verify-only start re-reads the migration table.
const chainPollInterval = 5 * time.Second

// chainQueryGrace is how long past the wait's deadline its polling queries may still run: enough
// for the final poll, due at the deadline itself, to answer, and no more.
const chainQueryGrace = 2 * time.Second

// migratePoolCap is the connection ceiling of a RunMigrate pool: one connection pinned by the
// session advisory lock, one for the chain and the grants transaction. dcctl budgets exactly
// this many for the migration job.
const migratePoolCap = 2

// ErrChainNotApplied is matched (errors.Is) when a verify-only start finds the chain
// incomplete or runs out of time reading the database.
var ErrChainNotApplied = errors.New("migration chain not applied")

// ChainNotAppliedError names what a verify-only start found missing: the schema, a core
// table, or the first migration id this build declares that the database has not recorded.
type ChainNotAppliedError struct {
	Area    string
	Missing string
}

func (e *ChainNotAppliedError) Error() string {
	return fmt.Sprintf("%s: %s is missing; the area's migration job has not applied this "+
		"build's chain (run the job, `%s migrate`, as the instance role; a serving pod never "+
		"migrates)", e.Area, e.Missing, e.Area)
}

// Is makes errors.Is(err, ErrChainNotApplied) true.
func (e *ChainNotAppliedError) Is(target error) bool { return target == ErrChainNotApplied }

// chainCheckTimeoutError retains the startup error classification without claiming anything is missing.
type chainCheckTimeoutError struct {
	area string
	err  error
}

func (e *chainCheckTimeoutError) Error() string {
	return fmt.Sprintf("%s: database schema verification timed out (%v). A lock or a busy database is likely. "+
		"Kubernetes restarts the pod to retry. During the next attempt, find the waiting session in "+
		"pg_stat_activity and use pg_blocking_pids(pid) to identify blocking sessions.", e.area, e.err)
}

func (e *chainCheckTimeoutError) Is(target error) bool { return target == ErrChainNotApplied }

// RunMigrate is the migration job's whole body: it connects as the owner, creates the schema,
// the core-owned tables and the chain exactly as an owner-mode start does, then — inside the
// SAME migration advisory lock — brings the area's runtime role to exactly RuntimeGrants with
// ApplyRuntimeGrants, and closes the pool. It opens no listener.
//
// It ignores Mode: an area whose serving pods are verify-only is migrated by this, and this is
// the only path on which such an area issues DDL. The runtime role is AreaRoleName of the
// instance and the area.
//
// The grants run inside the lock for the reason the core tables do: two jobs (an interrupted
// upgrade and its retry) racing REVOKE against GRANT could each read back the other's half.
func (rdb *RdbManager) RunMigrate(ctx context.Context) error {
	if err := validateManifest(rdb.Microservice.FunctionalArea, rdb.RuntimeGrants); err != nil {
		return err
	}
	rdb.Mode = ModeOwner
	rdb.applyGrantsTo = AreaRoleName(rdb.Microservice.InstanceId, rdb.Microservice.FunctionalArea)
	// Exactly two, whatever the serving setting: the advisory lock pins one connection for the
	// whole job, and a pool of one leaves the chain waiting forever for a second.
	if c := rdb.MicroserviceConfig.MaxOpenConnections; c != migratePoolCap {
		rdb.MicroserviceConfig.MaxOpenConnections = migratePoolCap
	}
	if c := rdb.MicroserviceConfig.MaxIdleConnections; c == 0 || c > migratePoolCap {
		rdb.MicroserviceConfig.MaxIdleConnections = migratePoolCap
	}
	err := rdb.ExecuteInitialize(ctx)
	if rdb.Database != nil {
		closeHandles(rdb.shardHandles)
		if cerr := closeHandle(rdb.Database); cerr != nil && err == nil {
			err = cerr
		}
	}
	return err
}

// initializeVerifyOnly is ExecuteInitialize for ModeVerifyOnly. The order is the point:
//
//  1. connect (no schema bootstrap, search_path without public, shards refused);
//  2. the structural privilege checks — a superuser, an owner or a role that can become one is
//     refused at once, not after a wait — run as the first step of each poll of
//  3. a bounded wait for the schema, the core tables, every declared migration id and the job's
//     grants of this build's manifest, so a dangerous privilege that appears mid-wait is refused
//     then too, never waited out;
//  4. all fourteen privilege checks, now that the tables the manifest names exist.
func (rdb *RdbManager) initializeVerifyOnly(ctx context.Context) error {
	area := rdb.Microservice.FunctionalArea
	if err := validateManifest(area, rdb.RuntimeGrants); err != nil {
		return err
	}
	if err := rdb.initializePostgres(ctx); err != nil {
		return err
	}
	fail := func(err error) error {
		_ = closeHandle(rdb.Database)
		rdb.Database = nil
		return err
	}
	db := rdb.Database.WithContext(ctx)
	if err := rdb.waitChainApplied(ctx, db, func(pollCtx context.Context, pdb *gorm.DB) error {
		_, err := verifyPrivileges(pollCtx, pdb, area, rdb.RuntimeGrants, false)
		return err
	}); err != nil {
		return fail(err)
	}
	report, err := verifyPrivileges(ctx, db, area, rdb.RuntimeGrants, true)
	if err != nil {
		return fail(err)
	}
	rdb.grantReport = report
	if len(report.Extras) > 0 {
		log.Warn().Str("schema", area).Strs("extra_privileges", report.Extras).
			Msg("The runtime role holds row privileges this build does not list; a newer migration " +
				"job granted them. Accepted because each is row-level only.")
	}
	rdb.registerGrantExtras(len(report.Extras))
	log.Info().Str("schema", area).Bool("stamp_matched", report.StampMatched).
		Msg("Verified the runtime role's privileges and the migration chain; no DDL was issued.")
	return nil
}

// waitChainApplied polls until the schema, the core-owned tables and every migration id this
// build declares are present and the job's grants of this build's manifest have landed, or the
// wait runs out. Ids the build does not know are tolerated: the database may be ahead of this pod
// during a rolling upgrade. structural runs first on every poll and ends the wait with its error.
//
// 🔑 THE GRANTS ARE PART OF "APPLIED". On an upgrade the runtime role can already read the
// migration table, and the job records each migration id as it goes but commits the grants in a
// transaction of their own after the chain. A pod polling in between sees its whole chain and,
// without this, would refuse on the very privileges the job is about to grant. So the wait goes
// on while the schema's stamp is not this build's and the manifest is not yet held. When the
// wait runs out on the grants alone it returns nil, and the full check that follows refuses,
// naming what is missing.
//
// 🔑 THE BUDGET BOUNDS THE QUERIES TOO, NOT ONLY THE SLEEPS. Reading the migration table takes a
// lock, so a session holding ACCESS EXCLUSIVE on it (a stuck migration, an operator's LOCK TABLE)
// would otherwise hold a poll past the wait indefinitely — a pod that neither serves nor exits.
// Every poll runs under the wait's deadline plus chainQueryGrace (the grace lets the final poll,
// due at the deadline itself, still answer). A query the deadline cancels ends the wait with a
// verification timeout that names the query.
func (rdb *RdbManager) waitChainApplied(ctx context.Context, db *gorm.DB, structural func(context.Context, *gorm.DB) error) error {
	area := rdb.Microservice.FunctionalArea
	return waitUntilApplied(ctx, area, rdb.ChainWait, func(pollCtx context.Context) (string, bool, error) {
		pdb := db.WithContext(pollCtx)
		if err := structural(pollCtx, pdb); err != nil {
			return "", false, err
		}
		missing, err := chainMissing(pollCtx, pdb, area, rdb.Migrations, false)
		if err != nil {
			return "", false, err
		}
		if missing != "" {
			return missing, false, nil
		}
		pending, err := grantsPending(pollCtx, pdb, area, rdb.RuntimeGrants)
		if err != nil {
			return "", false, err
		}
		if len(pending) == 0 {
			return "", false, nil
		}
		return fmt.Sprintf("the job's runtime grants of this build (%s)", joinLimited(pending, 3)), true, nil
	})
}

// waitUntilApplied is the loop of waitChainApplied over one poll. poll returns what is still
// missing ("" when nothing is), whether that is the runtime grants alone, or an error that ends
// the wait. It is separate so the timing rules can be tested against a clock.
//
// 🔑 THE WAIT CONCLUDES ONLY FROM A POLL THAT STARTED AT OR AFTER THE DEADLINE. A poll that began
// inside the budget and answered after it holds a reading taken before the deadline: what landed
// in between would be refused on a stale answer. It is followed by a fresh poll, and only a poll
// begun at the deadline or later may say "not applied" (or, for the grants alone, hand over to the
// full check). The fresh poll is still bounded by chainQueryGrace.
func waitUntilApplied(ctx context.Context, area string, wait time.Duration,
	poll func(context.Context) (missing string, grantsOnly bool, err error)) error {
	if wait <= 0 {
		wait = DefaultChainWait
	}
	interval := chainPollInterval
	if interval > wait {
		interval = wait
	}
	deadline := time.Now().Add(wait)
	pollCtx, cancel := context.WithDeadline(ctx, deadline.Add(chainQueryGrace))
	defer cancel()
	// lapsed reports a query that ran out of the wait's own budget as a verification timeout.
	// Parent cancellation and errors within the budget pass through.
	lapsed := func(err error) error {
		if pollCtx.Err() != nil && ctx.Err() == nil {
			return &chainCheckTimeoutError{area: area, err: err}
		}
		return err
	}
	for {
		startedAt := time.Now()
		missing, grantsOnly, err := poll(pollCtx)
		if err != nil {
			return lapsed(err)
		}
		if missing == "" {
			return nil
		}
		notApplied := &ChainNotAppliedError{Area: area, Missing: missing}
		log.Warn().Str("schema", area).Str("missing", missing).
			Msg("Waiting for the area's migration job; this pod does not serve until it has run.")
		// Poll until the real deadline: the last sleep is cut to what remains, so a budget
		// shorter than the interval (or not a multiple of it) is still waited out, and what
		// lands inside it is seen by a final poll at the deadline.
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if startedAt.Before(deadline) {
				continue
			}
			if grantsOnly {
				return nil
			}
			return notApplied
		}
		sleep := interval
		if remaining < sleep {
			sleep = remaining
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%w (stopped waiting: %v)", notApplied, ctx.Err())
		case <-timer.C:
		}
	}
}

// VerifyMigrationChain checks the serving login's access and every required ID.
// During a rolling restart later additive IDs are allowed. Set exact only
// when identifying a known source or target for an owner migration.
func VerifyMigrationChain(ctx context.Context, db *gorm.DB, area string, migrations []*gormigrate.Migration, exact bool) error {
	missing, err := chainMissing(ctx, db, area, migrations, exact)
	if err != nil {
		return err
	}
	if missing != "" {
		return ErrChainNotApplied
	}
	return nil
}

// chainMissing returns a description of the first thing missing, or "" when the chain is
// applied. A missing schema, bookkeeping table or not-yet-applied runtime grant is "not
// applied", never a raw SQL error: the catalog is read from pg_class / pg_namespace and the
// privilege functions, which need no privilege.
func chainMissing(ctx context.Context, db *gorm.DB, area string, migrations []*gormigrate.Migration, exact bool) (string, error) {
	var schemas int64
	if err := db.Raw(`SELECT count(*) FROM pg_namespace WHERE nspname = ?`, area).
		Scan(&schemas).Error; err != nil {
		return "", fmt.Errorf("looking up the %q schema: %w", area, err)
	}
	if schemas == 0 {
		return fmt.Sprintf("schema %q", area), nil
	}
	mtable := MigrationTableName(area)
	var present []string
	if err := db.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND c.relkind IN ('r', 'p') AND c.relname IN (?, ?, ?)`,
		area, mtable, auditEventsTable, FenceTable).Scan(&present).Error; err != nil {
		return "", fmt.Errorf("looking up the %q bookkeeping tables: %w", area, err)
	}
	have := map[string]bool{}
	for _, p := range present {
		have[p] = true
	}
	for _, t := range []string{mtable, auditEventsTable, FenceTable} {
		if !have[t] {
			return fmt.Sprintf("table %s.%s", QuoteIdentifier(area), QuoteIdentifier(t)), nil
		}
	}
	// Reading the migration table needs USAGE on the schema and SELECT on the table, and the
	// job grants both only after its chain, so on an area's first migration the tables above
	// exist well before this login may read them. Asked from the catalog, which needs no
	// privilege, so that window is "not applied yet" rather than a permission error.
	var access struct {
		Usage bool
		Read  bool
		Stamp *string
	}
	if err := db.Raw(`SELECT has_schema_privilege(n.oid, 'USAGE') AS usage,
		has_table_privilege(c.oid, 'SELECT') AS read,
		obj_description(n.oid, 'pg_namespace') AS stamp
		FROM pg_namespace n JOIN pg_class c ON c.relnamespace = n.oid
		WHERE n.nspname = ? AND c.relname = ?`, area, mtable).Scan(&access).Error; err != nil {
		return "", fmt.Errorf("looking up access to the %q migration table: %w", area, err)
	}
	if !access.Usage || !access.Read {
		stamp := ""
		if access.Stamp != nil {
			stamp = *access.Stamp
		}
		if !grantsApplied(stamp) {
			return fmt.Sprintf("the runtime grants on schema %s (the migration job applies them "+
				"after its chain)", QuoteIdentifier(area)), nil
		}
		// A job has granted, and still the login cannot read the table every manifest lists:
		// something revoked it. That is mis-provisioning, not a job still running.
		return "", fmt.Errorf("%s: the login cannot read %s.%s although a migration job has "+
			"applied runtime grants to the schema; something revoked them — run the area's "+
			"migration job again", area, QuoteIdentifier(area), QuoteIdentifier(mtable))
	}
	var ids []string
	if err := db.Raw(fmt.Sprintf(`SELECT id FROM %s.%s`, QuoteIdentifier(area),
		QuoteIdentifier(mtable))).Scan(&ids).Error; err != nil {
		return "", fmt.Errorf("reading the %q migration table: %w", area, err)
	}
	if exact && len(ids) != len(migrations) {
		return "unexpected migration ledger size", nil
	}
	recorded := make(map[string]bool, len(ids))
	for _, id := range ids {
		recorded[id] = true
	}
	// Every declared id, not only the last: a chain recorded with a hole in it is not this
	// build's chain.
	for _, m := range migrations {
		if !recorded[m.ID] {
			return fmt.Sprintf("migration %s", m.ID), nil
		}
	}
	return "", nil
}

// grantsPending returns the privileges of manifest the runtime role does not hold yet while the
// schema's stamp is not this build's: the window in which a migration job has recorded its chain
// but not committed its grants. Under this build's own stamp it returns nothing, since that job
// has granted this manifest and a privilege missing now was revoked — for the full check to
// refuse at once rather than wait out.
func grantsPending(ctx context.Context, db *gorm.DB, area string, manifest []Grant) ([]string, error) {
	var oid uint32
	if err := db.Raw(`SELECT oid FROM pg_roles WHERE rolname = current_user`).Scan(&oid).Error; err != nil {
		return nil, fmt.Errorf("%s: looking up the session's role: %w", area, err)
	}
	cat, err := readAreaCatalog(ctx, db, area, oid)
	if err != nil {
		return nil, fmt.Errorf("%s: reading the runtime grants: %w", area, err)
	}
	if cat.Stamp == grantStamp(manifest) {
		return nil, nil
	}
	return diffPrivileges(expectedKeys(manifest, cat.Sequences), cat.Have).Missing, nil
}

// auditEventsTable is the unqualified name GORM derives for AuditEvent.
const auditEventsTable = "audit_events"

// sortedKeys returns a set's members in order, for stable messages.
func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// joinLimited renders at most n items, saying how many more there were.
func joinLimited(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:n], ", "), len(items)-n)
}
