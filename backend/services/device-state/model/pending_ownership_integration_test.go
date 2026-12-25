// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// An upgraded writer takes the pending fact over in the transaction that creates the device's
// row, on both of its paths, so the row never commits without it.
func TestFirstReportTakesOverPendingOwnershipOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "pendingfirst")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Second)
	report := at.Add(-time.Minute)
	for name, update := range map[string]ProjectionUpdate{
		"heartbeat": withIncarnation(deletionUpdate("a", "heartbeat", report), 23),
		"locked":    withIncarnation(claim("a", "locked", report, presence.ClaimConnected, 1), 23),
	} {
		t.Run(name, func(t *testing.T) {
			update.Identity.Owners = Owners{Anchors: []string{"customer:old"}, At: report}
			applied, err := api.ApplyDeviceOwnership(ctx, update.DeviceToken, []string{"customer:new"}, at, 23)
			require.NoError(t, err)
			require.True(t, applied)
			requirePendingOwnership(t, api, ctx, update.DeviceToken, 1)
			require.Empty(t, visibleLegacyStates(t, api, ctx, update.DeviceToken))

			require.NoError(t, api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{update}))
			rows := visibleLegacyStates(t, api, ctx, update.DeviceToken)
			require.Len(t, rows, 1)
			require.Equal(t, ownerSet([]string{"customer:new"}), rows[0].ScopeAnchors)
			require.True(t, rows[0].ScopeAnchorsAt.Time.Equal(at.Add(ownershipSettle)))
			requirePendingOwnership(t, api, ctx, update.DeviceToken, 0)
		})
	}
}

// THE HANDOFF, both ways round. Each side is held open mid-transaction while the other runs:
// whichever commits second must find what the first left, and neither may strand the stamp in
// pending_ownerships beside a row that will never read it.
func TestOwnershipFactAndFirstReportHandOffOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "pendinghandoff")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Second)
	report := at.Add(-time.Minute)
	first := func(token string) ProjectionUpdate {
		u := withIncarnation(deletionUpdate("a", token, report), 23)
		u.Identity.Owners = Owners{Anchors: []string{"customer:old"}, At: report}
		return u
	}
	blocked := func(t *testing.T, done <-chan error) {
		t.Helper()
		select {
		case err := <-done:
			t.Fatalf("the second transaction did not wait for the first: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
	}
	settled := func(t *testing.T, token string) {
		t.Helper()
		rows := visibleLegacyStates(t, api, ctx, token)
		require.Len(t, rows, 1)
		require.Equal(t, ownerSet([]string{"customer:new"}), rows[0].ScopeAnchors)
		requirePendingOwnership(t, api, ctx, token, 0)
	}

	t.Run("report first", func(t *testing.T) {
		tx := api.RDB.DB(core.WithTenant(t.Context(), "")).Begin()
		require.NoError(t, tx.Error)
		require.NoError(t, api.MergeProjectionBatchTx(tx, []ProjectionUpdate{first("report-first")}))
		done := make(chan error, 1)
		go func() {
			_, err := api.ApplyDeviceOwnership(ctx, "report-first", []string{"customer:new"}, at, 23)
			done <- err
		}()
		blocked(t, done)
		require.NoError(t, tx.Commit().Error)
		require.NoError(t, <-done)
		settled(t, "report-first")
	})

	t.Run("fact first", func(t *testing.T) {
		tx := api.RDB.DB(ctx).Begin()
		require.NoError(t, tx.Error)
		applied, err := applyOwnership(tx, "fact-first", eventIncarnation(23), ownerSet([]string{"customer:new"}),
			at.Add(ownershipSettle))
		require.NoError(t, err)
		require.True(t, applied)
		done := make(chan error, 1)
		go func() {
			done <- api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{first("fact-first")})
		}()
		blocked(t, done)
		require.NoError(t, tx.Commit().Error)
		require.NoError(t, <-done)
		settled(t, "fact-first")
	})
}

// THE HOT PATH. A batch of devices that all have rows is ONE statement on Postgres, exactly as
// before: the upsert reports the rows it inserted through its own RETURNING, so it sends no
// pending_ownerships statement and no other read. Only a batch that creates rows reads
// pending_ownerships, once per tenant; one that finds facts waiting sends one update and one
// delete more, however many devices they are for.
func TestAnOrdinaryBatchSendsNoPendingOwnershipStatementOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "pendingcost")
	t0 := time.Now().UTC().Truncate(time.Second)
	batch := func(prefix string, n int) []ProjectionUpdate {
		var updates []ProjectionUpdate
		for i := range n {
			updates = append(updates, withIncarnation(data("a", fmt.Sprintf("%s%02d", prefix, i), t0), 23))
		}
		return updates
	}
	known, waiting := batch("d", 3), batch("w", 32)
	for _, u := range waiting {
		_, err := api.ApplyDeviceOwnership(core.WithTenant(t.Context(), "a"), u.DeviceToken, []string{"customer:new"}, t0, 23)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		name         string
		updates      []ProjectionUpdate
		at           time.Time
		pendingReads int64
	}{
		{"first sight", known, t0, 1},
		{"ordinary", known, t0.Add(time.Minute), 0},
		{"first sight, 32 facts waiting", waiting, t0, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range tc.updates {
				tc.updates[i].OccurredAt = tc.at
			}
			pending := rdbtest.NewStatementCounter("pending_ownerships")
			require.NoError(t, countedApi(api, pending).MergeProjectionBatch(context.Background(), tc.updates))
			all, marked := pending.Counts()
			require.Equal(t, tc.pendingReads, marked, "statements on pending_ownerships")
			// The erasure fence read and the heartbeat upsert, as before pending ownership.
			require.Equal(t, int64(2), all-marked, "statements other than pending_ownerships")
		})
	}
}

// THE LOCK ORDER of a deletion that finds no live view. A first report that also resets its new
// row deletes the device's leftover children and only then settles the pending fact; it is
// paused between the two while the deletion runs. The deletion must wait for the device's key
// before it touches the pending fact: one that deleted the fact first would wait on those
// children while the report waits on the fact, and PostgreSQL would abort one of them.
func TestAParentlessDeletionWaitsForAFirstReportOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "pendingdelete")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	// A reading whose device has no live view, old enough for the deletion to remove.
	require.NoError(t, api.RDB.DB(ctx).Exec(`INSERT INTO "device-state".latest_measurements
		(tenant_id, device_token, name, value, occurred_time, created_at, updated_at)
		VALUES ('a', 'd', 'leftover', 1, ?, ?, ?)`, at, at, at).Error)

	type pauseKey struct{}
	reached, resume := make(chan struct{}), make(chan struct{})
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:pause", func(db *gorm.DB) {
		// A dry run only builds the SQL of a subquery.
		if !db.DryRun && db.Statement.Context.Value(pauseKey{}) != nil && db.Statement.Schema != nil && db.Statement.Schema.Name == "PendingOwnership" {
			close(reached)
			<-resume
		}
	}))
	reported := make(chan error, 1)
	go func() {
		reported <- api.MergeProjectionBatch(context.WithValue(context.Background(), pauseKey{}, true), []ProjectionUpdate{
			withIncarnation(claim("a", "d", at, presence.ClaimConnected, 1), 17),
			withIncarnation(claim("a", "d", at, presence.ClaimConnected, 2), 23),
		})
	}()
	select {
	case <-reached:
	case err := <-reported:
		t.Fatalf("the report never reached its pending facts: %v", err)
	}
	type deletion struct {
		deleted bool
		err     error
	}
	done := make(chan deletion, 1)
	go func() {
		deleted, err := api.ApplyDeviceDeleted(ctx, "d", 23, time.Now().UTC())
		done <- deletion{deleted, err}
	}()
	require.Eventually(t, func() bool {
		var waiting int64
		require.NoError(t, api.RDB.Database.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting).Error)
		return waiting == 1
	}, 10*time.Second, 10*time.Millisecond, "the deletion must be waiting for the report")
	close(resume)
	require.NoError(t, <-reported)
	got := <-done
	require.NoError(t, got.err)
	require.True(t, got.deleted)
	require.Empty(t, visibleLegacyStates(t, api, ctx, "d"))
	requirePendingOwnership(t, api, ctx, "d", 0)
}
