// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOwnershipClaimRetriesWhenConflictRowDisappears(t *testing.T) {
	api := newSQLiteProjectionApi(t, "claimretry")
	ctx := core.WithTenant(t.Context(), "a")
	require.NoError(t, api.RDB.DB(ctx).Create(blankDeviceState("d")).Error)
	// Reproduce the statement results of the Postgres interleaving on the offline gate:
	// the insert conflicts, then the locked read finds no parent.
	require.NoError(t, api.RDB.Database.Callback().Create().After("gorm:create").
		Register("test:vanish_after_conflict", func(db *gorm.DB) {
			if db.Statement.Schema != nil && db.Statement.Schema.Name == "DeviceState" && db.RowsAffected == 0 {
				require.NoError(t, db.Session(&gorm.Session{NewDB: true}).Unscoped().
					Where("device_token = ?", "d").Delete(&DeviceState{}).Error)
			}
		}))

	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, time.Now(), 23)
	require.NoError(t, err)
	require.True(t, applied)
	var pending PendingOwnership
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", "d").Take(&pending).Error)
	require.Equal(t, int64(23), pending.Incarnation)
	requireLiveCounts(t, api, "a", "d", 0)
}

func TestParentlessDeletionClaimsKeyBeforePendingFacts(t *testing.T) {
	api := newSQLiteProjectionApi(t, "claimbeforepending")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now()
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	require.True(t, applied)

	var writes []string
	require.NoError(t, api.RDB.Database.Callback().Create().After("gorm:create").
		Register("test:record_claim", func(db *gorm.DB) {
			if db.Statement.Schema != nil && db.Statement.Schema.Name == "DeviceState" && db.RowsAffected == 1 {
				writes = append(writes, "claim parent key")
			}
		}))
	require.NoError(t, api.RDB.Database.Callback().Delete().After("gorm:delete").
		Register("test:record_pending_delete", func(db *gorm.DB) {
			if db.Statement.Schema != nil && db.Statement.Schema.Name == "PendingOwnership" && db.RowsAffected == 1 {
				writes = append(writes, "delete pending fact")
			}
		}))

	applied, err = api.ApplyDeviceDeleted(ctx, "d", 23, at)
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, []string{"claim parent key", "delete pending fact"}, writes)
	requireLiveCounts(t, api, "a", "d", 0)
}
