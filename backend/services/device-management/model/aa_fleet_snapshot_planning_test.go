// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The offline gate can check the emitted PostgreSQL clause. The fleetpg
// test checks that the server holds the resulting lock through a chunk.
func TestSnapshotPlannerRequestsSourceShareLock(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	var query string
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:snapshot_source_lock", func(tx *gorm.DB) {
		query = tx.Statement.SQL.String()
	}))
	_, err = fleetSnapshotForPlan(db.WithContext(t.Context()), 1)
	require.NoError(t, err)
	require.Contains(t, query, " FOR SHARE")
}

func TestSnapshotPlannerRollsBackChunkThatCrossesExpiry(t *testing.T) {
	now := time.Now().UTC()
	previous := fleetClock
	fleetClock = func() time.Time { return now }
	t.Cleanup(func() { fleetClock = previous })

	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
	f := seedSnapshotPlanner(t, api, ctx, fleetSnapshotPlanChunk+3, true)
	baseline := f.usage()
	var deadline time.Time
	before, after := 0, 0
	op, err := f.plan(fleetSnapshotPlanHooks{
		beforeCommit: func(*gorm.DB) error {
			before++
			if before == 2 {
				now = deadline.Add(time.Second)
			}
			return nil
		},
		afterCommit: func() error {
			after++
			if after == 1 {
				prefix := f.op()
				require.NotNil(t, prefix)
				require.Len(t, f.lines(prefix), fleetSnapshotPlanChunk)
				require.EqualValues(t, f.snap.DeviceCount, f.usage().Reserved)
				deadline = prefix.ExpiresAt.Time
			}
			return nil
		},
	})
	require.ErrorIs(t, err, errFleetSnapshotPlanExpired)
	require.Nil(t, op)
	require.Equal(t, 2, before, "both chunks reached the pre-commit hook")
	require.Equal(t, 1, after, "the chunk that crossed expiry must roll back")
	expired := f.op()
	require.NotNil(t, expired)
	require.Equal(t, FleetDispatchAborted, expired.Dispatch)
	require.Empty(t, f.lines(expired))
	require.Equal(t, baseline, f.usage())
}
