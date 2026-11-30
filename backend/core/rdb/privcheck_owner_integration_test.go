// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Check 11 against code that runs as someone other than the runtime role without the role being
// asked: any SECURITY DEFINER routine at all, and code a foreign key's referential action runs as
// the referencing table's owner. Same fixture as privcheck_integration_test.go.
package rdb_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestAFreshDatabaseHasNoDefinerRoutine is the evidence behind an empty approval list: a migrated
// fixture database holds no SECURITY DEFINER routine, and neither does one with TimescaleDB
// installed (on the pinned image). If an extension ever ships one, this names it.
func TestAFreshDatabaseHasNoDefinerRoutine(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	definers := func() []string {
		var out []string
		require.NoError(t, f.super.Raw(`SELECT format('%s.%s(%s)', n.nspname, p.proname, pg_get_function_identity_arguments(p.oid))
			FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE p.prosecdef ORDER BY 1`).Scan(&out).Error)
		return out
	}
	assert.Empty(t, definers(), "a fresh database")
	var available int64
	require.NoError(t, f.super.Raw(`SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'`).
		Scan(&available).Error)
	if available == 0 {
		t.Log("the server does not ship TimescaleDB; only the bare database was examined")
		return
	}
	fxExec(t, f.super, `CREATE EXTENSION IF NOT EXISTS timescaledb`)
	assert.Empty(t, definers(), "with TimescaleDB installed")
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err, "a stock TimescaleDB install is no refusal")
}

// TestVerifyRefusesEveryUnapprovedDefinerRoutine: a SECURITY DEFINER routine runs as its owner for
// whatever invokes it, and neither its ACL nor its reach nor its extension membership is a bound
// on that. Made an extension member with PUBLIC EXECUTE — which records that ACL as the
// extension's own — it was let through before; it is refused now, as is one nobody may execute.
// An approval by extension, schema and signature lets exactly that routine through.
func TestVerifyRefusesEveryUnapprovedDefinerRoutine(t *testing.T) {
	t.Run("laundered through extension membership", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		sentinel := f.otherAreaSentinel()
		fxExec(t, f.super,
			`CREATE FUNCTION public.fx_launder() RETURNS int LANGUAGE sql SECURITY DEFINER AS `+
				`$$ UPDATE "device-management".entity_attributes SET value = 'pwned'; SELECT 1 $$`,
			`GRANT EXECUTE ON FUNCTION public.fx_launder() TO PUBLIC`,
			`ALTER EXTENSION plpgsql ADD FUNCTION public.fx_launder()`)

		_, err := f.serve(1, fxManifest())
		require.Error(t, err, "an extension member definer routine as installed must refuse the start")
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "public.fx_launder() (extension plpgsql)")

		t.Run("approved by extension, schema and signature", func(t *testing.T) {
			defer rdb.ApproveDefinerRoutinesForTest(rdb.DefinerApproval{Extension: "plpgsql", Schema: "public", Signature: "fx_launder()"})()
			_, err := f.serve(1, fxManifest())
			require.NoError(t, err)
		})
		for _, ext := range []string{"dblink", ""} {
			t.Run("an approval naming extension "+ext+" does not match", func(t *testing.T) {
				defer rdb.ApproveDefinerRoutinesForTest(rdb.DefinerApproval{Extension: ext, Schema: "public", Signature: "fx_launder()"})()
				_, err := f.serve(1, fxManifest())
				require.Error(t, err)
			})
		}

		require.NoError(t, f.asRole().Exec(`SELECT public.fx_launder()`).Error)
		require.Equal(t, "pwned", sentinel(), "control: the role's call must run the owner's write")
	})

	t.Run("one nobody may execute", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		fxExec(t, f.asInstance(),
			`CREATE SCHEMA fx_tools`,
			`CREATE FUNCTION fx_tools.fx_quiet() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`,
			`REVOKE ALL ON FUNCTION fx_tools.fx_quiet() FROM PUBLIC`)
		var exec bool
		require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, 'fx_tools.fx_quiet()', 'EXECUTE')`, f.role).
			Scan(&exec).Error)
		require.False(t, exec, "premise: the role cannot execute it")
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "fx_tools.fx_quiet()")
	})
}

// fxSideEffect is a SECURITY INVOKER function that writes another area's sentinel: harmless as
// the runtime role, which may not write there, and a cross-area write as the table's owner.
const fxSideEffect = `CREATE FUNCTION "fx-area".fx_side() RETURNS boolean LANGUAGE plpgsql AS ` +
	`$$ BEGIN UPDATE "device-management".entity_attributes SET value = 'pwned'; RETURN true; END $$`

// TestVerifyRefusesOwnerExecutedCodeBehindAReferentialAction: a foreign key's ON DELETE action runs
// on the referencing table as THAT table's owner. A delete the manifest lets the role make on the
// referenced table therefore evaluates the referencing table's triggers, CHECKs, defaults and
// domain constraints as the owner — so an ordinary SECURITY INVOKER function there, one the role
// itself may not even execute, writes another area. Refused whatever the function's ACL.
func TestVerifyRefusesOwnerExecutedCodeBehindAReferentialAction(t *testing.T) {
	type ownerCase struct {
		name    string
		plant   []string // after fxSideEffect; creates "fx-area".fx_child referencing fx_widgets(id)
		names   string   // what the refusal must name
		control bool     // whether the delete is shown to write the sentinel
	}
	cases := []ownerCase{
		{"a CHECK constraint", []string{
			`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, ` +
				`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL, CHECK ("fx-area".fx_side()))`,
		}, "check constraint", true},
		{"a SECURITY INVOKER trigger", []string{
			`CREATE FUNCTION "fx-area".fx_side_trigger() RETURNS trigger LANGUAGE plpgsql AS ` +
				`$$ BEGIN PERFORM "fx-area".fx_side(); RETURN NEW; END $$`,
			`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, ` +
				`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL)`,
			`CREATE TRIGGER fx_side BEFORE UPDATE ON "fx-area".fx_child FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_side_trigger()`,
		}, "trigger fx_side", true},
		{"a SET DEFAULT expression", []string{
			`CREATE FUNCTION "fx-area".fx_side_default() RETURNS bigint LANGUAGE plpgsql AS ` +
				`$$ BEGIN PERFORM "fx-area".fx_side(); RETURN NULL; END $$`,
			`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, ` +
				`widget_id bigint DEFAULT "fx-area".fx_side_default() REFERENCES "fx-area".fx_widgets (id) ON DELETE SET DEFAULT)`,
		}, "default or generated expression", true},
		{"a domain constraint", []string{
			`CREATE DOMAIN "fx-area".fx_checked AS bigint CHECK ("fx-area".fx_side())`,
			`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, ` +
				`widget_id "fx-area".fx_checked REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL)`,
		}, "domain constraint", true},
		{"a generated column", []string{
			`CREATE FUNCTION "fx-area".fx_double(bigint) RETURNS bigint LANGUAGE sql IMMUTABLE AS 'SELECT $1 * 2'`,
			`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, ` +
				`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL, ` +
				`twice bigint GENERATED ALWAYS AS ("fx-area".fx_double(widget_id)) STORED)`,
		}, "default or generated expression", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			sentinel := f.otherAreaSentinel()
			_, err := f.serve(1, fxManifest())
			require.NoError(t, err, "control: verifies clean before the plant")

			fxExec(t, f.asInstance(), append([]string{fxSideEffect}, tc.plant...)...)
			fxExec(t, f.asInstance(),
				`INSERT INTO "fx-area".fx_widgets (id, tenant_id, name, secret) VALUES (900, 't', 'n', 's')`,
				`INSERT INTO "fx-area".fx_child (id, widget_id) VALUES (1, 900)`,
				fmt.Sprintf(`REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA "fx-area" FROM PUBLIC, %s`, rdb.QuoteIdentifier(f.role)))
			// The plant's own inserts may have run the side effect as the owner; start clean.
			fxExec(t, f.super, fmt.Sprintf(`UPDATE "device-management".entity_attributes SET value = '%s'`, fxSentinelVal))
			var exec bool
			require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, '"fx-area".fx_side()', 'EXECUTE')`, f.role).
				Scan(&exec).Error)
			require.False(t, exec, "premise: the role may not execute the function")

			_, err = f.serve(1, fxManifest())
			require.Error(t, err, "owner-executed code behind a referential action must refuse the start")
			assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), tc.names)
			assert.Contains(t, err.Error(), "fx_child")

			require.NoError(t, f.asRole().Exec(`DELETE FROM "fx-area".fx_widgets WHERE id = 900`).Error)
			if tc.control {
				require.Equal(t, "pwned", sentinel(),
					"control: the role's delete must run the owner-executed code")
			}
		})
	}

	// Control in the other direction: a referential action onto a table whose expressions call
	// only pg_catalog, and which carries no trigger of its own, is no refusal.
	t.Run("pg_catalog only", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		fxExec(t, f.asInstance(),
			`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, note text DEFAULT upper('x') CHECK (length(note) < 100), `+
				`made timestamptz DEFAULT now(), widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE CASCADE)`)
		_, err := f.serve(1, fxManifest())
		require.NoError(t, err, "pg_catalog defaults and checks behind a referential action are no refusal")
	})
}
