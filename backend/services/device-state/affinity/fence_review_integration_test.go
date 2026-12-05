// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The fence's handle and snapshot rules: what it must refuse so that passing it means holding it.
package affinity_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A transaction whose snapshot predates a release and a successor's claim must not pass the fence
// with the superseded lease, though the lease is unexpired and the fence lock is free. Under
// REPEATABLE READ and SERIALIZABLE the fence refuses outright; under READ COMMITTED (the
// default) the read after the lock is fresh and the lease is stale.
func TestTheFenceNeverReadsALeaseOlderThanItsLock(t *testing.T) {
	instance, podA, podB := newPods(t, "snap")
	fence, err := affinity.NewFence(instance)
	require.NoError(t, err)
	ctx := context.Background()
	for i, level := range []sql.IsolationLevel{sql.LevelRepeatableRead, sql.LevelSerializable, sql.LevelReadCommitted} {
		bucket := 10 + i
		leaseA, err := fence.Claim(ctx, podA, "pod-a", affinity.RoutingVersion, bucket, time.Minute)
		require.NoError(t, err)
		tx := podA.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		var one int
		require.NoError(t, tx.Raw(`SELECT count(*) FROM "device-state".projection_affinity_bucket_leases`).Scan(&one).Error, "take the snapshot")

		require.NoError(t, fence.Release(ctx, podB, leaseA))
		leaseB, err := fence.Claim(ctx, podB, "pod-b", affinity.RoutingVersion, bucket, time.Minute)
		require.NoError(t, err)
		require.Greater(t, leaseB.Generation, leaseA.Generation)

		require.ErrorIs(t, fence.Check(tx, leaseA), affinity.ErrFenceHandle, "a transaction with an existing snapshot is refused")
		require.NoError(t, tx.Rollback().Error)

		tx = podA.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		err = fence.Check(tx, leaseA)
		if level == sql.LevelReadCommitted {
			require.ErrorIs(t, err, affinity.ErrStaleLease, "read committed sees the takeover")
		} else {
			require.ErrorIs(t, err, affinity.ErrFenceIsolation, "isolation %v", level)
		}
		require.NoError(t, tx.Rollback().Error)
	}
}

// Check outside a transaction would take a transaction-scoped lock that ends with its own
// statement, so a pass would hold nothing: refused. The control is the same lease in a transaction.
func TestCheckRefusesAHandleOutsideATransaction(t *testing.T) {
	instance, podA, _ := newPods(t, "notx")
	fence, err := affinity.NewFence(instance)
	require.NoError(t, err)
	l, err := fence.Claim(context.Background(), podA, "pod-a", affinity.RoutingVersion, 4, time.Minute)
	require.NoError(t, err)
	require.ErrorIs(t, fence.Check(podA, l), affinity.ErrFenceHandle)
	tx := podA.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, fence.Check(tx, l))
}

func TestCheckRefusesAnOpenSavepoint(t *testing.T) {
	instance, pod, _ := newPods(t, "savepoint")
	fence, err := affinity.NewFence(instance)
	require.NoError(t, err)
	lease, err := fence.Claim(context.Background(), pod, "pod", affinity.RoutingVersion, 5, time.Minute)
	require.NoError(t, err)

	tx := pod.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.Exec("SAVEPOINT before_check").Error)
	require.ErrorIs(t, fence.Check(tx, lease), affinity.ErrFenceHandle)
	require.NoError(t, tx.Exec("ROLLBACK TO SAVEPOINT before_check").Error)
	require.NoError(t, tx.Exec("RELEASE SAVEPOINT before_check").Error)
	require.NoError(t, fence.Check(tx, lease))
}

// Claim, Renew, Release and Mutate commit their own transactions. Inside an outer one GORM would
// run them as a savepoint, and an outer rollback after a "successful" claim lets the generation be
// issued again: refused, and nothing is written. The control rolls back an outer transaction that
// held a refused claim and shows the generation sequence untouched.
func TestLeaseOperationsRefuseAnOpenTransaction(t *testing.T) {
	instance, podA, _ := newPods(t, "outer")
	fence, err := affinity.NewFence(instance)
	require.NoError(t, err)
	ctx := context.Background()
	l, err := fence.Claim(ctx, podA, "pod-a", affinity.RoutingVersion, 6, time.Minute)
	require.NoError(t, err)

	outer := podA.Begin()
	require.NoError(t, outer.Error)
	t.Cleanup(func() { outer.Rollback() })
	_, err = fence.Claim(ctx, outer, "pod-a", affinity.RoutingVersion, 6, time.Minute)
	require.ErrorIs(t, err, affinity.ErrFenceHandle, "Claim")
	_, err = fence.Renew(ctx, outer, l, time.Minute)
	require.ErrorIs(t, err, affinity.ErrFenceHandle, "Renew")
	require.ErrorIs(t, fence.Release(ctx, outer, l), affinity.ErrFenceHandle, "Release")
	require.ErrorIs(t, fence.Mutate(ctx, outer, l, func(*gorm.DB) error { return nil }), affinity.ErrFenceHandle, "Mutate")
	require.NoError(t, outer.Rollback().Error)

	again, err := fence.Claim(ctx, podA, "pod-a", affinity.RoutingVersion, 6, time.Minute)
	require.NoError(t, err)
	require.EqualValues(t, l.Generation+1, again.Generation, "no generation was spent inside the outer transaction")
	require.ErrorIs(t, fence.Mutate(ctx, podA, l, func(*gorm.DB) error { return nil }), affinity.ErrStaleLease)
}
