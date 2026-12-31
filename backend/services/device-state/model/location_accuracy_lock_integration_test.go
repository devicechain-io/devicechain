// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// Old pods write positions while the columns are added. The change gives up within its lock
// budget; a plain ALTER TABLE would queue and hold every later read and write behind it.
func TestVerticalAccuracyWaitsWithinTheLockBudgetOnPostgres(t *testing.T) {
	db := newPostgresProjectionApi(t, "accuracylock").RDB.Database
	migration := NewLocationVerticalAccuracySchema()
	require.NoError(t, migration.Rollback(db))
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec(`LOCK TABLE "device-state".latest_locations IN ROW EXCLUSIVE MODE`).Error)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := migration.Migrate(db.WithContext(rdb.WithMigrationLockBudget(ctx, time.Second)))
	require.ErrorContains(t, err, "no moment to alter")
	require.NoError(t, writer.Rollback().Error)
	for range 2 {
		require.NoError(t, migration.Migrate(db))
	}
	for _, column := range []string{"vertical_accuracy", "vertical_accuracy_at"} {
		require.True(t, db.Migrator().HasColumn(&LatestLocation{}, column), column)
	}
}
