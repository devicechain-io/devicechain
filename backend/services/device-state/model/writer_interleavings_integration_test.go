// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Another pod, of this release or the one before it, deletes the device between a conflicting
// claim and its locked read. The fact or deletion must settle on its own, not wait for
// redelivery.
func TestClaimsSurviveAConcurrentDeleteOnPostgres(t *testing.T) {
	deletes := map[string]func(*testing.T, *Api, context.Context, uint64, time.Time) bool{
		"this release": func(t *testing.T, other *Api, ctx context.Context, incarnation uint64, at time.Time) bool {
			removed, err := other.ApplyDeviceDeleted(ctx, "d", incarnation, at)
			require.NoError(t, err)
			return removed
		},
		// Frozen v1.17 parent match and hard delete. Its child cleanup issues the same SQL as
		// today, and it never touches pending_ownerships.
		"previous release": func(t *testing.T, other *Api, ctx context.Context, incarnation uint64, at time.Time) bool {
			var removed bool
			require.NoError(t, other.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
				var parent DeviceState
				require.NoError(t, deviceStateQuery(tx).Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("device_token = ?", "d").First(&parent).Error)
				require.Equal(t, eventIncarnation(incarnation), parent.Incarnation)
				var err error
				removed, err = deleteLiveProjection(tx, "d", true, at)
				return err
			}))
			return removed
		},
	}
	for release, deleteDevice := range deletes {
		for _, operation := range []string{"ownership", "deletion"} {
			t.Run(operation+" against "+release, func(t *testing.T) {
				claimAgainstDelete(t, operation, deleteDevice)
			})
		}
	}
}

func claimAgainstDelete(t *testing.T, operation string, deleteDevice func(*testing.T, *Api, context.Context, uint64, time.Time) bool) {
	api := newPostgresProjectionApi(t, "claimrace")
	other := newPostgresReplica(t, api)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "a"), 15*time.Second)
	defer cancel()
	at := time.Now().UTC().Truncate(time.Second)
	report := withIncarnation(deletionUpdate("a", "d", at), 17)
	writeReport := func() {
		require.NoError(t, other.MergeProjectionBatch(ctx, []ProjectionUpdate{report}))
	}
	if operation == "ownership" {
		writeReport()
	} else {
		report = withIncarnation(report, 23)
		applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 17)
		require.NoError(t, err)
		require.True(t, applied)
		// The report arrives after the deletion's first locked read has missed.
		var wrote bool
		require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").
			Register("test:report_after_miss", func(db *gorm.DB) {
				if !wrote && db.Statement.Schema != nil && db.Statement.Schema.Name == "DeviceState" {
					require.ErrorIs(t, db.Error, gorm.ErrRecordNotFound)
					wrote = true
					writeReport()
				}
			}))
	}

	var conflicts int
	require.NoError(t, api.RDB.Database.Callback().Create().After("gorm:create").
		Register("test:delete_after_conflict", func(db *gorm.DB) {
			if db.Statement.Schema == nil || db.Statement.Schema.Name != "DeviceState" || db.RowsAffected != 0 {
				return
			}
			require.NoError(t, db.Error)
			conflicts++
			require.True(t, deleteDevice(t, other, ctx, report.Incarnation, at))
		}))

	if operation == "ownership" {
		applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
		require.NoError(t, err)
		require.True(t, applied)
		var pending PendingOwnership
		require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", "d").Take(&pending).Error)
		require.Equal(t, int64(23), pending.Incarnation)
	} else {
		applied, err := api.ApplyDeviceDeleted(ctx, "d", 17, at)
		require.NoError(t, err)
		require.False(t, applied, "the other pod already removed the projection")
		requirePendingOwnership(t, api, ctx, "d", 0)
	}
	require.Equal(t, 1, conflicts)
	requireLiveCounts(t, api, "a", "d", 0)
}
