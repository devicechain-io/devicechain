// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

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
	for _, statement := range []string{readFloorsSQL, checkWriterSQL, enforceWriterSQL, advertiseSQL, evaluateInventorySQL} {
		require.Contains(t, statement, "SECURITY DEFINER")
		require.Contains(t, statement, "SET search_path = pg_catalog, dc_rollout_fence, pg_temp")
	}
	require.Contains(t, evaluateInventorySQL, "WHERE f.level < EXCLUDED.level")
	require.Contains(t, evaluateInventorySQL, "IF cardinality(v_blockers) = 0 AND p_raise")
	require.Contains(t, preserveFloorSQL, "NEW.level >= OLD.level")
	require.Contains(t, advertiseSQL, "clock_timestamp()")
	require.Contains(t, advertiseSQL, "a.incarnation = p_incarnation AND a.trusted")
	require.Contains(t, advertiseSQL, "AND a.image_digest = p_digest AND a.level = p_level")
}
