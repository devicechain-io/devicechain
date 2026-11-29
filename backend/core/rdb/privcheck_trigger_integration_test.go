// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Check 11's two halves against a real PostgreSQL server: SECURITY DEFINER trigger functions
// fired by the runtime role's own writes, and the exemption for an extension's routines while
// their ACL is what the extension installed. Same fixture as privcheck_integration_test.go.
package rdb_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// fxDefinerTrigger is a trigger function that writes another area's sentinel as its owner.
const fxDefinerTrigger = `CREATE FUNCTION "fx-area".fx_cross() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS ` +
	`$$ BEGIN UPDATE "device-management".entity_attributes SET value = 'pwned'; RETURN NEW; END $$`

// TestVerifyRefusesADefinerTriggerOnAWritableTable: a trigger fires on the writer's statement and
// runs a SECURITY DEFINER function as its owner, with no EXECUTE check at all. On a table the
// runtime role may write — a manifest table, or a partition reached through one — the role's own
// approved INSERT becomes a write anywhere the owner reaches. Refused whatever the function's
// EXECUTE grants say.
func TestVerifyRefusesADefinerTriggerOnAWritableTable(t *testing.T) {
	type trigCase struct {
		name   string
		setup  func(t *testing.T, f *grantFixture) []rdb.Grant // returns the manifest in force
		attach string
		insert string
	}
	cases := []trigCase{
		{"on a manifest table",
			func(t *testing.T, f *grantFixture) []rdb.Grant { return fxManifest() },
			`CREATE TRIGGER fx_cross AFTER INSERT ON "fx-area".fx_widgets FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`,
			`INSERT INTO "fx-area".fx_widgets (tenant_id, name, secret) VALUES ('t', 'n', 's')`},
		{"on a partition written through its parent",
			func(t *testing.T, f *grantFixture) []rdb.Grant {
				fxExec(t, f.asInstance(),
					`CREATE TABLE "fx-area".fx_parted (k text NOT NULL) PARTITION BY LIST (k)`,
					`CREATE TABLE "fx-area".fx_parted_a PARTITION OF "fx-area".fx_parted FOR VALUES IN ('a')`)
				m := append(fxManifest(), rdb.Grant{Table: "fx_parted", Privs: []rdb.Priv{rdb.PrivInsert}})
				require.NoError(t, f.migrate(1, m))
				return m
			},
			`CREATE TRIGGER fx_cross AFTER INSERT ON "fx-area".fx_parted_a FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_cross()`,
			`INSERT INTO "fx-area".fx_parted (k) VALUES ('a')`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			sentinel := f.otherAreaSentinel()
			manifest := tc.setup(t, f)
			_, err := f.serve(1, manifest)
			require.NoError(t, err, "control: verifies clean before the plant")

			fxExec(t, f.asInstance(), fxDefinerTrigger, tc.attach,
				fmt.Sprintf(`REVOKE EXECUTE ON FUNCTION "fx-area".fx_cross() FROM PUBLIC, %s`, rdb.QuoteIdentifier(f.role)))
			var exec bool
			require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, '"fx-area".fx_cross()', 'EXECUTE')`, f.role).
				Scan(&exec).Error)
			require.False(t, exec, "premise: the role holds no EXECUTE on the trigger function")

			_, err = f.serve(1, manifest)
			require.Error(t, err, "a definer trigger on a table the role writes must refuse the start")
			assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), `"fx-area".fx_cross()`)

			// Control: the role's approved INSERT crosses into the other area.
			require.NoError(t, f.asRole().Exec(tc.insert).Error)
			require.Equal(t, "pwned", sentinel(), "control: the role's own INSERT must fire the owner's write")
		})
	}
}

// TestVerifyExemptsAnExtensionRoutineAsInstalled is the positive control for check 11's extension
// exemption, which no stock extension on the test images exercises (TimescaleDB grants the role
// no SECURITY DEFINER routine; dblink withholds its one from PUBLIC). A routine made an extension
// member records its ACL as the extension's initial privileges, exactly as an extension script's
// does. As installed it is let through — callable, and as a trigger on a table the role writes —
// and a grant beyond its initial ACL is refused.
func TestVerifyExemptsAnExtensionRoutineAsInstalled(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	fxExec(t, f.super,
		`CREATE FUNCTION public.fx_ext_definer() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`,
		`ALTER EXTENSION plpgsql ADD FUNCTION public.fx_ext_definer()`,
		`CREATE FUNCTION public.fx_ext_trigger() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS `+
			`$$ BEGIN RETURN NEW; END $$`,
		`ALTER EXTENSION plpgsql ADD FUNCTION public.fx_ext_trigger()`,
		`CREATE TRIGGER fx_ext AFTER INSERT ON "fx-area".fx_widgets FOR EACH ROW EXECUTE FUNCTION public.fx_ext_trigger()`)
	var exec bool
	require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, 'public.fx_ext_definer()', 'EXECUTE')`, f.role).
		Scan(&exec).Error)
	require.True(t, exec, "premise: the role can execute the extension's SECURITY DEFINER routine")

	_, err := f.serve(1, fxManifest())
	require.NoError(t, err, "an extension's routines as installed must not refuse the start")

	for _, fn := range []string{"public.fx_ext_definer()", "public.fx_ext_trigger()"} {
		t.Run("granted beyond its install ACL: "+fn, func(t *testing.T) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT EXECUTE ON FUNCTION %s TO %s`, fn, rdb.QuoteIdentifier(f.role)))
			t.Cleanup(func() {
				_ = f.super.Exec(fmt.Sprintf(`REVOKE EXECUTE ON FUNCTION %s FROM %s`, fn, rdb.QuoteIdentifier(f.role))).Error
			})
			_, err := f.serve(1, fxManifest())
			require.Error(t, err)
			assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), fn)
		})
	}
}
