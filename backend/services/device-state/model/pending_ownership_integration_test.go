// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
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
// pending_ownerships, once per tenant.
func TestAnOrdinaryBatchSendsNoPendingOwnershipStatementOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "pendingcost")
	t0 := time.Now().UTC().Truncate(time.Second)
	var updates []ProjectionUpdate
	for _, tok := range []string{"d1", "d2", "d3"} {
		updates = append(updates, withIncarnation(data("a", tok, t0), 23))
	}
	for _, tc := range []struct {
		name         string
		at           time.Time
		pendingReads int64
	}{
		{"first sight", t0, 1},
		{"ordinary", t0.Add(time.Minute), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i := range updates {
				updates[i].OccurredAt = tc.at
			}
			pending := rdbtest.NewStatementCounter("pending_ownerships")
			require.NoError(t, countedApi(api, pending).MergeProjectionBatch(context.Background(), updates))
			all, marked := pending.Counts()
			require.Equal(t, tc.pendingReads, marked, "statements on pending_ownerships")
			// The erasure fence read and the heartbeat upsert, as before pending ownership.
			require.Equal(t, int64(2), all-marked, "statements other than pending_ownerships")
		})
	}
}
