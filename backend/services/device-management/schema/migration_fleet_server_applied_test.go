// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestFleetServerAppliedMigrationExpandsAndReplays(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, insertOp(db, "test", "READY"))
	attempt := func(ordinal int, posting, verdict string) error {
		t.Helper()
		return db.Exec(fmt.Sprintf(insertLine, ", settlement", 1, ordinal, "1", posting, ", '"+verdict+"'")).Error
	}
	require.NoError(t, attempt(1, "POSTED", "CONFIRMED"))
	require.Error(t, attempt(2, "POSTED", "SERVER_APPLIED"))
	migration := NewFleetServerAppliedSchema()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, attempt(2, "POSTED", "SERVER_APPLIED"))
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, attempt(3, "POSTED", "SERVER_APPLIED"))
	require.NoError(t, attempt(4, "POSTED", "AMBIGUOUS"))
	require.Error(t, attempt(5, "PLANNED", "SERVER_APPLIED"))
	require.Error(t, attempt(6, "POSTED", "NOT_A_VERDICT"))
}
