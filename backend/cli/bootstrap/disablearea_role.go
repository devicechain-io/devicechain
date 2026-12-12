// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	pgx "github.com/jackc/pgx/v5"
)

// The guarded drop of ONE area's database login.
//
// 🔴 NEITHER INSTANCE-WIDE HELPER IS REUSED. dropAreaLogins drops every login of the instance and
// endAreaLoginSessions ends the sessions of every one of them, both on the way to dropping the
// whole database, where nothing a login owned survives anyway. Here the database STAYS, and with
// it every row the area wrote, so the drop has to be unable to take any of it.
//
// 🔴 NO STATEMENT IN THIS PATH CAN DROP AN OBJECT. What the login holds is PRIVILEGES inside the
// instance's database (CONNECT on it, and the grants the area's migration Job made on its
// schema's tables), and DROP ROLE refuses a role that still holds any. They are read from the
// catalog's ACL dependencies and taken back one REVOKE at a time, never with DROP OWNED BY: that
// statement also drops every object the role owns, so a table that came to be owned by the
// login between the ownership check and the statement would go with it. A REVOKE removes a
// privilege and nothing else, and DROP ROLE itself refuses a role that owns anything.
//
// 🔴 "OWNS NOTHING" IS A PROPERTY OF THE LOGIN, VERIFIED AT SERVICE START (core/rdb privcheck),
// NOT GUARANTEED AT DISABLE TIME. A migration, a person with a psql session or an older release
// can have left an object owned by it. So the check is made here, freshly, on the exact role and
// in the same transaction as the revokes, and a login that owns something is refused with the
// objects named and that transaction rolled back.
//
// The privileges are in a database dcctl has no session in. So the drop signs in to the
// instance's database as the provisioner (given CONNECT for exactly the length of the drop) and
// revokes as the instance's own login, which is the grantor of what the area's login holds. The
// instance's login is never made a member of the area's: a grantor needs nothing of the grantee
// to take its own grants back.

// areaDatabaseOpener opens a session as the provisioner on the named database.
type areaDatabaseOpener func(ctx context.Context, database string, fn func(instanceDBQuerier) error) error

// areaDropSession fences the original session, the privilege transaction and any
// replacement session used for cleanup. Only undoing local session state and
// rolling back uncommitted work are safe without the Lease.
type areaDropSession struct {
	instanceDBQuerier
	confirm func(context.Context) error
}

func (s areaDropSession) Exec(ctx context.Context, sql string, args ...any) (pgconnCommandTag, error) {
	if sql != "ROLLBACK" && sql != "RESET ROLE" {
		if err := s.confirm(ctx); err != nil {
			return nil, err
		}
	}
	return s.instanceDBQuerier.Exec(ctx, sql, args...)
}

func (s areaDropSession) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	// This SELECT terminates other sessions, once per round.
	if sql == areaLoginSessionsSQL {
		if err := s.confirm(ctx); err != nil {
			return refusedDropRow{err}
		}
	}
	return s.instanceDBQuerier.QueryRow(ctx, sql, args...)
}

type refusedDropRow struct{ err error }

func (r refusedDropRow) Scan(...any) error { return r.err }

// errAreaLoginOwns is a refusal: the login owns objects, so dropping it would drop them.
// duringDrop says the refusal was made by the drop itself, which by then has switched the login
// to NOLOGIN and ended its sessions; the precheck's refusal is made before anything moved.
type errAreaLoginOwns struct {
	role       string
	objects    []string
	duringDrop bool
}

func (e *errAreaLoginOwns) Error() string {
	const show = 10
	list := e.objects
	more := ""
	if len(list) > show {
		more = fmt.Sprintf(" and %d more", len(list)-show)
		list = list[:show]
	}
	state := "Nothing has been changed"
	if e.duringDrop {
		state = "The login has been switched to NOLOGIN and its sessions ended, which enabling the area again " +
			"undoes; no object, row, login or Secret has been dropped or deleted, and no privilege was taken " +
			"from the login"
	}
	return fmt.Sprintf("the database login %q owns %s%s. An area's login owns nothing, and dropping it would "+
		"drop what it owns, which would be data. %s. Move the objects to "+
		"the instance's own login (REASSIGN OWNED, or ALTER ... OWNER TO) or drop them yourself if they are "+
		"not wanted, then run disable-area again", e.role, strings.Join(list, ", "), more, state)
}

// guardedAreaRole is the exact login a disable-area run may drop: <instance>_<area> of an
// area-bound area and nothing else. The name is built, never taken, validated as a name the
// server keeps whole and does not reserve, and it is never one of the store's own roles.
func guardedAreaRole(instance, area string) (string, error) {
	if err := validateAreaRoleName(instance, area); err != nil {
		return "", err
	}
	if !isAreaBound(area) {
		return "", fmt.Errorf("%s is not an area-bound area, so no database login of it is dropped", area)
	}
	role := areaRoleName(instance, area)
	// Instance "dc" with an area named "owner" or "provisioner" would build one of these.
	switch role {
	case rdbProvisionerUsername, rdbOwnerUsername:
		return "", fmt.Errorf("%q is not an area's database login and will not be dropped", role)
	}
	return role, nil
}

// validateAreaLoginForDrop reads the area's login and refuses one dcctl's provisioner did not
// make as an area login: not created by the provisioner (no ADMIN), SUPERUSER, CREATEDB,
// CREATEROLE, REPLICATION or BYPASSRLS, a member of any role, or holding TEMPORARY or CREATE on
// the instance's database. found is false when there is no such login, which is not an error:
// there is nothing to drop.
func validateAreaLoginForDrop(ctx context.Context, q instanceDBQuerier, instance, area string) (role string, found bool, err error) {
	role, err = guardedAreaRole(instance, area)
	if err != nil {
		return "", false, err
	}
	l, found, err := readInstanceLogin(ctx, q, role)
	if err != nil || !found {
		return role, false, err
	}
	if err := l.refuseIfNotDcctlsAreaLogin(role); err != nil {
		return role, true, err
	}
	if err := refuseAreaLoginGrants(ctx, q, role, instance, false); err != nil {
		return role, true, err
	}
	return role, true, nil
}

// areaLoginOwnerCountsSQL counts, per database, the objects a role owns, from the shared
// dependency catalog, which names every database's. $1 is the role.
const areaLoginOwnerCountsSQL = `
		select coalesce(array_agg(x order by x), '{}')
		from (select coalesce(d.datname::text, 'a shared object') || ' (' || count(*) || ')' as x
		      from pg_shdepend s left join pg_database d on d.oid = s.dbid
		      where s.refclassid = 'pg_authid'::regclass and s.deptype = 'o'
		        and s.refobjid = (select oid from pg_roles where rolname = $1)
		      group by d.datname) t`

// refuseIfAreaLoginOwns refuses a login that owns anything in any database, naming the databases
// and how many objects each holds. It writes nothing. The drop repeats the check, naming the
// objects, inside its own transaction; this one is what lets a disable refuse before it takes
// the area out of the release.
func refuseIfAreaLoginOwns(ctx context.Context, q instanceDBQuerier, role string) error {
	var owned []string
	if err := q.QueryRow(ctx, areaLoginOwnerCountsSQL, role).Scan(&owned); err != nil {
		return fmt.Errorf("checking what the database login %q owns: %w", role, err)
	}
	if len(owned) > 0 {
		return &errAreaLoginOwns{role: role, objects: []string{"objects in " + strings.Join(owned, ", ")}}
	}
	return nil
}

// areaLoginOwnedObjectsSQL names the objects a role owns in the CURRENT database, and any shared
// object (a database, a tablespace) it owns. $1 is the role.
const areaLoginOwnedObjectsSQL = `
		select coalesce(array_agg(pg_describe_object(s.classid, s.objid, s.objsubid)
		                          order by pg_describe_object(s.classid, s.objid, s.objsubid)), '{}')
		from pg_shdepend s
		where s.refclassid = 'pg_authid'::regclass and s.deptype = 'o'
		  and s.refobjid = (select oid from pg_roles where rolname = $1)
		  and s.dbid in (0, (select oid from pg_database where datname = current_database()))`

// areaLoginGrantsSQL lists every object the role is named in the ACL of, in the CURRENT database
// and among the shared objects: its kind and its identity, each as the server spells it
// (pg_identify_object). A column grant is listed as its table, since revoking a table's
// privileges revokes its columns'. $1 is the role.
const areaLoginGrantsSQL = `
		select coalesce(array_agg(t.kind order by t.kind, t.ident), '{}'),
		       coalesce(array_agg(t.ident order by t.kind, t.ident), '{}')
		from (select distinct o.type as kind, o.identity as ident
		      from pg_shdepend s, lateral pg_identify_object(s.classid, s.objid, 0) o
		      where s.refclassid = 'pg_authid'::regclass and s.deptype = 'a'
		        and s.refobjid = (select oid from pg_roles where rolname = $1)
		        and s.dbid in (0, (select oid from pg_database where datname = current_database()))) t`

// areaLoginDependenciesLeftSQL counts what still depends on the role in the CURRENT database
// and among the shared objects. $1 is the role.
const areaLoginDependenciesLeftSQL = `select count(*) from pg_shdepend s
		where s.refclassid = 'pg_authid'::regclass and s.refobjid = (select oid from pg_roles where rolname = $1)
		  and s.dbid in (0, (select oid from pg_database where datname = current_database()))`

// areaLoginSessionsSQL ends the current role's other sessions and answers how many ended within
// the wait and how many there were.
const areaLoginSessionsSQL = `select count(*) filter (where pg_terminate_backend(pid, 5000)), count(*)
		from pg_stat_activity where usename = current_user and pid <> pg_backend_pid()`

// provisionerConnectSQL is whether a role ($1) holds CONNECT on a database ($2).
const provisionerConnectSQL = `select has_database_privilege($1, $2, 'CONNECT')`

// revokeTargetFor is the object clause of the REVOKE that takes back every privilege on one
// object of the given kind. ok is false for a kind this build has no REVOKE for: the caller
// refuses it by name, since a privilege silently left behind would only surface as a DROP ROLE
// that fails without saying why.
func revokeTargetFor(kind, identity string) (target string, ok bool) {
	switch kind {
	case "table", "view", "materialized view", "foreign table":
		return "TABLE " + identity, true
	case "sequence":
		return "SEQUENCE " + identity, true
	case "schema":
		return "SCHEMA " + identity, true
	case "database":
		return "DATABASE " + identity, true
	case "function", "procedure", "aggregate":
		return "ROUTINE " + identity, true
	case "type":
		return "TYPE " + identity, true
	}
	return "", false
}

// dropTakeBackTimeout bounds the statements that take the provisioner's CONNECT back, which run
// on a context of their own.
const dropTakeBackTimeout = 30 * time.Second

// areaLoginSessionRounds is how many times the login's sessions are asked to end before the
// drop gives up on one that will not.
const areaLoginSessionRounds = 3

// dropAreaLoginGuarded removes the database login of one area of an instance, and returns one
// line per thing it did. It does nothing, and returns none, for a login that is not there.
//
// In order: validate the exact role; NOLOGIN; end that role's sessions only, failing if one
// survives; then, signed in to the instance's database, in ONE transaction check ownership by
// name and refuse (rolling back, naming the objects) if the role owns anything, else REVOKE
// each privilege it holds there; then DROP ROLE.
//
// 🔴 THE PROVISIONER'S CONNECT on the instance's database is given for the length of that
// transaction and, while the Lease is held, taken back even on panic (the deferred
// call), on a context the caller's cancellation does not reach, and on a NEW session when the
// one this run holds is gone (a cancellation in the middle of a statement closes it). A
// take-back that fails anyway is added to the error returned, with the statement to run: it is
// never dropped. After a process kill or Lease loss, the next disable-area, or
// the next enable-area (ensureAreaLogin), takes it back then.
func dropAreaLoginGuarded(ctx context.Context, q instanceDBQuerier, open areaDatabaseOpener, instance, area string) (actions []string, err error) {
	role, found, err := validateAreaLoginForDrop(ctx, q, instance, area)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	ident := pgx.Identifier{role}.Sanitize()
	db := pgx.Identifier{instance}.Sanitize()
	// By name: inside asInstanceLogin CURRENT_USER is the instance's login, not the provisioner.
	prov := pgx.Identifier{rdbProvisionerUsername}.Sanitize()

	// Nothing may sign in as it from here on. A pooled session of a pod Helm has not finished
	// removing is the next thing to end.
	if _, err := q.Exec(ctx, "ALTER ROLE "+ident+" NOLOGIN"); err != nil {
		return nil, fmt.Errorf("switching the database login %q to NOLOGIN: %w", role, err)
	}
	actions = append(actions, fmt.Sprintf("switched the database login %s to NOLOGIN", role))

	ended, err := endOneAreaLoginSessions(ctx, q, ident, role)
	if ended > 0 {
		actions = append(actions, fmt.Sprintf("ended %d session(s) of the database login %s", ended, role))
	}
	if err != nil {
		return actions, err
	}

	// Registered BEFORE the grant, so a grant the server made and this side never heard the
	// answer to is taken back too.
	takenBack := false
	defer func() {
		if takenBack {
			return
		}
		if rerr := takeBackDropGrants(ctx, q, open, instance, role); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}()
	// CONNECT on the instance's database, for the provisioner, and only for this.
	if err := asInstanceLogin(ctx, q, db, instance, "GRANT CONNECT ON DATABASE "+db+" TO "+prov); err != nil {
		return actions, fmt.Errorf("letting the provisioner sign in to the database of instance %q: %w", instance, err)
	}
	revoked := 0
	privErr := open(ctx, instance, func(iq instanceDBQuerier) error {
		n, err := revokeAreaLoginPrivileges(ctx, iq, role, ident, db)
		revoked = n
		return err
	})
	if privErr != nil {
		var owns *errAreaLoginOwns
		if errors.As(privErr, &owns) {
			owns.duringDrop = true
		}
		return actions, privErr
	}
	// Before the role goes, not after: a run killed between the two must leave a login the next
	// run still finds, or nothing would ever take the CONNECT back.
	takenBack = true
	if err := takeBackDropGrants(ctx, q, open, instance, role); err != nil {
		return actions, err
	}
	if revoked > 0 {
		actions = append(actions, fmt.Sprintf("revoked the privileges the database login %s held on %d object(s) of the "+
			"instance's database (its schema and rows are untouched)", role, revoked))
	}

	if _, err := q.Exec(ctx, "DROP ROLE "+ident); err != nil {
		return actions, fmt.Errorf("dropping the database login %q: %w", role, err)
	}
	var left bool
	if err := q.QueryRow(ctx, `select exists(select 1 from pg_roles where rolname = $1)`, role).Scan(&left); err != nil {
		return actions, fmt.Errorf("confirming the database login %q is gone: %w", role, err)
	}
	if left {
		return actions, fmt.Errorf("after dropping it, the relational store still has the database login %q", role)
	}
	return append(actions, fmt.Sprintf("dropped the database login %s", role)), nil
}

// takeBackDropGrants takes back what the drop gave for its own length: the provisioner's CONNECT
// on the instance's database. It also revokes a membership of the instance's login in the
// area's login. Nothing in this build grants one (a grantor needs nothing of the grantee), but
// a build that did and was killed half-way would have left it, and the instance's login
// inheriting an area's is not a state to leave behind a refusal.
//
// 🔴 ON A CONTEXT OF ITS OWN, AND ON A SESSION OF ITS OWN IF IT HAS TO BE. The caller's context
// may be the cancelled one, and pgx closes a connection whose statement was cancelled, so the
// session this run holds may be gone. It is tried first; if it cannot do it, a new session on
// the "postgres" database does. The CONNECT is then READ BACK: a REVOKE by a role that is not
// the grantor is a warning, not an error.
func takeBackDropGrants(ctx context.Context, q instanceDBQuerier, open areaDatabaseOpener, instance, role string) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropTakeBackTimeout)
	defer cancel()
	ident := pgx.Identifier{role}.Sanitize()
	db := pgx.Identifier{instance}.Sanitize()
	prov := pgx.Identifier{rdbProvisionerUsername}.Sanitize()
	revokeConnect := "REVOKE CONNECT ON DATABASE " + db + " FROM " + prov
	revokeMembership := fmt.Sprintf("REVOKE %s FROM %s", ident, db)

	takeBack := func(s instanceDBQuerier) error {
		var errs []error
		if _, err := s.Exec(cctx, revokeMembership); err != nil {
			errs = append(errs, fmt.Errorf("taking the instance login's membership of %q back: %w", role, err))
		}
		if err := asInstanceLogin(cctx, s, db, instance, revokeConnect); err != nil {
			errs = append(errs, fmt.Errorf("taking the provisioner's CONNECT on the database of instance %q back: %w", instance, err))
		}
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
		var still bool
		if err := s.QueryRow(cctx, provisionerConnectSQL, rdbProvisionerUsername, instance).Scan(&still); err != nil {
			return fmt.Errorf("checking that the provisioner's CONNECT on the database of instance %q is gone: %w", instance, err)
		}
		if still {
			return fmt.Errorf("the provisioner still holds CONNECT on the database of instance %q after it was revoked", instance)
		}
		return nil
	}
	first := takeBack(q)
	if first == nil {
		return nil
	}
	if errors.Is(first, ErrClaimLost) {
		return fmt.Errorf("the provisioner's temporary CONNECT may remain until the next disable-area or enable-area: %w", first)
	}
	second := open(cctx, "postgres", takeBack)
	if second == nil {
		return nil
	}
	return fmt.Errorf("dcctl's provisioner was given CONNECT on the database of instance %q for the length of the "+
		"login drop and that COULD NOT BE TAKEN BACK (on this run's session: %w; on a new one: %w). Run disable-area "+
		"again, or as the database's owner run: %s; and as a superuser: %s",
		instance, first, second, revokeConnect, revokeMembership)
}

// revokeAreaLoginPrivileges runs inside a session on the instance's database: in one transaction
// it refuses a login that owns anything there and otherwise, as the instance's login, revokes
// every privilege the login holds, one object at a time. It returns how many objects that was.
func revokeAreaLoginPrivileges(ctx context.Context, iq instanceDBQuerier, role, ident, owner string) (revoked int, err error) {
	if _, err := iq.Exec(ctx, "BEGIN"); err != nil {
		return 0, fmt.Errorf("opening a transaction in the instance's database: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropTakeBackTimeout)
			defer cancel()
			_, _ = iq.Exec(rctx, "ROLLBACK")
		}
	}()
	var owned []string
	if err := iq.QueryRow(ctx, areaLoginOwnedObjectsSQL, role).Scan(&owned); err != nil {
		return 0, fmt.Errorf("checking what the database login %q owns: %w", role, err)
	}
	if len(owned) > 0 {
		return 0, &errAreaLoginOwns{role: role, objects: owned}
	}
	var kinds, identities []string
	if err := iq.QueryRow(ctx, areaLoginGrantsSQL, role).Scan(&kinds, &identities); err != nil {
		return 0, fmt.Errorf("reading what the database login %q was granted: %w", role, err)
	}
	if len(kinds) != len(identities) {
		return 0, fmt.Errorf("reading what the database login %q was granted: %d kinds for %d objects", role, len(kinds), len(identities))
	}
	// Every statement is built before the first is run, so a kind with no REVOKE refuses the
	// login whole instead of leaving it half revoked.
	stmts := make([]string, 0, len(kinds))
	var unknown []string
	for i, kind := range kinds {
		target, ok := revokeTargetFor(kind, identities[i])
		if !ok {
			unknown = append(unknown, kind+" "+identities[i])
			continue
		}
		stmts = append(stmts, "REVOKE ALL PRIVILEGES ON "+target+" FROM "+ident)
	}
	if len(unknown) > 0 {
		return 0, fmt.Errorf("the database login %q holds a privilege on %s, a kind of object dcctl grants an area's "+
			"login nothing on and does not revoke. No privilege has been taken from the login; revoke that one "+
			"yourself and run disable-area again", role, strings.Join(unknown, ", "))
	}
	// As the instance's login: the grantor of what the area's login holds.
	if _, err := iq.Exec(ctx, "SET LOCAL ROLE "+owner); err != nil {
		return 0, fmt.Errorf("acting as the login of the instance: %w", err)
	}
	for _, stmt := range stmts {
		if _, err := iq.Exec(ctx, stmt); err != nil {
			return 0, fmt.Errorf("revoking a privilege of the database login %q (%s): %w", role, stmt, err)
		}
	}
	// Checked, not assumed: a REVOKE only warns when the privilege was not its to revoke.
	var left int
	if err := iq.QueryRow(ctx, areaLoginDependenciesLeftSQL, role).Scan(&left); err != nil {
		return 0, fmt.Errorf("checking what still depends on the database login %q: %w", role, err)
	}
	if left > 0 {
		return 0, fmt.Errorf("%d grant(s) to the database login %q were made by a role other than the instance's own "+
			"login, so dcctl cannot revoke them. No privilege has been taken from the login; revoke them yourself "+
			"and run disable-area again", left, role)
	}
	if _, err := iq.Exec(ctx, "COMMIT"); err != nil {
		return 0, fmt.Errorf("committing the removal of the privileges of %q: %w", role, err)
	}
	committed = true
	return len(stmts), nil
}

// endOneAreaLoginSessions ends the sessions of ONE login and returns how many it ended. The
// provisioner grants itself SET on the login (without INHERIT, as endAreaLoginSessions does) and
// acts as it, since a role may always end its own sessions.
//
// 🔴 A SESSION THAT SURVIVES IS A FAILURE, NOT A DETAIL. pg_terminate_backend with a timeout
// answers false for a backend that had not exited when the wait ran out, and a session still
// open is one still using the login's privileges while they are being revoked. It is asked
// again, and after the last round the drop stops with the count.
func endOneAreaLoginSessions(ctx context.Context, q instanceDBQuerier, ident, role string) (int, error) {
	if _, err := q.Exec(ctx, fmt.Sprintf("GRANT %s TO CURRENT_USER WITH SET TRUE, INHERIT FALSE", ident)); err != nil {
		return 0, fmt.Errorf("letting the provisioner act as the database login %q: %w", role, err)
	}
	if _, err := q.Exec(ctx, "SET ROLE "+ident); err != nil {
		return 0, fmt.Errorf("acting as the database login %q: %w", role, err)
	}
	total, alive := 0, 0
	var termErr error
	for round := 0; round < areaLoginSessionRounds; round++ {
		var ended, found int
		if termErr = q.QueryRow(ctx, areaLoginSessionsSQL).Scan(&ended, &found); termErr != nil {
			break
		}
		total += ended
		alive = found - ended
		if alive == 0 {
			break
		}
	}
	if _, err := q.Exec(ctx, "RESET ROLE"); err != nil {
		return total, fmt.Errorf("returning to the provisioner after acting as %q: %w", role, err)
	}
	if termErr != nil {
		return total, fmt.Errorf("ending the sessions of the database login %q: %w", role, termErr)
	}
	if alive > 0 {
		return total, fmt.Errorf("%d session(s) of the database login %q had not ended after being told to %d times, "+
			"so its privileges are not revoked while they are in use. The login has been switched to NOLOGIN and "+
			"nothing was dropped or deleted; end them (pg_terminate_backend) and run disable-area again",
			alive, role, areaLoginSessionRounds)
	}
	return total, nil
}

// asInstanceLogin runs one statement as the instance's own login, which owns the instance's
// database and so can grant and revoke CONNECT on it, and returns to the provisioner.
func asInstanceLogin(ctx context.Context, q instanceDBQuerier, db, instance, stmt string) error {
	if _, err := q.Exec(ctx, "SET ROLE "+db); err != nil {
		return fmt.Errorf("acting as the login for instance %q: %w", instance, err)
	}
	_, stmtErr := q.Exec(ctx, stmt)
	if _, err := q.Exec(ctx, "RESET ROLE"); err != nil {
		return fmt.Errorf("returning to the provisioner after acting as %q: %w", instance, err)
	}
	return stmtErr
}
