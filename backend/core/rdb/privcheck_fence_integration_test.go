// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Check 11 against the shared rollout fence: the routines dcctl installs at the first raise are
// approved by exact signature and owner, and nothing else is. Same fixture as
// privcheck_integration_test.go.
package rdb_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
)

// fenceFixture installs the fence as dcctl does: a NOLOGIN owner with CREATE on the database, the
// operator and registrar logins, and the instance login as the serving role.
func fenceFixture(t *testing.T) (*grantFixture, func()) {
	t.Helper()
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	owner := rolloutfence.LoginRoleName(f.instance, rolloutfence.OwnerRoleKey)
	require.Equal(t, rdb.FenceOwnerRoleName(f.instance), owner, "rdb and the fence must name the same owner")
	roles := []string{owner,
		rolloutfence.LoginRoleName(f.instance, rolloutfence.OperatorLoginKey),
		rolloutfence.LoginRoleName(f.instance, rolloutfence.RegistrarLoginKey)}
	admin := fxOpen(t, f.host, f.port, "postgres", "postgres", "postgres")
	fxExec(t, admin,
		fmt.Sprintf(`CREATE ROLE %s NOLOGIN NOINHERIT`, rdb.QuoteIdentifier(roles[0])),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOINHERIT`, rdb.QuoteIdentifier(roles[1])),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOINHERIT`, rdb.QuoteIdentifier(roles[2])),
		fmt.Sprintf(`GRANT CREATE ON DATABASE %s TO %s`, rdb.QuoteIdentifier(f.instance), rdb.QuoteIdentifier(owner)))
	t.Cleanup(func() {
		cleanup := fxOpen(t, f.host, f.port, "postgres", "postgres", "postgres")
		_ = cleanup.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, rdb.QuoteIdentifier(f.instance))).Error
		for _, role := range roles {
			_ = cleanup.Exec(`DROP ROLE IF EXISTS ` + rdb.QuoteIdentifier(role)).Error
		}
	})
	install := func() {
		ctx := context.Background()
		conn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://postgres:postgres@%s:%d/%s?sslmode=disable", f.host, f.port, f.instance))
		require.NoError(t, err)
		defer func() { _ = conn.Close(ctx) }()
		require.NoError(t, pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			return rolloutfence.Install(ctx, tx, f.instance)
		}))
	}
	return f, install
}

func fenceDefiners(t *testing.T, f *grantFixture) []string {
	var out []string
	require.NoError(t, f.super.Raw(`SELECT format('%s(%s)', p.proname, pg_get_function_identity_arguments(p.oid))
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'dc_rollout_fence' AND p.prosecdef ORDER BY 1`).Scan(&out).Error)
	return out
}

// TestTheFenceRoutinesAreApprovedByExactSignatureAndOwner: the routines the first raise installs
// pass, owned by the fence's NOLOGIN owner; another definer routine beside them, one of them under
// another owner, and all of them under an owner that can log in are each refused.
func TestTheFenceRoutinesAreApprovedByExactSignatureAndOwner(t *testing.T) {
	t.Run("as installed", func(t *testing.T) {
		f, install := fenceFixture(t)
		install()
		require.Len(t, fenceDefiners(t, f), 16)
		_, err := f.serve(1, fxManifest())
		require.NoError(t, err)
	})

	t.Run("an unapproved definer routine in the fence's schema, by its owner", func(t *testing.T) {
		f, install := fenceFixture(t)
		install()
		owner := rdb.QuoteIdentifier(rdb.FenceOwnerRoleName(f.instance))
		require.NoError(t, f.super.Transaction(func(tx *gorm.DB) error {
			fxExec(t, tx,
				`SET LOCAL ROLE `+owner,
				`CREATE FUNCTION dc_rollout_fence.fx_extra() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`)
			return nil
		}))
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "dc_rollout_fence.fx_extra()")
	})

	t.Run("an unapproved definer routine elsewhere", func(t *testing.T) {
		f, install := fenceFixture(t)
		install()
		fxExec(t, f.asInstance(),
			`CREATE SCHEMA fx_tools`,
			`CREATE FUNCTION fx_tools.fx_quiet() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`)
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "fx_tools.fx_quiet()")
	})

	t.Run("a fence routine owned by another role", func(t *testing.T) {
		f, install := fenceFixture(t)
		install()
		fxExec(t, f.super, fmt.Sprintf(`ALTER FUNCTION dc_rollout_fence.abort_raise(bigint) OWNER TO %s`,
			rdb.QuoteIdentifier(f.instance)))
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "dc_rollout_fence.abort_raise(p_epoch bigint) (owned by "+f.instance+", not the fence owner")
		assert.NotContains(t, err.Error(), "dc_rollout_fence.read_floors(", "the routines the fence owner still owns stay approved")
	})

	t.Run("a fence owner that can log in", func(t *testing.T) {
		f, install := fenceFixture(t)
		install()
		fxExec(t, f.super, `ALTER ROLE `+rdb.QuoteIdentifier(rdb.FenceOwnerRoleName(f.instance))+` LOGIN`)
		_, err := f.serve(1, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "dc_rollout_fence.abort_raise(p_epoch bigint) (owned by "+
			rdb.FenceOwnerRoleName(f.instance)+", which can log in")
	})

	t.Run("a role named after the fence owner sentinel", func(t *testing.T) {
		f, install := fenceFixture(t)
		install()
		owner := rdb.QuoteIdentifier(rdb.FenceOwner)
		// Keep the cluster-wide role and ownership change local to the fixture transaction.
		tx := f.super.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { require.NoError(t, tx.Rollback().Error) })
		fxExec(t, tx, `CREATE ROLE `+owner+` NOLOGIN`,
			`ALTER FUNCTION dc_rollout_fence.abort_raise(bigint) OWNER TO `+owner,
			`SET LOCAL SESSION AUTHORIZATION `+rdb.QuoteIdentifier(f.role))
		_, err := rdb.VerifyRuntimePrivileges(context.Background(), tx, fxArea, fxManifest())
		require.Error(t, err)
		assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
		assert.Contains(t, err.Error(), "dc_rollout_fence.abort_raise(p_epoch bigint) (owned by "+rdb.FenceOwner)
	})
}
