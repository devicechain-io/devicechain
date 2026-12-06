// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAffinityPurgeACLRejectsAnyUnexpectedGrantee(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	// PostgreSQL provides the exploded ACL and the name of the instance database.
	// Supply those inputs and run the production predicate over every grantee.
	predicate := strings.ReplaceAll(affinityPurgeForeignExecute, "current_database()", "'acme'")
	var foreign []int
	require.NoError(t, db.Raw(`WITH pg_roles(oid, rolname) AS (
		VALUES (1, 'schema_owner'), (2, 'acme'), (3, 'acme_device-state'), (4, 'another_role')),
		acl(grantee, privilege_type) AS (VALUES (0, 'EXECUTE'), (1, 'EXECUTE'), (2, 'EXECUTE'), (3, 'EXECUTE'), (4, 'EXECUTE'))
		SELECT a.grantee FROM acl a CROSS JOIN (SELECT 1 AS proowner) p WHERE `+predicate+` ORDER BY a.grantee`).Scan(&foreign).Error)
	require.Equal(t, []int{0, 3, 4}, foreign)
}

func TestAffinityPurgeRoutinesArePinnedAndNarrow(t *testing.T) {
	require.Len(t, affinityPurgeRoutines, 3)
	for _, routine := range affinityPurgeRoutines {
		t.Run(routine.name, func(t *testing.T) {
			require.Contains(t, routine.createSQL(), `SECURITY DEFINER SET search_path = pg_catalog AS $purge$`)
			catalog := affinityPurgeDefiner{
				Schema: "device-state", Name: routine.name, OwnerMatches: true,
				OneTextArg: true, Pinned: true, Body: routine.body, Language: routine.language,
				Result: routine.result,
			}
			require.True(t, catalog.approved())
			for _, change := range []func(*affinityPurgeDefiner){
				func(row *affinityPurgeDefiner) { row.Name = "extra_purge" },
				func(row *affinityPurgeDefiner) { row.OwnerMatches = false },
				func(row *affinityPurgeDefiner) { row.OneTextArg = false },
				func(row *affinityPurgeDefiner) { row.Pinned = false },
				func(row *affinityPurgeDefiner) { row.ForeignExecute = true },
				func(row *affinityPurgeDefiner) { row.Body += "SELECT 1;" },
			} {
				changed := catalog
				change(&changed)
				require.False(t, changed.approved(), "%+v", changed)
			}
		})
	}
}

func TestAffinityPurgeRoutinesUseTenantPredicates(t *testing.T) {
	for _, routine := range affinityPurgeRoutines {
		switch routine.name {
		case AffinityPlantFence:
			require.Contains(t, routine.body, "SELECT $1, pg_catalog.current_setting(")
			require.Contains(t, routine.body, "ON CONFLICT (token, epoch) DO UPDATE SET completed_at = NULL\n"+
				"\t\tWHERE purged_tenants.completed_at IS NOT NULL;")
		case AffinityLiftFence:
			require.Contains(t, routine.body, "WHERE token = $1 AND completed_at IS NULL")
		case AffinitySweep:
			for _, table := range affinityPurgeTables {
				require.Contains(t, routine.body, `DELETE FROM "device-state".`+QuoteIdentifier(table)+" WHERE tenant_id = $1;")
			}
			require.Contains(t, routine.body, "retained pg_catalog.text := $1 || '~' ||")
			require.Contains(t, routine.body, "WHERE tenant_id = $1 OR (tenant_id = retained")
		}
	}
}
