// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Test gaps in the verify-only contract: the wait's budget while a polling query is blocked, an
// owner-mode pod's traffic while the migration job runs, the owner's built-in PUBLIC EXECUTE
// routine default, and a SECURITY DEFINER routine outside the area schema. Same fixture and
// invocation as privcheck_integration_test.go.
package rdb_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// holdLock opens a superuser transaction holding lock on a relation, and returns its release.
func (f *grantFixture) holdLock(relation, mode string) (release func()) {
	f.t.Helper()
	holder := fxOpen(f.t, f.host, f.port, "postgres", "postgres", f.instance).Begin()
	require.NoError(f.t, holder.Error)
	require.NoError(f.t, holder.Exec(fmt.Sprintf(`LOCK TABLE %s IN %s MODE`, relation, mode)).Error)
	var once sync.Once
	release = func() { once.Do(func() { _ = holder.Rollback().Error }) }
	f.t.Cleanup(release)
	return release
}

// TestVerifyOnlyWaitIsBoundedWhileAQueryIsBlocked: reading the migration table takes a lock, so a
// session holding ACCESS EXCLUSIVE on it blocks the poll's query. The wait's budget must bound
// that query too, or the pod neither serves nor exits for as long as the lock is held.
func TestVerifyOnlyWaitIsBoundedWhileAQueryIsBlocked(t *testing.T) {
	const budget = 3 * time.Second
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	release := f.holdLock(`"fx-area".fx_area_migrations`, "ACCESS EXCLUSIVE")

	m := f.manager(f.role, fxRuntimePw, rdb.ModeVerifyOnly, 1, fxManifest())
	m.ChainWait = budget
	t.Cleanup(func() { closeManager(m) })
	began := time.Now()
	done := make(chan error, 1)
	go func() { done <- m.ExecuteInitialize(context.Background()) }()
	select {
	case err := <-done:
		elapsed := time.Since(began)
		require.Error(t, err)
		assert.ErrorIs(t, err, rdb.ErrChainNotApplied, "%v", err)
		assert.ErrorContains(t, err, "database schema verification timed out")
		assert.ErrorContains(t, err, `reading the "fx-area" migration table`)
		assert.GreaterOrEqual(t, elapsed, budget-100*time.Millisecond, "the start gave up before its budget")
	case <-time.After(budget + 15*time.Second):
		t.Fatal("a blocked polling query held the start far past its budget")
	}

	// Control: the lock was the only thing in the way.
	release()
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err)
}

// crudWithin does an owner-mode pod's row work under a deadline and returns the first error.
func crudWithin(m *rdb.RdbManager, name string, d time.Duration) error {
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "tenant-a"), d)
	defer cancel()
	w := &fxWidget{TenantId: "tenant-a", Name: name, Secret: "s"}
	if err := m.DB(ctx).Create(w).Error; err != nil {
		return fmt.Errorf("create: %w", err)
	}
	if err := m.DB(ctx).Model(w).Update("name", name+"-renamed").Error; err != nil {
		return fmt.Errorf("update: %w", err)
	}
	var got fxWidget
	if err := m.DB(ctx).First(&got, w.ID).Error; err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if err := m.DB(ctx).Delete(&fxWidget{}, w.ID).Error; err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

// TestAnOwnerModePodServesWhileTheJobRuns: an owner-mode pod of the previous release that is
// already serving keeps doing bounded row work while the upgrade's migration job is paused inside
// its chain and, separately, inside its grants transaction — not only before and after.
func TestAnOwnerModePodServesWhileTheJobRuns(t *testing.T) {
	const bound = 10 * time.Second
	newer := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect}, Sequences: true})
	f := newGrantFixture(t)
	old := f.ownerPod(1)
	require.NoError(t, old.ExecuteInitialize(context.Background()))
	require.NoError(t, crudWithin(old, "before", bound))

	// Inside the chain: the job holds the migration lock and has created its new table.
	releaseChain, chainJob := f.pausedUpgrade(newer)
	require.EqualValues(t, 1, f.advisory(true), "premise: the job holds the migration lock")
	require.NoError(t, crudWithin(old, "during-chain", bound), "the old pod must serve while the chain runs")
	releaseChain()
	require.NoError(t, <-chainJob)

	// Inside the grants transaction: the job is blocked there, its REVOKEs and GRANTs uncommitted.
	unblock, grantsJob := f.blockedGrantsJob(newer)
	require.NoError(t, crudWithin(old, "during-grants", bound), "the old pod must serve while the grants are applied")
	unblock()
	require.NoError(t, <-grantsJob)
	require.NoError(t, crudWithin(old, "after", bound))

	// Control: the bound catches a pod that cannot serve — a lock on its table fails the same
	// row work inside the bound rather than passing it late.
	release := f.holdLock(`"fx-area".fx_widgets`, "ACCESS EXCLUSIVE")
	began := time.Now()
	require.Error(t, crudWithin(old, "locked", 2*time.Second), "control: a blocked pod must fail the bound")
	require.Less(t, time.Since(began), bound, "control: the bound must end the attempt")
	release()
}

// TestVerifyRefusesTheBuiltInPublicRoutineDefault: with no default privilege of its own for
// routines, PostgreSQL gives PUBLIC EXECUTE on every routine the owner creates. Restoring that
// built-in default after a job leaves no pg_default_acl row to see — only its absence — and must
// still refuse the start, before any routine is created.
func TestVerifyRefusesTheBuiltInPublicRoutineDefault(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err, "control: verifies clean after the job")

	fxExec(t, f.asInstance(), `ALTER DEFAULT PRIVILEGES GRANT EXECUTE ON ROUTINES TO PUBLIC`)
	var rows int64
	require.NoError(t, f.super.Raw(`SELECT count(*) FROM pg_default_acl
		WHERE defaclrole = ?::regrole AND defaclnamespace = 0 AND defaclobjtype = 'f'`, f.instance).Scan(&rows).Error)
	require.Zero(t, rows, "premise: the built-in default leaves no row")
	var routines int64
	require.NoError(t, f.super.Raw(`SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = ?`, fxArea).Scan(&routines).Error)
	require.Zero(t, routines, "premise: no routine exists for any other check to see")

	_, err = f.serve(1, fxManifest())
	require.Error(t, err, "the built-in PUBLIC EXECUTE default must refuse the start")
	assert.Equal(t, []int{12}, refusedChecks(t, err), "%v", err)
	assert.Contains(t, err.Error(), "built-in default")

	// The job takes it away again, and a new definer routine is then executable by nobody.
	require.NoError(t, f.migrate(1, fxManifest()))
	_, err = f.serve(1, fxManifest())
	require.NoError(t, err)
	fxExec(t, f.asInstance(), `CREATE FUNCTION "fx-area".fx_new() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`)
	var exec bool
	require.NoError(t, f.super.Raw(`SELECT has_function_privilege(?, '"fx-area".fx_new()', 'EXECUTE')`, f.role).
		Scan(&exec).Error)
	assert.False(t, exec, "after the job, a new definer routine must not be executable by the role")
}

// TestVerifyRefusesADefinerRoutineInAnotherSchema: check 11 looks beyond the area schema. A
// definer routine in a separate schema the role may use — one with no purged_tenants table, so no
// area fence and no check 6 — writes another area as its owner once the role may execute it.
// Withholding EXECUTE makes it harmless; withholding only the schema's USAGE does not lift the
// refusal, since a view can still call it.
func TestVerifyRefusesADefinerRoutineInAnotherSchema(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	sentinel := f.otherAreaSentinel()
	qr := rdb.QuoteIdentifier(f.role)
	fxExec(t, f.asInstance(),
		`CREATE SCHEMA fx_tools`,
		fmt.Sprintf(`GRANT USAGE ON SCHEMA fx_tools TO %s`, qr),
		`CREATE FUNCTION fx_tools.fx_escalate() RETURNS int LANGUAGE sql SECURITY DEFINER AS `+
			`$$ UPDATE "device-management".entity_attributes SET value = 'pwned'; SELECT 1 $$`)
	call := `SELECT fx_tools.fx_escalate()`

	// EXECUTE withheld (the job's routine default): not callable, and refused all the same — a
	// definer routine is refused wherever it is and whoever may execute it.
	err := f.asRole().Exec(call).Error
	assert.Equal(t, "42501", sqlState(err), "premise: without EXECUTE the role cannot call it: %v", err)
	_, err = f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)

	fxExec(t, f.asInstance(), fmt.Sprintf(`GRANT EXECUTE ON FUNCTION fx_tools.fx_escalate() TO %s`, qr))
	_, err = f.serve(1, fxManifest())
	require.Error(t, err, "an executable definer routine outside the area schema must refuse the start")
	assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
	assert.Contains(t, err.Error(), "fx_tools.fx_escalate()")
	require.NoError(t, f.asRole().Exec(call).Error)
	require.Equal(t, "pwned", sentinel(), "control: the routine must write the other area as its owner")

	// USAGE withheld, EXECUTE kept: the direct call is denied, the refusal stands.
	fxExec(t, f.asInstance(), fmt.Sprintf(`REVOKE USAGE ON SCHEMA fx_tools FROM %s`, qr))
	err = f.asRole().Exec(call).Error
	assert.Equal(t, "42501", sqlState(err), "%v", err)
	_, err = f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
}
