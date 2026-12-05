// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Schema is device-state's schema, the one the exclusion protects as a whole.
const Schema = "device-state"

// ErrLegacyCanWrite is matched (errors.Is) by every refusal that found a way for the legacy
// database role — the instance login a v1.12 pod or an `off` pod signs in as — to change
// device-state's rows.
var ErrLegacyCanWrite = errors.New("legacy database role can write device-state")

// ErrExclusionUnverifiable is matched (errors.Is) when the exclusion could not be decided: the
// legacy role is unnamed or unknown, or the catalog could not be read. Unverifiable refuses,
// exactly as a found write path does.
var ErrExclusionUnverifiable = errors.New("database exclusion of the legacy role could not be verified")

// ExclusionError names every write path the check found, sorted. Its message starts
// `projection.deviceAffinity=on refused: legacy database role "<role>" can ...`.
type ExclusionError struct {
	Role  string
	Paths []string
}

func (e *ExclusionError) Error() string {
	shown := e.Paths
	more := ""
	if len(shown) > 4 {
		more = fmt.Sprintf(" (and %d more)", len(shown)-4)
		shown = shown[:4]
	}
	return fmt.Sprintf("projection.deviceAffinity=on refused: legacy database role %q %s%s. Affinity needs the "+
		"instance login that v1.12 and off pods use to be limited to the tenant purge routines in schema %q: revoke the extra access, or run "+
		"the affinity bootstrap on a fresh instance", e.Role, strings.Join(shown, "; "), more, Schema)
}

// Is makes errors.Is(err, ErrLegacyCanWrite) true.
func (e *ExclusionError) Is(target error) bool { return target == ErrLegacyCanWrite }

func unverifiable(format string, args ...any) error {
	return fmt.Errorf("projection.deviceAffinity=on refused: %w: %s", ErrExclusionUnverifiable, fmt.Sprintf(format, args...))
}

// Walk rewrite dependencies outwards from the protected relations. UNION visits
// each view/base pair once, even if several rule paths lead to the same view.
const viewDependentsCTE = `
view_dependents(view_oid, base_name) AS (
	SELECT oid, name FROM rels
	UNION
	SELECT e.view_oid, w.base_name
	FROM view_dependents w JOIN view_edges e ON e.referenced_oid = w.view_oid)`

// exclusionQuery lists, as sentences, every way the legacy role can change the schema's rows.
// It asks the catalog about another role, which needs no privilege, so the runtime login runs it.
//
// The roles considered are every role the legacy role is a MEMBER of, directly or through a
// chain, with or without INHERIT — pg_has_role's MEMBER is what SET ROLE can reach — and itself.
// has_table_privilege already counts what PUBLIC and pg_write_all_data give. For each such role:
//
//   - owning the schema, or any relation, routine or type in it: an owner can grant itself
//     anything, and a routine's owner can redefine what a trigger runs as the writer;
//   - CREATE on the schema;
//   - INSERT, UPDATE, DELETE, TRUNCATE, TRIGGER or REFERENCES on any relation in it, at table or
//     column level — TRIGGER attaches code that runs as whoever writes next, REFERENCES lets it
//     block the writer's deletes — whether or not it also holds USAGE on the schema: an inert
//     grant is one GRANT USAGE away from live;
//   - UPDATE (setval) on any sequence in it;
//   - owning a routine any trigger on the schema's tables calls, wherever the routine lives;
//   - writing a view outside the schema whose rules depend on one of the schema's relations,
//     directly or through other views: writes through a view can use the view owner's privileges.
//
// The separate definer check looks across the database, including routines in other
// schemas. Within device-state even EXECUTE on an extra invoker routine is refused.
const exclusionQuery = `
WITH RECURSIVE legacy AS (SELECT oid FROM pg_roles WHERE rolname = @legacy),
reach AS (
	SELECT r.oid, CASE WHEN r.oid = l.oid THEN '' ELSE ' through role ' || quote_ident(r.rolname) END AS via
	FROM pg_roles r CROSS JOIN legacy l WHERE pg_has_role(l.oid, r.oid, 'MEMBER')),
nsp AS (SELECT oid, nspowner FROM pg_namespace WHERE nspname = @schema),
rels AS (
	SELECT c.oid, c.relkind, quote_ident(@schema) || '.' || quote_ident(c.relname) AS name, c.relowner
	FROM pg_class c JOIN nsp ON c.relnamespace = nsp.oid WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')),
view_edges AS (
	SELECT rw.ev_class AS view_oid, d.refobjid AS referenced_oid
	FROM pg_rewrite rw JOIN pg_class v ON v.oid = rw.ev_class
	JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = rw.oid AND d.refclassid = 'pg_class'::regclass
	WHERE v.relkind = 'v' AND d.refobjid <> rw.ev_class),
` + viewDependentsCTE + `,
paths AS (
	SELECT 'owns schema ' || quote_ident(@schema) || reach.via AS path
	FROM nsp JOIN reach ON reach.oid = nsp.nspowner
	UNION
	SELECT 'can CREATE in schema ' || quote_ident(@schema) || reach.via
	FROM nsp CROSS JOIN reach WHERE has_schema_privilege(reach.oid, nsp.oid, 'CREATE')
	UNION
	SELECT 'owns ' || rels.name || reach.via FROM rels JOIN reach ON reach.oid = rels.relowner
	UNION
	SELECT 'owns routine ' || p.oid::regprocedure::text || reach.via
	FROM pg_proc p JOIN nsp ON p.pronamespace = nsp.oid JOIN reach ON reach.oid = p.proowner
	UNION
	SELECT 'can EXECUTE ' || p.oid::regprocedure::text || reach.via
	FROM pg_proc p JOIN nsp ON p.pronamespace = nsp.oid CROSS JOIN reach
	WHERE NOT p.prosecdef AND has_function_privilege(reach.oid, p.oid, 'EXECUTE')
	UNION
	SELECT 'owns type ' || quote_ident(@schema) || '.' || quote_ident(t.typname) || reach.via
	FROM pg_type t JOIN nsp ON t.typnamespace = nsp.oid JOIN reach ON reach.oid = t.typowner
	WHERE t.typrelid = 0 OR NOT EXISTS (SELECT 1 FROM rels WHERE rels.oid = t.typrelid)
	UNION
	SELECT 'can ' || priv || ' ' || rels.name || reach.via
	FROM rels CROSS JOIN reach
	CROSS JOIN unnest(ARRAY['INSERT', 'UPDATE', 'DELETE', 'TRUNCATE', 'TRIGGER', 'REFERENCES']) AS priv
	WHERE rels.relkind IN ('r', 'p', 'v', 'f') AND has_table_privilege(reach.oid, rels.oid, priv)
	UNION
	SELECT 'can ' || priv || ' a column of ' || rels.name || reach.via
	FROM rels CROSS JOIN reach CROSS JOIN unnest(ARRAY['INSERT', 'UPDATE', 'REFERENCES']) AS priv
	WHERE rels.relkind IN ('r', 'p', 'v', 'f') AND NOT has_table_privilege(reach.oid, rels.oid, priv)
		AND has_any_column_privilege(reach.oid, rels.oid, priv)
	UNION
	SELECT 'can UPDATE (setval) sequence ' || rels.name || reach.via
	FROM rels CROSS JOIN reach WHERE rels.relkind = 'S' AND has_sequence_privilege(reach.oid, rels.oid, 'UPDATE')
	UNION
	SELECT 'owns routine ' || p.oid::regprocedure::text || ', which trigger ' || quote_ident(tg.tgname) ||
		' on ' || rels.name || ' calls' || reach.via
	FROM pg_trigger tg JOIN rels ON rels.oid = tg.tgrelid JOIN pg_proc p ON p.oid = tg.tgfoid
	JOIN reach ON reach.oid = p.proowner
	UNION
	SELECT 'can ' || priv || ' view ' || v.oid::regclass::text || ', which reads ' || w.base_name || reach.via
	FROM view_dependents w JOIN pg_class v ON v.oid = w.view_oid
	CROSS JOIN reach CROSS JOIN unnest(ARRAY['INSERT', 'UPDATE', 'DELETE']) AS priv
	WHERE v.relkind = 'v' AND v.relnamespace <> (SELECT oid FROM nsp)
		AND CASE WHEN has_table_privilege(reach.oid, v.oid, priv) THEN true
			WHEN priv = 'DELETE' THEN false ELSE has_any_column_privilege(reach.oid, v.oid, priv) END)
SELECT path FROM paths ORDER BY path`

type legacyRole struct {
	Oid        uint32
	Super      bool
	CreateRole bool
	Self       bool
}

// VerifyExclusion refuses unless legacyRole — the instance login that v1.12 and `off` pods sign
// in as — can change device-state's rows only through the approved tenant purge
// routines. It reads only the catalog. It refuses (ErrExclusionUnverifiable) when legacyRole is empty or
// names no role, and (ErrLegacyCanWrite, an *ExclusionError naming every path) when:
//
//   - the legacy role is this session's own login;
//   - it is a superuser, or has CREATEROLE (before PostgreSQL 16 that alone can grant it any
//     role, and the check does not distinguish);
//   - any path exclusionQuery lists exists.
func VerifyExclusion(ctx context.Context, db *gorm.DB, legacy string) error {
	if legacy == "" {
		return unverifiable("the legacy database role is not named")
	}
	db = db.WithContext(ctx)
	var roles []legacyRole
	if err := db.Raw(`SELECT oid, rolsuper AS super, rolcreaterole AS create_role, rolname = current_user AS self `+
		`FROM pg_roles WHERE rolname = ?`, legacy).Scan(&roles).Error; err != nil {
		return unverifiable("reading role %q: %v", legacy, err)
	}
	if len(roles) != 1 {
		return unverifiable("the legacy database role %q does not exist", legacy)
	}
	r := roles[0]
	var paths []string
	if r.Self {
		paths = append(paths, "is this pod's own login")
	}
	if r.Super {
		paths = append(paths, "is a superuser")
	}
	if r.CreateRole {
		paths = append(paths, "has CREATEROLE")
	}
	var found []string
	if err := db.Raw(exclusionQuery, map[string]any{"legacy": legacy, "schema": Schema}).Scan(&found).Error; err != nil {
		return unverifiable("reading what role %q can do in schema %q: %v", legacy, Schema, err)
	}
	var schemas int64
	if err := db.Raw(`SELECT count(*) FROM pg_namespace WHERE nspname = ?`, Schema).Scan(&schemas).Error; err != nil {
		return unverifiable("looking up schema %q: %v", Schema, err)
	}
	if schemas != 1 {
		return unverifiable("schema %q does not exist", Schema)
	}
	paths = append(paths, found...)
	definers, err := rdb.UnapprovedDefinerRoutines(db)
	if err != nil {
		return unverifiable("reading SECURITY DEFINER routines: %v", err)
	}
	for _, definer := range definers {
		paths = append(paths, "has an unapproved SECURITY DEFINER routine "+definer+" in its database")
	}
	if len(paths) > 0 {
		return &ExclusionError{Role: legacy, Paths: paths}
	}
	return nil
}
