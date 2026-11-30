// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Check 11 against code that runs with an owner's privileges because of something the runtime role
// does, against a real PostgreSQL server: SECURITY DEFINER triggers on any relation its writes
// reach (directly, through partitions, foreign-key referential actions and updatable views, and
// INSTEAD OF chains), rewrite rules, and event triggers; and the extension exemption, which covers
// a callable routine and never an attached trigger. Same fixture as privcheck_integration_test.go.
package rdb_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// fxCrossBody is a plpgsql body that writes another area's sentinel and lets the row through.
const fxCrossBody = `$$ BEGIN UPDATE "device-management".entity_attributes SET value = 'pwned'; ` +
	`IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END $$`

// fxDefinerTrigger is a trigger function that writes another area's sentinel as its owner.
const fxDefinerTrigger = `CREATE FUNCTION "fx-area".fx_cross() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS ` +
	fxCrossBody

// TestVerifyRefusesADefinerTriggerTheRolesWritesReach: a trigger fires on the writing statement
// and runs a SECURITY DEFINER function as its owner, with no EXECUTE check at all. Wherever the
// runtime role's approved writes land — the table itself, a partition written through its parent,
// a table a foreign key's referential action writes, the base table of an updatable view, an
// INSTEAD OF trigger behind a view over a view — the write crosses into whatever the owner
// reaches. Refused whatever the function's EXECUTE grants say.
func TestVerifyRefusesADefinerTriggerTheRolesWritesReach(t *testing.T) {
	type trigCase struct {
		name   string
		setup  func(t *testing.T, f *grantFixture) []rdb.Grant // the objects, and the manifest in force
		attach []string
		write  string
	}
	withGrant := func(g rdb.Grant) []rdb.Grant { return append(fxManifest(), g) }
	cases := []trigCase{
		{"on a manifest table",
			func(t *testing.T, f *grantFixture) []rdb.Grant { return fxManifest() },
			[]string{`CREATE TRIGGER fx_cross AFTER INSERT ON "fx-area".fx_widgets FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`},
			`INSERT INTO "fx-area".fx_widgets (tenant_id, name, secret) VALUES ('t', 'n', 's')`},
		{"on a partition written through its parent",
			func(t *testing.T, f *grantFixture) []rdb.Grant {
				fxExec(t, f.asInstance(),
					`CREATE TABLE "fx-area".fx_parted (k text NOT NULL) PARTITION BY LIST (k)`,
					`CREATE TABLE "fx-area".fx_parted_a PARTITION OF "fx-area".fx_parted FOR VALUES IN ('a')`)
				return withGrant(rdb.Grant{Table: "fx_parted", Privs: []rdb.Priv{rdb.PrivInsert}})
			},
			[]string{`CREATE TRIGGER fx_cross AFTER INSERT ON "fx-area".fx_parted_a FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`},
			`INSERT INTO "fx-area".fx_parted (k) VALUES ('a')`},
		{"on a table an ON DELETE CASCADE writes",
			func(t *testing.T, f *grantFixture) []rdb.Grant {
				fxExec(t, f.asInstance(),
					`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE CASCADE)`,
					`INSERT INTO "fx-area".fx_widgets (id, tenant_id, name, secret) VALUES (900, 't', 'n', 's')`,
					`INSERT INTO "fx-area".fx_child VALUES (1, 900)`)
				return fxManifest()
			},
			[]string{`CREATE TRIGGER fx_cross AFTER DELETE ON "fx-area".fx_child FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`},
			`DELETE FROM "fx-area".fx_widgets WHERE id = 900`},
		{"on a table an ON DELETE SET NULL writes",
			func(t *testing.T, f *grantFixture) []rdb.Grant {
				fxExec(t, f.asInstance(),
					`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL)`,
					`INSERT INTO "fx-area".fx_widgets (id, tenant_id, name, secret) VALUES (900, 't', 'n', 's')`,
					`INSERT INTO "fx-area".fx_child VALUES (1, 900)`)
				return fxManifest()
			},
			[]string{`CREATE TRIGGER fx_cross AFTER UPDATE ON "fx-area".fx_child FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`},
			`DELETE FROM "fx-area".fx_widgets WHERE id = 900`},
		{"on the base table of an updatable view",
			func(t *testing.T, f *grantFixture) []rdb.Grant {
				fxExec(t, f.asInstance(),
					`CREATE TABLE "fx-area".fx_hidden (a int)`,
					`CREATE VIEW "fx-area".fx_view AS SELECT a FROM "fx-area".fx_hidden`)
				return withGrant(rdb.Grant{Table: "fx_view", Privs: []rdb.Priv{rdb.PrivInsert}})
			},
			[]string{`CREATE TRIGGER fx_cross AFTER INSERT ON "fx-area".fx_hidden FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`},
			`INSERT INTO "fx-area".fx_view (a) VALUES (1)`},
		{"INSTEAD OF behind a view over a view",
			func(t *testing.T, f *grantFixture) []rdb.Grant {
				fxExec(t, f.asInstance(),
					`CREATE TABLE "fx-area".fx_hidden (a int)`,
					`CREATE VIEW "fx-area".fx_inner AS SELECT a FROM "fx-area".fx_hidden WHERE a > 0 GROUP BY a`,
					`CREATE VIEW "fx-area".fx_outer AS SELECT a FROM "fx-area".fx_inner`)
				return withGrant(rdb.Grant{Table: "fx_outer", Privs: []rdb.Priv{rdb.PrivInsert}})
			},
			[]string{`CREATE TRIGGER fx_cross INSTEAD OF INSERT ON "fx-area".fx_inner FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`},
			`INSERT INTO "fx-area".fx_outer (a) VALUES (1)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			sentinel := f.otherAreaSentinel()
			manifest := tc.setup(t, f)
			require.NoError(t, f.migrate(1, manifest))
			_, err := f.serve(1, manifest)
			require.NoError(t, err, "control: verifies clean before the plant")

			fxExec(t, f.asInstance(), append([]string{fxDefinerTrigger}, tc.attach...)...)
			fxExec(t, f.asInstance(),
				fmt.Sprintf(`REVOKE EXECUTE ON FUNCTION "fx-area".fx_cross() FROM PUBLIC, %s`, rdb.QuoteIdentifier(f.role)))
			var exec bool
			require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, '"fx-area".fx_cross()', 'EXECUTE')`, f.role).
				Scan(&exec).Error)
			require.False(t, exec, "premise: the role holds no EXECUTE on the trigger function")

			_, err = f.serve(1, manifest)
			require.Error(t, err, "a definer trigger the role's writes reach must refuse the start")
			assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), `"fx-area".fx_cross()`)

			// Control: the role's approved write crosses into the other area.
			require.NoError(t, f.asRole().Exec(tc.write).Error)
			require.Equal(t, "pwned", sentinel(), "control: the role's own write must fire the owner's code")
		})
	}
}

// TestVerifyRefusesARuleOnAWritableRelation: a rule rewrites the role's statement into others that
// run with the rule owner's privileges. Here an INSERT the manifest allows is made to also insert
// into a table the role cannot touch, whose definer trigger then writes another area. Rules are
// refused outright on any relation the role's writes reach, not followed.
func TestVerifyRefusesARuleOnAWritableRelation(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	sentinel := f.otherAreaSentinel()
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err, "control: verifies clean before the plant")

	fxExec(t, f.asInstance(),
		`CREATE TABLE "fx-area".fx_log (a int)`,
		fxDefinerTrigger,
		`CREATE TRIGGER fx_cross AFTER INSERT ON "fx-area".fx_log FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`,
		`CREATE RULE fx_also AS ON INSERT TO "fx-area".fx_widgets DO ALSO INSERT INTO "fx-area".fx_log VALUES (1)`)
	_, err = f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
	assert.Contains(t, err.Error(), "rule fx_also")

	require.NoError(t, f.asRole().Exec(`INSERT INTO "fx-area".fx_widgets (tenant_id, name, secret) VALUES ('t', 'n', 's')`).Error)
	require.Equal(t, "pwned", sentinel(), "control: the rule must carry the role's INSERT to the owner's code")
}

// TestVerifyRefusesAnEnabledDefinerEventTrigger: an event trigger fires on what any session does —
// here a GRANT the role may issue that grants nothing and only warns — and runs its function as
// the owner; no privilege of the role's is consulted. An enabled one with a SECURITY DEFINER
// function is refused unless approved by name; a disabled one is not.
func TestVerifyRefusesAnEnabledDefinerEventTrigger(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	sentinel := f.otherAreaSentinel()
	fxExec(t, f.super,
		`CREATE FUNCTION public.fx_evt() RETURNS event_trigger LANGUAGE plpgsql SECURITY DEFINER AS `+
			`$$ BEGIN UPDATE "device-management".entity_attributes SET value = 'pwned'; END $$`,
		`CREATE EVENT TRIGGER fx_evt ON ddl_command_start EXECUTE FUNCTION public.fx_evt()`)
	t.Cleanup(func() { _ = f.super.Exec(`DROP EVENT TRIGGER IF EXISTS fx_evt`).Error })

	_, err := f.serve(1, fxManifest())
	require.Error(t, err, "an enabled definer event trigger must refuse the start")
	assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
	assert.Contains(t, err.Error(), "event trigger fx_evt")

	t.Run("approved by name", func(t *testing.T) {
		defer rdb.ApproveEventTriggersForTest("fx_evt")()
		_, err := f.serve(1, fxManifest())
		require.NoError(t, err, "an approved event trigger is no refusal")
	})

	// Control: the role's GRANT, which grants nothing, runs the owner's code.
	require.NoError(t, f.asRole().Exec(`GRANT SELECT ON "fx-area".fx_widgets TO CURRENT_USER`).Error)
	require.Equal(t, "pwned", sentinel(), "control: the event trigger must fire on the role's statement")

	fxExec(t, f.super, `ALTER EVENT TRIGGER fx_evt DISABLE`)
	_, err = f.serve(1, fxManifest())
	require.NoError(t, err, "a disabled event trigger fires on nothing and is no refusal")
}

// TestVerifyRefusesADefinerLoginTrigger: from PostgreSQL 17 an event trigger can fire on login,
// on every connection the role opens.
func TestVerifyRefusesADefinerLoginTrigger(t *testing.T) {
	f := newGrantFixture(t)
	if f.serverVersion() < 170000 {
		t.Skip("login event triggers exist from PostgreSQL 17")
	}
	require.NoError(t, f.migrate(1, fxManifest()))
	sentinel := f.otherAreaSentinel()
	fxExec(t, f.super,
		`CREATE FUNCTION public.fx_login() RETURNS event_trigger LANGUAGE plpgsql SECURITY DEFINER AS `+
			`$$ BEGIN UPDATE "device-management".entity_attributes SET value = 'pwned' `+
			`WHERE session_user <> 'postgres'; END $$`,
		`CREATE EVENT TRIGGER fx_login ON login EXECUTE FUNCTION public.fx_login()`)
	t.Cleanup(func() { _ = f.super.Exec(`DROP EVENT TRIGGER IF EXISTS fx_login`).Error })

	_, err := f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
	assert.Contains(t, err.Error(), "event trigger fx_login")
	require.Equal(t, "pwned", sentinel(), "control: the role's own login must run the owner's code")
}

// TestTheExtensionExemptionCoversACallableRoutineOnly: no stock extension on the test images
// exercises the exemption (TimescaleDB grants the role no SECURITY DEFINER routine; dblink
// withholds its one from PUBLIC), so the fixture makes routines extension members, which records
// their ACL as the extension's initial privileges. A member routine the role may only CALL is let
// through as installed and refused once granted beyond that. A member trigger function ATTACHED
// to a table the role writes is refused as installed: membership says who may call a routine,
// not that it was meant to be attached there.
func TestTheExtensionExemptionCoversACallableRoutineOnly(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	fxExec(t, f.super,
		`CREATE FUNCTION public.fx_ext_definer() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`,
		`ALTER EXTENSION plpgsql ADD FUNCTION public.fx_ext_definer()`)
	var exec bool
	require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, 'public.fx_ext_definer()', 'EXECUTE')`, f.role).
		Scan(&exec).Error)
	require.True(t, exec, "premise: the role can execute the extension's SECURITY DEFINER routine")
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err, "a callable extension routine as installed must not refuse the start")

	t.Run("callable, granted beyond its install ACL", func(t *testing.T) {
		qr := rdb.QuoteIdentifier(f.role)
		fxExec(t, f.super, fmt.Sprintf(`GRANT EXECUTE ON FUNCTION public.fx_ext_definer() TO %s`, qr))
		t.Cleanup(func() {
			_ = f.super.Exec(fmt.Sprintf(`REVOKE EXECUTE ON FUNCTION public.fx_ext_definer() FROM %s`, qr)).Error
		})
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "public.fx_ext_definer()")
	})

	t.Run("attached as installed", func(t *testing.T) {
		fxExec(t, f.super,
			`CREATE FUNCTION public.fx_ext_trigger() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS `+
				`$$ BEGIN RETURN NEW; END $$`,
			`ALTER EXTENSION plpgsql ADD FUNCTION public.fx_ext_trigger()`,
			`CREATE TRIGGER fx_ext AFTER INSERT ON "fx-area".fx_widgets FOR EACH ROW EXECUTE FUNCTION public.fx_ext_trigger()`)
		_, err := f.serve(1, fxManifest())
		require.Error(t, err, "an extension's definer trigger function attached where the role writes must refuse")
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "public.fx_ext_trigger()")
	})
}
