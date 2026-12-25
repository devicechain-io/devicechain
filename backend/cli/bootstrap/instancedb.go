// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	pgx "github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// An instance's relational database, and the login that owns it.
//
// 🔑 THE ISOLATION IS OWNERSHIP, NOT CONVENTION. Every instance on a cluster shares one
// relational store. What keeps one instance out of another's data is that each
// instance's services connect as a login of their own, which owns exactly one database
// — the one named after the instance — and that PUBLIC has had CONNECT on it revoked.
// No login a service holds can create a database or a role, so nothing running in a
// pod can widen that.
//
// The one identity that can is the cluster's provisioner role, and only dcctl signs in
// as it. Everything below runs as that role.
//
// 🔴 POSTGRESQL 16 CHANGED WHAT CREATEROLE MEANS, AND THE STATEMENTS FOLLOW FROM IT. A
// CREATEROLE role that creates a role is given ADMIN on it, and nothing else: it cannot
// act as that role, and ownership checks do not pass through it. So `CREATE DATABASE …
// OWNER x` — which requires being able to SET ROLE x — fails for the role that has just
// created x, until it grants itself SET on x. That grant is deliberately SET without
// INHERIT: the provisioner can become an instance's login to create, revoke on and drop
// that instance's database, and holds none of its privileges otherwise.

// instanceDBQuerier is the part of a pgx connection these statements need. One
// SESSION, not a pool: `SET ROLE` is session state, and a pool would run the
// statement after it on a connection that never heard of it.
type instanceDBQuerier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconnCommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// pgconnCommandTag keeps the interface satisfiable by *pgx.Conn without importing
// pgconn here for one type.
type pgconnCommandTag = interface{ String() string }

// All login writers take the same session lock on postgres. A writer paused
// between a Lease check and SQL submission cannot overtake a successor's
// changes. Confirm again after waiting, and before each subsequent write.
//
// The wait is bounded: pg_advisory_lock waits for as long as the holder keeps it, and a
// holder that stalled (a run suspended mid-write, a session left open by a hung client)
// would otherwise hold its successor here past every deadline the successor checks only
// between attempts.
func lockLoginChanges(ctx context.Context, q instanceDBQuerier, confirm func(context.Context) error) (func(), error) {
	if err := awaitAdmissionLock(ctx, q); err != nil {
		return nil, err
	}
	unlock := func() {
		_, _ = q.Exec(context.WithoutCancel(ctx), "select pg_advisory_unlock($1)", int64(instanceAdmissionLock))
	}
	if err := confirm(ctx); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// awaitAdmissionLock takes instanceAdmissionLock, waiting at most admissionLockWait.
func awaitAdmissionLock(run context.Context, q instanceDBQuerier) error {
	ctx, cancel := context.WithTimeout(run, admissionLockWait)
	defer cancel()
	if _, err := q.Exec(ctx, "select pg_advisory_lock($1)", int64(instanceAdmissionLock)); err != nil {
		if run.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("serialising admission to the relational store: another session has held its "+
				"admission lock for %s; check pg_locks for the advisory lock's holder: %w", admissionLockWait, err)
		}
		return fmt.Errorf("serialising admission to the relational store: %w", err)
	}
	return nil
}

const instanceSessionsSQL = `select count(*) filter (where pg_terminate_backend(pid, 5000))
		from pg_stat_activity where datname = $1 and usename = current_user and pid <> pg_backend_pid()`

type fencedLoginSession struct {
	instanceDBQuerier
	confirm func(context.Context) error
}

func (s fencedLoginSession) Exec(ctx context.Context, sql string, args ...any) (pgconnCommandTag, error) {
	if sql != "ROLLBACK" && sql != "RESET ROLE" {
		if err := s.confirm(ctx); err != nil {
			return nil, err
		}
	}
	return s.instanceDBQuerier.Exec(ctx, sql, args...)
}

func (s fencedLoginSession) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	// This SELECT terminates other sessions, once per round.
	if sql == areaLoginSessionsSQL || sql == instanceSessionsSQL {
		if err := s.confirm(ctx); err != nil {
			return refusedLoginRow{err}
		}
	}
	return s.instanceDBQuerier.QueryRow(ctx, sql, args...)
}

type refusedLoginRow struct{ err error }

func (r refusedLoginRow) Scan(...any) error { return r.err }

// pgxSession adapts *pgx.Conn to instanceDBQuerier.
type pgxSession struct{ conn *pgx.Conn }

func (s pgxSession) Exec(ctx context.Context, sql string, args ...any) (pgconnCommandTag, error) {
	return s.conn.Exec(ctx, sql, args...)
}

func (s pgxSession) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return s.conn.QueryRow(ctx, sql, args...)
}

// errInstanceDatabaseNotOurs marks a refusal: something by this name exists and is not
// what dcctl would have made. A caller retrying on transient errors must not retry this.
var errInstanceDatabaseNotOurs = errors.New("the instance's database or login is not dcctl's")

// connectionAdmission is what one instance may hold on the shared store, and what the
// store has to give.
type connectionAdmission struct {
	// Limit is this instance's login's CONNECTION LIMIT.
	Limit int
	// Budget is the store's max_connections.
	Budget int
	// Areas is the area logins this admission counts as the instance's own, each at the limit it
	// will hold. An area login of the instance NOT listed here (its area is disabled, or no longer
	// area-bound) still exists on the store and is counted as granted, at its existing limit.
	Areas []areaLimit
}

// rdbReservedConnections is what the budget keeps back from every instance: the
// superuser reserve (3), the provisioner's own limit (3), and room for the metrics
// exporter, the database operator and dcctl's own sessions.
const rdbReservedConnections = 20

// instanceAdmissionLock serialises admission across concurrent bootstraps of different
// instances, which take different cluster claims. A session-level advisory lock, so it
// is released when the provisioner's session ends however this returns.
const instanceAdmissionLock = 0x6463_7264_6261_646d // "dcrdbadm"

// admissionLockWait bounds the wait for instanceAdmissionLock. A healthy holder keeps it for
// one bounded admission or login change, well inside this; the bound is the time a whole
// database provisioning attempt is given.
var admissionLockWait = instanceDatabaseTimeout

// errNoConnectionBudget marks an instance the store has no connections left for.
var errNoConnectionBudget = errors.New("the relational store has no connection budget left for this instance")

// ensureInstanceDatabase makes the instance's login and database exist, owned and
// fenced as described above, with the login holding password and limited to
// admit.Limit connections. Safe to run again: a re-run changes only the password and
// the limit, to the ones given.
//
// 🔴 THE LIMIT IS THE ADMISSION, NOT A HINT. Every instance's services draw on one
// store, and one instance's rollout that takes every slot locks out all the others while
// the store reports itself healthy. So each login is capped, and an instance is admitted
// only while the caps already granted plus its own fit in the budget. The count lives in
// the store — the limits of the logins the provisioner administers — so it needs no
// second record, and dropping a login gives its share back.
func ensureInstanceDatabase(ctx context.Context, q instanceDBQuerier, instance, password string, admit connectionAdmission) error {
	return ensureInstanceDatabaseAndAreaLogins(ctx, q, instance, password, admit, nil)
}

// ensureInstanceDatabaseAndAreaLogins is ensureInstanceDatabase that also makes every area
// login given exist (areadbrole.go), admitting the instance's login and its area logins
// together: admit.Limit is the instance login's own limit, and what is admitted is it plus
// every area login's. With no area logins it is exactly ensureInstanceDatabase.
func ensureInstanceDatabaseAndAreaLogins(ctx context.Context, q instanceDBQuerier, instance, password string,
	admit connectionAdmission, areas []areaLogin) error {
	return ensureInstanceDatabaseAndAreaLoginsFenced(ctx, q, instance, password, admit, areas,
		func(context.Context) error { return nil })
}

// ensureInstanceDatabaseAndAreaLoginsFenced asks confirm once the admission lock is held, before
// the first login is created or re-passworded.
//
// 🔴 THE ADVISORY LOCK CAN BLOCK FOR AS LONG AS ANOTHER ADMISSION HOLDS IT, and the cluster lock
// was last asked before the session opened. A bootstrap whose lock was reclaimed while it waited
// must not then write its password and connection limit over the successor's; the upgrade's grow
// asks at the same point (growInstanceAndAreaLogins).
func ensureInstanceDatabaseAndAreaLoginsFenced(ctx context.Context, q instanceDBQuerier, instance, password string,
	admit connectionAdmission, areas []areaLogin, confirm func(context.Context) error) error {
	if err := validateAdmission(instance, admit); err != nil {
		return err
	}
	for _, a := range areas {
		if err := validateAreaRoleName(instance, a.Area); err != nil {
			return err
		}
	}
	ident := pgx.Identifier{instance}.Sanitize()
	verifier, err := scramSHA256Verifier(password)
	if err != nil {
		return err
	}

	unlock, err := lockLoginChanges(ctx, q, confirm)
	if err != nil {
		return err
	}
	defer unlock()
	// closing is the unfenced session, for the one write that only takes access away.
	closing := q
	q = fencedLoginSession{q, confirm}
	if err := admitInstance(ctx, q, instance, admitted(admit, limitsOf(areas))); err != nil {
		return err
	}

	// THE LOGIN.
	login, found, err := readInstanceLogin(ctx, q, instance)
	switch {
	case err != nil:
		return err
	case !found:
		// 🔴 THE PASSWORD TRAVELS AS A SCRAM VERIFIER, NEVER AS ITSELF. A role's
		// password cannot be a bind parameter — CREATE ROLE is a utility statement — so
		// whatever is written here is statement text, which is exactly what
		// log_statement and pg_stat_statements record. A verifier is what the server
		// would have stored anyway, and it cannot be replayed as a login.
		if _, err := q.Exec(ctx, fmt.Sprintf(
			"CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION CONNECTION LIMIT %d PASSWORD '%s'",
			ident, admit.Limit, verifier)); err != nil {
			return fmt.Errorf("creating the login for instance %q: %w", instance, err)
		}
	default:
		if err := login.refuseIfNotDcctls(instance); err != nil {
			return err
		}
		// LOGIN said again, as ensureAreaLogin does: a login switched to NOLOGIN outside dcctl
		// would otherwise be re-passworded and handed to services that cannot sign in with it.
		if _, err := q.Exec(ctx, fmt.Sprintf("ALTER ROLE %s LOGIN CONNECTION LIMIT %d PASSWORD '%s'", ident, admit.Limit, verifier)); err != nil {
			return fmt.Errorf("setting the password of the login for instance %q: %w", instance, err)
		}
	}

	// SET, so the provisioner can act as the login; INHERIT FALSE, so it holds none of
	// the login's privileges while it is not.
	if _, err := q.Exec(ctx, fmt.Sprintf("GRANT %s TO CURRENT_USER WITH SET TRUE, INHERIT FALSE", ident)); err != nil {
		return fmt.Errorf("letting the provisioner act as the login for instance %q: %w", instance, err)
	}

	// THE DATABASE.
	//
	// 🔴 THE SAME READING THE PRECHECK TOOK, NOT A SECOND OPINION. This branch used to
	// spell the owner lookup itself, which left the decision that matters most — "there
	// is already a database under this name and it is ours" — sitting in two places and
	// acted on in only one of them. It is a storeState now, and a run that reaches here
	// has already been admitted against that same value at step 4, before the root key
	// was written. See storestate.go.
	store, err := readInstanceStore(ctx, q, instance)
	if err != nil {
		return err
	}
	switch store.State {
	case storeStateAbsent:
		// CREATE DATABASE cannot run inside a transaction block, and does not here: each
		// Exec on a plain connection is its own implicit transaction.
		if _, err := q.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s OWNER %s", ident, ident)); err != nil {
			return closeAfterFailedCreate(ctx, closing, ident, instance,
				fmt.Errorf("creating the database for instance %q: %w", instance, err))
		}
	case storeStateForeign:
		return refuseAPreIsolationDatabase(instance, store)
	case storeStateOurs:
		// Already here, and this instance's: an interrupted bootstrap being finished, or
		// a recovery that step 4 admitted because the run carries the key those rows are
		// sealed by. Either way the database is left exactly as it is.
	default:
		return fmt.Errorf("the relational store did not say what it holds for instance %q, so dcctl "+
			"cannot tell whether there is a database here to keep", instance)
	}

	// 🔴 AS THE OWNER. REVOKE by anyone else who holds no grant option is not an error —
	// it is a WARNING that nothing was revoked, and PUBLIC keeps CONNECT. So the revoke
	// runs as the login, and the result is then read back rather than assumed.
	//
	// 🔴 NOT FENCED. A run that lost the lock after CREATE DATABASE must still close the
	// database it opened: fenced, the REVOKE was the write refused, and every login on the
	// store could connect until some later run got this far. Taking PUBLIC's access away is
	// what any holder wants and cannot undo a successor's work; the next fenced statement
	// still stops this run.
	//
	// 🔴 NOR CANCELLED WITH THE RUN. An interrupt that lands between CREATE DATABASE and here
	// cancels ctx, and a revoke on ctx would then never be sent: the database would stay open
	// to every login on the store. So the revoke has a bounded context of its own.
	if err := revokePublicAccess(ctx, closing, ident, instance); err != nil {
		return err
	}
	if err := confirm(ctx); err != nil {
		return err
	}
	var publicCanConnect bool
	if err := q.QueryRow(ctx,
		`select has_database_privilege('public', $1, 'CONNECT')`, instance).Scan(&publicCanConnect); err != nil {
		return fmt.Errorf("checking PUBLIC's access to the database for instance %q: %w", instance, err)
	}
	if publicCanConnect {
		return fmt.Errorf("database %q is still open to every login on the relational store after "+
			"revoking PUBLIC's access, so any other instance could connect to it", instance)
	}

	// THE AREA LOGINS, once the database they are given CONNECT on exists.
	for _, a := range areas {
		if err := ensureAreaLogin(ctx, q, instance, a); err != nil {
			return err
		}
	}
	return nil
}

// admitted is the admission of an instance's login together with its area logins: the limit
// admission counts is all of them.
func admitted(admit connectionAdmission, areas []areaLimit) connectionAdmission {
	return connectionAdmission{Limit: connectionNeed{Instance: admit.Limit, Areas: areas}.total(), Budget: admit.Budget, Areas: areas}
}

// validateAdmission refuses an instance name that is not one, and a limit or budget that
// was never settled.
func validateAdmission(instance string, admit connectionAdmission) error {
	if err := ValidateInstanceName(instance); err != nil {
		return err
	}
	if admit.Limit <= 0 || admit.Budget <= 0 {
		return fmt.Errorf("no connection limit was settled for instance %q (limit %d, budget %d); an "+
			"unlimited login could starve every other instance on the store", instance, admit.Limit, admit.Budget)
	}
	return nil
}

// instanceLogin is what the store says about the role named after an instance.
type instanceLogin struct {
	super, createdb, createrole bool
	// replication and bypassrls are refused on an area login (refuseIfNotDcctlsAreaLogin).
	replication, bypassrls bool
	// admin is whether the provisioner holds ADMIN on it — whether it created it.
	admin bool
	// limit is its CONNECTION LIMIT; negative is none.
	limit int
	// canLogin is rolcanlogin. A login that cannot log in is counted by admission only for
	// the sessions it still holds (grantedLimitsSQL), never for its limit, so enabling it again
	// is entering the count.
	canLogin bool
}

// instanceLoginSQL reads the role named after an instance, as the provisioner sees it.
const instanceLoginSQL = `
		select r.rolsuper, r.rolcreatedb, r.rolcreaterole, r.rolreplication, r.rolbypassrls, r.rolconnlimit, r.rolcanlogin,
		       coalesce((select bool_or(m.admin_option) from pg_auth_members m
		                 where m.roleid = r.oid and m.member = (select oid from pg_roles where rolname = current_user)), false)
		from pg_roles r where r.rolname = $1`

// readInstanceLogin reads the role named after an instance, reporting whether there is
// one. The one reader both writers of the login — the bootstrap that passwords it and the
// upgrade that re-sizes it — decide from.
func readInstanceLogin(ctx context.Context, q instanceDBQuerier, instance string) (instanceLogin, bool, error) {
	var l instanceLogin
	var limit int32
	err := q.QueryRow(ctx, instanceLoginSQL, instance).Scan(&l.super, &l.createdb, &l.createrole, &l.replication, &l.bypassrls, &limit, &l.canLogin, &l.admin)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return instanceLogin{}, false, nil
	case err != nil:
		return instanceLogin{}, false, fmt.Errorf("looking up the login for instance %q: %w", instance, err)
	}
	l.limit = int(limit)
	return l, true, nil
}

// refuseIfNotDcctls refuses a role by the instance's name that is not the login dcctl's
// provisioner made for it.
//
// 🔴 A ROLE BY THIS NAME THAT THE PROVISIONER DID NOT CREATE IS NOT REUSED. ADMIN is what
// creating it granted, so its absence means somebody else made it — and re-passwording a
// stranger's role would hand this instance's services whatever that role can reach.
func (l instanceLogin) refuseIfNotDcctls(instance string) error {
	if !l.admin {
		return fmt.Errorf("%w: a role named %q already exists on the relational store and was "+
			"not created by dcctl's provisioner, so it may be something else's login. Refusing to "+
			"take it over; remove it, or choose another instance name", errInstanceDatabaseNotOurs, instance)
	}
	if l.super || l.createdb || l.createrole {
		return fmt.Errorf("%w: the login %q holds SUPERUSER, CREATEDB or CREATEROLE, which an "+
			"instance's login never has — with any of them it could reach past its own database. "+
			"Refusing to hand it to services", errInstanceDatabaseNotOurs, instance)
	}
	return nil
}

// grantedLimitsSQL reads the limits of every login the provisioner administers but the
// instance's own: its login ($1) and its area logins (the names $2, areaLoginNames).
//
// 🔴 BOTH, OR A RE-ADMIT COUNTS THE INSTANCE TWICE. Excluding only the login would count the
// instance's area logins as granted to someone else and then admit them again as this
// instance's need, so an upgrade that adds nothing could be refused.
//
// 🔴 A DISABLED LOGIN STILL HOLDS THE SESSIONS IT HAD. NOLOGIN refuses new connections and
// ends none, so a login switched to NOLOGIN outside dcctl keeps every pooled connection its
// pods opened before. Its limit is no longer a ceiling anyone enforces, but those sessions
// still occupy the server's connections, so it is counted for exactly the sessions
// pg_stat_activity shows it holding until they drain, and only then for nothing. Counting it as
// zero at once admitted another instance onto connections that were still in use.
const grantedLimitsSQL = `
		select coalesce(array_agg(rolname order by rolname), '{}'),
		       coalesce(array_agg(held order by rolname), '{}')
		from (select r.rolname,
		             case when r.rolcanlogin then r.rolconnlimit
		                  else (select count(*)::int4 from pg_stat_activity a where a.usesysid = r.oid) end as held
		      from pg_roles r
		      join pg_auth_members m on m.roleid = r.oid and m.admin_option
		      where m.member = (select oid from pg_roles where rolname = current_user)
		        and r.rolname <> $1 and r.rolname <> all($2::text[])) granted
		where held <> 0`

// admitInstance refuses an instance whose connection limit does not fit in what the
// store has left.
func admitInstance(ctx context.Context, q instanceDBQuerier, instance string, admit connectionAdmission) error {
	var granted int
	var unlimited []string
	var names []string
	var limits []int32
	if err := q.QueryRow(ctx, grantedLimitsSQL, instance, areaRoleNames(instance, admit.Areas)).Scan(&names, &limits); err != nil {
		return fmt.Errorf("reading the connection limits already granted on the relational store: %w", err)
	}
	for i, n := range names {
		if limits[i] < 0 {
			unlimited = append(unlimited, n)
			continue
		}
		granted += int(limits[i])
	}
	// 🔴 AN UNLIMITED LOGIN MAKES THE BUDGET MEANINGLESS, so it is refused rather than
	// counted as zero. It is an instance built before logins were limited.
	if len(unlimited) > 0 {
		return fmt.Errorf("%w: the login(s) %s on the relational store have no connection limit — they "+
			"were built before instances were admitted against a budget — so there is no telling what "+
			"is left. Recreate them (`dcctl destroy` then `dcctl bootstrap`) first",
			errNoConnectionBudget, strings.Join(unlimited, ", "))
	}
	// An instance with area logins holds more than one login, so "other instance(s)" counts
	// instances, not logins.
	others := map[string]bool{}
	for _, n := range names {
		if instanceOfLogin(n) != instance {
			others[instanceOfLogin(n)] = true
		}
	}
	usable := admit.Budget - rdbReservedConnections
	if granted+admit.Limit > usable {
		return fmt.Errorf("%w: instance %q needs %d connections, and the store's budget of %d (less %d "+
			"reserved) has %d left after the %d already granted to %d other instance(s), %d short: --max-connections must be at least %d. Destroy an "+
			"instance, or raise the budget by re-running `dcctl install` with a larger --max-connections", errNoConnectionBudget, instance, admit.Limit, admit.Budget,
			rdbReservedConnections, max(usable-granted, 0), granted, len(others),
			granted+admit.Limit-usable, granted+admit.Limit+rdbReservedConnections)
	}
	return nil
}

// dropInstanceDatabase removes the instance's database and login, and reports success
// only once the catalog shows neither. Absent already is success.
func dropInstanceDatabase(ctx context.Context, q instanceDBQuerier, instance string) error {
	if err := ValidateInstanceName(instance); err != nil {
		return err
	}
	ident := pgx.Identifier{instance}.Sanitize()

	// The same reading the bootstrap takes, for the same reason: what a destroy may drop
	// and what a bootstrap may build onto are one question about the store, and the
	// answer is settled in one place.
	store, err := readInstanceStore(ctx, q, instance)
	if err != nil {
		return err
	}
	switch store.State {
	case storeStateAbsent:
	case storeStateForeign:
		return fmt.Errorf("%w: database %q is owned by %q, not by the instance's own login, so dcctl did "+
			"not create it and will not drop it", errInstanceDatabaseNotOurs, instance, store.Owner)
	case storeStateUnknown:
		return fmt.Errorf("the relational store did not say what it holds for instance %q, and dcctl "+
			"will not report the instance destroyed without knowing whether its database is still there", instance)
	default:
		// As the owner, for the reason ensureInstanceDatabase revokes as the owner:
		// ownership does not pass through a membership without INHERIT. FORCE ends the
		// sessions still open on it, which are all this instance's — but only those of its own
		// login: the area logins' sessions are ended first, by a path allowed to end them.
		if err := endAreaLoginSessions(ctx, q, instance); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, "SET ROLE "+ident); err != nil {
			return fmt.Errorf("acting as the login for instance %q: %w", instance, err)
		}
		_, dropErr := q.Exec(ctx, fmt.Sprintf("DROP DATABASE %s WITH (FORCE)", ident))
		if pgErrorCode(dropErr) == "42501" {
			dropErr = dropInstanceDatabaseWithoutForce(ctx, q, instance, ident)
		}
		if _, err := q.Exec(ctx, "RESET ROLE"); err != nil {
			return errors.Join(dropErr, fmt.Errorf("returning to the provisioner after acting as %q: %w", instance, err))
		}
		if dropErr != nil {
			// 🔴 A SESSION THIS ROLE CANNOT END IS A WAIT, NOT A REFUSAL. FORCE terminates
			// the database's other sessions, but a non-superuser may not terminate a
			// superuser's — and the database operator's metrics exporter connects to every
			// database as one, briefly, on each scrape. So "permission denied to terminate"
			// and "being accessed by other users" are retried until the exporter lets go.
			// (An autovacuum worker, which FORCE may not end either, is ended by the drop
			// without FORCE that a refused FORCE falls back to, so it is not waited on.)
			if code := pgErrorCode(dropErr); code == "42501" || code == "55006" {
				return notReady("dropping the database for instance %q while a session holds it: %v", instance, dropErr)
			}
			return fmt.Errorf("dropping the database for instance %q: %w", instance, dropErr)
		}
	}

	var admin bool
	err = q.QueryRow(ctx, `
		select coalesce((select bool_or(m.admin_option) from pg_auth_members m
		                 where m.roleid = r.oid and m.member = (select oid from pg_roles where rolname = current_user)), false)
		from pg_roles r where r.rolname = $1`, instance).Scan(&admin)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("looking up the login for instance %q: %w", instance, err)
	case !admin:
		return fmt.Errorf("%w: role %q was not created by dcctl's provisioner, so it will not be dropped. "+
			"If it is this instance's login and nothing else uses it, a database superuser can remove it "+
			"(`DROP ROLE %s`) and the destroy can be run again", errInstanceDatabaseNotOurs, instance, ident)
	default:
		if _, err := q.Exec(ctx, "DROP ROLE "+ident); err != nil {
			return fmt.Errorf("dropping the login for instance %q: %w", instance, err)
		}
	}

	// The instance's area logins, whichever areas made them. After the database, so the CONNECT
	// they were granted on it has gone with it and nothing in it still names them; and in the
	// database-already-absent case too, since an interrupted destroy can leave them behind.
	if err := dropAreaLogins(ctx, q, instance); err != nil {
		return err
	}

	// 🔴 VERIFIED, NOT ASSUMED. The statements above can succeed and still leave something
	// behind — a database recreated by a service mid-drop, a role another grantor still
	// holds — and a destroy that reports success over a database still sitting in the
	// shared store is the one outcome this function exists to prevent.
	var dbLeft, roleLeft, areaLeft bool
	if err := q.QueryRow(ctx, `select exists(select 1 from pg_database where datname = $1),
	                                  exists(select 1 from pg_roles where rolname = $1),
	                                  exists(select 1 from pg_roles where rolname = any($2::text[]))`,
		instance, areaLoginNames(instance)).Scan(&dbLeft, &roleLeft, &areaLeft); err != nil {
		return fmt.Errorf("confirming the database and login for instance %q are gone: %w", instance, err)
	}
	if dbLeft || roleLeft || areaLeft {
		return fmt.Errorf("after dropping them, the relational store still has database=%t login=%t "+
			"area logins=%t for instance %q", dbLeft, roleLeft, areaLeft, instance)
	}
	return nil
}

// dropInstanceDatabaseWithoutForce is the drop for when FORCE was refused permission to end a
// session, run as the instance's login like the FORCE it follows. It ends the login's own sessions
// itself, then drops without FORCE.
//
// 🔴 AN AUTOVACUUM WORKER IS NOT A SESSION FORCE MAY END, AND IT IS NOT A WAIT EITHER. FORCE
// terminates every other backend on the database with the current role's privileges, and an
// autovacuum worker belongs to no role, so a role that is not a superuser is refused for as long
// as a worker is on the database — with autovacuum on, as it is on every store, that is any
// moment the launcher picks this database, and on a large one it lasts as long as the vacuum.
// A plain DROP DATABASE ends autovacuum workers itself, which needs no privilege, and waits
// briefly for every other backend; one that stays (a superuser's, such as the metrics
// exporter's, or a session of the login that reconnected after it was ended) is still 55006,
// which the caller retries. So nothing that was a wait becomes a pass, and nothing loops: this
// runs once per attempt, and the attempts are bounded by the caller's deadline.
func dropInstanceDatabaseWithoutForce(ctx context.Context, q instanceDBQuerier, instance, ident string) error {
	var ended int
	if err := q.QueryRow(ctx, instanceSessionsSQL,
		instance).Scan(&ended); err != nil {
		return fmt.Errorf("ending the sessions of the login for instance %q on its database: %w", instance, err)
	}
	_, err := q.Exec(ctx, "DROP DATABASE "+ident)
	return err
}

// pgErrorCode is the SQLSTATE of a PostgreSQL error, or "" for anything else.
func pgErrorCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// scramSHA256Verifier computes the SCRAM-SHA-256 verifier PostgreSQL stores for a
// password, in the form it accepts as `PASSWORD '<verifier>'`.
//
// Restricted to printable ASCII, where SASLprep — which the server applies to the
// password at login — is the identity. Every password dcctl mints is URL-safe base64;
// anything outside that range is refused rather than hashed into a verifier the login
// would never match.
func scramSHA256Verifier(password string) (string, error) {
	if password == "" {
		return "", errors.New("refusing to set an empty password on an instance's login")
	}
	for _, r := range password {
		if r < 0x21 || r > 0x7e {
			return "", errors.New("an instance login's password must be printable ASCII")
		}
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("reading randomness for a password salt: %w", err)
	}
	const iterations = 4096
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac(salted, "Client Key"))
	server := mac(salted, "Server Key")
	b64 := base64.StdEncoding.EncodeToString
	v := fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b64(salt), b64(stored[:]), b64(server))
	if strings.ContainsRune(v, '\'') {
		return "", errors.New("a SCRAM verifier contained a quote, which base64 cannot produce")
	}
	return v, nil
}

// revokePublicAccess takes PUBLIC's CONNECT and TEMPORARY on the instance's database, as
// its owner, on a bounded context detached from the run's: see the call site for why it is
// neither fenced nor cancelled with the run.
func revokePublicAccess(run context.Context, closing instanceDBQuerier, ident, instance string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(run), dropTakeBackTimeout)
	defer cancel()
	if _, err := closing.Exec(ctx, "SET ROLE "+ident); err != nil {
		return fmt.Errorf("acting as the login for instance %q: %w", instance, err)
	}
	_, revokeErr := closing.Exec(ctx, fmt.Sprintf("REVOKE CONNECT, TEMPORARY ON DATABASE %s FROM PUBLIC", ident))
	if _, err := closing.Exec(ctx, "RESET ROLE"); err != nil {
		return errors.Join(revokeErr, fmt.Errorf("returning to the provisioner after acting as %q: %w", instance, err))
	}
	if revokeErr != nil {
		return fmt.Errorf("revoking PUBLIC's access to the database for instance %q: %w", instance, revokeErr)
	}
	return nil
}

// closeAfterFailedCreate answers a CREATE DATABASE that returned an error, which does not
// mean the database was not made: PostgreSQL can commit it and the reply be lost to a
// cancellation or a dropped connection. Asked on a detached, bounded context, a database
// that is there and this instance's is closed to PUBLIC before the error is returned. One
// that cannot be checked is named in the error; the next run that reaches it (the "ours"
// path) revokes again.
func closeAfterFailedCreate(run context.Context, closing instanceDBQuerier, ident, instance string, createErr error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(run), dropTakeBackTimeout)
	defer cancel()
	store, err := readInstanceStore(ctx, closing, instance)
	if err != nil {
		return errors.Join(createErr, fmt.Errorf("could not tell whether the database for instance %q was "+
			"created anyway, so it may still be open to every login on the relational store until a "+
			"re-run of this command closes it: %w", instance, err))
	}
	if store.State != storeStateOurs {
		return createErr
	}
	if err := revokePublicAccess(run, closing, ident, instance); err != nil {
		return errors.Join(createErr, err)
	}
	return createErr
}
