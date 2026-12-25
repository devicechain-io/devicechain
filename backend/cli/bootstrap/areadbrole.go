// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	pgx "github.com/jackc/pgx/v5"
)

// The database login of an AREA-BOUND relational area.
//
// An area-bound area (auth.IsAreaBoundCaller) that opens the relational store does not sign in
// as the instance's login. It signs in as a login of its own, <instance>_<area>, which owns
// nothing, is a member of nothing, and holds CONNECT on the instance's database and nothing
// else that dcctl grants. The area's migration Job uses the instance's login, which owns
// its schema, to grant access before the area's pods start. The rollout fence uses a
// separate NOLOGIN owner role with database CREATE for its private schema. With device-state
// affinity enabled, the bootstrap Job uses a separate schema owner, provisioned with CONNECT
// and CREATE on the instance's database.
//
// 🔑 THE NAME CANNOT BE ANOTHER INSTANCE'S. Instance names are [a-z0-9-] (ValidateInstanceName),
// so a name with an underscore in it is never an instance's login, and "a-b_x" is never an area
// login of instance "a".
//
// 🔴 BUT "<instance>_" IS NOT A PREFIX ONLY AREA LOGINS HAVE. PostgreSQL's own roles start "pg_",
// dcctl's store roles "dc_" (dc_owner, dc_provisioner), the operator's replication role
// "streaming_" — and "pg", "dc" and "streaming" are valid instance names. So admission and
// destroy never read an instance's area logins by prefix: they read exactly the names
// <instance>_<area> for every relational area (areaLoginNames), enabled or not, so a login left
// by an area that is no longer enabled is still counted as this instance's and still dropped
// with it, and a role that merely shares the prefix is neither counted, dropped nor refused.

// 🔴 POSTGRESQL TRUNCATES AN IDENTIFIER LONGER THAN 63 BYTES, SILENTLY. Two areas whose names
// agree for their first 63 bytes would then be one login. So a name that does not fit is
// refused, never shortened.

// maxRoleNameLen is PostgreSQL's NAMEDATALEN - 1.
const maxRoleNameLen = 63

// Stage credentials for both stores, including purge of disabled areas. The keys
// fit even the longest instance name. They never enter areaLoginWired or Helm.
// Until the writer protocol has its own grants and connection budget, NOLOGIN
// keeps these passwords inert. No change to the shared owner's sessions or ACLs.
var stagedWriterKeys = []string{
	"dm-migrate", "dm-purge",
	"cd-migrate", "cd-purge",
}

// tenantPurgeLogin is the login user-management erases deleted tenants with, and nothing else. It
// is not an area: its Secret is named by user-management's Deployment alone.
//
// 🔴 UNLIKE EVERY AREA LOGIN IT IS A MEMBER OF THE INSTANCE'S LOGIN, because an erasure sweeps every
// area's schema. It INHERITS that login's rights and may not SET ROLE to it, so session_user and
// current_user both stay the purge login and what it creates is never the instance's.
const (
	tenantPurgeLogin = "tenant-purge"
	// tenantPurgeConnections is fixed: a user-management pod holds at most one such connection,
	// and only while a pass runs or tries the coordinator's lock.
	tenantPurgeConnections = 4
)

func stagedWriter(area string) bool { return slices.Contains(stagedWriterKeys, area) }

// writerLogin is a staged or serving login. Errors about its password never carry the server's text.
func writerLogin(area string) bool { return stagedWriter(area) || servingLoginArea(area) != "" }

// areaRoleName is the name of an area's runtime or provisioning login.
func areaRoleName(instance, area string) string {
	if area == rolloutfence.OwnerRoleKey || area == tenantPurgeLogin || isFenceLogin(area) || writerLogin(area) {
		return rolloutfence.LoginRoleName(instance, area)
	}
	return instance + "_" + area
}

// areaLoginAreas lists every relational area and the separate affinity bootstrap owner.
// Admission and destroy use this list even when an area is disabled. A variable so tests
// can stand in areas the catalog does not have.
var areaLoginAreas = func() []string {
	out := make([]string, 0, len(relationalAreas)+7+len(stagedWriterKeys))
	out = append(out, stagedWriterKeys...)
	for _, area := range config.SchemaOwnerLoginAreas() {
		out = append(out, config.SchemaOwnerLoginKey(area))
	}
	out = append(out, deviceStateOwnerArea, tenantPurgeLogin)
	out = append(out, rolloutfence.OwnerRoleKey, rolloutfence.OperatorLoginKey, rolloutfence.RegistrarLoginKey)
	for a := range relationalAreas {
		out = append(out, string(a))
	}
	sort.Strings(out)
	return out
}

// areaLoginNames enumerates the instance's area logins and fence owner role
// for admission and destroy.
func areaLoginNames(instance string) []string {
	areas := areaLoginAreas()
	out := make([]string, 0, len(areas))
	for _, a := range areas {
		out = append(out, areaRoleName(instance, a))
	}
	return out
}

// validateAreaRoleName refuses a login name the server would shorten.
func validateAreaRoleName(instance, area string) error {
	if area == "" || strings.ContainsAny(area, "_\x00") {
		return fmt.Errorf("%q is not an area a database login can be named after", area)
	}
	// PostgreSQL reserves every role name beginning "pg_", so instance "pg" can be built but
	// can have no area login: refused here with what to do, not as the server's SQLSTATE.
	if strings.HasPrefix(areaRoleName(instance, area), "pg_") {
		return fmt.Errorf("the database login of area %s of instance %q would be named %q, and PostgreSQL "+
			"reserves every role name beginning \"pg_\". Choose another instance name", area, instance,
			areaRoleName(instance, area))
	}
	if n := len(areaRoleName(instance, area)); n > maxRoleNameLen {
		return fmt.Errorf("the database login of area %s of instance %q would be named %q, which is %d "+
			"bytes; PostgreSQL keeps only the first %d, so two logins could become one. Choose a shorter "+
			"instance name", area, instance, areaRoleName(instance, area), n, maxRoleNameLen)
	}
	return nil
}

// areaLogin is one area login as dcctl provisions it: its limit, and the password its Secret
// holds.
type areaLogin struct {
	Area     string
	Password string
	Limit    int
}

// limitsOf is the limits of logins, for admission.
func limitsOf(logins []areaLogin) []areaLimit {
	out := make([]areaLimit, 0, len(logins))
	for _, l := range logins {
		out = append(out, areaLimit{Area: l.Area, Limit: l.Limit})
	}
	return out
}

// refuseIfNotDcctlsAreaLogin is refuseIfNotDcctls for an area login, which must not hold
// REPLICATION or BYPASSRLS either: the first reads every database's WAL, the second walks past
// every row policy a later area adds.
func (l instanceLogin) refuseIfNotDcctlsAreaLogin(role string) error {
	if err := l.refuseIfNotDcctls(role); err != nil {
		return err
	}
	if l.replication || l.bypassrls {
		return fmt.Errorf("%w: the login %q holds REPLICATION or BYPASSRLS, which an area's login never "+
			"has. Refusing to hand it to services", errInstanceDatabaseNotOurs, role)
	}
	return nil
}

// areaLoginHave is what the store holds for one area login: found, its limit, and whether it can
// log in.
type areaLoginHave struct {
	found    bool
	limit    int
	canLogin bool
}

// readAreaLogins reads every area login wanted, refusing one dcctl's provisioner did not make.
// An absent login is not an error: it is one this run creates.
func readAreaLogins(ctx context.Context, q instanceDBQuerier, instance string, want []areaLimit) ([]areaLoginHave, error) {
	have := make([]areaLoginHave, len(want))
	for i, a := range want {
		if err := validateAreaRoleName(instance, a.Area); err != nil {
			return nil, err
		}
		role := areaRoleName(instance, a.Area)
		l, found, err := readInstanceLogin(ctx, q, role)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if err := l.refuseIfNotDcctlsAreaLogin(role); err != nil {
			return nil, err
		}
		have[i] = areaLoginHave{found: true, limit: l.limit, canLogin: l.canLogin}
	}
	return have, nil
}

// areaLoginsGrow reports whether any area login has to be created, enabled again or raised to
// hold want.
//
// 🔴 A DISABLED LOGIN IS A GROW. Admission counts a login that cannot log in only for the
// sessions it still holds (grantedLimitsSQL), so a login switched to NOLOGIN outside dcctl gave
// back its connections as those drained, and another instance may have been admitted into them
// since. ensureAreaLogin
// enables it again, which is entering the count: it is admitted like a login being created,
// never restored past the budget by an upgrade that changes no limit.
func areaLoginsGrow(have []areaLoginHave, want []areaLimit) bool {
	for i := range want {
		if stagedWriter(want[i].Area) {
			continue // No new connections, even on first creation.
		}
		if !have[i].found || !have[i].canLogin || loginResizeFor(have[i].limit, want[i].Limit) == loginResizeGrow {
			return true
		}
	}
	return false
}

// peakAreaLimits is each area login's limit while a rollout runs: the larger of what it holds
// and what this release needs, since a login is lowered only after the rollout.
func peakAreaLimits(have []areaLoginHave, want []areaLimit) []areaLimit {
	out := make([]areaLimit, len(want))
	for i, a := range want {
		out[i] = a
		if have[i].found && have[i].limit > a.Limit {
			out[i].Limit = have[i].limit
		}
	}
	return out
}

// ensureAreaLogin makes the area's login exist with exactly the attributes above, the
// password's verifier and limit, and CONNECT on the instance's database. The affinity schema
// owner also gets CREATE, which it needs to create the schema. The instance's database must
// exist. A re-run restores the requested privileges, verifier, limit and LOGIN.
//
// 🔴 IT ALSO TAKES BACK WHAT A KILLED disable-area LEFT. That run switches the login to NOLOGIN
// and gives dcctl's provisioner CONNECT on the instance's database for the length of the drop
// (disablearea_role.go); killed in between, it leaves both, and enabling the area again is the
// other way out of that state besides running the disable again. So an existing login has any
// membership the instance's login holds in it revoked before it is enabled, and the provisioner's
// CONNECT is revoked beside the login's own being granted: dcctl has no session in an instance's
// database outside that drop, and a login the area's pods are handed is inherited by nothing.
func ensureAreaLogin(ctx context.Context, q instanceDBQuerier, instance string, l areaLogin) error {
	if err := validateAreaRoleName(instance, l.Area); err != nil {
		return err
	}
	if !writerLogin(l.Area) && l.Limit <= 0 {
		return fmt.Errorf("no connection limit was settled for the database login of area %s of instance "+
			"%q; an unlimited login could starve every other instance on the store", l.Area, instance)
	}
	role := areaRoleName(instance, l.Area)
	allowCreate := l.Area == deviceStateOwnerArea
	ident := pgx.Identifier{role}.Sanitize()
	db := pgx.Identifier{instance}.Sanitize()
	verifier, err := scramSHA256Verifier(l.Password)
	if err != nil {
		return err
	}

	login, found, err := readInstanceLogin(ctx, q, role)
	if err != nil {
		return err
	}
	if found {
		if err := login.refuseIfNotDcctlsAreaLogin(role); err != nil {
			return err
		}
		// 🔴 REFUSED BEFORE IT IS TOUCHED. The ALTER below enables the login and gives it the
		// Secret's password, so a refusal that came after it would leave a role it refused
		// usable — one that, through a membership, could act as the schema's owner. What an
		// existing login holds is read, and refused, first.
		if err := refuseAreaLoginGrants(ctx, q, role, instance, allowCreate); err != nil {
			return err
		}
	}
	scrubbed := func(err error) error {
		// A server error can quote the statement, including the verifier.
		if errors.Is(err, ErrClaimLost) {
			return ErrClaimLost
		}
		if rdb.IsInsufficientPrivilege(err) {
			return fmt.Errorf("staging the %s database credential for instance %q failed (SQLSTATE 42501): "+
				"PostgreSQL denied permission to manage the role. Ask the database administrator to check "+
				"that %s has CREATEROLE and has ADMIN on %q if it already exists, then retry dcctl",
				l.Area, instance, rdbProvisionerUsername, role)
		}
		return fmt.Errorf("staging the %s database credential for instance %q failed", l.Area, instance)
	}
	// A serving login stays staged until settleSchemaOwners enables it.
	if stagedWriter(l.Area) || (servingLoginArea(l.Area) != "" && !login.canLogin) {
		action := "CREATE"
		if found {
			action = "ALTER"
		}
		_, err := q.Exec(ctx, fmt.Sprintf("%s ROLE %s NOLOGIN NOINHERIT CONNECTION LIMIT 0 PASSWORD '%s'", action, ident, verifier))
		if err != nil {
			return scrubbed(err)
		}
		return nil
	}
	if !found {
		// The verifier, never the password: see ensureInstanceDatabase.
		if _, err := q.Exec(ctx, fmt.Sprintf(
			"CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS CONNECTION LIMIT %d PASSWORD '%s'",
			ident, l.Limit, verifier)); err != nil {
			return fmt.Errorf("creating the database login of area %s of instance %q: %w", l.Area, instance, err)
		}
	} else {
		// Before the login is enabled: nothing inherits a login that is about to be handed out.
		if _, err := q.Exec(ctx, fmt.Sprintf("REVOKE %s FROM %s", ident, db)); err != nil {
			return fmt.Errorf("taking the membership the login of instance %q holds in the database login of area %s back: %w",
				instance, l.Area, err)
		}
		// 🔴 LOGIN, SAID AGAIN. A login switched to NOLOGIN outside dcctl keeps its admin
		// membership and its attributes, so nothing above refuses it — and a password set on a
		// role that cannot log in is a login the area's pods are handed and cannot use. The
		// convergence restores it rather than reporting success over it. A disabled login is
		// counted for its sessions, never its limit, so the upgrade admits it as new before it
		// reaches here (areaLoginsGrow).
		if _, err := q.Exec(ctx, fmt.Sprintf("ALTER ROLE %s LOGIN NOINHERIT CONNECTION LIMIT %d PASSWORD '%s'",
			ident, l.Limit, verifier)); err != nil {
			if writerLogin(l.Area) {
				return scrubbed(err)
			}
			return fmt.Errorf("setting the password of the database login of area %s of instance %q: %w",
				l.Area, instance, err)
		}
	}

	// 🔴 AS THE OWNER, for the reason ensureInstanceDatabase revokes as the owner: a GRANT by a
	// role that holds no grant option is a WARNING, not an error, and grants nothing.
	if _, err := q.Exec(ctx, "SET ROLE "+db); err != nil {
		return fmt.Errorf("acting as the login for instance %q: %w", instance, err)
	}
	grants := "CONNECT"
	if allowCreate {
		grants += ", CREATE"
	}
	_, grantErr := q.Exec(ctx, fmt.Sprintf("GRANT %s ON DATABASE %s TO %s", grants, db, ident))
	_, revokeErr := q.Exec(ctx, fmt.Sprintf("REVOKE CONNECT ON DATABASE %s FROM %s", db,
		pgx.Identifier{rdbProvisionerUsername}.Sanitize()))
	if _, err := q.Exec(ctx, "RESET ROLE"); err != nil {
		return errors.Join(grantErr, revokeErr, fmt.Errorf("returning to the provisioner after acting as %q: %w", instance, err))
	}
	if revokeErr != nil {
		return errors.Join(grantErr, fmt.Errorf("taking the provisioner's CONNECT on the database of instance %q back: %w", instance, revokeErr))
	}
	if grantErr != nil {
		return fmt.Errorf("letting the database login of area %s connect to the database of instance %q: %w",
			l.Area, instance, grantErr)
	}

	if l.Area == tenantPurgeLogin {
		if err := grantPurgeMembership(ctx, q, role, instance); err != nil {
			return err
		}
	}

	// Read back the required privileges because PostgreSQL may warn instead of
	// failing a GRANT. Also check that the login holds no unexpected privileges.
	var canConnect bool
	if err := q.QueryRow(ctx, `select has_database_privilege($1, $2, 'CONNECT')`, role, instance).Scan(&canConnect); err != nil {
		return fmt.Errorf("checking whether the database login %q can connect to database %q: %w", role, instance, err)
	}
	if !canConnect {
		return fmt.Errorf("the database login %q still cannot connect to database %q after it was granted "+
			"CONNECT, so area %s's services could not start", role, instance, l.Area)
	}
	if allowCreate {
		var canCreate bool
		if err := q.QueryRow(ctx, `select has_database_privilege($1, $2, 'CREATE')`, role, instance).Scan(&canCreate); err != nil {
			return fmt.Errorf("checking whether the affinity bootstrap login %q can create a schema in database %q: %w", role, instance, err)
		}
		if !canCreate {
			return fmt.Errorf("the affinity bootstrap login %q still lacks CREATE on database %q", role, instance)
		}
	}
	return refuseAreaLoginGrants(ctx, q, role, instance, allowCreate)
}

// grantPurgeMembership lets the purge login inherit the instance login's rights without being able
// to act as it, and reads the result back. The GRANT also resets the options of a membership that
// exists already.
func grantPurgeMembership(ctx context.Context, q instanceDBQuerier, role, instance string) error {
	if _, err := q.Exec(ctx, fmt.Sprintf("GRANT %s TO %s WITH INHERIT TRUE, SET FALSE, ADMIN FALSE",
		pgx.Identifier{instance}.Sanitize(), pgx.Identifier{role}.Sanitize())); err != nil {
		return fmt.Errorf("letting the tenant deletion login of instance %q inherit the instance's rights: %w", instance, err)
	}
	var inherits, sets bool
	if err := q.QueryRow(ctx, `select pg_has_role($1::name, $2::name, 'USAGE'), pg_has_role($1::name, $2::name, 'SET')
		or exists (select from pg_auth_members m where m.admin_option
			and m.member = (select oid from pg_roles where rolname = $1::name))`, role, instance).Scan(&inherits, &sets); err != nil {
		return fmt.Errorf("checking the membership of the tenant deletion login %q: %w", role, err)
	}
	if !inherits || sets {
		return fmt.Errorf("%w: the tenant deletion login %q must inherit the rights of %q and must not be able to "+
			"act as it or administer it (inherits=%t, can act or administer=%t). Another grant gives it more; revoke "+
			"that and re-run dcctl", errInstanceDatabaseNotOurs, role, instance, inherits, sets)
	}
	return nil
}

// A previous attempt may have committed just the Secret or also the ALTER.
// Make the password certain before patching a stale Deployment on a failed
// retry. Only change the password of an existing, active, validated login:
// creating, re-enabling or resizing it would require admission.
func recoverAreaPassword(ctx context.Context, st *State, l areaLogin) error {
	return upgradeLoginSession(ctx, st, func(q instanceDBQuerier) error {
		confirm := lockFence(st, "recovering the database login of "+l.Area)
		unlock, err := lockLoginChanges(ctx, q, confirm)
		if err != nil {
			return err
		}
		defer unlock()
		have, err := readAreaLogins(ctx, q, st.Instance, []areaLimit{{Area: l.Area}})
		if err != nil {
			return err
		}
		if !have[0].canLogin {
			return fmt.Errorf("cannot recover the inactive database login of %s; re-run dcctl upgrade", l.Area)
		}
		role := areaRoleName(st.Instance, l.Area)
		if err := refuseAreaLoginGrants(ctx, q, role, st.Instance, false); err != nil {
			return err
		}
		verifier, err := scramSHA256Verifier(l.Password)
		if err != nil {
			return err
		}
		if err := confirm(ctx); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, fmt.Sprintf("ALTER ROLE %s PASSWORD '%s'", pgx.Identifier{role}.Sanitize(), verifier)); err != nil {
			return fmt.Errorf("recovering the database login of %s failed; re-run dcctl upgrade", l.Area)
		}
		return nil
	})
}

// refuseAreaLoginGrants refuses memberships and TEMPORARY for all area logins.
// Only the affinity schema owner may hold CREATE on the instance's database.
func refuseAreaLoginGrants(ctx context.Context, q instanceDBQuerier, role, instance string, allowCreate bool) error {
	// 🔴 A MEMBER OF NOTHING. A membership is a privilege the GRANT in ensureAreaLogin cannot
	// see: a login that is a member of the instance's login would act as the schema's owner.
	// dcctl grants it none, so any membership is somebody else's, and refused.
	var memberOf []string
	if err := q.QueryRow(ctx, `
		select coalesce(array_agg(g.rolname::text order by g.rolname), '{}')
		from pg_auth_members m join pg_roles g on g.oid = m.roleid
		where m.member = (select oid from pg_roles where rolname = $1)`, role).Scan(&memberOf); err != nil {
		return fmt.Errorf("reading the memberships of the database login %q: %w", role, err)
	}
	purge := role == areaRoleName(instance, tenantPurgeLogin)
	allowTemp := false
	if purge {
		// grantPurgeMembership holds this one membership to INHERIT alone.
		memberOf = slices.DeleteFunc(memberOf, func(r string) bool { return r == instance })
	}
	for _, area := range config.SchemaOwnerLoginAreas() {
		key := config.SchemaOwnerLoginKey(area)
		owner := areaRoleName(instance, ownerRoleKey(key))
		allowTemp = allowTemp || role == owner // settleSchemaOwners grants it.
		if role == areaRoleName(instance, key) {
			memberOf = slices.DeleteFunc(memberOf, func(r string) bool { return r == owner })
		}
	}
	if len(memberOf) > 0 {
		return fmt.Errorf("%w: the database login %q is a member of %s, and an area's login is a member of "+
			"nothing — through a membership it could act as another role. Refusing to hand it to services",
			errInstanceDatabaseNotOurs, role, strings.Join(memberOf, ", "))
	}
	if purge {
		return nil // It inherits the database owner's TEMPORARY and CREATE.
	}
	var canTemp, canCreate bool
	if err := q.QueryRow(ctx, `select has_database_privilege($1, $2, 'TEMPORARY'),
	                                  has_database_privilege($1, $2, 'CREATE')`,
		role, instance).Scan(&canTemp, &canCreate); err != nil {
		return fmt.Errorf("checking what the database login %q holds on database %q: %w", role, instance, err)
	}
	allowCreate = allowCreate || role == areaRoleName(instance, rolloutfence.OwnerRoleKey)
	if (canTemp && !allowTemp) || (canCreate && !allowCreate) {
		return fmt.Errorf("%w: the database login %q holds TEMPORARY=%t CREATE=%t on database %q, which "+
			"exceeds the privileges dcctl grants this login. Refusing to hand it to services",
			errInstanceDatabaseNotOurs, role, canTemp, canCreate, instance)
	}
	return nil
}

// shrinkAreaLogins lowers every area login that holds more than want. No admission and no lock,
// for the reason shrinkInstanceLogin needs neither.
func shrinkAreaLogins(ctx context.Context, q instanceDBQuerier, instance string, want []areaLimit) error {
	have, err := readAreaLogins(ctx, q, instance, want)
	if err != nil {
		return err
	}
	for i, a := range want {
		if !have[i].found || loginResizeFor(have[i].limit, a.Limit) != loginResizeShrink {
			continue
		}
		if err := alterInstanceLoginLimit(ctx, q, areaRoleName(instance, a.Area), a.Limit); err != nil {
			return err
		}
	}
	return nil
}

// instanceAreaLoginsSQL lists the roles that exist by one of an instance's area-login names
// (areaLoginNames), and whether the provisioner administers each.
const instanceAreaLoginsSQL = `
		select r.rolname::text,
		       coalesce((select bool_or(m.admin_option) from pg_auth_members m
		                 where m.roleid = r.oid and m.member = (select oid from pg_roles where rolname = current_user)), false)
		from pg_roles r where r.rolname = any($1::text[]) order by r.rolname`

// dropAreaLogins drops every area login of the instance, whichever areas made them. A role by
// one of those names that dcctl's provisioner did not create is refused, as the instance's own
// login is; a role that only shares the "<instance>_" prefix is not looked at.
func dropAreaLogins(ctx context.Context, q instanceDBQuerier, instance string) error {
	var names []string
	var admins []bool
	if err := q.QueryRow(ctx, `select coalesce(array_agg(name order by name), '{}'), coalesce(array_agg(admin order by name), '{}')
		from (`+instanceAreaLoginsSQL+`) as l(name, admin)`, areaLoginNames(instance)).Scan(&names, &admins); err != nil {
		return fmt.Errorf("looking up the area database logins of instance %q: %w", instance, err)
	}
	for i, name := range names {
		ident := pgx.Identifier{name}.Sanitize()
		if !admins[i] {
			return fmt.Errorf("%w: role %q was not created by dcctl's provisioner, so it will not be dropped. "+
				"If it is an area login of this instance and nothing else uses it, a database superuser can "+
				"remove it (`DROP ROLE %s`) and the destroy can be run again", errInstanceDatabaseNotOurs, name, ident)
		}
		if _, err := q.Exec(ctx, "DROP ROLE "+ident); err != nil {
			return fmt.Errorf("dropping the area database login %q of instance %q: %w", name, instance, err)
		}
	}
	return nil
}

// endAreaLoginSessions ends every session an area login of the instance holds on the instance's
// database, so the drop that follows (run as the instance's login) has only that login's own
// sessions left to end.
//
// 🔴 THE DROP CANNOT DO THIS ITSELF. `DROP DATABASE … WITH (FORCE)` terminates the database's
// other sessions with the privileges of the CURRENT role, and the instance's login is neither a
// member of its area logins nor of pg_signal_backend — so one open area-login session (a
// diagnostic psql, a pod Helm has not finished removing) turned every attempt into 42501 until
// the destroy gave up. The provisioner ends them instead, as each area login: it grants itself
// SET on the login (SET without INHERIT, as it does for the instance's login) and a role may
// always terminate its own sessions. A login the provisioner does not administer is left alone;
// dropAreaLogins refuses it by name afterwards. An instance with no area login finds nothing.
func endAreaLoginSessions(ctx context.Context, q instanceDBQuerier, instance string) error {
	var names []string
	if err := q.QueryRow(ctx, `select coalesce(array_agg(name order by name), '{}')
		from (`+instanceAreaLoginsSQL+`) as l(name, admin)
		where admin and exists(select 1 from pg_stat_activity a where a.datname = $2 and a.usename = name)`,
		areaLoginNames(instance), instance).Scan(&names); err != nil {
		return fmt.Errorf("looking up the area database logins with sessions on the database of instance %q: %w", instance, err)
	}
	for _, name := range names {
		ident := pgx.Identifier{name}.Sanitize()
		if _, err := q.Exec(ctx, fmt.Sprintf("GRANT %s TO CURRENT_USER WITH SET TRUE, INHERIT FALSE", ident)); err != nil {
			return fmt.Errorf("letting the provisioner act as the area database login %q: %w", name, err)
		}
		if _, err := q.Exec(ctx, "SET ROLE "+ident); err != nil {
			return fmt.Errorf("acting as the area database login %q: %w", name, err)
		}
		// pg_terminate_backend with a timeout waits for each session to exit, so the drop does
		// not find it still dying. One that outlives the wait is the drop's to retry.
		var ended int
		termErr := q.QueryRow(ctx, instanceSessionsSQL,
			instance).Scan(&ended)
		if _, err := q.Exec(ctx, "RESET ROLE"); err != nil {
			return errors.Join(termErr, fmt.Errorf("returning to the provisioner after acting as %q: %w", name, err))
		}
		if termErr != nil {
			return fmt.Errorf("ending the sessions of the area database login %q on the database of instance %q: %w",
				name, instance, termErr)
		}
	}
	return nil
}

// instanceOfLogin is the instance a login the provisioner administers belongs to: the login
// itself, or the part before the underscore of an area login.
func instanceOfLogin(name string) string {
	if strings.HasPrefix(name, "_pg_") {
		return "pg"
	}
	inst, _, _ := strings.Cut(name, "_")
	return inst
}

// areaRoleNames is the login names of the given areas of instance.
func areaRoleNames(instance string, areas []areaLimit) []string {
	out := make([]string, 0, len(areas))
	for _, a := range areas {
		out = append(out, areaRoleName(instance, a.Area))
	}
	return out
}
