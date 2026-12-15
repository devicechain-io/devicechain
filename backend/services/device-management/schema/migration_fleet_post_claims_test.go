// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestFleetPostClaimsReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, insertOp(db, "legacy", "READY"))
	require.NoError(t, insertLn(db, 1, 1, "1", "PLANNED"))
	// Resume after the first table committed, then replay the whole step.
	require.NoError(t, db.AutoMigrate(&fleetPostHeader{}))
	for range 2 {
		require.NoError(t, NewFleetPostClaimsSchema().Migrate(db))
	}
	require.NoError(t, insertOp(db, "old-writer", "READY"))
	require.NoError(t, insertLn(db, 2, 1, "2", "PLANNED"))
	var n int
	require.NoError(t, db.Raw(`SELECT count(*) FROM fleet_operations o JOIN fleet_operation_lines l ON l.operation_id=o.id
WHERE o.claims_required IS NULL AND l.claim_verdict IS NULL`).Row().Scan(&n))
	require.Equal(t, 2, n)
}
