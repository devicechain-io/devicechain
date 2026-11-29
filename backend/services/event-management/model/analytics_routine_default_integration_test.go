// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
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
