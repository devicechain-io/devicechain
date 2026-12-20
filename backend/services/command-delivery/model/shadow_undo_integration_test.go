// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The answer to a COMMIT can be lost before the server has applied it. The undo runs on another
// connection, where the row is not visible yet, and must still leave nothing behind.
func TestClaimsV20CDUndoWaitsForTheLostInsert(t *testing.T) {
	for _, commit := range []bool{true, false} {
		api := newPostgresApi(t)
		db := api.RDB.Database.WithContext(core.WithSystemContext(t.Context()))
		row := shadowBoot{ShadowBoot: controljournal.ShadowBoot{BootID: "lost"}, ProcessKeyID: "lost", StartedAt: time.Now().UTC()}
		lost := db.Begin()
		require.NoError(t, lost.Error)
		defer lost.Rollback()
		require.NoError(t, lost.Create(&row).Error)
		ctx, cancel := context.WithTimeout(db.Statement.Context, 20*time.Second)
		defer cancel()
		undone := make(chan error, 1)
		go func() { undone <- undoShadowBoot(db.WithContext(ctx), row) }()
		require.Eventually(t, func() bool {
			var waiting int64
			return lost.Raw("SELECT count(*) FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid))").Scan(&waiting).Error == nil && waiting == 1
		}, 10*time.Second, 10*time.Millisecond, "the undo did not wait for the insert")
		if commit {
			require.NoError(t, lost.Commit().Error)
		} else {
			require.NoError(t, lost.Rollback().Error)
		}
		require.NoError(t, <-undone)
		var rows int64
		require.NoError(t, db.Model(&shadowBoot{}).Where("boot_id = ?", "lost").Count(&rows).Error)
		require.Zero(t, rows)
	}
}
