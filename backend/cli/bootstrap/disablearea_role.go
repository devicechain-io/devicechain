// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"

	pgx "github.com/jackc/pgx/v5"
)

// The guarded drop of ONE area's database login.
//
// 🔴 NEITHER INSTANCE-WIDE HELPER IS REUSED. dropAreaLogins drops every login of the instance and
// endAreaLoginSessions ends the sessions of every one of them, both on the way to dropping the
// whole database, where nothing a login owned survives anyway. Here the database STAYS, and with
// it every row the area wrote, so the drop has to be provably unable to take any of it: a role
// that owns something is refused, with the objects named and nothing removed.
//
// 🔴 "OWNS NOTHING" IS A PROPERTY OF THE LOGIN, VERIFIED AT SERVICE START (core/rdb privcheck),
// NOT GUARANTEED AT DISABLE TIME. A migration, a person with a psql session or an older release
// can have left an object owned by it, and DROP OWNED BY removes owned objects: it would take a
// table with the role. So the check is made here, freshly, on the exact role and in the same
// transaction as the DROP OWNED, and the role is dropped only after it found nothing.
//
// What the login does hold is PRIVILEGES inside the instance's database (CONNECT on it, and
// the grants the area's migration Job made on its schema's tables). Those are in a database dcctl
// has no session in, and DROP ROLE refuses a role that still holds any. So the drop signs in to
// the instance's database as the provisioner (given CONNECT for exactly the length of the drop,
// and then not), acts as the instance's own login, which is the grantor of what the area's login
// holds, and runs DROP OWNED BY inside the ownership check's transaction.

// areaDatabaseOpener opens a session as the provisioner on the named database.
type areaDatabaseOpener func(ctx context.Context, database string, fn func(instanceDBQuerier) error) error

// errAreaLoginOwns is a refusal: the login owns objects, so dropping it would drop them.
type errAreaLoginOwns struct {
	role    string
	objects []string
}

func (e *errAreaLoginOwns) Error() string {
	const show = 10
	list := e.objects
	more := ""
	if len(list) > show {
		more = fmt.Sprintf(" and %d more", len(list)-show)
		list = list[:show]
	}
	return fmt.Sprintf("the database login %q owns %s%s. An area's login owns nothing, and dropping it would "+
		"drop what it owns, which would be data. Nothing has been dropped or deleted. Move the objects to "+
		"the instance's own login (REASSIGN OWNED, or ALTER ... OWNER TO) or drop them yourself if they are "+
		"not wanted, then run disable-area again", e.role, strings.Join(list, ", "), more)
}

// guardedAreaRole is the exact login a disable-area run may drop: <instance>_<area> and nothing
// else. The name is built, never taken, and it is never the instance's own login, the
// provisioner, the owner or a role the server reserves.
func guardedAreaRole(instance, area string) (string, error) {
	if err := validateAreaRoleName(instance, area); err != nil {
		return "", err
	}
	if !isAreaBound(area) {
		return "", fmt.Errorf("%s is not an area-bound area, so no database login of it is dropped", area)
	}
	role := areaRoleName(instance, area)
	switch role {
	case instance, rdbProvisionerUsername, rdbOwnerUsername:
		return "", fmt.Errorf("%q is not an area's database login and will not be dropped", role)
	}
	if role != instance+"_"+area || strings.HasPrefix(role, "pg_") {
		return "", fmt.Errorf("%q is not the database login of area %s of instance %q", role, area, instance)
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
	if err := refuseAreaLoginGrants(ctx, q, role, instance); err != nil {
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

// dropAreaLoginGuarded removes the database login of one area of an instance, and returns one
// line per thing it did. It does nothing, and returns none, for a login that is not there.
//
// In order: validate the exact role; NOLOGIN; end that role's sessions only; then, signed in to
// the instance's database, in ONE transaction check ownership by name and refuse (rolling back,
// naming the objects) if the role owns anything, else DROP OWNED BY (its privileges only); then
// DROP ROLE. The provisioner's CONNECT on the instance's database, given for the length of that
// transaction, is taken back whatever happens.
func dropAreaLoginGuarded(ctx context.Context, q instanceDBQuerier, open areaDatabaseOpener, instance, area string) ([]string, error) {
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
	var actions []string

	// Nothing may sign in as it from here on. A pooled session of a pod Helm has not finished
	// removing is the next thing to end.
	if _, err := q.Exec(ctx, "ALTER ROLE "+ident+" NOLOGIN"); err != nil {
		return nil, fmt.Errorf("switching the database login %q to NOLOGIN: %w", role, err)
	}
	actions = append(actions, fmt.Sprintf("switched the database login %s to NOLOGIN", role))

	ended, err := endOneAreaLoginSessions(ctx, q, ident, role)
	if err != nil {
		return actions, err
	}
	if ended > 0 {
		actions = append(actions, fmt.Sprintf("ended %d session(s) of the database login %s", ended, role))
	}

	// CONNECT on the instance's database, for the provisioner, and only for this.
	if err := asInstanceLogin(ctx, q, db, instance, "GRANT CONNECT ON DATABASE "+db+" TO "+prov); err != nil {
		return actions, fmt.Errorf("letting the provisioner sign in to the database of instance %q: %w", instance, err)
	}
	revokeConnect := func() error {
		return asInstanceLogin(context.WithoutCancel(ctx), q, db, instance, "REVOKE CONNECT ON DATABASE "+db+" FROM "+prov)
	}
	// 🔴 WHY THE INSTANCE'S LOGIN INHERITS THE AREA'S, FOR THIS ONE STATEMENT. The area's login holds
	// grants the instance's login made (the migration Job's, and CONNECT). DROP OWNED revokes them as
	// the best grantor the CURRENT role can be, which is the object's owner only if the current role has
	// the owner's privileges — and it may only be run by a role that has the dropped role's. Run as
	// the area's login it revokes nothing ("no privileges could be revoked") and DROP ROLE then
	// refuses; run as a provisioner that INHERITs both it would hold the owner's whole power. So
	// the instance's login, which is the grantor, is made to inherit the area's login for the
	// length of the statement, and the membership is taken back whatever happens (DROP ROLE would
	// remove it too).
	if _, err := q.Exec(ctx, fmt.Sprintf("GRANT %s TO %s WITH INHERIT TRUE", ident, db)); err != nil {
		_ = revokeConnect()
		return actions, fmt.Errorf("letting the login of instance %q revoke what it granted to %q: %w", instance, role, err)
	}
	privErr := open(ctx, instance, func(iq instanceDBQuerier) error {
		return dropAreaLoginPrivileges(ctx, iq, role, ident, db)
	})
	if _, rerr := q.Exec(context.WithoutCancel(ctx), fmt.Sprintf("REVOKE %s FROM %s", ident, db)); rerr != nil && privErr == nil {
		privErr = fmt.Errorf("taking the instance login's membership of %q back: %w", role, rerr)
	}
	if rerr := revokeConnect(); rerr != nil && privErr == nil {
		privErr = fmt.Errorf("taking the provisioner's CONNECT on the database of instance %q back: %w", instance, rerr)
	}
	if privErr != nil {
		return actions, privErr
	}
	actions = append(actions, fmt.Sprintf("removed the privileges the database login %s held in the instance's database "+
		"(its schema and rows are untouched)", role))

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

// dropAreaLoginPrivileges runs inside a session on the instance's database: in one transaction,
// as the area's login, it refuses a login that owns anything there and otherwise drops what is
// granted to it.
func dropAreaLoginPrivileges(ctx context.Context, iq instanceDBQuerier, role, ident, owner string) (err error) {
	if _, err := iq.Exec(ctx, "BEGIN"); err != nil {
		return fmt.Errorf("opening a transaction in the instance's database: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = iq.Exec(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	var owned []string
	if err := iq.QueryRow(ctx, areaLoginOwnedObjectsSQL, role).Scan(&owned); err != nil {
		return fmt.Errorf("checking what the database login %q owns: %w", role, err)
	}
	if len(owned) > 0 {
		return &errAreaLoginOwns{role: role, objects: owned}
	}
	// As the instance's login: the grantor of what the area's login holds, with the area's login's
	// privileges inherited for this statement (see dropAreaLoginGuarded).
	if _, err := iq.Exec(ctx, "SET LOCAL ROLE "+owner); err != nil {
		return fmt.Errorf("acting as the login of the instance: %w", err)
	}
	if _, err := iq.Exec(ctx, "DROP OWNED BY "+ident); err != nil {
		return fmt.Errorf("removing the privileges granted to the database login %q: %w", role, err)
	}
	// Checked, not assumed: DROP OWNED only warns when a privilege was not its to revoke.
	var left int
	if err := iq.QueryRow(ctx, `select count(*) from pg_shdepend s
		where s.refclassid = 'pg_authid'::regclass and s.refobjid = (select oid from pg_roles where rolname = $1)
		  and s.dbid in (0, (select oid from pg_database where datname = current_database()))`, role).Scan(&left); err != nil {
		return fmt.Errorf("checking what still depends on the database login %q: %w", role, err)
	}
	if left > 0 {
		return fmt.Errorf("%d grant(s) to the database login %q were made by a role other than the instance's own "+
			"login, so dcctl cannot revoke them; revoke them yourself and run disable-area again", left, role)
	}
	if _, err := iq.Exec(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("committing the removal of the privileges of %q: %w", role, err)
	}
	committed = true
	return nil
}

// endOneAreaLoginSessions ends the sessions of ONE login and returns how many it ended. The
// provisioner grants itself SET on the login (without INHERIT, as endAreaLoginSessions does) and
// acts as it, since a role may always end its own sessions.
func endOneAreaLoginSessions(ctx context.Context, q instanceDBQuerier, ident, role string) (int, error) {
	if _, err := q.Exec(ctx, fmt.Sprintf("GRANT %s TO CURRENT_USER WITH SET TRUE, INHERIT FALSE", ident)); err != nil {
		return 0, fmt.Errorf("letting the provisioner act as the database login %q: %w", role, err)
	}
	if _, err := q.Exec(ctx, "SET ROLE "+ident); err != nil {
		return 0, fmt.Errorf("acting as the database login %q: %w", role, err)
	}
	var ended int
	termErr := q.QueryRow(ctx, `select count(*) filter (where pg_terminate_backend(pid, 5000))
		from pg_stat_activity where usename = current_user and pid <> pg_backend_pid()`).Scan(&ended)
	if _, err := q.Exec(ctx, "RESET ROLE"); err != nil {
		return ended, fmt.Errorf("returning to the provisioner after acting as %q: %w", role, err)
	}
	if termErr != nil {
		return ended, fmt.Errorf("ending the sessions of the database login %q: %w", role, termErr)
	}
	return ended, nil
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
