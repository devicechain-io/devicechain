// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func fleetLineVerdicts(t *testing.T, db *gorm.DB) map[int]*string {
	t.Helper()
	var rows []struct {
		Ordinal      int
		ClaimVerdict *string
	}
	require.NoError(t, db.Raw(`SELECT ordinal, claim_verdict FROM fleet_operation_lines ORDER BY ordinal`).Scan(&rows).Error)
	out := make(map[int]*string, len(rows))
	for _, r := range rows {
		out[r.Ordinal] = r.ClaimVerdict
	}
	return out
}

// A previous-release eraser redacts a line without knowing claim_verdict. The
// migration scrubs what such an eraser already left, and its trigger clears the
// verdict in the same row write for every later one.
func TestFleetRedactionScrubPostgres(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, NewFleetPostClaimsSchema().Migrate(db))
	require.NoError(t, insertOp(db, "claims", "RUNNING"))
	for ordinal := 1; ordinal <= 3; ordinal++ {
		require.NoError(t, insertLn(db, 1, ordinal, "NULL", "POSTED"))
	}
	require.NoError(t, db.Exec(`UPDATE fleet_operation_lines SET claim_verdict = '{"tenant":"acme"}'`).Error)
	// The older eraser's exact shape: no claim_verdict in its SET list.
	oldErase := func(ordinal int) {
		t.Helper()
		res := db.Exec(`UPDATE fleet_operation_lines SET target_key = '', prior = NULL, posted_value = NULL, detail = '',
redacted_at = now() WHERE operation_id = 1 AND ordinal = ? AND redacted_at IS NULL`, ordinal)
		require.NoError(t, res.Error)
		require.EqualValues(t, 1, res.RowsAffected)
	}
	oldErase(1)
	require.NotNil(t, fleetLineVerdicts(t, db)[1], "fixture: an older eraser leaves the verdict")

	for range 2 {
		require.NoError(t, NewFleetRedactionScrubSchema().Migrate(db))
	}
	verdicts := fleetLineVerdicts(t, db)
	require.Nil(t, verdicts[1], "the migration scrubs a line redacted before it")
	require.NotNil(t, verdicts[2])
	require.NotNil(t, verdicts[3])

	oldErase(2)
	// An ordinary write to a live line keeps its verdict.
	require.NoError(t, db.Exec(`UPDATE fleet_operation_lines SET code = 'X' WHERE operation_id = 1 AND ordinal = 3`).Error)
	verdicts = fleetLineVerdicts(t, db)
	require.Nil(t, verdicts[2], "the trigger clears a verdict an older eraser leaves")
	require.NotNil(t, verdicts[3])
}
