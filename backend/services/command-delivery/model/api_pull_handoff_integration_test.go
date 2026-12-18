// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
)

// A cancel that waits for a concurrent begin must see the begin it waited for.
// The update's own snapshot predates it, so without the row lock taken first the
// command is recorded as never delivered while its write is in flight.
func TestCancelledBatchWaitsForABeginOnPostgres(t *testing.T) {
	f, sys, requests := pgDispatchFixtureSeeded(t, "dcpullcancel", func(f *dispatchFixture) {
		b := CommandBatch{OriginClass: sql.NullString{String: string(control.ClassManual), Valid: true}}
		b.Token, b.TenantId = uuid.NewString(), "acme"
		require.NoError(t, f.db.Create(&b).Error)
		require.NoError(t, f.db.Model(&Command{}).Where("token = ?", "cancelled").UpdateColumn("batch_id", b.ID).Error)
	}, "cancelled")
	reply, err := f.ReserveDispatch(f.ctx, requests[0])
	require.NoError(t, err)
	id := reply.Body.Attempt.CommandID
	require.NoError(t, f.db.Model(&CommandBatch{}).Where("id IN (?)", f.db.Model(&Command{}).Select("batch_id").Where("id = ?", id)).
		UpdateColumn("cancelled_at", time.Now()).Error)

	begin := f.db.Begin()
	require.NoError(t, begin.Error)
	defer begin.Rollback()
	require.NoError(t, begin.Exec("SELECT 1 FROM commands WHERE id = ? FOR UPDATE", id).Error)
	var r dispatchReservation
	require.NoError(t, begin.Where("command_id = ?", id).Take(&r).Error)
	digest := handoff.Digest{1}
	require.NoError(t, transitionAttempt(begin, r, handoff.InFlight, digest[:]))

	type result struct {
		stopped bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		stopped, err := f.API.stopCancelledBatchCommand(f.ctx, "id = ?", []any{id})
		done <- result{stopped, err}
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, begin.Commit().Error)
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.False(t, got.stopped)
	case <-time.After(30 * time.Second):
		t.Fatal("the cancel did not finish")
	}
	assertStatus(t, f.API, f.ctx, "cancelled", CommandSent)

	// Once CD has proof that nothing was sent, the cancel lands.
	require.NoError(t, f.db.Where("command_id = ?", id).Take(&r).Error)
	require.NoError(t, transitionAttempt(f.db, r, handoff.NotSent, digest[:]))
	stopped, err := f.API.stopCancelledBatchCommand(f.ctx, "id = ?", []any{id})
	require.NoError(t, err)
	require.True(t, stopped)
	assertStatus(t, f.API, f.ctx, "cancelled", CommandCancelled)
}
