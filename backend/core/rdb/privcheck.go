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
	// Check is the check's number, 1 to 8, as VerifyRuntimePrivileges documents them.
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
//     column level.
//  8. It has USAGE on its own schema. Inside it, on tables, columns and sequences: TRUNCATE,
//     REFERENCES, TRIGGER, MAINTAIN and any
//     sequence privilege but USAGE are refused always. When the schema's grant stamp is this
//     build's manifest digest — or there is no stamp — its privileges equal the manifest
//     exactly, an extra as much a refusal as a missing one. When the stamp is another build's,
//     nothing the manifest lists may be missing, and extras must be row-level; they are
//     reported, not refused, so a pod of the previous release survives the next release's job
//     (and a helm rollback, which runs no hook).
//
// It guards against mis-provisioning — an operator handing the area a superuser, the database
// owner, or a login that can become one. It is not what holds a compromised pod: Postgres is.
func VerifyRuntimePrivileges(ctx context.Context, db *gorm.DB, area string, manifest []Grant) (*PrivilegeReport, error) {
	if err := validateManifest(area, manifest); err != nil {
		return nil, err
	}
	return verifyPrivileges(ctx, db, area, manifest, true)
}

// verifyPrivileges runs checks 1-7 and, in every case, the always-refused half of check 8;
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
		report.StampMatched = cat.Stamp == "" || cat.Stamp == grantStamp(manifest)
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
