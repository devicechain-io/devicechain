// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
)

// PrivilegeRefusal is one failed startup check of a verify-only area's login.
type PrivilegeRefusal struct {
	// Check is the check's number, 1 to 14, as VerifyRuntimePrivileges documents them.
	Check  int
	Detail string
}

func (r PrivilegeRefusal) Error() string { return fmt.Sprintf("check %d: %s", r.Check, r.Detail) }

// PrivilegeRefusals is the error VerifyRuntimePrivileges returns: every failed check, lowest
// number first, and the provisioning statements of the login the area expects.
type PrivilegeRefusals struct {
	Area     string
	Instance string
	Role     string
	Refusals []PrivilegeRefusal
}

// Checks returns the failed checks' numbers, lowest first.
func (e *PrivilegeRefusals) Checks() []int {
	out := make([]int, 0, len(e.Refusals))
	for _, r := range e.Refusals {
		out = append(out, r.Check)
	}
	return out
}

func (e *PrivilegeRefusals) Error() string {
	lines := []string{fmt.Sprintf("%s: refusing to serve: the database login %q does not hold "+
		"exactly this area's runtime grants (expected login %q):", e.Area, e.Role,
		AreaRoleName(e.Instance, e.Area))}
	for _, r := range e.Refusals {
		lines = append(lines, "  - "+r.Error())
	}
	lines = append(lines, "The area's login is provisioned as:", ProvisioningStatements(e.Instance, e.Area))
	return strings.Join(lines, "\n")
}

// PrivilegeReport is what a passing verification found.
type PrivilegeReport struct {
	// StampMatched is true when the migration job that last ran used this build's manifest, and
	// so the role's row privileges had to equal it exactly.
	StampMatched bool
	// Extras are row-level privileges this build does not list, accepted only because a job of
	// a different build granted them (always empty when StampMatched).
	Extras []string
}

// VerifyRuntimePrivileges asks what the login behind db CAN DO — not what it is called — and
// refuses it, naming every failed check, when that is more than area's manifest:
//
//  1. session_user = current_user, and it is not a superuser, cannot create databases or roles,
//     replicate or bypass row security.
//  2. The roles it can reach are itself and PUBLIC: no other role r with
//     pg_has_role(current_user, r, 'MEMBER') — which catches a login that can SET ROLE to the
//     instance role, directly or through a chain, with or without INHERIT.
//  3. It is not the database owner, and has neither CREATE nor TEMPORARY on the database.
//  4. It owns no object (no pg_shdepend ownership row names it).
//  5. It has CREATE on no schema, its own and public included (counting what PUBLIC holds).
//  6. On every other schema holding a purged_tenants table — how the tenant purge finds area
//     schemas — it has no USAGE.
//  7. On every relation outside its schema and the system schemas it has none of INSERT, UPDATE,
//     DELETE, TRUNCATE, REFERENCES, TRIGGER (or, from PostgreSQL 17, MAINTAIN), at table or
//     column level, and on every sequence there neither USAGE (nextval) nor UPDATE (setval):
//     both are checked on the sequence alone, so they work by OID without schema USAGE.
//  8. It has USAGE on its own schema. Inside it, on tables, columns and sequences: TRUNCATE,
//     REFERENCES, TRIGGER, MAINTAIN and any
//     sequence privilege but USAGE are refused always. When the schema's grant stamp is this
//     build's manifest digest — or there is no stamp — its privileges equal the manifest
//     exactly, an extra as much a refusal as a missing one. When the stamp is another build's,
//     nothing the manifest lists may be missing, and extras must be row-level; they are
//     reported, not refused, so a pod of the previous release survives the next release's job
//     (and a helm rollback, which runs no hook).
//  9. It holds no privilege WITH GRANT OPTION on the database, any schema, relation, column,
//     sequence or routine — whatever the stamp, and even where the privilege itself is exactly
//     the manifest's: a grant option lets the role hand the privilege on, to PUBLIC among others.
//  10. Neither it nor PUBLIC holds any privilege on a configuration parameter (PostgreSQL 15 and
//     later: SET or ALTER SYSTEM ON PARAMETER, grant options included). The manifest grants
//     none, and one is a change to server behaviour the role was never meant to make —
//     session_replication_role = replica switches off ordinary triggers and foreign keys.
//  11. It can execute no SECURITY DEFINER routine outside the system schemas, whether or not it
//     has USAGE on the routine's schema: a view it may read calls the routine without naming
//     the schema. Such a routine runs as its owner, so executing it is a write with the
//     owner's privileges; the manifest approves none. Trigger functions cannot be called, so
//     they are judged by what fires them instead: no SECURITY DEFINER trigger may sit on a
//     relation the role can write (INSERT, UPDATE, DELETE or TRUNCATE, partitions included),
//     whatever its EXECUTE grants, since firing checks none. An extension's own routine is let
//     through, in both halves, only while its ACL grants the role and PUBLIC nothing beyond what
//     the extension installed it with.
//  12. No default privilege (ALTER DEFAULT PRIVILEGES) grants it or PUBLIC anything on objects
//     created in its schema — whether set for that schema or, by the schema's owner, for every
//     schema — and, once a migration job has applied grants, the owner's routines default to
//     no EXECUTE for PUBLIC. A default privilege is applied the moment a migration creates an
//     object, while pods already serve and before the job's grants transaction.
//  13. It holds UPDATE, or anything WITH GRANT OPTION, on no large object (directly or through
//     PUBLIC), and lo_compat_privileges is off — on, it switches large-object privilege checks
//     off altogether. Creating a large object needs no privilege at all, so lo_create is outside
//     what any grant can withhold; one the role creates is an object it owns, which check 4
//     refuses on its next start.
//  14. It has no USAGE, plain or WITH GRANT OPTION, on any foreign server or foreign-data
//     wrapper, directly or through PUBLIC. A server reached through a user mapping — one for
//     PUBLIC owns nothing of the role's, so check 4 does not see it — runs SQL with the
//     mapping's credentials.
//
// Checks 1-7, 9-14 and the always-refused half of 8 are structural: a start refuses on them at
// once, before and throughout its wait for the migration job.
//
// It guards against mis-provisioning — an operator handing the area a superuser, the database
// owner, or a login that can become one. It is not what holds a compromised pod: Postgres is.
func VerifyRuntimePrivileges(ctx context.Context, db *gorm.DB, area string, manifest []Grant) (*PrivilegeReport, error) {
	if err := validateManifest(area, manifest); err != nil {
		return nil, err
	}
	return verifyPrivileges(ctx, db, area, manifest, true)
}

// verifyPrivileges runs checks 1-7 and 9-14 and, in every case, the always-refused half of check 8;
// withDML adds check 8's comparison with the manifest, which needs the chain applied.
func verifyPrivileges(ctx context.Context, db *gorm.DB, area string, manifest []Grant, withDML bool) (*PrivilegeReport, error) {
	db = db.WithContext(ctx)
	var who struct {
		SessionUser string
		CurrentUser string
		Database    string
		Oid         uint32
	}
	if err := db.Raw(`SELECT session_user AS session_user, current_user AS current_user,
		current_database() AS database, (SELECT oid FROM pg_roles WHERE rolname = current_user) AS oid`).
		Scan(&who).Error; err != nil {
		return nil, fmt.Errorf("%s: reading the session's identity: %w", area, err)
	}
	refused := &PrivilegeRefusals{Area: area, Instance: who.Database, Role: who.CurrentUser}
	refuse := func(check int, format string, args ...any) {
		refused.Refusals = append(refused.Refusals, PrivilegeRefusal{Check: check, Detail: fmt.Sprintf(format, args...)})
	}

	// 1.
	var attrs struct {
		Rolsuper, Rolcreatedb, Rolcreaterole, Rolreplication, Rolbypassrls bool
	}
	if err := db.Raw(`SELECT rolsuper, rolcreatedb, rolcreaterole, rolreplication, rolbypassrls
		FROM pg_roles WHERE oid = ?::oid`, who.Oid).Scan(&attrs).Error; err != nil {
		return nil, fmt.Errorf("%s: check 1: %w", area, err)
	}
	if who.SessionUser != who.CurrentUser {
		refuse(1, "the session runs as %q but acts as %q", who.SessionUser, who.CurrentUser)
	}
	var flags []string
	for _, f := range []struct {
		on   bool
		name string
	}{{attrs.Rolsuper, "SUPERUSER"}, {attrs.Rolcreatedb, "CREATEDB"}, {attrs.Rolcreaterole, "CREATEROLE"},
		{attrs.Rolreplication, "REPLICATION"}, {attrs.Rolbypassrls, "BYPASSRLS"}} {
		if f.on {
			flags = append(flags, f.name)
		}
	}
	if len(flags) > 0 {
		refuse(1, "the login has %s", strings.Join(flags, ", "))
	}

	// 2.
	var reachable []string
	if err := db.Raw(`SELECT rolname FROM pg_roles r
		WHERE r.oid <> ?::oid AND pg_has_role(?::oid, r.oid, 'MEMBER') ORDER BY 1`, who.Oid, who.Oid).
		Scan(&reachable).Error; err != nil {
		return nil, fmt.Errorf("%s: check 2: %w", area, err)
	}
	if len(reachable) > 0 {
		refuse(2, "the login can act as role(s) %s", joinLimited(reachable, 5))
	}

	// 3.
	var dbPriv struct {
		Owner, Create, Temporary bool
	}
	if err := db.Raw(`SELECT d.datdba = ?::oid AS owner,
		has_database_privilege(?::oid, d.oid, 'CREATE') AS "create",
		has_database_privilege(?::oid, d.oid, 'TEMPORARY') AS temporary
		FROM pg_database d WHERE d.datname = current_database()`, who.Oid, who.Oid, who.Oid).
		Scan(&dbPriv).Error; err != nil {
		return nil, fmt.Errorf("%s: check 3: %w", area, err)
	}
	if dbPriv.Owner {
		refuse(3, "the login owns database %q", who.Database)
	}
	if dbPriv.Create {
		refuse(3, "the login has CREATE on database %q", who.Database)
	}
	if dbPriv.Temporary {
		refuse(3, "the login has TEMPORARY on database %q", who.Database)
	}

	// 4.
	var owned int64
	if err := db.Raw(`SELECT count(*) FROM pg_shdepend
		WHERE refclassid = 'pg_authid'::regclass AND refobjid = ?::oid AND deptype = 'o'`, who.Oid).
		Scan(&owned).Error; err != nil {
		return nil, fmt.Errorf("%s: check 4: %w", area, err)
	}
	if owned > 0 {
		refuse(4, "the login owns %d object(s); it must own none", owned)
	}

	// 5.
	var creatable []string
	if err := db.Raw(`SELECT nspname FROM pg_namespace
		WHERE has_schema_privilege(?::oid, oid, 'CREATE') ORDER BY 1`, who.Oid).
		Scan(&creatable).Error; err != nil {
		return nil, fmt.Errorf("%s: check 5: %w", area, err)
	}
	if len(creatable) > 0 {
		refuse(5, "the login can create objects in schema(s) %s", joinLimited(creatable, 5))
	}

	// 6.
	var foreign []string
	if err := db.Raw(`SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relname = ? AND c.relkind IN ('r','p') AND n.nspname <> ?
		  AND has_schema_privilege(?::oid, n.oid, 'USAGE') ORDER BY 1`, FenceTable, area, who.Oid).
		Scan(&foreign).Error; err != nil {
		return nil, fmt.Errorf("%s: check 6: %w", area, err)
	}
	if len(foreign) > 0 {
		refuse(6, "the login has USAGE on another area's schema: %s", joinLimited(foreign, 5))
	}

	// 7.
	var outside []string
	if err := db.Raw(`SELECT DISTINCT format('%I.%I %s', n.nspname, c.relname, p.priv)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER']) AS p(priv)
		WHERE n.nspname <> ? AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp\_%'
		  AND c.relkind IN ('r','p','v','m','f')
		  AND (has_table_privilege(?::oid, c.oid, p.priv)
		       OR (p.priv IN ('INSERT','UPDATE','REFERENCES')
		           AND has_any_column_privilege(?::oid, c.oid, p.priv)))
		ORDER BY 1`, area, who.Oid, who.Oid).Scan(&outside).Error; err != nil {
		return nil, fmt.Errorf("%s: check 7: %w", area, err)
	}
	maintain, err := hasMaintainPrivilege(db)
	if err != nil {
		return nil, fmt.Errorf("%s: check 7: %w", area, err)
	}
	if maintain {
		var held []string
		if err := db.Raw(`SELECT format('%I.%I MAINTAIN', n.nspname, c.relname)
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname <> ? AND n.nspname NOT IN ('pg_catalog', 'information_schema')
			  AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp\_%'
			  AND c.relkind IN ('r','p','v','m','f') AND has_table_privilege(?::oid, c.oid, 'MAINTAIN')
			ORDER BY 1`, area, who.Oid).Scan(&held).Error; err != nil {
			return nil, fmt.Errorf("%s: check 7: %w", area, err)
		}
		outside = append(outside, held...)
	}
	// Sequences too. setval needs UPDATE and nextval USAGE on the sequence alone: given its OID,
	// which pg_class shows anyone, neither looks the schema up, so the schema USAGE check 6
	// withholds does not stand between the role and another area's keys. SELECT (currval,
	// last_value) writes nothing and is left alone, like SELECT on a table above.
	var seqs []string
	if err := db.Raw(`SELECT format('%I.%I %s', n.nspname, c.relname, p.priv)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['USAGE','UPDATE']) AS p(priv)
		WHERE n.nspname <> ? AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp\_%'
		  AND c.relkind = 'S' AND has_sequence_privilege(?::oid, c.oid, p.priv)
		ORDER BY 1`, area, who.Oid).Scan(&seqs).Error; err != nil {
		return nil, fmt.Errorf("%s: check 7: %w", area, err)
	}
	outside = append(outside, seqs...)
	if len(outside) > 0 {
		refuse(7, "the login can write or attach to relations outside its schema: %s", joinLimited(outside, 5))
	}

	// 8.
	report := &PrivilegeReport{}
	cat, err := readAreaCatalog(ctx, db, area, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 8: %w", area, err)
	}
	// Its own schema first: without USAGE the role can do nothing in it, which is a
	// mis-provisioning to name here rather than a permission error on the first read.
	//
	// 🔑 EXCEPT BEFORE THE FIRST JOB HAS GRANTED. On an area's first migration the job creates
	// the schema at its start and grants USAGE (with the stamp, in one transaction) only at its
	// end, so a pod that starts in between sees a schema it cannot use. That is "not applied
	// yet", which the chain wait owns; the structural pass leaves it alone while the schema
	// carries no grant stamp. The full pass, after the wait, refuses it as before.
	var ownUsage []bool
	if err := db.Raw(`SELECT has_schema_privilege(?::oid, oid, 'USAGE') FROM pg_namespace WHERE nspname = ?`,
		who.Oid, area).Scan(&ownUsage).Error; err != nil {
		return nil, fmt.Errorf("%s: check 8: %w", area, err)
	}
	if len(ownUsage) == 1 && !ownUsage[0] && (withDML || grantsApplied(cat.Stamp)) {
		refuse(8, "the login has no USAGE on its own schema %q", area)
	}
	var dangerous []string
	for _, k := range sortedKeys(cat.Have) {
		if !rowLevel(k) {
			dangerous = append(dangerous, k)
		}
	}
	if len(dangerous) > 0 {
		refuse(8, "the login holds privileges no runtime role may hold in %q: %s", area, joinLimited(dangerous, 5))
	}
	if withDML {
		report.StampMatched = !foreignGrantStamp(cat.Stamp, manifest)
		d := diffPrivileges(expectedKeys(manifest, cat.Sequences), cat.Have)
		var extraRow []string
		for _, k := range d.Extra {
			if rowLevel(k) {
				extraRow = append(extraRow, k)
			}
		}
		if len(d.Missing) > 0 {
			refuse(8, "the login lacks privileges this build's runtime grants list: %s", joinLimited(d.Missing, 5))
		}
		if report.StampMatched && len(extraRow) > 0 {
			refuse(8, "the login holds privileges this build's runtime grants do not list: %s", joinLimited(extraRow, 5))
		}
		if !report.StampMatched {
			report.Extras = extraRow
		}
	}

	// 9.
	options, err := heldGrantOptions(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 9: %w", area, err)
	}
	if len(options) > 0 {
		refuse(9, "the login holds privileges WITH GRANT OPTION, so it can hand them on (to PUBLIC "+
			"among others): %s", joinLimited(options, 5))
	}

	// 10.
	params, err := heldParameterPrivileges(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 10: %w", area, err)
	}
	if len(params) > 0 {
		refuse(10, "the login or PUBLIC holds privileges on configuration parameters, which no "+
			"runtime grant includes: %s", joinLimited(params, 5))
	}

	// 11.
	definers, err := executableDefinerRoutines(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 11: %w", area, err)
	}
	if len(definers) > 0 {
		refuse(11, "the login can execute SECURITY DEFINER routines, which run with their owner's "+
			"privileges: %s", joinLimited(definers, 5))
	}
	fired, err := firedDefinerTriggers(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 11: %w", area, err)
	}
	if len(fired) > 0 {
		refuse(11, "the login's writes fire SECURITY DEFINER triggers, which run with their owner's "+
			"privileges: %s", joinLimited(fired, 5))
	}

	// 12.
	defaults, err := dangerousDefaultPrivileges(db, area, who.Oid, grantsApplied(cat.Stamp))
	if err != nil {
		return nil, fmt.Errorf("%s: check 12: %w", area, err)
	}
	if len(defaults) > 0 {
		refuse(12, "default privileges would grant on objects a migration creates in %q (run the "+
			"area's migration job, which resets its owner's): %s", area, joinLimited(defaults, 5))
	}

	// 13.
	largeObjects, err := heldLargeObjectPrivileges(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 13: %w", area, err)
	}
	if len(largeObjects) > 0 {
		refuse(13, "the login can write large objects or hand their privileges on: %s",
			joinLimited(largeObjects, 5))
	}

	// 14.
	foreignUse, err := heldForeignPrivileges(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 14: %w", area, err)
	}
	if len(foreignUse) > 0 {
		refuse(14, "the login can use foreign servers or foreign-data wrappers, which run SQL with "+
			"another login's credentials: %s", joinLimited(foreignUse, 5))
	}

	if len(refused.Refusals) > 0 {
		sort.SliceStable(refused.Refusals, func(i, j int) bool { return refused.Refusals[i].Check < refused.Refusals[j].Check })
		return nil, refused
	}
	return report, nil
}

// registerGrantExtras publishes how many row privileges a verify-only start accepted beyond its
// own manifest. Non-zero only between a newer migration job and this pod's replacement; a value
// that stays non-zero after a rollout has finished is a manifest the job and the pods disagree on.
func (rdb *RdbManager) registerGrantExtras(n int) {
	if rdb.Microservice == nil {
		return
	}
	reg := rdb.Microservice.MetricsRegisterer()
	if reg == nil {
		return
	}
	g := prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: core.METRICS_NAMESPACE,
		Subsystem: rdb.Microservice.MetricsSubsystem(),
		Name:      "runtime_grant_extra_privileges",
		Help: "Row privileges the area's runtime database role holds beyond this build's runtime " +
			"grants, accepted at startup because the migration job of another build granted them. " +
			"Zero once every pod runs the build whose job ran last.",
	})
	g.Set(float64(n))
	if err := reg.Register(g); err != nil {
		// A second initialization in one process (a test) finds the first gauge; this is an
		// instrument and is not worth failing a start for.
		if are, ok := err.(prometheus.AlreadyRegisteredError); ok {
			if existing, ok := are.ExistingCollector.(prometheus.Gauge); ok {
				existing.Set(float64(n))
			}
		}
	}
}

// RuntimeGrantReport is what the verify-only start found, or nil for an owner-mode manager.
func (rdb *RdbManager) RuntimeGrantReport() *PrivilegeReport { return rdb.grantReport }

// heldGrantOptions lists every privilege role holds WITH GRANT OPTION on the database, a schema,
// a relation, a column, a sequence or a routine, outside the system schemas. It asks the has_*_privilege
// functions, so an option held through a role counts as one held directly. Columns are asked
// only where the column carries its own ACL: a column option with none is the table's, which the
// relation query already names.
func heldGrantOptions(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(`
		SELECT format('database %I %s', d.datname, p.priv)
		FROM pg_database d CROSS JOIN unnest(ARRAY['CREATE','CONNECT','TEMPORARY']) AS p(priv)
		WHERE d.datname = current_database()
		  AND has_database_privilege(?::oid, d.oid, p.priv || ' WITH GRANT OPTION')
		UNION ALL
		SELECT format('schema %I %s', n.nspname, p.priv)
		FROM pg_namespace n CROSS JOIN unnest(ARRAY['USAGE','CREATE']) AS p(priv)
		WHERE has_schema_privilege(?::oid, n.oid, p.priv || ' WITH GRANT OPTION')
		UNION ALL
		SELECT format('table %I.%I %s', n.nspname, c.relname, p.priv)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['SELECT','INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER']) AS p(priv)
		WHERE c.relkind IN ('r','p','v','m','f')
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%'
		  AND has_table_privilege(?::oid, c.oid, p.priv || ' WITH GRANT OPTION')
		UNION ALL
		SELECT format('column %I.%I.%I %s', n.nspname, c.relname, a.attname, p.priv)
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['SELECT','INSERT','UPDATE','REFERENCES']) AS p(priv)
		WHERE a.attnum > 0 AND NOT a.attisdropped AND a.attacl IS NOT NULL
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%'
		  AND NOT has_table_privilege(?::oid, c.oid, p.priv || ' WITH GRANT OPTION')
		  AND has_column_privilege(?::oid, c.oid, a.attnum, p.priv || ' WITH GRANT OPTION')
		UNION ALL
		SELECT format('sequence %I.%I %s', n.nspname, c.relname, p.priv)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['USAGE','SELECT','UPDATE']) AS p(priv)
		WHERE c.relkind = 'S'
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%'
		  AND has_sequence_privilege(?::oid, c.oid, p.priv || ' WITH GRANT OPTION')
		UNION ALL
		SELECT format('routine %I.%I(%s) EXECUTE', n.nspname, p.proname, pg_get_function_identity_arguments(p.oid))
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%'
		  AND has_function_privilege(?::oid, p.oid, 'EXECUTE WITH GRANT OPTION')
		ORDER BY 1`, role, role, role, role, role, role, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	maintain, err := hasMaintainPrivilege(db)
	if err != nil || !maintain {
		return held, err
	}
	var more []string
	if err := db.Raw(`SELECT format('table %I.%I MAINTAIN', n.nspname, c.relname)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r','p','v','m','f')
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%'
		  AND has_table_privilege(?::oid, c.oid, 'MAINTAIN WITH GRANT OPTION')
		ORDER BY 1`, role).Scan(&more).Error; err != nil {
		return nil, err
	}
	return append(held, more...), nil
}

// heldParameterPrivileges lists every privilege on a configuration parameter granted to role or
// to PUBLIC, grant options included. Parameter privileges exist from PostgreSQL 15; an older
// server has none to hold. A grant reached through another role is check 2's to refuse.
func heldParameterPrivileges(db *gorm.DB, role uint32) ([]string, error) {
	var version int
	if err := db.Raw(`SELECT current_setting('server_version_num')::int`).Scan(&version).Error; err != nil {
		return nil, fmt.Errorf("reading the server version: %w", err)
	}
	if version < 150000 {
		return nil, nil
	}
	var held []string
	if err := db.Raw(`SELECT format('parameter %s %s to %s%s', p.parname, a.privilege_type,
			CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE 'the login' END,
			CASE WHEN a.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END)
		FROM pg_parameter_acl p CROSS JOIN LATERAL aclexplode(p.paracl) a
		WHERE a.grantee IN (?::oid, 0)
		ORDER BY 1`, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	return held, nil
}

// executableDefinerRoutines lists the SECURITY DEFINER routines role can execute outside the
// system schemas.
//
// 🔴 SCHEMA USAGE IS NOT ASKED, BECAUSE IT DOES NOT STAND BETWEEN THE ROLE AND THE ROUTINE. A
// view resolves the routine when it is created; whoever reads the view later needs EXECUTE on the
// routine and nothing on its schema. Check 7 lets the role SELECT outside its schema, so a view
// it may read in public, over a definer routine in a schema it cannot use, still runs that
// routine as its owner.
//
// Trigger and event-trigger functions are left out: they cannot be called, only fired, and what
// fires them is a write the other checks govern. An extension's own routine is left out only
// while its ACL grants role and PUBLIC no EXECUTE beyond what the extension installed it with
// (pg_init_privs; no entry there means the built-in default): the extension's author decided who
// may call it, and a grant added since is someone else's decision this check refuses.
func executableDefinerRoutines(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(`SELECT format('%I.%I(%s)', n.nspname, p.proname, pg_get_function_identity_arguments(p.oid))
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		LEFT JOIN pg_init_privs i ON i.classoid = 'pg_proc'::regclass AND i.objoid = p.oid AND i.objsubid = 0
		WHERE p.prosecdef
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp\_%'
		  AND p.prorettype NOT IN ('trigger'::regtype, 'event_trigger'::regtype)
		  AND has_function_privilege(?::oid, p.oid, 'EXECUTE')
		  AND (NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass
		                   AND d.objid = p.oid AND d.deptype = 'e')
		       OR EXISTS (SELECT 1 FROM aclexplode(coalesce(p.proacl, acldefault('f', p.proowner))) a
		                  WHERE a.grantee IN (?::oid, 0) AND a.privilege_type = 'EXECUTE'
		                    AND NOT EXISTS (
		                      SELECT 1 FROM aclexplode(coalesce(i.initprivs, acldefault('f', p.proowner))) b
		                      WHERE b.grantee = a.grantee AND b.privilege_type = 'EXECUTE')))
		ORDER BY 1`, role, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	return held, nil
}

// firedDefinerTriggers lists the SECURITY DEFINER trigger functions attached to a relation role
// can write. A trigger fires on the writer's statement and runs its function as the function's
// owner, and PostgreSQL checks no EXECUTE privilege when it fires — so revoking EXECUTE does not
// disarm one, and the role's own manifest-approved INSERT becomes a write with the owner's
// privileges anywhere the owner reaches. Every trigger counts, enabled or not, row or statement,
// on a table or a view (INSTEAD OF) — and on a partition or inheritance child of one the role can
// write, since a write through the parent fires the child's own triggers. An extension's own trigger function is let through on the same terms as in
// executableDefinerRoutines.
func firedDefinerTriggers(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(`SELECT DISTINCT format('trigger %I on %I.%I runs %I.%I()', t.tgname, n.nspname, c.relname,
			pn.nspname, p.proname)
		FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_proc p ON p.oid = t.tgfoid JOIN pg_namespace pn ON pn.oid = p.pronamespace
		LEFT JOIN pg_init_privs i ON i.classoid = 'pg_proc'::regclass AND i.objoid = p.oid AND i.objsubid = 0
		WHERE p.prosecdef
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND EXISTS (
		    WITH RECURSIVE reach(relid) AS (
		      SELECT c.oid
		      UNION SELECT h.inhparent FROM pg_inherits h JOIN reach r ON h.inhrelid = r.relid)
		    SELECT 1 FROM reach r
		    WHERE has_table_privilege(?::oid, r.relid, 'INSERT') OR has_table_privilege(?::oid, r.relid, 'UPDATE')
		       OR has_table_privilege(?::oid, r.relid, 'DELETE') OR has_table_privilege(?::oid, r.relid, 'TRUNCATE')
		       OR has_any_column_privilege(?::oid, r.relid, 'INSERT')
		       OR has_any_column_privilege(?::oid, r.relid, 'UPDATE'))
		  AND (NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass
		                   AND d.objid = p.oid AND d.deptype = 'e')
		       OR EXISTS (SELECT 1 FROM aclexplode(coalesce(p.proacl, acldefault('f', p.proowner))) a
		                  WHERE a.grantee IN (?::oid, 0) AND a.privilege_type = 'EXECUTE'
		                    AND NOT EXISTS (
		                      SELECT 1 FROM aclexplode(coalesce(i.initprivs, acldefault('f', p.proowner))) b
		                      WHERE b.grantee = a.grantee AND b.privilege_type = 'EXECUTE')))
		ORDER BY 1`, role, role, role, role, role, role, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	return held, nil
}

// dangerousDefaultPrivileges lists the default privileges that would grant role or PUBLIC anything
// on an object created in area's schema: those set for the schema itself, by any role, and those
// the schema's owner set for every schema. Types are left out — USAGE on a type reads and writes
// nothing, and every type grants it to PUBLIC by default.
//
// applied adds the owner's EFFECTIVE routine default: with no default privilege of its own for
// routines, PostgreSQL gives PUBLIC EXECUTE on every new one, which the migration job withdraws.
// It is asked only once a job has applied grants, so a pod that starts before an area's first job
// waits for it rather than refusing.
func dangerousDefaultPrivileges(db *gorm.DB, area string, role uint32, applied bool) ([]string, error) {
	var held []string
	if err := db.Raw(`SELECT format('%s created by %s %s: %s to %s%s',
			CASE d.defaclobjtype WHEN 'r' THEN 'tables' WHEN 'S' THEN 'sequences' WHEN 'f' THEN 'routines'
			                     WHEN 'n' THEN 'schemas' ELSE d.defaclobjtype::text END,
			pg_get_userbyid(d.defaclrole),
			CASE WHEN d.defaclnamespace = 0 THEN 'in every schema' ELSE format('in %I', s.nspname) END,
			a.privilege_type,
			CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE 'the login' END,
			CASE WHEN a.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END)
		FROM pg_default_acl d CROSS JOIN LATERAL aclexplode(d.defaclacl) a
		JOIN pg_namespace s ON s.nspname = ?
		WHERE a.grantee IN (?::oid, 0) AND d.defaclobjtype <> 'T'
		  AND (d.defaclnamespace = s.oid OR (d.defaclnamespace = 0 AND d.defaclrole = s.nspowner))
		ORDER BY 1`, area, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	if !applied {
		return held, nil
	}
	var builtIn []string
	if err := db.Raw(`SELECT format('routines created by %s in every schema: EXECUTE to PUBLIC (the built-in default)',
			pg_get_userbyid(s.nspowner))
		FROM pg_namespace s
		WHERE s.nspname = ?
		  AND NOT EXISTS (SELECT 1 FROM pg_default_acl d WHERE d.defaclnamespace = 0
		                  AND d.defaclrole = s.nspowner AND d.defaclobjtype = 'f')`, area).
		Scan(&builtIn).Error; err != nil {
		return nil, err
	}
	return append(held, builtIn...), nil
}

// heldLargeObjectPrivileges lists the large objects role or PUBLIC may write (UPDATE: lo_put,
// lo_truncate, lowrite) or holds any privilege on WITH GRANT OPTION, at most 20 of them, and
// whether lo_compat_privileges switches the checks off. pg_largeobject_metadata is readable by
// every role; the data in pg_largeobject is not.
func heldLargeObjectPrivileges(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(`SELECT format('large object %s %s to %s%s', l.oid, a.privilege_type,
			CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE 'the login' END,
			CASE WHEN a.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END)
		FROM pg_largeobject_metadata l CROSS JOIN LATERAL aclexplode(l.lomacl) a
		WHERE a.grantee IN (?::oid, 0) AND (a.privilege_type = 'UPDATE' OR a.is_grantable)
		ORDER BY l.oid, a.privilege_type LIMIT 20`, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	var compat string
	if err := db.Raw(`SELECT current_setting('lo_compat_privileges')`).Scan(&compat).Error; err != nil {
		return nil, err
	}
	if compat == "on" {
		held = append(held, "lo_compat_privileges is on, so no large-object privilege is checked")
	}
	return held, nil
}

// heldForeignPrivileges lists the foreign servers and foreign-data wrappers role can use, or hand
// on, counting PUBLIC.
func heldForeignPrivileges(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(`SELECT format('foreign server %I %s', s.srvname, p.priv)
		FROM pg_foreign_server s CROSS JOIN unnest(ARRAY['USAGE', 'USAGE WITH GRANT OPTION']) AS p(priv)
		WHERE has_server_privilege(?::oid, s.oid, p.priv)
		UNION ALL
		SELECT format('foreign-data wrapper %I %s', w.fdwname, p.priv)
		FROM pg_foreign_data_wrapper w CROSS JOIN unnest(ARRAY['USAGE', 'USAGE WITH GRANT OPTION']) AS p(priv)
		WHERE has_foreign_data_wrapper_privilege(?::oid, w.oid, p.priv)
		ORDER BY 1`, role, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	return held, nil
}
