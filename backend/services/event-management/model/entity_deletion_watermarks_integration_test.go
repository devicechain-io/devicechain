// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntegrationDeletionResweepWaitsForOlderTransaction(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itwatermarktxn"))
	ctx := core.WithTenant(context.Background(), "acme")
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	// Pin a second connection in a transaction before arming the watermark. It
	// represents a persist that saw no watermark and then waited on unrelated rows.
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	var started time.Time
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT transaction_timestamp()").Scan(&started))
	cutoff := time.Now().UTC().Truncate(time.Microsecond)
	_, err = api.DeleteAnchorsForEntity(ctx, "area", "floor", cutoff)
	require.NoError(t, err)
	var w EntityDeletionWatermark
	require.NoError(t, api.RDB.DB(ctx).Take(&w).Error)
	require.NotNil(t, w.ResweepAfter)
	require.NotNil(t, w.ArmedAt)
	require.True(t, started.Before(*w.ArmedAt))
	assert.WithinDuration(t, w.ArmedAt.Add(EntityDeletionResweepDelay), *w.ResweepAfter, time.Millisecond,
		"the arm time and the schedule come from one database clock reading")
	plant := func(id string) {
		require.NoError(t, api.RDB.DB(ctx).Create(&EventAnchor{EventId: []byte(id), DeviceToken: "pump",
			OccurredTime: cutoff.Add(-time.Hour), AnchorType: "area", AnchorToken: "floor"}).Error)
	}
	count := func() int64 {
		var n int64
		require.NoError(t, api.RDB.DB(ctx).Model(&EventAnchor{}).Count(&n).Error)
		return n
	}
	plant("first")
	before := time.Now().UTC()
	require.NoError(t, api.ResweepEntityDeletionWatermark(context.Background(), w))
	assert.Equal(t, int64(1), count(), "a postponed pass does not scan: the cleanup that counts runs once older transactions end")
	var rearmed EntityDeletionWatermark
	require.NoError(t, api.RDB.DB(ctx).Take(&rearmed).Error)
	require.NotNil(t, rearmed.ResweepAfter, "an older transaction can still persist late anchors")
	assert.WithinDuration(t, before.Add(time.Minute), *rearmed.ResweepAfter, 5*time.Second)
	assert.False(t, rearmed.ResweepAfter.Equal(*w.ResweepAfter), "CAS must replace the schedule")
	require.NotNil(t, rearmed.ArmedAt)
	assert.True(t, rearmed.ArmedAt.Equal(*w.ArmedAt), "a re-arm must not move the arm time")

	require.NoError(t, tx.Commit())
	// A transaction that started after the first resweep saw the committed
	// watermark must not hold the schedule open.
	newer, err := conn.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer newer.Rollback()
	require.NoError(t, newer.QueryRowContext(ctx, "SELECT transaction_timestamp()").Scan(&started))
	plant("after-commit")
	require.NoError(t, api.ResweepEntityDeletionWatermark(context.Background(), rearmed))
	assert.Zero(t, count(), "the clearing pass cleans")
	var cleared EntityDeletionWatermark
	require.NoError(t, api.RDB.DB(ctx).Take(&cleared).Error)
	assert.Nil(t, cleared.ResweepAfter, "the next pass can clear after the old transaction ends")
}

func TestIntegrationResweepWaitsForWriterStartedBeforeWatermarkCommit(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itwatermarkcommit"))
	ctx := core.WithTenant(context.Background(), "acme")
	cutoff := time.Now().UTC().Truncate(time.Microsecond)

	// Run the real arm inside an outer transaction so we control when it becomes visible.
	deletion := api.RDB.DB(ctx).Begin()
	require.NoError(t, deletion.Error)
	defer deletion.Rollback()
	deleting := NewApi(&rdb.RdbManager{Database: deletion})
	_, err := deleting.recordEntityDeletion(ctx, "area", "floor", cutoff)
	require.NoError(t, err)

	writer := api.RDB.DB(ctx).Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	var started time.Time
	require.NoError(t, writer.Raw("SELECT transaction_timestamp()").Scan(&started).Error)
	require.NoError(t, api.CreateEventAnchors(ctx, writer, []*EventAnchor{{
		EventId: []byte("late"), DeviceToken: "pump", OccurredTime: cutoff.Add(-time.Hour),
		AnchorType: "area", AnchorToken: "floor",
	}}))
	var count int64
	require.NoError(t, writer.Model(&EventAnchor{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "the writer missed the uncommitted watermark")
	require.NoError(t, deletion.Commit().Error)

	read := func() EntityDeletionWatermark {
		t.Helper()
		var w EntityDeletionWatermark
		require.NoError(t, api.RDB.DB(ctx).Take(&w).Error)
		return w
	}
	w := read()
	require.NotNil(t, w.ArmedAt)
	require.True(t, started.After(*w.ArmedAt))
	require.NoError(t, api.ResweepEntityDeletionWatermark(context.Background(), w))
	retry := read()
	require.NotNil(t, retry.ResweepAfter, "the writer can still commit its anchor")
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&EventAnchor{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, api.ResweepEntityDeletionWatermark(context.Background(), retry))
	require.NoError(t, api.RDB.DB(ctx).Model(&EventAnchor{}).Count(&count).Error)
	assert.Zero(t, count)
	assert.Nil(t, read().ResweepAfter)
}
