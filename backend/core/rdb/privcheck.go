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

// Checks returns the failed checks' numbers, lowest first, each once however many refusals it
// made.
func (e *PrivilegeRefusals) Checks() []int {
	out := make([]int, 0, len(e.Refusals))
	for _, r := range e.Refusals {
		if len(out) == 0 || out[len(out)-1] != r.Check {
			out = append(out, r.Check)
		}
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
	// ExactStamp requires the literal schema comment written by this build's migration job.
	ExactStamp bool
	// StampMatched means no well-formed foreign stamp allows rolling overlap.
	// Missing and unrelated comments also require exact row privileges.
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
//  11. No SECURITY DEFINER routine exists in the database unless approved by extension, schema
//     and signature — the list is empty — whoever may execute it and wherever it is: a view
//     calls a routine without naming its schema, a trigger fires one without asking for EXECUTE,
//     and a referential action runs as a table's owner. Beyond that, on what the role's writes
//     reach — directly, through partitions and inheritance children, through foreign-key
//     referential actions, or through updatable views — no SECURITY DEFINER trigger and no rule
//     other than SELECT may sit; on what a referential action reaches, which runs as the table's
//     owner, no non-internal trigger at all, and no CHECK, DEFAULT, generated, domain or index
//     expression calling code outside pg_catalog. No enabled event trigger (DDL or login) may
//     run a SECURITY DEFINER function unless approved by name.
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

// Keep the check numbers without suggesting the main login's provisioning SQL.
type auxiliaryRefusals struct{ *PrivilegeRefusals }

func (e *auxiliaryRefusals) Unwrap() error { return e.PrivilegeRefusals }

func (e *auxiliaryRefusals) Error() string {
	lines := []string{fmt.Sprintf("%s: refusing auxiliary login %q", e.Area, e.Role)}
	for _, r := range e.Refusals {
		lines = append(lines, "  - "+r.Error())
	}
	return strings.Join(lines, "\n")
}

// VerifyAuxiliaryPrivileges checks the actual serving pool against an exact
// manifest. Pass the expected login from provisioning and pin search_path to
// area. VerifyMigrationChain can share the same ReadSnapshotDB context.
func VerifyAuxiliaryPrivileges(ctx context.Context, db *gorm.DB, area, role string, manifest []Grant) error {
	if role == "" {
		return fmt.Errorf("%s: an auxiliary login is required", area)
	}
	if err := validateRoleManifest(area, manifest, auxiliaryLogin); err != nil {
		return err
	}
	return ReadSnapshotDB(ctx, db, SnapshotOptions{}, func(tx *gorm.DB) error {
		_, err := verifyRolePrivileges(tx.Statement.Context, tx, area, manifest, true, role)
		return err
	})
}

// verifyPrivileges runs checks 1-7 and 9-14 and, in every case, the always-refused half of check 8;
// withDML adds check 8's comparison with the manifest, which needs the chain applied.
func verifyPrivileges(ctx context.Context, db *gorm.DB, area string, manifest []Grant, withDML bool) (*PrivilegeReport, error) {
	return verifyRolePrivileges(ctx, db, area, manifest, withDML, "")
}

// Only the runtime login (empty auxiliaryRole) participates in stamp overlap.
func verifyRolePrivileges(ctx context.Context, db *gorm.DB, area string, manifest []Grant, withDML bool, auxiliaryRole string) (*PrivilegeReport, error) {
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
	if auxiliaryRole != "" {
		if who.CurrentUser != auxiliaryRole {
			refuse(1, "expected auxiliary login %q, got %q", auxiliaryRole, who.CurrentUser)
		}
		var pinned bool
		if err := db.Raw(`SELECT pg_catalog.current_schemas(false) = ARRAY[?]::name[]`, area).Row().Scan(&pinned); err != nil {
			return nil, fmt.Errorf("%s: checking the auxiliary search path: %w", area, err)
		}
		if !pinned {
			refuse(1, "expected only schema %q on the search path", area)
		}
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

	// 7. Runtime logins may read outside the area. For a limited login even
	// SELECT on a single column of an outside view can expose other data.
	read := ""
	if auxiliaryRole != "" {
		read = "'SELECT',"
	}
	var outside []string
	if err := db.Raw(`SELECT DISTINCT format('%I.%I %s', n.nspname, c.relname, p.priv)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY[`+read+`'INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER']) AS p(priv)
		WHERE n.nspname <> ? AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp\_%'
		  AND c.relkind IN ('r','p','v','m','f')
		  AND (has_table_privilege(?::oid, c.oid, p.priv)
		       OR (p.priv IN (`+read+`'INSERT','UPDATE','REFERENCES')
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
	// withholds does not stand between the role and another area's keys. SELECT follows the same rule
	// as on tables above.
	var seqs []string
	if err := db.Raw(`SELECT format('%I.%I %s', n.nspname, c.relname, p.priv)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY[`+read+`'USAGE','UPDATE']) AS p(priv)
		WHERE n.nspname <> ? AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp\_%'
		  AND c.relkind = 'S' AND has_sequence_privilege(?::oid, c.oid, p.priv)
		ORDER BY 1`, area, who.Oid).Scan(&seqs).Error; err != nil {
		return nil, fmt.Errorf("%s: check 7: %w", area, err)
	}
	outside = append(outside, seqs...)
	if len(outside) > 0 {
		if auxiliaryRole != "" {
			refuse(7, "unexpected privileges outside the schema: %s", joinLimited(outside, 5))
		} else {
			refuse(7, "the login can write or attach to relations outside its schema: %s", joinLimited(outside, 5))
		}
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
	if auxiliaryRole != "" {
		if err := checkManifestTables(area, manifest, cat); err != nil {
			return nil, err
		}
		var executable bool
		if err := db.Raw(`SELECT EXISTS (SELECT FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE (n.nspname = ? OR (p.prosecdef AND n.nspname NOT IN ('pg_catalog', 'information_schema')
			       AND n.nspname NOT LIKE 'pg\_toast%'))
			  AND has_function_privilege(?::oid, p.oid, 'EXECUTE'))`, area, who.Oid).
			Row().Scan(&executable); err != nil {
			return nil, fmt.Errorf("%s: checking routine access: %w", area, err)
		}
		if executable {
			refuse(8, "the auxiliary login can execute a routine in %q or a SECURITY DEFINER routine outside system schemas", area)
		}
	}
	missingUsage := len(ownUsage) == 1 && !ownUsage[0] && (withDML || grantsApplied(cat.Stamp))
	if missingUsage || (auxiliaryRole != "" && len(ownUsage) != 1) {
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
		if auxiliaryRole == "" {
			report.ExactStamp = cat.Stamp == grantStamp(manifest)
			report.StampMatched = !foreignGrantStamp(cat.Stamp, manifest)
		} else {
			report.StampMatched = true
		}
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
	definers, err := UnapprovedDefinerRoutines(db)
	if err != nil {
		return nil, fmt.Errorf("%s: check 11: %w", area, err)
	}
	if len(definers) > 0 {
		refuse(11, "SECURITY DEFINER routines exist that no approval names; each runs with its "+
			"owner's privileges for whoever, or whatever, invokes it: %s", joinLimited(definers, 5))
	}
	ownerRun, err := ownerExecutedCode(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 11: %w", area, err)
	}
	if len(ownerRun) > 0 {
		refuse(11, "the login's deletes or updates reach tables through referential actions, which "+
			"run as the table's owner, and run code there: %s", joinLimited(ownerRun, 5))
	}
	fired, err := firedDefinerTriggers(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 11: %w", area, err)
	}
	if len(fired) > 0 {
		refuse(11, "the login's writes fire SECURITY DEFINER triggers, which run with their owner's "+
			"privileges: %s", joinLimited(fired, 5))
	}
	rules, err := reachedRewriteRules(db, who.Oid)
	if err != nil {
		return nil, fmt.Errorf("%s: check 11: %w", area, err)
	}
	if len(rules) > 0 {
		refuse(11, "the login's writes reach rewrite rules, which run other statements with their "+
			"owner's privileges: %s", joinLimited(rules, 5))
	}
	events, err := enabledDefinerEventTriggers(db)
	if err != nil {
		return nil, fmt.Errorf("%s: check 11: %w", area, err)
	}
	if len(events) > 0 {
		refuse(11, "enabled event triggers run SECURITY DEFINER functions on what the login does: %s",
			joinLimited(events, 5))
	}

	// 12.
	auxiliary := auxiliaryRole != ""
	defaults, err := dangerousDefaultPrivileges(db, area, who.Oid, auxiliary || grantsApplied(cat.Stamp), auxiliary)
	if err != nil {
		return nil, fmt.Errorf("%s: check 12: %w", area, err)
	}
	if auxiliary && len(defaults) > 0 {
		refuse(12, "default privileges would give the auxiliary login extra rights: %s", joinLimited(defaults, 5))
	} else if len(defaults) > 0 {
		refuse(12, "default privileges would grant on objects a migration creates in %q (run the "+
			"area's migration job, which resets its owner's): %s", area, joinLimited(defaults, 5))
	}

	// 13.
	largeObjects, err := heldLargeObjectPrivileges(db, who.Oid, auxiliary)
	if err != nil {
		return nil, fmt.Errorf("%s: check 13: %w", area, err)
	}
	if auxiliary && len(largeObjects) > 0 {
		refuse(13, "the auxiliary login has large object access: %s", joinLimited(largeObjects, 5))
	} else if len(largeObjects) > 0 {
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
		if auxiliaryRole != "" {
			return nil, &auxiliaryRefusals{refused}
		}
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

// DefinerApproval names one SECURITY DEFINER routine a verify-only start accepts: the extension
// it belongs to ("" for none), its schema, and its signature as name(identity arguments), the way
// pg_get_function_identity_arguments spells them.
//
// Owner, when set, binds the approval to the routine's owner as well: a literal role name, or
// FenceOwner. Every approval this file ships sets it (TestEveryShippedDefinerApprovalNamesItsOwner);
// an empty Owner is left to test instruments.
type DefinerApproval struct {
	Extension string
	Schema    string
	Signature string
	Owner     string
}

// FenceOwner denotes the owner policy for rollout fence approvals. It requires
// the catalog owner to be FenceOwnerRoleName(current_database()), with NOLOGIN
// and the restricted attributes checked below.
const FenceOwner = "(the rollout fence owner of this database)"

// FenceOwnerRoleName is the NOLOGIN role dcctl creates to own an instance's rollout fence schema,
// for the instance whose database is named database. It matches rolloutfence.LoginRoleName(instance,
// rolloutfence.OwnerRoleKey) (pinned by a rolloutfence test): the instance named pg takes a leading
// underscore, keeping the name out of PostgreSQL's reserved pg_ prefix.
func FenceOwnerRoleName(database string) string {
	if database == "pg" {
		return "_pg_fence-own"
	}
	return database + "_fence-own"
}

// fenceDefinerApproval approves one of the rollout fence's routines: no extension, the fence's
// private schema, the exact signature, owned by the fence owner.
func fenceDefinerApproval(signature string) DefinerApproval {
	return DefinerApproval{Schema: "dc_rollout_fence", Signature: signature, Owner: FenceOwner}
}

// approvedDefinerRoutines is the list of SECURITY DEFINER routines a verify-only start accepts.
// No area of its own needs one, and a stock TimescaleDB install has none
// (TestAFreshDatabaseHasNoDefinerRoutine). An entry is a decision made here, by name, with its
// reason — never one a catalog state can make, which is what the extension exemption it replaces
// got wrong: ALTER EXTENSION … ADD FUNCTION makes any routine a member and records its current ACL
// as the initial one.
//
// The only entries are the shared rollout fence's routines, which dcctl installs into the
// instance's database at the first raise (never earlier: a verify-only pod of a release without
// these entries refuses them). Each runs as the fence's NOLOGIN owner, which owns nothing but the
// fence's private schema, pins its search_path, and is EXECUTE-granted to named logins only. Each is
// approved by exact signature and owner; the same name owned by anyone else is still refused.
var approvedDefinerRoutines = map[DefinerApproval]bool{
	// The serving logins' fail-closed floor read.
	fenceDefinerApproval("read_floors(p_instance text)"): true,
	// The serving and operator logins' floor read with the pending epoch.
	fenceDefinerApproval("read_floor_state(p_instance text)"): true,
	// A writer's in-transaction generation check, holding the floor until commit.
	fenceDefinerApproval("check_writer(p_area text)"): true,
	// The write-guard trigger function a registered guard attaches to a protected table.
	fenceDefinerApproval("enforce_writer()"): true,
	// The registrar login's process advertisement and heartbeat.
	fenceDefinerApproval("advertise(p_instance text, p_area text, p_pod text, p_pod_name text, p_incarnation text, p_digest text, p_level bigint, p_register boolean)"): true,
	// The operator login's read of recorded process evidence.
	fenceDefinerApproval("read_evidence(p_instance text, p_areas jsonb)"): true,
	// The operator login's blocker evaluation against the database clock.
	fenceDefinerApproval("inventory_blockers(p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint)"): true,
	// The same evaluation at a given snapshot time, for status.
	fenceDefinerApproval("inventory_blockers_at(p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint, p_now bigint)"): true,
	// Records drains proven by the operator's inventory, inside a raise.
	fenceDefinerApproval("record_inventory(p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint)"): true,
	// Registers a write guard on an owner-held table (feature wiring; nothing calls it yet).
	fenceDefinerApproval("register_guard(p_area text, p_name text, p_table regclass)"): true,
	// A guard's acknowledgement of a pending epoch.
	fenceDefinerApproval("acknowledge_guard(p_epoch bigint, p_area text, p_name text)"): true,
	// The operator login's list of guards that have not acknowledged an epoch.
	fenceDefinerApproval("guard_gaps(p_epoch bigint)"): true,
	// The operator login's first phase of a raise.
	fenceDefinerApproval("prepare_raise(p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint)"): true,
	// The operator login's commit of a prepared raise.
	fenceDefinerApproval("commit_raise(p_instance text, p_epoch bigint, p_inventory jsonb, p_lifetime bigint)"): true,
	// The operator login's abort of a pending epoch.
	fenceDefinerApproval("abort_raise(p_epoch bigint)"): true,
	// The operator login's inventory evaluation inside a raise.
	fenceDefinerApproval("evaluate_inventory(p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint)"): true,
}

func (r affinityPurgeDefiner) approvedBySignature() bool {
	key := DefinerApproval{Extension: r.Extension, Schema: r.Schema, Signature: r.Signature}
	if approvedDefinerRoutines[key] {
		return true
	}
	if r.Owner == FenceOwnerRoleName(r.Database) && !r.OwnerLogin && r.OwnerPrivate {
		key.Owner = FenceOwner
		return approvedDefinerRoutines[key]
	}
	key.Owner = r.Owner
	return key.Owner != FenceOwner && approvedDefinerRoutines[key]
}

// UnapprovedDefinerRoutines lists every SECURITY DEFINER routine in the database that is not
// approved, wherever it lives and whoever may execute it.
//
// 🔴 REACHABILITY AND ACLS ARE NOT ASKED, BECAUSE NEITHER BOUNDS WHO RUNS THE ROUTINE. Schema
// USAGE does not (a view calls it without naming the schema), EXECUTE does not (a trigger fires
// without asking, and a referential action evaluates a table's expressions as its owner, who may
// execute anything the owner owns), and extension membership does not (it can be given to any
// routine after the fact). A routine that runs as someone else is code a verify-only area did not
// ship; the system schemas hold none.
// The affinity purge exception also checks its ACL. The instance login is named
// after the database that dcctl provisions. The function owner retains its owner ACL.
func UnapprovedDefinerRoutines(db *gorm.DB) ([]string, error) {
	var rows []affinityPurgeDefiner
	if err := db.Raw(`SELECT coalesce((SELECT e.extname FROM pg_depend d JOIN pg_extension e ON e.oid = d.refobjid
		           WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e'
		             AND d.refclassid = 'pg_extension'::regclass LIMIT 1), '') AS extension,
			n.nspname AS schema,
			format('%s(%s)', p.proname, pg_get_function_identity_arguments(p.oid)) AS signature,
			format('%I.%I(%s)', n.nspname, p.proname, pg_get_function_identity_arguments(p.oid)) AS label,
			p.proname AS name, p.proowner = n.nspowner AS owner_matches,
			COALESCE(p.prokind = 'f' AND p.pronargs = 1 AND p.proargtypes[0] = 'pg_catalog.text'::regtype
				AND p.provariadic = 0 AND p.pronargdefaults = 0 AND p.proallargtypes IS NULL
				AND NOT p.proretset, false) AS one_text_arg,
			COALESCE(p.proconfig = ARRAY[?::text], false) AS pinned,
			EXISTS (SELECT 1 FROM aclexplode(COALESCE(p.proacl, acldefault('f', p.proowner))) a
				WHERE `+affinityPurgeForeignExecute+`) AS foreign_execute,
			p.prosrc AS body, l.lanname AS language, format_type(p.prorettype, NULL) AS result,
			o.rolname AS owner,
			current_database() AS database,
			o.rolcanlogin AS owner_login,
			NOT (o.rolsuper OR o.rolbypassrls OR o.rolcreaterole OR o.rolreplication) AS owner_private
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		JOIN pg_language l ON l.oid = p.prolang
		JOIN pg_roles o ON o.oid = p.proowner
		WHERE p.prosecdef
		ORDER BY 2, 3`, "search_path="+affinityPurgeSearchPath).Scan(&rows).Error; err != nil {
		return nil, err
	}
	var held []string
	for _, r := range rows {
		if r.approved() || r.approvedBySignature() {
			continue
		}
		label := r.Label
		if r.Extension != "" {
			label += " (extension " + r.Extension + ")"
		}
		switch {
		case r.Schema != "dc_rollout_fence":
		case r.Owner == FenceOwnerRoleName(r.Database):
			label += " (owned by " + r.Owner + ", which can log in or holds a superuser, replication, " +
				"role-creation or RLS-bypass attribute)"
		default:
			label += " (owned by " + r.Owner + ", not the fence owner " + FenceOwnerRoleName(r.Database) + ")"
		}
		held = append(held, label)
	}
	return held, nil
}

// reachableWritesCTE is a WITH RECURSIVE prefix defining reach(relid, owner, op, cols): every
// relation a write the role may make can end up writing, whoever's privileges that onward write
// runs with, and what that write is. Its one bind parameter is the role, repeated six times.
//
//   - The seed: every relation outside the system schemas the role may INSERT, UPDATE, DELETE or
//     TRUNCATE, at table or column level, counting PUBLIC. Its op is 'any': the role's own writes
//     are not narrowed to the statements its grants allow.
//   - Inheritance: a write through a parent reaches its partitions and inheritance children as
//     the same write, except an UPDATE through a partitioned table: that may move a row between
//     partitions as a DELETE and an INSERT, so it reaches the partitions as 'any'.
//   - Referential actions: a foreign key with ON DELETE or ON UPDATE CASCADE, SET NULL or SET
//     DEFAULT runs its action on the referencing table as THAT table's owner, so a delete or
//     update that reaches the referenced table reaches it as the write the action makes. ON DELETE
//     CASCADE deletes ('delete'); ON DELETE SET NULL or SET DEFAULT, and every ON UPDATE action,
//     updates the referencing columns ('update', cols). An ON DELETE action follows a write that
//     may delete ('any', 'delete'); an ON UPDATE action follows one that may update a referenced
//     column ('any', or an 'update' whose cols include one, or any 'update' when a referenced
//     column is generated: a stored generated column is recomputed when a column it is computed
//     from is set, and any generated referenced column counts as changed, which fails closed, as
//     the UPDATE OF match in ownerExecutedCode does). cols is every referencing column even for
//     SET NULL (col, ...), a superset of what that form sets, which fails closed.
//   - Views: a write into an automatically updatable view is a write into its base relation, run
//     with the view owner's privileges. Every relation the view's query depends on is followed —
//     a superset of its base relation, which is the direction that fails closed.
//
// Each step is taken from every relation already reached, so chains of any of the three, mixed,
// are followed to the end. Columns are carried by NAME: a partition's or inheritance child's
// attribute numbers need not match its parent's. reach.owner is true once a path has passed a
// referential action: from there on, the writes run as a table owner, not as the role
// (ownerExecutedCode), and op is 'delete', 'update' or, after a partitioned update, 'any'.
const reachableWritesCTE = `WITH RECURSIVE
	edges(src, dst, fk, srcpart, deltype, updtype, fkcols, refcols, refgen) AS (
	  SELECT h.inhparent, h.inhrelid, false, pc.relkind = 'p', NULL::"char", NULL::"char", NULL::name[], NULL::name[], false
	  FROM pg_inherits h JOIN pg_class pc ON pc.oid = h.inhparent
	  UNION ALL
	  SELECT k.confrelid, k.conrelid, true, false, k.confdeltype, k.confupdtype,
	    ARRAY(SELECT a.attname FROM pg_attribute a
	          WHERE a.attrelid = k.conrelid AND a.attnum = ANY (k.conkey) ORDER BY a.attnum),
	    ARRAY(SELECT a.attname FROM pg_attribute a
	          WHERE a.attrelid = k.confrelid AND a.attnum = ANY (k.confkey) ORDER BY a.attnum),
	    EXISTS (SELECT 1 FROM pg_attribute a
	            WHERE a.attrelid = k.confrelid AND a.attnum = ANY (k.confkey) AND a.attgenerated <> '')
	  FROM pg_constraint k
	  WHERE k.contype = 'f' AND (k.confdeltype IN ('c', 'n', 'd') OR k.confupdtype IN ('c', 'n', 'd'))
	  UNION ALL
	  SELECT w.ev_class, d.refobjid, false, false, NULL::"char", NULL::"char", NULL::name[], NULL::name[], false
	  FROM pg_rewrite w
	  JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = w.oid
	   AND d.refclassid = 'pg_class'::regclass AND d.refobjid <> w.ev_class
	  WHERE w.rulename = '_RETURN'),
	reach(relid, owner, op, cols) AS (
	  SELECT c.oid, false, 'any'::text, NULL::name[] FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	  WHERE c.relkind IN ('r', 'p', 'v', 'f')
	    AND n.nspname NOT IN ('pg_catalog', 'information_schema')
	    AND (has_table_privilege(?::oid, c.oid, 'INSERT') OR has_table_privilege(?::oid, c.oid, 'UPDATE')
	         OR has_table_privilege(?::oid, c.oid, 'DELETE') OR has_table_privilege(?::oid, c.oid, 'TRUNCATE')
	         OR has_any_column_privilege(?::oid, c.oid, 'INSERT')
	         OR has_any_column_privilege(?::oid, c.oid, 'UPDATE'))
	  UNION
	  SELECT e.dst, r.owner OR e.fk, s.op, s.cols
	  FROM reach r JOIN edges e ON e.src = r.relid
	  CROSS JOIN LATERAL (
	    SELECT CASE WHEN r.op = 'update' AND e.srcpart THEN 'any' ELSE r.op END,
	           CASE WHEN r.op = 'update' AND e.srcpart THEN NULL ELSE r.cols END
	    WHERE NOT e.fk
	    UNION ALL
	    SELECT CASE e.deltype WHEN 'c' THEN 'delete' ELSE 'update' END,
	           CASE e.deltype WHEN 'c' THEN NULL ELSE e.fkcols END
	    WHERE e.fk AND e.deltype IN ('c', 'n', 'd') AND r.op IN ('any', 'delete')
	    UNION ALL
	    SELECT 'update', e.fkcols
	    WHERE e.fk AND e.updtype IN ('c', 'n', 'd')
	      AND (r.op = 'any' OR (r.op = 'update' AND (r.cols && e.refcols OR e.refgen)))) s(op, cols))
`

// firedDefinerTriggers lists the SECURITY DEFINER trigger functions attached to a relation the
// role's writes reach (reachableWritesCTE). A trigger fires on the writing statement and runs its
// function as the function's owner, and PostgreSQL checks no EXECUTE privilege when it fires — so
// revoking EXECUTE does not disarm one, and the role's own manifest-approved INSERT becomes a write
// with the owner's privileges anywhere the owner reaches. Every trigger counts, enabled or not,
// row or statement, INSTEAD OF included.
//
// No extension exemption: membership in an extension says who may CALL a routine, not that it was
// meant to be attached here — ALTER EXTENSION … ADD FUNCTION makes any routine a member and records
// its current ACL as the initial one, so it proves nothing about an attachment.
func firedDefinerTriggers(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(reachableWritesCTE+`SELECT DISTINCT format('trigger %I on %I.%I runs %I.%I()', t.tgname,
			n.nspname, c.relname, pn.nspname, p.proname)
		FROM reach r
		JOIN pg_trigger t ON t.tgrelid = r.relid
		JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_proc p ON p.oid = t.tgfoid JOIN pg_namespace pn ON pn.oid = p.pronamespace
		WHERE p.prosecdef
		ORDER BY 1`, role, role, role, role, role, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	return held, nil
}

// reachedRewriteRules lists the rules other than SELECT on a relation the role's writes reach. A
// rule rewrites the role's statement into others that run with the rule owner's privileges, onto
// relations nothing here can model short of parsing rule bodies, so any such rule is refused
// outright rather than followed.
func reachedRewriteRules(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(reachableWritesCTE+`SELECT DISTINCT format('rule %I on %I.%I (%s)', w.rulename,
			n.nspname, c.relname,
			CASE w.ev_type WHEN '2' THEN 'UPDATE' WHEN '3' THEN 'INSERT' WHEN '4' THEN 'DELETE'
			                ELSE w.ev_type::text END)
		FROM reach r
		JOIN pg_rewrite w ON w.ev_class = r.relid
		JOIN pg_class c ON c.oid = w.ev_class JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE w.ev_type <> '1'
		ORDER BY 1`, role, role, role, role, role, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	return held, nil
}

// approvedEventTriggers names the event triggers whose SECURITY DEFINER function a verify-only
// start accepts. Empty: none is needed by any area, and an approval is a decision to add here by
// name, with its reason, not something a catalog state can grant.
var approvedEventTriggers = map[string]bool{}

// enabledDefinerEventTriggers lists the enabled event triggers — DDL and, from PostgreSQL 17,
// login — whose function is SECURITY DEFINER and that are not approved. An event trigger fires on
// what any session does, the role's own denied DDL and harmless GRANTs included, and runs as its
// function's owner; no privilege of the role's is consulted.
func enabledDefinerEventTriggers(db *gorm.DB) ([]string, error) {
	type row struct {
		Name  string
		Label string
	}
	var rows []row
	if err := db.Raw(`SELECT e.evtname AS name,
			format('event trigger %I on %s runs %I.%I()', e.evtname, e.evtevent, n.nspname, p.proname) AS label
		FROM pg_event_trigger e
		JOIN pg_proc p ON p.oid = e.evtfoid JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE e.evtenabled <> 'D' AND p.prosecdef
		ORDER BY 2`).Scan(&rows).Error; err != nil {
		return nil, err
	}
	var held []string
	for _, r := range rows {
		if !approvedEventTriggers[r.Name] {
			held = append(held, r.Label)
		}
	}
	return held, nil
}

// ownerExecutedCode lists, on every relation a referential action writes (reach.owner), the code
// that write runs as the table's owner: every trigger that is not internal (the foreign keys' own
// are) and that the write can fire, SECURITY INVOKER included, since it is invoked by the owner;
// and every CHECK, DEFAULT,
// generated column, domain constraint and index expression that calls a function or operator
// outside pg_catalog. A referential action plans and executes as the referencing table's owner,
// so a function the role may not execute is executed all the same.
//
// It fails closed on what it cannot read: anything recorded as depending on a routine or operator
// outside pg_catalog counts, whatever the routine does.
//
// A trigger can fire when the action's write is one of its events (reachableWritesCTE says which
// write): a delete fires DELETE triggers; an update fires UPDATE triggers with no column list and
// those whose list names a column the action sets or any generated column (one fires when a column
// it is computed from is set; any counts, which fails closed); 'any' fires every trigger. Row or statement,
// BEFORE or AFTER, with a WHEN condition or without: none of those bounds whether a trigger fires,
// so none is asked. What cannot fire is not refused: an INSERT or TRUNCATE trigger behind a delete
// or an update, a DELETE trigger behind an update, and an UPDATE OF trigger whose columns the
// action does not set — the shipped pair is ON DELETE SET NULL on
// devices.expected_provisioning_profile_id beside BEFORE UPDATE OF device_type_id on devices.
func ownerExecutedCode(db *gorm.DB, role uint32) ([]string, error) {
	var held []string
	if err := db.Raw(reachableWritesCTE+`, owned AS (SELECT DISTINCT relid FROM reach WHERE owner),
	foreign_code(classid, objid) AS (
	  SELECT d.classid, d.objid FROM pg_depend d
	  JOIN pg_proc p ON d.refclassid = 'pg_proc'::regclass AND p.oid = d.refobjid
	  WHERE p.pronamespace <> 'pg_catalog'::regnamespace
	  UNION
	  SELECT d.classid, d.objid FROM pg_depend d
	  JOIN pg_operator o ON d.refclassid = 'pg_operator'::regclass AND o.oid = d.refobjid
	  WHERE o.oprnamespace <> 'pg_catalog'::regnamespace),
	domains(rel, attname, typ) AS (
	  SELECT a.attrelid, a.attname, a.atttypid FROM pg_attribute a JOIN owned o ON o.relid = a.attrelid
	  WHERE a.attnum > 0 AND NOT a.attisdropped
	  UNION
	  SELECT dm.rel, dm.attname, t.typbasetype FROM domains dm JOIN pg_type t ON t.oid = dm.typ
	  WHERE t.typtype = 'd')
	SELECT DISTINCT label FROM (
	  SELECT format('trigger %I on %I.%I', t.tgname, n.nspname, c.relname) AS label
	  FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
	  WHERE NOT t.tgisinternal AND EXISTS (
	    SELECT 1 FROM reach r WHERE r.owner AND r.relid = t.tgrelid AND (
	      r.op = 'any'
	      OR (r.op = 'delete' AND t.tgtype::int & 8 <> 0)
	      OR (r.op = 'update' AND t.tgtype::int & 16 <> 0
	          AND (cardinality(t.tgattr::int2[]) = 0 OR EXISTS (
	            SELECT 1 FROM pg_attribute a WHERE a.attrelid = t.tgrelid AND a.attnum = ANY (t.tgattr::int2[])
	              AND (a.attname = ANY (r.cols) OR a.attgenerated <> ''))))))
	  UNION ALL
	  SELECT format('check constraint %I on %I.%I', k.conname, n.nspname, c.relname)
	  FROM owned o JOIN pg_constraint k ON k.conrelid = o.relid AND k.contype = 'c'
	  JOIN foreign_code f ON f.classid = 'pg_constraint'::regclass AND f.objid = k.oid
	  JOIN pg_class c ON c.oid = o.relid JOIN pg_namespace n ON n.oid = c.relnamespace
	  UNION ALL
	  SELECT format('default or generated expression of %I.%I.%I', n.nspname, c.relname, a.attname)
	  FROM owned o JOIN pg_attrdef ad ON ad.adrelid = o.relid
	  JOIN foreign_code f ON f.classid = 'pg_attrdef'::regclass AND f.objid = ad.oid
	  JOIN pg_attribute a ON a.attrelid = ad.adrelid AND a.attnum = ad.adnum
	  JOIN pg_class c ON c.oid = o.relid JOIN pg_namespace n ON n.oid = c.relnamespace
	  UNION ALL
	  SELECT format('domain constraint %I on %I.%I.%I', k.conname, n.nspname, c.relname, dm.attname)
	  FROM domains dm JOIN pg_constraint k ON k.contypid = dm.typ
	  JOIN foreign_code f ON f.classid = 'pg_constraint'::regclass AND f.objid = k.oid
	  JOIN pg_class c ON c.oid = dm.rel JOIN pg_namespace n ON n.oid = c.relnamespace
	  UNION ALL
	  SELECT format('index expression of %I.%I', n.nspname, ic.relname)
	  FROM owned o JOIN pg_index x ON x.indrelid = o.relid
	  JOIN pg_class ic ON ic.oid = x.indexrelid
	  JOIN foreign_code f ON f.classid = 'pg_class'::regclass AND f.objid = x.indexrelid
	  JOIN pg_namespace n ON n.oid = ic.relnamespace) found
	ORDER BY 1`, role, role, role, role, role, role).Scan(&held).Error; err != nil {
		return nil, err
	}
	return held, nil
}

// dangerousDefaultPrivileges lists the default privileges that would grant role or PUBLIC anything
// on an object created in area's schema: those set for the schema itself, by any role, and those
// the schema's owner set for every schema. Types are left out — USAGE on a type reads and writes
// nothing, and every type grants it to PUBLIC by default.
//
// For an auxiliary login, direct grants count for every creator, schema and object type.
//
// applied adds the owner's EFFECTIVE routine default: with no default privilege of its own for
// routines, PostgreSQL gives PUBLIC EXECUTE on every new one, which the migration job withdraws.
// It is asked only once a job has applied grants, so a pod that starts before an area's first job
// waits for it rather than refusing.
func dangerousDefaultPrivileges(db *gorm.DB, area string, role uint32, applied, auxiliary bool) ([]string, error) {
	schemaName, direct := "s.nspname", ""
	args := []any{area, role}
	if auxiliary {
		schemaName = "(SELECT nspname FROM pg_namespace WHERE oid = d.defaclnamespace)"
		direct = " OR a.grantee = ?::oid"
		args = append(args, role)
	}
	var held []string
	if err := db.Raw(`SELECT format('%s created by %s %s: %s to %s%s',
			CASE d.defaclobjtype WHEN 'r' THEN 'tables' WHEN 'S' THEN 'sequences' WHEN 'f' THEN 'routines'
			                     WHEN 'n' THEN 'schemas' ELSE d.defaclobjtype::text END,
			pg_get_userbyid(d.defaclrole),
			CASE WHEN d.defaclnamespace = 0 THEN 'in every schema' ELSE format('in %I', `+schemaName+`) END,
			a.privilege_type,
			CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE 'the login' END,
			CASE WHEN a.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END)
		FROM pg_default_acl d CROSS JOIN LATERAL aclexplode(d.defaclacl) a
		JOIN pg_namespace s ON s.nspname = ?
		WHERE a.grantee IN (?::oid, 0) AND d.defaclobjtype <> 'T'
		  AND (d.defaclnamespace = s.oid OR (d.defaclnamespace = 0 AND d.defaclrole = s.nspowner))`+direct+`
		ORDER BY 1`, args...).Scan(&held).Error; err != nil {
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
// whether lo_compat_privileges switches the checks off. Auxiliary logins also refuse SELECT.
// pg_largeobject_metadata is readable by
// every role; the data in pg_largeobject is not.
func heldLargeObjectPrivileges(db *gorm.DB, role uint32, auxiliary bool) ([]string, error) {
	read := ""
	if auxiliary {
		read = " OR a.privilege_type = 'SELECT'"
	}
	var held []string
	if err := db.Raw(`SELECT format('large object %s %s to %s%s', l.oid, a.privilege_type,
			CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE 'the login' END,
			CASE WHEN a.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END)
		FROM pg_largeobject_metadata l CROSS JOIN LATERAL aclexplode(l.lomacl) a
		WHERE a.grantee IN (?::oid, 0) AND (a.privilege_type = 'UPDATE' OR a.is_grantable`+read+`)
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
