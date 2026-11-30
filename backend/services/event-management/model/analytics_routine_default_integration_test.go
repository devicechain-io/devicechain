// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestIntegrationAnalyticsReaderTenantSurvivesAWithdrawnRoutineDefault: every view's predicate
// calls analytics.reader_tenant(), and a function in a view runs with the reader's EXECUTE. The
// surface used to rely on PostgreSQL's default PUBLIC EXECUTE for it. A verify-only area's
// migration job withdraws that default for every routine the instance role creates in the
// database, so the next time the function is created from scratch — first install, or a rebuild
// after it was dropped — no reader could call it and every BI query failed. The reconciliation
// grants EXECUTE to both reader groups by name.
func TestIntegrationAnalyticsReaderTenantSurvivesAWithdrawnRoutineDefault(t *testing.T) {
	mgr, sys := analyticsHarness(t)
	ctx := context.Background()
	reader := AnalyticsRolePrefix + tenantA
	require.Len(t, tenantsVisible(t, connectAs(t, reader), "measurement_events"), 1, "premise: the surface works")

	// What another area's migration job does to the owner's defaults.
	var owner string
	require.NoError(t, sys.Raw(`SELECT pg_get_userbyid(proowner) FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = ? AND p.proname = 'reader_tenant'`,
		AnalyticsSchema).Scan(&owner).Error)
	require.NoError(t, sys.Exec(fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s REVOKE EXECUTE ON ROUTINES FROM PUBLIC`,
		quoteIdent(owner))).Error)
	t.Cleanup(func() {
		_ = sys.Exec(fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s GRANT EXECUTE ON ROUTINES TO PUBLIC`,
			quoteIdent(owner))).Error
	})

	// The function is created afresh, by an owner-mode boot, under that default.
	require.NoError(t, sys.Exec(fmt.Sprintf(`DROP FUNCTION %q.reader_tenant() CASCADE`, AnalyticsSchema)).Error)
	require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))
	var public bool
	require.NoError(t, sys.Raw(fmt.Sprintf(`SELECT has_function_privilege('public', '%s.reader_tenant()', 'EXECUTE')`,
		quoteIdent(AnalyticsSchema))).Scan(&public).Error)
	require.False(t, public, "premise: the recreated function carries no PUBLIC EXECUTE")
	require.Len(t, tenantsVisible(t, connectAs(t, reader), "measurement_events"), 1,
		"a reader must still read its tenant through a recreated reader_tenant()")

	// Control: without the groups' EXECUTE the same read fails, and a boot repairs it.
	for _, group := range analyticsGroupRoles() {
		require.NoError(t, sys.Exec(fmt.Sprintf(`REVOKE EXECUTE ON FUNCTION %q.reader_tenant() FROM %s`,
			AnalyticsSchema, quoteIdent(group))).Error)
	}
	var n int
	err := connectAs(t, reader).QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %q."measurement_events"`,
		AnalyticsSchema)).Scan(&n)
	require.Error(t, err, "control: with no EXECUTE on reader_tenant() the read must fail")
	require.Contains(t, err.Error(), "reader_tenant")
	require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))
	require.Len(t, tenantsVisible(t, connectAs(t, reader), "measurement_events"), 1, "a boot restores EXECUTE")
}

// withdrawRoutineDefault does what a verify-only area's migration job does to the owner's
// defaults: routines the instance role creates no longer carry PUBLIC EXECUTE. The default is
// restored when the test ends.
func withdrawRoutineDefault(t *testing.T, sys *gorm.DB) {
	t.Helper()
	var owner string
	require.NoError(t, sys.Raw(`SELECT pg_get_userbyid(proowner) FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = ? AND p.proname = 'reader_tenant'`,
		AnalyticsSchema).Scan(&owner).Error)
	require.NoError(t, sys.Exec(fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s REVOKE EXECUTE ON ROUTINES FROM PUBLIC`,
		quoteIdent(owner))).Error)
	t.Cleanup(func() {
		_ = sys.Exec(fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s GRANT EXECUTE ON ROUTINES TO PUBLIC`,
			quoteIdent(owner))).Error
	})
}

func dropReaderTenant(t *testing.T, sys *gorm.DB) {
	t.Helper()
	require.NoError(t, sys.Exec(fmt.Sprintf(`DROP FUNCTION %q.reader_tenant() CASCADE`, AnalyticsSchema)).Error)
}

// readErr reads one view as a login and returns the query's error.
func readErr(t *testing.T, login, view string) error {
	t.Helper()
	var n int
	return connectAs(t, login).QueryRow(context.Background(),
		fmt.Sprintf(`SELECT count(*) FROM %q.%q`, AnalyticsSchema, view)).Scan(&n)
}

// groupOnlyLogins returns, per group role, a login that belongs to exactly that group and the
// view only that group may read. tenantB's login is the general-only one (the suite never adds
// it to the position group); the position-only one is created here, because every other login
// in the suite is a general-group member.
func groupOnlyLogins(t *testing.T, mgr *rdb.RdbManager, sys *gorm.DB) map[string][2]string {
	t.Helper()
	posOnly := AnalyticsRolePrefix + "posonly"
	t.Cleanup(func() {
		_ = sys.Exec(fmt.Sprintf("DROP OWNED BY %q", posOnly)).Error
		_ = sys.Exec(fmt.Sprintf("DROP ROLE IF EXISTS %q", posOnly)).Error
	})
	require.NoError(t, sys.Exec(fmt.Sprintf("CREATE ROLE %q LOGIN PASSWORD '%s' CONNECTION LIMIT 4 IN ROLE %q",
		posOnly, analyticsITPassword, AnalyticsLocationReaderRole)).Error)
	var general int
	require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid
		JOIN pg_roles r ON r.oid = m.member WHERE r.rolname = ? AND g.rolname = ?`, posOnly, AnalyticsReaderRole).
		Scan(&general).Error)
	require.Zero(t, general, "premise: the position-only login is not in the general group")
	require.NoError(t, ReconcileAnalyticsSurface(context.Background(), mgr, newTestAnalyticsMetrics()))
	return map[string][2]string{
		AnalyticsReaderRole:         {AnalyticsRolePrefix + tenantB, analyticsViewsGrantedTo(AnalyticsReaderRole)[0]},
		AnalyticsLocationReaderRole: {posOnly, analyticsViewsGrantedTo(AnalyticsLocationReaderRole)[0]},
	}
}

// TestIntegrationEachReaderGroupHoldsItsOwnReaderTenantExecute: tenant A's login is in BOTH
// groups, so either group's EXECUTE satisfies it and the test above cannot tell one missing
// grant from none. Here each login belongs to exactly one group: with the default withdrawn and
// the function rebuilt, BOTH must read, and removing one group's EXECUTE must break exactly
// that group's login and no other.
func TestIntegrationEachReaderGroupHoldsItsOwnReaderTenantExecute(t *testing.T) {
	mgr, sys := analyticsHarness(t)
	ctx := context.Background()
	logins := groupOnlyLogins(t, mgr, sys)
	withdrawRoutineDefault(t, sys)
	dropReaderTenant(t, sys)
	require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))

	for _, group := range analyticsGroupRoles() {
		require.NoError(t, readErr(t, logins[group][0], logins[group][1]),
			"%s's grant on reader_tenant() must be enough for a login that belongs only to it", group)
	}
	for _, group := range analyticsGroupRoles() {
		t.Run(group, func(t *testing.T) {
			require.NoError(t, sys.Exec(fmt.Sprintf(`REVOKE EXECUTE ON FUNCTION %q.reader_tenant() FROM %s`,
				AnalyticsSchema, quoteIdent(group))).Error)
			t.Cleanup(func() { require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics())) })
			err := readErr(t, logins[group][0], logins[group][1])
			require.Error(t, err, "control: without %s's EXECUTE its own login cannot read", group)
			require.Contains(t, err.Error(), "reader_tenant")
			for _, other := range analyticsGroupRoles() {
				if other != group {
					require.NoError(t, readErr(t, logins[other][0], logins[other][1]),
						"%s's login must not depend on %s's grant", other, group)
				}
			}
		})
	}
}

// v110ReconcileAnalyticsSurface is the v1.10 reconciler, as an old pod running during a rolling
// upgrade runs it. v1.10.0's reconciliation differs from this build's in exactly one place,
// grantStatements: it grants USAGE and the views and never EXECUTE on reader_tenant()
// (git diff v1.10.0 -- analytics.go shows that one added statement). Everything else, the
// generation guard, the unconditional function rebuild, the surface repair and the convergence
// plan, is shared, so the old behaviour is the shared reconciliation with that statement kind
// filtered out.
func v110ReconcileAnalyticsSurface(ctx context.Context, mgr *rdb.RdbManager) error {
	return withAnalyticsGeneration(ctx, mgr, AnalyticsSurfaceGeneration, newTestAnalyticsMetrics(), func(db *gorm.DB) error {
		if err := execAnalyticsFunction(db); err != nil {
			return err
		}
		intact, _, err := analyticsSurfaceIntact(db)
		if err != nil {
			return err
		}
		if !intact {
			if err := execAnalyticsSurface(db); err != nil {
				return err
			}
		}
		var rows []analyticsRoleRow
		if err := db.Raw(analyticsRolesQuery(), analyticsRolesQueryArgs()...).Scan(&rows).Error; err != nil {
			return err
		}
		roles, _, _ := partitionAnalyticsRoles(rows)
		for _, g := range analyticsGrantees(roles) {
			for _, stmt := range convergeStatements(g) {
				if strings.HasPrefix(stmt, "GRANT EXECUTE ON FUNCTION") {
					continue
				}
				if err := db.Exec(stmt).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// TestIntegrationAnalyticsRollingOverlapWithTheV110Reconciler: during a rolling upgrade an old pod
// reconciles the same generation, under the withdrawn routine default. It must not undo the
// new pod's repair (new, then old), and a function the old pod recreated with no grants is
// repaired by the next new reconcile (old first, then new).
func TestIntegrationAnalyticsRollingOverlapWithTheV110Reconciler(t *testing.T) {
	mgr, sys := analyticsHarness(t)
	ctx := context.Background()
	logins := groupOnlyLogins(t, mgr, sys)
	withdrawRoutineDefault(t, sys)
	readAll := func() map[string]error {
		out := map[string]error{}
		for _, group := range analyticsGroupRoles() {
			out[group] = readErr(t, logins[group][0], logins[group][1])
		}
		return out
	}

	t.Run("new then old", func(t *testing.T) {
		dropReaderTenant(t, sys)
		require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))
		for group, err := range readAll() {
			require.NoError(t, err, "premise: after the new reconcile %s's login reads", group)
		}
		require.NoError(t, v110ReconcileAnalyticsSurface(ctx, mgr))
		for group, err := range readAll() {
			require.NoError(t, err, "the v1.10 reconciler must not undo the repair for %s's login", group)
		}
	})

	t.Run("old recreates then new repairs", func(t *testing.T) {
		dropReaderTenant(t, sys)
		require.NoError(t, v110ReconcileAnalyticsSurface(ctx, mgr))
		for group, err := range readAll() {
			require.Error(t, err, "control: the v1.10 reconciler recreated the function and cannot grant EXECUTE, so %s's login must fail", group)
			require.Contains(t, err.Error(), "reader_tenant")
		}
		require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))
		for group, err := range readAll() {
			require.NoError(t, err, "the next new reconcile must repair %s's login", group)
		}
	})
}
