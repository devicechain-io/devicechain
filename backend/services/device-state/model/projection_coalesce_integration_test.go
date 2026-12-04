// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/internal/coalesce"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCoalescedProjectionMatchesSerialOracleOnPostgres(t *testing.T) {
	a, b := newPostgresProjectionApi(t, "coalesceda"), newPostgresProjectionApi(t, "coalescedb")
	reuse := func(t *testing.T, name string) *Api {
		api := a
		if name == "b" {
			api = b
		}
		truncateProjection(t, api)
		return api
	}
	for _, c := range equivalenceCases() {
		t.Run(c.name, func(t *testing.T) {
			assertEquivalentWith(t, reuse, c, coalescedProjection)
		})
	}
	for _, c := range projectionReplayCases() {
		t.Run("replay/"+c.name, func(t *testing.T) {
			assertProjectionReplayWith(t, newPostgresProjectionApi(t, "coalescedreplay"), c, coalescedProjection)
		})
	}
	assertDroppedBatchCompositionWith(t, func(t *testing.T, name string) *Api { return newPostgresProjectionApi(t, name) }, coalescedProjection, true)
}

// A coalesced replica and a legacy batching replica still contend for the same
// row. Pause after the coalesced write has taken the row lock and use
// pg_blocking_pids to prove the legacy writer reaches that lock.
func TestCoalescedAndLegacyReplicasStillContendOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "coalescedreplica")
	legacy := newPostgresReplica(t, api)
	serial := newPostgresProjectionApi(t, "coalescedserial")
	const tenant, device = "acme", "same-device"
	first := reading(tenant, device, at(time.Second), "temp", 10)
	second := claim(tenant, device, at(2*time.Second), presence.ClaimDisconnected, 1)
	later := reading(tenant, device, at(3*time.Second), "temp", 30)
	batches := [][]ProjectionUpdate{{first}, {second}}
	coalesce.Join(batches, projectionUpdateKey)
	require.Len(t, batches[0], 2)

	var holder atomic.Int64
	locked, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	require.NoError(t, api.RDB.Database.Callback().Raw().After("gorm:raw").Register("test:hold_coalesced_parent", func(tx *gorm.DB) {
		if !writesDeviceStates(tx) || holder.Load() != 0 {
			return
		}
		var pid int
		row := tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT pg_backend_pid()").Row()
		if err := row.Scan(&pid); err != nil {
			tx.AddError(err)
			return
		}
		holder.Store(int64(pid))
		close(locked)
		<-release
	}))
	coalescedDone := mergeAsync(api, batches[0])
	select {
	case <-locked:
	case err := <-coalescedDone:
		t.Fatalf("coalesced transaction finished before taking the lock: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("coalesced transaction did not take the lock")
	}
	legacyDone := mergeAsync(legacy, []ProjectionUpdate{later})
	require.True(t, eventually(5*time.Second, func() bool {
		return blockedBy(t, legacy, int(holder.Load())) > 0
	}), "legacy writer must wait for the coalesced replica's row lock")
	close(release)
	require.NoError(t, await(t, coalescedDone, "coalesced replica"))
	require.NoError(t, await(t, legacyDone, "legacy replica"))
	for _, u := range []ProjectionUpdate{first, second, later} {
		require.NoError(t, mergeOneAtATime(serial, u))
	}
	require.Equal(t, projectionRows(t, serial), projectionRows(t, api))
}

func TestCanceledCoalescedProjectionRollsBackBeforeReplayOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "coalescedcancel")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := reading("acme", "one", at(time.Second), "temp", 10)
	b := reading("acme", "one", at(2*time.Second), "temp", 20)
	var armed atomic.Bool
	armed.Store(true)
	require.NoError(t, api.RDB.Database.Callback().Raw().After("gorm:raw").Register("test:cancel_coalesced_write", func(tx *gorm.DB) {
		if writesDeviceStates(tx) && tx.Error == nil && armed.CompareAndSwap(true, false) {
			cancel()
		}
	}))
	require.Error(t, coalescedProjection(api, ctx, []ProjectionUpdate{a, b}))
	require.False(t, armed.Load(), "cancellation fired after parent DML")
	require.Empty(t, projectionRows(t, api))
	require.NoError(t, coalescedProjection(api, context.Background(), []ProjectionUpdate{a, b}))
	serial := newPostgresProjectionApi(t, "coalescedcancelserial")
	require.NoError(t, mergeOneAtATime(serial, a))
	require.NoError(t, mergeOneAtATime(serial, b))
	require.Equal(t, projectionRows(t, serial), projectionRows(t, api))
}

func TestCoalescingReducesCommittedParentWritesOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "coalescedcost")
	ctx := context.Background()
	a := reading("acme", "one", at(time.Second), "temp", 10)
	for _, repeat := range []bool{true, false} {
		b := reading("acme", "two", at(2*time.Second), "temp", 20)
		if repeat {
			b.DeviceToken = a.DeviceToken
		}
		var writes int64
		api.OnProjectionParentWrites = func(rows int64) { writes += rows }
		truncateProjection(t, api)
		require.NoError(t, api.MergeProjectionEvent(ctx, a))
		require.NoError(t, api.MergeProjectionEvent(ctx, b))
		require.EqualValues(t, 2, writes)
		serial := projectionRows(t, api)
		truncateProjection(t, api)
		writes = 0
		require.NoError(t, coalescedProjection(api, ctx, []ProjectionUpdate{a, b}))
		want := 2
		if repeat {
			want = 1
		}
		require.EqualValues(t, want, writes)
		require.Equal(t, serial, projectionRows(t, api))
	}
}
