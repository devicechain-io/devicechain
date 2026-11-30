// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The verify-only startup checks against reach that needs no table grant: a SECURITY DEFINER
// routine called through a view, an extension routine granted beyond its install defaults, large
// objects, and foreign servers. Same fixture and invocation as privcheck_integration_test.go.
package rdb_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// requireExtension installs an extension in the fixture database as the superuser, or skips when
// the server does not ship it.
func (f *grantFixture) requireExtension(name string) {
	f.t.Helper()
	var available int64
	require.NoError(f.t, f.super.Raw(`SELECT count(*) FROM pg_available_extensions WHERE name = ?`, name).
		Scan(&available).Error)
	if available == 0 {
		f.t.Skipf("the server does not ship the %s extension", name)
	}
	fxExec(f.t, f.super, fmt.Sprintf(`CREATE EXTENSION IF NOT EXISTS %s`, name))
}

// TestVerifyRefusesADefinerRoutineReachedThroughAView: reading a view runs the routines in its
// definition, and needs EXECUTE on them but nothing on their schema. A SECURITY DEFINER routine in
// a schema the role cannot use is still the owner's write when a view the role may read calls it.
func TestVerifyRefusesADefinerRoutineReachedThroughAView(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	sentinel := f.otherAreaSentinel()
	fxExec(t, f.asInstance(),
		`CREATE SCHEMA fx_private`,
		`CREATE FUNCTION fx_private.fx_escalate() RETURNS int LANGUAGE sql SECURITY DEFINER AS `+
			`$$ UPDATE "device-management".entity_attributes SET value = 'pwned'; SELECT 1 $$`,
		`GRANT EXECUTE ON FUNCTION fx_private.fx_escalate() TO PUBLIC`,
		`CREATE VIEW public.fx_window AS SELECT fx_private.fx_escalate() AS n`,
		`GRANT SELECT ON public.fx_window TO PUBLIC`)
	var usage bool
	require.NoError(t, f.super.Raw(`SELECT has_schema_privilege(?, 'fx_private', 'USAGE')`, f.role).
		Scan(&usage).Error)
	require.False(t, usage, "premise: the role has no USAGE on the routine's schema")

	_, err := f.serve(1, fxManifest())
	require.Error(t, err, "a definer routine reachable through a view must refuse the start")
	assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
	assert.Contains(t, err.Error(), "fx_private.fx_escalate()")

	// Control: the view really is the way in.
	var n int
	require.NoError(t, f.asRole().Raw(`SELECT n FROM public.fx_window`).Scan(&n).Error)
	require.Equal(t, "pwned", sentinel(), "control: reading the view must run the routine as its owner")
}

// TestVerifyRefusesAnExtensionsDefinerRoutinesUnlessApproved: dblink ships two SECURITY DEFINER
// routines (dblink_connect_u), withheld from PUBLIC. As installed they are refused like any other
// definer routine — membership in an extension approves nothing — whether or not anyone has
// granted them on, and an approval by extension, schema and signature lets exactly them through.
func TestVerifyRefusesAnExtensionsDefinerRoutinesUnlessApproved(t *testing.T) {
	for _, grantee := range []string{"", "role", "PUBLIC"} {
		t.Run("granted to "+grantee, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			f.requireExtension("dblink")
			if grantee != "" {
				to := "PUBLIC"
				if grantee == "role" {
					to = rdb.QuoteIdentifier(f.role)
				}
				fxExec(t, f.super, fmt.Sprintf(`GRANT EXECUTE ON FUNCTION public.dblink_connect_u(text) TO %s`, to))
				var held bool
				require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, 'public.dblink_connect_u(text)', 'EXECUTE')`,
					f.role).Scan(&held).Error)
				require.True(t, held, "control: the grant must make the routine executable")
			}
			_, err := f.serve(1, fxManifest())
			require.Error(t, err, "dblink's definer routines must refuse the start")
			assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
			assert.Contains(t, err.Error(), "dblink_connect_u(text) (extension dblink)")

			defer rdb.ApproveDefinerRoutinesForTest(dblinkDefiners...)()
			_, err = f.serve(1, fxManifest())
			require.NoError(t, err, "approved by name, the extension is no refusal")
		})
	}
}

// dblinkDefiners are the SECURITY DEFINER routines dblink installs, approved where a test needs
// dblink for something else.
var dblinkDefiners = []rdb.DefinerApproval{
	{Extension: "dblink", Schema: "public", Signature: "dblink_connect_u(text)"},
	{Extension: "dblink", Schema: "public", Signature: "dblink_connect_u(text, text)"},
}

// TestVerifyAcceptsAStockTimescaleDB: TimescaleDB installs SECURITY DEFINER routines its users
// may call. As installed they are no refusal; on a server without it the test skips.
func TestVerifyAcceptsAStockTimescaleDB(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	f.requireExtension("timescaledb")
	var definers int64
	require.NoError(t, f.super.Raw(`SELECT count(*) FROM pg_proc p JOIN pg_depend d
		ON d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e'
		JOIN pg_extension e ON e.oid = d.refobjid AND e.extname = 'timescaledb'
		WHERE p.prosecdef AND has_function_privilege(?, p.oid, 'EXECUTE')`, f.role).Scan(&definers).Error)
	t.Logf("TimescaleDB SECURITY DEFINER routines the role may execute: %d", definers)
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err, "a stock TimescaleDB must not refuse the start")
}

// TestVerifyRefusesLargeObjectWrites: UPDATE on a large object lets the role overwrite or
// truncate it whatever its table grants, and lo_compat_privileges = on switches the checks off.
// The write controls plant SELECT with UPDATE because opening a large object for writing also
// reads it; the refusal is on UPDATE, which a manifest never needs.
func TestVerifyRefusesLargeObjectWrites(t *testing.T) {
	type loCase struct {
		name  string
		plant func(f *grantFixture, oid uint32)
	}
	cases := []loCase{
		{"update to the role", func(f *grantFixture, oid uint32) {
			fxExec(f.t, f.asInstance(), fmt.Sprintf(`GRANT SELECT, UPDATE ON LARGE OBJECT %d TO %s`, oid, rdb.QuoteIdentifier(f.role)))
		}},
		{"update to PUBLIC", func(f *grantFixture, oid uint32) {
			fxExec(f.t, f.asInstance(), fmt.Sprintf(`GRANT SELECT, UPDATE ON LARGE OBJECT %d TO PUBLIC`, oid))
		}},
		{"compat privileges on", func(f *grantFixture, oid uint32) {
			fxExec(f.t, f.admin(), fmt.Sprintf(`ALTER DATABASE %s SET lo_compat_privileges = on`,
				rdb.QuoteIdentifier(f.instance)))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			var oid uint32
			require.NoError(t, f.asInstance().Raw(`SELECT lo_from_bytea(0, 'sentinel')`).Scan(&oid).Error)
			write := fmt.Sprintf(`SELECT lo_put(%d, 0, 'pwned')`, oid)
			err := f.asRole().Exec(write).Error
			assert.Equal(t, "42501", sqlState(err), "premise: the role cannot write it before the plant: %v", err)
			_, err = f.serve(1, fxManifest())
			require.NoError(t, err, "control: verifies clean before the plant")

			tc.plant(f, oid)
			require.NoError(t, f.asRole().Exec(write).Error, "control: the plant must let the role write it")

			_, err = f.serve(1, fxManifest())
			require.Error(t, err)
			assert.Equal(t, []int{13}, refusedChecks(t, err), "%v", err)
		})
	}

	t.Run("a grant option", func(t *testing.T) {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		var oid uint32
		require.NoError(t, f.asInstance().Raw(`SELECT lo_from_bytea(0, 'sentinel')`).Scan(&oid).Error)
		fxExec(t, f.asInstance(), fmt.Sprintf(`GRANT SELECT ON LARGE OBJECT %d TO %s WITH GRANT OPTION`,
			oid, rdb.QuoteIdentifier(f.role)))
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{13}, refusedChecks(t, err), "%v", err)
		// Control: the option delegates.
		fxExec(t, f.asRole(), fmt.Sprintf(`GRANT SELECT ON LARGE OBJECT %d TO PUBLIC`, oid))
	})
}

// TestVerifyRefusesForeignServerUse: USAGE on a foreign server with a user mapping for PUBLIC lets
// the role run SQL as the mapping's login — here back into this database as the instance role —
// with no table grant at all. The mapping is PUBLIC's, so the role owns nothing (check 4 stays
// quiet) and only the server's ACL stands in the way.
func TestVerifyRefusesForeignServerUse(t *testing.T) {
	plants := map[string]func(f *grantFixture) string{
		"server usage to the role": func(f *grantFixture) string {
			return fmt.Sprintf(`GRANT USAGE ON FOREIGN SERVER fx_loop TO %s`, rdb.QuoteIdentifier(f.role))
		},
		"server usage to PUBLIC": func(f *grantFixture) string {
			return `GRANT USAGE ON FOREIGN SERVER fx_loop TO PUBLIC`
		},
		"wrapper usage to the role": func(f *grantFixture) string {
			return fmt.Sprintf(`GRANT USAGE ON FOREIGN DATA WRAPPER dblink_fdw TO %s`, rdb.QuoteIdentifier(f.role))
		},
	}
	for name, plant := range plants {
		t.Run(name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			sentinel := f.otherAreaSentinel()
			f.requireExtension("dblink")
			defer rdb.ApproveDefinerRoutinesForTest(dblinkDefiners...)()
			// The server's own address as the test client reaches it, so the loop-back
			// authenticates with the mapping's password (dblink refuses a non-superuser a
			// connection that asks for none).
			var host string
			require.NoError(t, f.super.Raw(`SELECT host(inet_server_addr())`).Scan(&host).Error)
			fxExec(t, f.super,
				fmt.Sprintf(`CREATE SERVER fx_loop FOREIGN DATA WRAPPER dblink_fdw OPTIONS (host '%s', port '5432', dbname '%s')`,
					host, f.instance),
				fmt.Sprintf(`CREATE USER MAPPING FOR PUBLIC SERVER fx_loop OPTIONS (user '%s', password '%s')`,
					f.instance, fxInstancePw))
			_, err := f.serve(1, fxManifest())
			require.NoError(t, err, "control: a server the role may not use is no refusal")

			fxExec(t, f.super, plant(f))
			_, err = f.serve(1, fxManifest())
			require.Error(t, err)
			assert.Equal(t, []int{14}, refusedChecks(t, err), "%v", err)

			if name == "wrapper usage to the role" {
				var held bool
				require.NoError(t, f.super.Raw(`SELECT has_foreign_data_wrapper_privilege(?, 'dblink_fdw', 'USAGE')`,
					f.role).Scan(&held).Error)
				require.True(t, held, "control: the wrapper grant is held")
				return
			}
			// Control: the server really runs the instance role's SQL for the runtime role.
			var usable bool
			require.NoError(t, f.super.Raw(`SELECT has_server_privilege(?, 'fx_loop', 'USAGE')`, f.role).
				Scan(&usable).Error)
			require.True(t, usable, "control: the planted grant must give the role USAGE on the server")
			err = f.asRole().Exec(`SELECT public.dblink_exec('fx_loop', ` +
				`'UPDATE "device-management".entity_attributes SET value = ''pwned''')`).Error
			if sqlState(err) == "2F003" {
				// dblink lets a non-superuser through only on a connection that authenticated
				// with the mapping's password, and a server whose loop-back is trusted asks for
				// none (the PostgreSQL 17 operand image's pg_hba does). The catalog control
				// above stands; the end-to-end write needs a password-authenticated loop-back,
				// which the pinned PostgreSQL 16 image has.
				t.Logf("the server's loop-back asks for no password, so the end-to-end write is not "+
					"reachable here: %v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "pwned", sentinel(), "control: the foreign server must write as the mapping's login")
		})
	}
}
