// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestFencePostgresCIRequiresTheLiveSuite(t *testing.T) {
	script, err := os.ReadFile("../../../hack/migration-diff.sh")
	require.NoError(t, err)
	for _, required := range []string{
		`-run Postgres ./rolloutfence`,
		`--- PASS: TestFencePostgresOwnershipAndWriterExclusion (`,
		`grep -q -- '--- SKIP' <<<"$fence_pg_out"`,
	} {
		require.True(t, strings.Contains(string(script), required), "real-server gate lacks %q", required)
	}
	allowlist, err := os.ReadFile("../../../hack/silent-skip-allowlist.txt")
	require.NoError(t, err)
	require.Contains(t, string(allowlist), "github.com/devicechain-io/dc-microservice/rolloutfence TestFencePostgresOwnershipAndWriterExclusion # ")
}

func TestFenceSQLContracts(t *testing.T) {
	t.Run("per-area state", func(t *testing.T) {
		require.Contains(t, checkWriterSQL, "WHERE area = p_area FOR SHARE")
		require.NotContains(t, evaluateInventorySQL, "WHERE singleton")
	})
	t.Run("floor revision", func(t *testing.T) {
		require.Contains(t, preserveFloorSQL, "SET revision = s.revision + 1")
	})
	t.Run("all relations", func(t *testing.T) {
		require.NotContains(t, verifyFenceGrantsSQL, "relkind")
	})
	t.Run("exact routines", func(t *testing.T) {
		require.NotRegexp(t, `\bproname\b`, verifyFenceGrantsSQL)
		require.Contains(t, verifyFenceGrantsSQL, "'dc_rollout_fence.check_writer(text)'::regprocedure")
	})
	t.Run("read-only status", func(t *testing.T) {
		require.Contains(t, statusQuery, "dc_rollout_fence.inventory_blockers(")
		require.Contains(t, inventoryBlockersSQL, "STABLE SECURITY DEFINER")
		require.NotRegexp(t, `(?mi)^\s*(INSERT|UPDATE|DELETE|TRUNCATE)\b`, inventoryBlockersSQL)
		require.Contains(t, readEvidenceSQL, "STABLE SECURITY DEFINER")
		require.Contains(t, readEvidenceSQL, "a.instance = p_instance AND p_instance = current_database() AND p_areas ? a.area")
		require.NotRegexp(t, `(?mi)^\s*(INSERT|UPDATE|DELETE|TRUNCATE)\b`, readEvidenceSQL)
	})
	t.Run("savepoint detection", func(t *testing.T) {
		require.Contains(t, checkWriterQuery, "FROM pg_catalog.pg_export_snapshot()")
	})
	t.Run("admission lock timeout", func(t *testing.T) {
		require.Regexp(t, `SET lock_timeout = '[1-9][0-9]*ms'`, evaluateInventorySQL)
	})
}

func TestFenceRaiseRetriesOnlyLockTimeout(t *testing.T) {
	timeout := &pgconn.PgError{Code: "55P03"}
	attempts := 0
	err := retryRaise(t.Context(), func(ctx context.Context) error {
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		attempts++
		return timeout
	})
	require.ErrorIs(t, err, ErrWritersBusy)
	require.ErrorContains(t, err, "writers busy, retry")
	require.Equal(t, 3, attempts)

	attempts = 0
	require.NoError(t, retryRaise(t.Context(), func(context.Context) error {
		attempts++
		if attempts == 1 {
			return timeout
		}
		return nil
	}))
	require.Equal(t, 2, attempts)

	attempts = 0
	require.ErrorIs(t, retryRaise(t.Context(), func(context.Context) error {
		attempts++
		return ErrLowerFloor
	}), ErrLowerFloor)
	require.Equal(t, 1, attempts)
}

func TestFenceServingGrantsAreExecuteOnly(t *testing.T) {
	const serving = "fence-serving"
	const operator = "fence-operator"
	for _, statement := range fenceGrants(serving, operator) {
		if !strings.HasPrefix(statement, "GRANT ") || !strings.Contains(statement, `"fence-serving"`) {
			continue
		}
		require.Contains(t, []string{
			`GRANT USAGE ON SCHEMA dc_rollout_fence TO "fence-serving"`,
			`GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO "fence-serving"`,
			`GRANT EXECUTE ON FUNCTION dc_rollout_fence.check_writer(text) TO "fence-serving"`,
		}, statement)
	}
}

func TestFenceCheckRequiresAnExistingTransaction(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.ErrorIs(t, CheckWriter(t.Context(), db, eventArea), ErrWriterTransaction)
}

func TestFenceWriterSQLUsesAuthenticatedGenerationAndLocksFloor(t *testing.T) {
	require.Contains(t, checkWriterSQL, "r.oid = w.principal AND r.rolname = w.role_name")
	require.Contains(t, checkWriterSQL, "r.rolname = session_user")
	require.Contains(t, checkWriterSQL, "FOR SHARE")
	require.Contains(t, checkWriterSQL, "v_level IS NULL OR v_level < v_floor")
}

func TestFenceDefinerRoutinesPinSearchPath(t *testing.T) {
	for _, statement := range []string{readFloorsSQL, checkWriterSQL, enforceWriterSQL, advertiseSQL, readEvidenceSQL, inventoryBlockersSQL, evaluateInventorySQL} {
		require.Contains(t, statement, "SECURITY DEFINER")
		require.Contains(t, statement, "SET search_path = pg_catalog, dc_rollout_fence, pg_temp")
	}
	require.Contains(t, evaluateInventorySQL, "WHERE f.level < EXCLUDED.level")
	require.Contains(t, evaluateInventorySQL, "IF v_blockers = '[]'::jsonb")
	require.Contains(t, preserveFloorSQL, "NEW.level < OLD.level")
	require.Contains(t, advertiseSQL, "clock_timestamp()")
	require.Contains(t, advertiseSQL, "a.incarnation = p_incarnation AND a.trusted")
	require.Contains(t, advertiseSQL, "AND a.image_digest = p_digest AND a.level = p_level")
}
