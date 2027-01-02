// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"gorm.io/gorm"
)

// Priv is one row privilege a runtime role may be granted on a table of its own area.
//
// 🔴 IT IS A CLOSED SET OF FOUR, AND WHAT IS MISSING IS THE POINT. TRUNCATE, REFERENCES and
// TRIGGER are not expressible: TRIGGER attaches code that runs as whoever next writes the
// table — the tenant purge, as the instance role — REFERENCES lets the role block another
// role's deletes with a foreign key, and TRUNCATE bypasses every row-level trigger and the
// audit journal. A manifest cannot ask for them, and the startup check refuses them whatever
// the manifest says.
type Priv uint8

const (
	PrivSelect Priv = iota + 1
	PrivInsert
	PrivUpdate
	PrivDelete
)

// String renders a privilege as Postgres spells it.
func (p Priv) String() string {
	switch p {
	case PrivSelect:
		return "SELECT"
	case PrivInsert:
		return "INSERT"
	case PrivUpdate:
		return "UPDATE"
	case PrivDelete:
		return "DELETE"
	default:
		return fmt.Sprintf("Priv(%d)", uint8(p))
	}
}

func (p Priv) valid() bool { return p >= PrivSelect && p <= PrivDelete }

// Grant is one table's entry in an area's runtime grants manifest.
//
// Privs are table-level. Columns are column-level grants for privileges NOT held at table level
// (DELETE has no column form). Sequences grants USAGE — nextval and currval, never setval — on
// every sequence the table owns (a serial or identity column), which is what an INSERT into
// such a table needs.
type Grant struct {
	Table     string
	Privs     []Priv
	Columns   map[Priv][]string
	Sequences bool
}

// AreaRoleName is the runtime login of an area that serves in ModeVerifyOnly:
// `<instance>_<area>`. Instance names are `[a-z0-9-]`, so the underscore cannot collide with
// another instance's own login; every statement quotes it, because instance names carry `-`.
func AreaRoleName(instance, area string) string { return instance + "_" + area }

// ManifestDigest is a stable digest of a manifest: order-insensitive in tables, privileges and
// columns, and sensitive to every grant. The migration job stamps it on the schema, and a
// serving pod compares it with its own to decide how strictly check 8 applies.
func ManifestDigest(manifest []Grant) string {
	keys := sortedKeys(expectedKeys(manifest, nil))
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
	}
	// Sequences are a flag per table, not a catalog fact, so the flag itself is digested.
	for _, g := range sortedGrants(manifest) {
		if g.Sequences {
			h.Write([]byte("sequences " + g.Table))
			h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// grantStampPrefix starts the schema comment the migration job writes. COMMENT ON SCHEMA needs
// ownership, so the runtime role, which owns nothing, cannot forge it.
const grantStampPrefix = "devicechain runtime grants digest="

func grantStamp(manifest []Grant) string { return grantStampPrefix + ManifestDigest(manifest) }

// grantsApplied reports whether a schema comment is a migration job's grant stamp: whether
// ApplyRuntimeGrants has ever committed on the schema. The stamp is written in the same
// transaction as the role's USAGE, so an unstamped schema is one whose runtime role has never
// been granted anything by a job.
func grantsApplied(stamp string) bool { return strings.HasPrefix(stamp, grantStampPrefix) }

// foreignGrantStamp reports whether a schema comment is a WELL-FORMED grant stamp of a
// different manifest: the only state in which a verify-only start tolerates extra row
// privileges (a newer build's job ran before this pod was replaced). An absent comment, an
// unrelated one (an operator's description of the schema) and a malformed stamp are not a
// job's word about the grants, so they are held to exact equality like this build's own.
func foreignGrantStamp(comment string, manifest []Grant) bool {
	if comment == grantStamp(manifest) || !strings.HasPrefix(comment, grantStampPrefix) {
		return false
	}
	digest := strings.TrimPrefix(comment, grantStampPrefix)
	if len(digest) != hex.EncodedLen(sha256.Size) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// ValidateManifest is the shape check the migration job and a verify-only pod apply to an area's
// runtime grants before they connect, exported so an area can hold its own manifest to it in a
// unit test rather than finding out at its first verify-only start.
func ValidateManifest(area string, manifest []Grant) error { return validateManifest(area, manifest) }

// validateManifest refuses a manifest a verify-only area cannot run on. Beyond shape, it requires
// the three grants every verify-only area needs whatever its own tables are: SELECT on its
// migration table (to see the chain is applied), INSERT and SELECT with sequences on the audit
// journal (the audit callbacks write it on every mutation, RETURNING its key) and SELECT on the
// erasure fence (the fence callback
// reads it on every tenant-scoped write).
func validateManifest(area string, manifest []Grant) error {
	return validateRoleManifest(area, manifest, runtimeLogin)
}

type grantTarget int

const (
	runtimeLogin grantTarget = iota
	auxiliaryLogin
)

func validateRoleManifest(area string, manifest []Grant, target grantTarget) error {
	if len(manifest) == 0 {
		return fmt.Errorf("%s: a verify-only area must declare its runtime grants; none were given", area)
	}
	seen := map[string]bool{}
	byTable := map[string]Grant{}
	for _, g := range manifest {
		if strings.TrimSpace(g.Table) == "" {
			return fmt.Errorf("%s: a runtime grant names no table", area)
		}
		if seen[g.Table] {
			return fmt.Errorf("%s: table %q appears twice in the runtime grants", area, g.Table)
		}
		seen[g.Table] = true
		byTable[g.Table] = g
		table := map[Priv]bool{}
		for _, p := range g.Privs {
			if !p.valid() {
				return fmt.Errorf("%s: table %q: %v is not a grantable row privilege", area, g.Table, p)
			}
			table[p] = true
		}
		if len(g.Privs) == 0 && len(g.Columns) == 0 {
			return fmt.Errorf("%s: table %q is listed with no privilege", area, g.Table)
		}
		for p, cols := range g.Columns {
			if !p.valid() || p == PrivDelete {
				return fmt.Errorf("%s: table %q: %v has no column form", area, g.Table, p)
			}
			if table[p] {
				return fmt.Errorf("%s: table %q: %v is granted on the table and on columns", area, g.Table, p)
			}
			if len(cols) == 0 {
				return fmt.Errorf("%s: table %q: column %v lists no column", area, g.Table, p)
			}
			for _, c := range cols {
				if strings.TrimSpace(c) == "" {
					return fmt.Errorf("%s: table %q: an empty column name", area, g.Table)
				}
			}
		}
	}
	if target == auxiliaryLogin {
		return nil
	}
	need := func(table string, p Priv, seqs bool) error {
		g, ok := byTable[table]
		has := false
		for _, q := range g.Privs {
			has = has || q == p
		}
		if !ok || !has || (seqs && !g.Sequences) {
			what := p.String()
			if seqs {
				what += " with its sequences"
			}
			return fmt.Errorf("%s: the runtime grants must give %s on %q; every verify-only area "+
				"needs it", area, what, table)
		}
		return nil
	}
	if err := need(MigrationTableName(area), PrivSelect, false); err != nil {
		return err
	}
	if err := need(auditEventsTable, PrivInsert, true); err != nil {
		return err
	}
	// SELECT as well: the journal's INSERT returns its key, and RETURNING reads the row.
	if err := need(auditEventsTable, PrivSelect, false); err != nil {
		return err
	}
	return need(FenceTable, PrivSelect, false)
}

func sortedGrants(manifest []Grant) []Grant {
	out := append([]Grant(nil), manifest...)
	sort.Slice(out, func(i, j int) bool { return out[i].Table < out[j].Table })
	return out
}

// Privilege keys. A role's effective privileges inside its area schema, and the manifest's
// expectation of them, are both rendered as sets of these strings, so check 8 and the job's
// read-back are one comparison.
func tableKey(table, priv string) string       { return "table " + table + " " + priv }
func columnKey(table, col, priv string) string { return "column " + table + "." + col + " " + priv }
func sequenceKey(seq, priv string) string      { return "sequence " + seq + " " + priv }

// rowLevel reports whether a privilege key is row access only: SELECT, INSERT, UPDATE or DELETE
// on a table, SELECT, INSERT or UPDATE on a column, or USAGE on a sequence. Everything else —
// TRUNCATE, REFERENCES, TRIGGER, a sequence's UPDATE (setval) or SELECT — is not, and is refused
// in every state.
func rowLevel(key string) bool {
	fields := strings.Fields(key)
	if len(fields) != 3 {
		return false
	}
	switch fields[0] {
	case "table":
		switch fields[2] {
		case "SELECT", "INSERT", "UPDATE", "DELETE":
			return true
		}
	case "column":
		switch fields[2] {
		case "SELECT", "INSERT", "UPDATE":
			return true
		}
	case "sequence":
		return fields[2] == "USAGE"
	}
	return false
}

// expectedKeys renders a manifest as privilege keys. sequences maps a table to the sequences it
// owns; nil leaves sequences out (the digest digests the flag instead).
func expectedKeys(manifest []Grant, sequences map[string][]string) map[string]bool {
	want := map[string]bool{}
	for _, g := range manifest {
		for _, p := range g.Privs {
			want[tableKey(g.Table, p.String())] = true
		}
		for p, cols := range g.Columns {
			for _, c := range cols {
				want[columnKey(g.Table, c, p.String())] = true
			}
		}
		if g.Sequences {
			for _, s := range sequences[g.Table] {
				want[sequenceKey(s, "USAGE")] = true
			}
		}
	}
	return want
}

// privilegeDiff compares effective privileges with a manifest's expectation.
type privilegeDiff struct {
	Missing []string
	Extra   []string
}

func diffPrivileges(want, have map[string]bool) privilegeDiff {
	var d privilegeDiff
	for _, k := range sortedKeys(want) {
		if !have[k] && !tablePrivilegeCovers(k, have) {
			d.Missing = append(d.Missing, k)
		}
	}
	for _, k := range sortedKeys(have) {
		if !want[k] {
			d.Extra = append(d.Extra, k)
		}
	}
	return d
}

// tablePrivilegeCovers reports whether a wanted column key is satisfied by the same privilege
// held on the whole table. The catalog reader lists a column privilege only where the table
// privilege is not held, so a newer job that widened a column grant to the table would
// otherwise leave an older pod's column requirement looking missing though its access grew.
func tablePrivilegeCovers(key string, have map[string]bool) bool {
	fields := strings.Fields(key)
	if len(fields) != 3 || fields[0] != "column" {
		return false
	}
	table, _, ok := strings.Cut(fields[1], ".")
	return ok && have[tableKey(table, fields[2])]
}

// areaCatalog is what the catalog says about one area schema for one role.
type areaCatalog struct {
	// Have is the role's EFFECTIVE privileges on the schema's relations and sequences: what it
	// can do, counting grants to PUBLIC and through any role it is a member of, read with the
	// has_*_privilege functions rather than from ACLs. A column privilege is listed only where
	// the same privilege is not held on the whole table.
	Have map[string]bool
	// Sequences maps each table to the sequences it owns (serial and identity columns).
	Sequences map[string][]string
	// Relations is every relation and sequence name in the schema.
	Relations map[string]bool
	// Columns maps each relation to its live columns.
	Columns map[string]map[string]bool
	// Stamp is the schema's comment: the migration job's grant stamp, or "".
	Stamp string
}

// readAreaCatalog reads an area schema's catalog for role, a role-valued SQL expression bound as
// an OID (the caller passes the OID it looked up, or current_user's).
func readAreaCatalog(ctx context.Context, db *gorm.DB, schema string, role uint32) (*areaCatalog, error) {
	cat := &areaCatalog{
		Have:      map[string]bool{},
		Sequences: map[string][]string{},
		Relations: map[string]bool{},
		Columns:   map[string]map[string]bool{},
	}
	db = db.WithContext(ctx)

	type relPriv struct {
		Relname string
		Priv    string
	}
	var tablePrivs []relPriv
	if err := db.Raw(`SELECT c.relname, p.priv
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['SELECT','INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER']) AS p(priv)
		WHERE n.nspname = ? AND c.relkind IN ('r','p','v','m','f')
		  AND has_table_privilege(?::oid, c.oid, p.priv)`, schema, role).Scan(&tablePrivs).Error; err != nil {
		return nil, fmt.Errorf("reading table privileges in %q: %w", schema, err)
	}
	for _, r := range tablePrivs {
		cat.Have[tableKey(r.Relname, r.Priv)] = true
	}
	// PostgreSQL 17 added MAINTAIN (VACUUM, ANALYZE, REINDEX, CLUSTER, LOCK TABLE). No runtime
	// role needs it, and an older server rejects the name, so it is asked only where it exists.
	maintain, err := hasMaintainPrivilege(db)
	if err != nil {
		return nil, err
	}
	if maintain {
		var held []string
		if err := db.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = ? AND c.relkind IN ('r','p','v','m','f')
			  AND has_table_privilege(?::oid, c.oid, 'MAINTAIN')`, schema, role).Scan(&held).Error; err != nil {
			return nil, fmt.Errorf("reading MAINTAIN privileges in %q: %w", schema, err)
		}
		for _, r := range held {
			cat.Have[tableKey(r, "MAINTAIN")] = true
		}
	}

	type colPriv struct {
		Relname string
		Attname string
		Priv    string
	}
	var colPrivs []colPriv
	if err := db.Raw(`SELECT c.relname, a.attname, p.priv
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
		CROSS JOIN unnest(ARRAY['SELECT','INSERT','UPDATE','REFERENCES']) AS p(priv)
		WHERE n.nspname = ? AND c.relkind IN ('r','p','v','m','f')
		  AND NOT has_table_privilege(?::oid, c.oid, p.priv)
		  AND has_column_privilege(?::oid, c.oid, a.attnum, p.priv)`, schema, role, role).
		Scan(&colPrivs).Error; err != nil {
		return nil, fmt.Errorf("reading column privileges in %q: %w", schema, err)
	}
	for _, r := range colPrivs {
		cat.Have[columnKey(r.Relname, r.Attname, r.Priv)] = true
	}

	var seqPrivs []relPriv
	if err := db.Raw(`SELECT c.relname, p.priv
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['USAGE','SELECT','UPDATE']) AS p(priv)
		WHERE n.nspname = ? AND c.relkind = 'S'
		  AND has_sequence_privilege(?::oid, c.oid, p.priv)`, schema, role).Scan(&seqPrivs).Error; err != nil {
		return nil, fmt.Errorf("reading sequence privileges in %q: %w", schema, err)
	}
	for _, r := range seqPrivs {
		cat.Have[sequenceKey(r.Relname, r.Priv)] = true
	}

	type owned struct {
		Seq   string
		Table string
	}
	var owns []owned
	if err := db.Raw(`SELECT s.relname AS seq, t.relname AS "table"
		FROM pg_depend d
		JOIN pg_class s ON s.oid = d.objid AND s.relkind = 'S'
		JOIN pg_class t ON t.oid = d.refobjid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE d.classid = 'pg_class'::regclass AND d.refclassid = 'pg_class'::regclass
		  AND d.deptype IN ('a','i') AND n.nspname = ?
		ORDER BY 1`, schema).Scan(&owns).Error; err != nil {
		return nil, fmt.Errorf("reading the sequences owned by tables in %q: %w", schema, err)
	}
	for _, o := range owns {
		cat.Sequences[o.Table] = append(cat.Sequences[o.Table], o.Seq)
	}

	type relCol struct {
		Relname string
		Attname *string
	}
	var rels []relCol
	if err := db.Raw(`SELECT c.relname, a.attname
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
		WHERE n.nspname = ? AND c.relkind IN ('r','p','v','m','f','S')`, schema).Scan(&rels).Error; err != nil {
		return nil, fmt.Errorf("reading the relations in %q: %w", schema, err)
	}
	for _, r := range rels {
		cat.Relations[r.Relname] = true
		if r.Attname != nil {
			if cat.Columns[r.Relname] == nil {
				cat.Columns[r.Relname] = map[string]bool{}
			}
			cat.Columns[r.Relname][*r.Attname] = true
		}
	}

	var stamp *string
	if err := db.Raw(`SELECT obj_description(oid, 'pg_namespace') FROM pg_namespace WHERE nspname = ?`,
		schema).Scan(&stamp).Error; err != nil {
		return nil, fmt.Errorf("reading the grant stamp of %q: %w", schema, err)
	}
	if stamp != nil {
		cat.Stamp = *stamp
	}
	return cat, nil
}

// checkManifestTables refuses a manifest naming a table or column the schema does not hold. A
// grant to nothing is a manifest out of step with its chain, which is a bug to see, not skip.
func checkManifestTables(area string, manifest []Grant, cat *areaCatalog) error {
	for _, g := range sortedGrants(manifest) {
		if !cat.Relations[g.Table] {
			return fmt.Errorf("%s: the runtime grants name table %q, which the schema does not hold",
				area, g.Table)
		}
		for _, cols := range g.Columns {
			for _, c := range cols {
				if !cat.Columns[g.Table][c] {
					return fmt.Errorf("%s: the runtime grants name column %q of %q, which does not exist",
						area, c, g.Table)
				}
			}
		}
	}
	return nil
}

// ApplyRuntimeGrants brings role's privileges in the area schema to exactly manifest, in one
// transaction, as the schema's owner (the instance role). The caller holds the migration
// advisory lock; RunMigrate does.
//
//  1. Refuse, printing the provisioning statements, if the role does not exist.
//  2. REVOKE ALL on every table, sequence and routine in the schema, from the role and from
//     PUBLIC (revoking a table privilege revokes its column privileges too). A routine is
//     executable by PUBLIC by default, and a SECURITY DEFINER one runs as its owner; the
//     manifest grants no routine.
//  3. REVOKE ALL ON SCHEMA from the role and from PUBLIC, and reset the owner's default
//     privileges (defaultPrivilegeResets) so no new object grants either anything.
//  4. REVOKE CREATE ON SCHEMA public FROM PUBLIC (a no-op where the default already withholds it).
//  5. GRANT USAGE ON SCHEMA to the role.
//  6. One GRANT per manifest entry: table-level, column-level, and USAGE on owned sequences.
//  7. Stamp the manifest digest on the schema (COMMENT ON SCHEMA: only the owner can).
//  8. Read back: the role's effective privileges equal the manifest in both directions, and it
//     holds CREATE on no schema.
//
// A table a later migration adds gets no grant until the manifest lists it, which is the
// direction that fails closed — and the job resets the default privileges BEFORE its chain as
// well as here, so no default reopens one in the window between a migration creating it and
// this transaction.
func ApplyRuntimeGrants(ctx context.Context, db *gorm.DB, area, role string, manifest []Grant) error {
	return applyRoleGrants(ctx, db, area, role, manifest, runtimeLogin)
}

// ApplyAuxiliaryGrants reconciles a separate, pre-provisioned login under
// the owner's migration lock. Only the main job manages PUBLIC and the stamp.
// VerifyAuxiliaryPrivileges must then pass on the login's actual pool.
func ApplyAuxiliaryGrants(ctx context.Context, db *gorm.DB, area, role string, manifest []Grant) error {
	return applyRoleGrants(ctx, db, area, role, manifest, auxiliaryLogin)
}

func applyRoleGrants(ctx context.Context, db *gorm.DB, area, role string, manifest []Grant, target grantTarget) error {
	if err := validateRoleManifest(area, manifest, target); err != nil {
		return err
	}
	schema := QuoteIdentifier(area)
	quotedRole := QuoteIdentifier(role)
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		oid, err := grantRoleOID(tx, area, role, target)
		if err != nil {
			return err
		}
		cat, err := readAreaCatalog(ctx, tx, area, oid)
		if err != nil {
			return err
		}
		if err := checkManifestTables(area, manifest, cat); err != nil {
			return err
		}

		from := quotedRole
		if target == runtimeLogin {
			from += ", PUBLIC"
		}
		stmts := []string{
			fmt.Sprintf(`REVOKE ALL ON ALL TABLES IN SCHEMA %s FROM %s`, schema, from),
			fmt.Sprintf(`REVOKE ALL ON ALL SEQUENCES IN SCHEMA %s FROM %s`, schema, from),
			fmt.Sprintf(`REVOKE ALL ON ALL ROUTINES IN SCHEMA %s FROM %s`, schema, from),
			fmt.Sprintf(`REVOKE ALL ON SCHEMA %s FROM %s`, schema, from),
		}
		if target == runtimeLogin {
			stmts = append(stmts, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`)
		}
		stmts = append(stmts, fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s`, schema, quotedRole))
		for _, g := range sortedGrants(manifest) {
			table := schema + "." + QuoteIdentifier(g.Table)
			if len(g.Privs) > 0 {
				privs := make([]string, 0, len(g.Privs))
				for _, p := range g.Privs {
					privs = append(privs, p.String())
				}
				sort.Strings(privs)
				stmts = append(stmts, fmt.Sprintf(`GRANT %s ON TABLE %s TO %s`,
					strings.Join(privs, ", "), table, quotedRole))
			}
			colPrivs := make([]Priv, 0, len(g.Columns))
			for p := range g.Columns {
				colPrivs = append(colPrivs, p)
			}
			sort.Slice(colPrivs, func(i, j int) bool { return colPrivs[i] < colPrivs[j] })
			for _, p := range colPrivs {
				cols := make([]string, 0, len(g.Columns[p]))
				for _, c := range g.Columns[p] {
					cols = append(cols, QuoteIdentifier(c))
				}
				sort.Strings(cols)
				stmts = append(stmts, fmt.Sprintf(`GRANT %s (%s) ON TABLE %s TO %s`,
					p, strings.Join(cols, ", "), table, quotedRole))
			}
			if g.Sequences {
				for _, s := range cat.Sequences[g.Table] {
					stmts = append(stmts, fmt.Sprintf(`GRANT USAGE ON SEQUENCE %s.%s TO %s`,
						schema, QuoteIdentifier(s), quotedRole))
				}
			}
		}
		stmts = append(stmts, resetDefaultsFor(schema, from)...)
		if target == runtimeLogin {
			stmts = append(stmts, fmt.Sprintf(`COMMENT ON SCHEMA %s IS %s`, schema,
				quoteLiteral(grantStamp(manifest))))
		}
		for _, s := range stmts {
			if err := tx.Exec(s).Error; err != nil {
				return fmt.Errorf("%s: applying runtime grants (%s): %w", area, s, err)
			}
		}

		after, err := readAreaCatalog(ctx, tx, area, oid)
		if err != nil {
			return err
		}
		d := diffPrivileges(expectedKeys(manifest, after.Sequences), after.Have)
		if len(d.Missing) > 0 || len(d.Extra) > 0 {
			return fmt.Errorf("%s: after applying the runtime grants, %q holds privileges that do "+
				"not equal the manifest (missing: %s; extra: %s) — something outside this job grants "+
				"them, such as membership in a role that holds them or a grant to PUBLIC elsewhere",
				area, role, joinLimited(d.Missing, 8), joinLimited(d.Extra, 8))
		}
		var creatable []string
		if err := tx.Raw(`SELECT nspname FROM pg_namespace WHERE has_schema_privilege(?::oid, oid, 'CREATE')
			ORDER BY 1`, oid).Scan(&creatable).Error; err != nil {
			return fmt.Errorf("reading back schema CREATE for %q: %w", role, err)
		}
		if len(creatable) > 0 {
			return fmt.Errorf("%s: after applying the runtime grants, %q can still create objects in "+
				"schema(s) %s", area, role, joinLimited(creatable, 8))
		}
		return nil
	})
}

// runtimeRoleOID looks up the runtime role, refusing — with the statements that provision it —
// when it does not exist.
func runtimeRoleOID(tx *gorm.DB, area, role string) (uint32, error) {
	return grantRoleOID(tx, area, role, runtimeLogin)
}

func grantRoleOID(tx *gorm.DB, area, role string, target grantTarget) (uint32, error) {
	var oids []uint32
	if err := tx.Raw(`SELECT oid FROM pg_roles WHERE rolname = ?`, role).Scan(&oids).Error; err != nil {
		return 0, fmt.Errorf("looking up the runtime role %q: %w", role, err)
	}
	if target == auxiliaryLogin {
		if len(oids) != 1 {
			return 0, fmt.Errorf("%s: auxiliary login %q must already exist", area, role)
		}
		var instance string
		if err := tx.Raw(`SELECT current_database()`).Row().Scan(&instance); err != nil {
			return 0, err
		}
		if role == AreaRoleName(instance, area) || role == instance {
			return 0, fmt.Errorf("%s: auxiliary login must be separate from the runtime and owner logins", area)
		}
	}
	if len(oids) != 1 {
		var instance string
		if err := tx.Raw(`SELECT current_database()`).Scan(&instance).Error; err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("%s: the area's database login %q does not exist, so the migration job "+
			"cannot grant it anything and the area's pods could not sign in. It is created before the "+
			"migration job runs: `dcctl install` and `dcctl upgrade` create it and its Secret; an instance "+
			"managed without dcctl creates it with:\n%s", area, role, ProvisioningStatements(instance, area))
	}
	return oids[0], nil
}

// defaultPrivilegeResets are the statements that withdraw, from the runtime role and PUBLIC,
// every default privilege the current role (the schema's owner, as the migration job) holds over
// what it creates: for every schema, and for the area's schema. A default privilege applies the
// moment an object is created, so one granting TRUNCATE to PUBLIC would reach a table a migration
// creates while pods already serve, before the job's grants transaction takes it away.
//
// Routines need the every-schema form: PostgreSQL's built-in default gives PUBLIC EXECUTE on a new
// routine, and a per-schema default can only add to the built-in one, never withdraw from it.
// Types are left alone: USAGE on a type reads and writes nothing.
func defaultPrivilegeResets(schema, quotedRole string) []string {
	return resetDefaultsFor(schema, quotedRole+", PUBLIC")
}

func resetDefaultsFor(schema, grantees string) []string {
	out := make([]string, 0, 7)
	for _, kind := range []string{"TABLES", "SEQUENCES", "ROUTINES", "SCHEMAS"} {
		out = append(out, fmt.Sprintf(`ALTER DEFAULT PRIVILEGES REVOKE ALL ON %s FROM %s`, kind, grantees))
	}
	for _, kind := range []string{"TABLES", "SEQUENCES", "ROUTINES"} {
		out = append(out, fmt.Sprintf(`ALTER DEFAULT PRIVILEGES IN SCHEMA %s REVOKE ALL ON %s FROM %s`,
			schema, kind, grantees))
	}
	return out
}

// normalizeDefaultPrivileges runs defaultPrivilegeResets in one transaction. The migration job
// calls it under the migration lock BEFORE the core tables and the chain, so nothing they create
// is born with a grant to the runtime role or PUBLIC; ApplyRuntimeGrants repeats it after.
func normalizeDefaultPrivileges(ctx context.Context, db *gorm.DB, area, role string) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := runtimeRoleOID(tx, area, role); err != nil {
			return err
		}
		for _, s := range defaultPrivilegeResets(QuoteIdentifier(area), QuoteIdentifier(role)) {
			if err := tx.Exec(s).Error; err != nil {
				return fmt.Errorf("%s: resetting default privileges before migrating (%s): %w", area, s, err)
			}
		}
		return nil
	})
}

// quoteLiteral renders a SQL string literal. Only ever given text this package builds (the
// stamp); COMMENT takes no bind parameter, which is why it is a literal at all.
func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// ProvisioningStatements are the statements that create an area's runtime login, as printed by
// every refusal. They carry the expected role name and a placeholder where the password
// verifier goes — never a password. dcctl runs the equivalent; a self-managed database runs
// these, and the same startup verification decides.
func ProvisioningStatements(instance, area string) string {
	role := QuoteIdentifier(AreaRoleName(instance, area))
	return strings.Join([]string{
		fmt.Sprintf("  CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT "+
			"NOREPLICATION NOBYPASSRLS CONNECTION LIMIT <n> PASSWORD '<scram-sha-256 verifier>';", role),
		"  -- grant this role no role, and grant it to no role",
		fmt.Sprintf("  GRANT CONNECT ON DATABASE %s TO %s;  -- as the instance role, the database owner",
			QuoteIdentifier(instance), role),
		fmt.Sprintf("  -- schema, table and sequence privileges are applied by the area's migration job (`%s migrate`)", area),
	}, "\n")
}

// hasMaintainPrivilege reports whether the server knows the MAINTAIN table privilege
// (PostgreSQL 17 and later).
func hasMaintainPrivilege(db *gorm.DB) (bool, error) {
	var version int
	if err := db.Raw(`SELECT current_setting('server_version_num')::int`).Scan(&version).Error; err != nil {
		return false, fmt.Errorf("reading the server version: %w", err)
	}
	return version >= 170000, nil
}
