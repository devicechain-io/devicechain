// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The old pods still read profiles while the column is added. The change gives up within its
// lock budget; a plain ALTER TABLE would queue and hold every later reader behind it.
func TestOutcomeColumnWaitsWithinTheLockBudgetPostgres(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, db.Exec("CREATE TABLE device_profiles (id bigint PRIMARY KEY)").Error)
	reader := db.Begin()
	require.NoError(t, reader.Error)
	defer reader.Rollback()
	require.NoError(t, reader.Exec("SELECT count(*) FROM device_profiles").Error)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := OutcomeDeclarationSchema.Migrate(db.WithContext(rdb.WithMigrationLockBudget(ctx, time.Second)))
	require.ErrorContains(t, err, "no moment to alter")
	require.NoError(t, reader.Rollback().Error)
	for range 2 {
		require.NoError(t, OutcomeDeclarationSchema.Migrate(db))
	}
	require.True(t, db.Migrator().HasColumn(&profileOutcomeSnapshot{}, "OutcomeDeclaration"))
}

// The reservation index is built in the transaction that holds the bounded table lock.
func TestReservationIndexIsBuiltUnderTheBoundedLockPostgres(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, IntentExecutionsSchema.Migrate(db))
	require.NoError(t, OutcomeOffersSchema.Migrate(db))
	var bounded []bool
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("index_lock", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "uix_intent_reservation") {
			_, open := tx.Statement.ConnPool.(gorm.TxCommitter)
			bounded = append(bounded, open)
		}
	}))
	for range 2 {
		require.NoError(t, OutcomePermitsSchema.Migrate(db))
	}
	require.Equal(t, []bool{true, true}, bounded)
}
