// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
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
	for i, routine := range slices.Concat(affinityPurgeRoutines, affinityPurgeApprovedAhead) {
		t.Run(fmt.Sprintf("%d-%s", i, routine.name), func(t *testing.T) {
			require.Contains(t, routine.createSQL(), `SECURITY DEFINER SET search_path = pg_catalog AS $purge$`)
			catalog := affinityPurgeDefiner{
				Schema: "device-state", Name: routine.name, OwnerMatches: true,
				OneTextArg: true, Pinned: true, Body: routine.body, Language: routine.language,
				Result: routine.result,
			}
			require.True(t, catalog.approved())
			for _, change := range []func(*affinityPurgeDefiner){
				func(row *affinityPurgeDefiner) { row.Schema = "public" },
				func(row *affinityPurgeDefiner) { row.Extension = "other" },
				func(row *affinityPurgeDefiner) { row.Name = "extra_purge" },
				func(row *affinityPurgeDefiner) { row.Language = "other" },
				func(row *affinityPurgeDefiner) { row.Result = "text" },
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

// The installed sweep body is the one v1.16 installs and approves, byte for byte: a pod of the
// previous release that restarts mid-roll refuses any other. The body approved ahead is the next
// release's, which also deletes pending_ownerships. Both are pinned: changing either is a
// rolling-upgrade change in its own right (see affinityPurgeApprovedAhead).
func TestAffinitySweepBodiesArePinned(t *testing.T) {
	digest := func(body string) string {
		sum := sha256.Sum256([]byte(body))
		return hex.EncodeToString(sum[:])
	}
	require.Equal(t, "cd039f906ac322255f70d2becca16c65084c6730e82afcd2c0ed11d22fdabf8e", digest(affinitySweepBody()),
		"the installed sweep body changed; a previous release's pod would refuse it")
	require.Len(t, affinityPurgeApprovedAhead, 1)
	ahead := affinityPurgeApprovedAhead[0]
	require.Equal(t, AffinitySweep, ahead.name)
	require.Equal(t, "747d9e663c239123444ed30d1cbe1c864c000f4a4f1e715435b077d381f0d82f", digest(ahead.body),
		"the sweep body approved for the next release changed")
	require.Contains(t, ahead.body, `DELETE FROM "device-state"."pending_ownerships" WHERE tenant_id = $1;`)
	require.NotContains(t, affinitySweepBody(), "pending_ownerships", "this release does not install the next body")
	require.Equal(t, affinityPurgeTables, slices.DeleteFunc(slices.Clone(affinityPurgeTablesAhead),
		func(table string) bool { return table == "pending_ownerships" }), "the next body differs by that table only")
}

// The verifier accepts the installed body and the next release's, and nothing else under the
// sweep's name; only the installed one is created by the bootstrap.
func TestAffinityVerifierApprovesTheInstalledAndTheNextSweepBody(t *testing.T) {
	row := func(body string) affinityPurgeDefiner {
		return affinityPurgeDefiner{Schema: "device-state", Name: AffinitySweep, OwnerMatches: true,
			OneTextArg: true, Pinned: true, Body: body, Language: "plpgsql", Result: "jsonb"}
	}
	require.True(t, row(affinitySweepBody()).approved(), "installed body")
	require.True(t, row(affinityPurgeApprovedAhead[0].body).approved(), "next release's body")
	require.False(t, row(affinityPurgeApprovedAhead[0].body+" ").approved())
	other := slices.Clone(affinityPurgeTablesAhead)
	other = append(other, "latest_texts")
	require.False(t, row(affinitySweepBodyFor(other)).approved())
	installed := 0
	for _, routine := range affinityPurgeRoutines {
		if routine.name == AffinitySweep {
			installed++
			require.Equal(t, affinitySweepBody(), routine.body)
		}
	}
	require.Equal(t, 1, installed)
}

func TestAffinityBootstrapInstallsOnlyTheCurrentSweep(t *testing.T) {
	ddl := rdbtest.NewStatementCounter(`CREATE OR REPLACE FUNCTION "device-state".sweep_tenant(`)
	ddl.Record(true)
	db := sqlitetest.OpenMemory(t, &gorm.Config{DryRun: true, Logger: ddl})
	require.NoError(t, InstallAffinityPurge(db, "legacy"))
	sweeps := ddl.MarkedSQL()
	require.Len(t, sweeps, 1)
	require.Contains(t, sweeps[0], "$purge$"+affinitySweepBody()+"$purge$")
}
