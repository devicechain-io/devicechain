// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRegistrarBindsHeartbeatToVerifiedPodAndRelease(t *testing.T) {
	db, ledger := openLedger(t)
	p := process(eventArea, "pod")
	identity := Identity{Instance: fenceInstance, Process: p}
	manifest := Manifest{eventArea: {releaseDigest: 2}}
	unauthenticated := errors.New("invalid projected token")
	registrar, err := NewRegistrar(ledger, func(_ context.Context, token string) (Identity, error) {
		if token != "bound-token" {
			return identity, unauthenticated
		}
		return identity, nil
	}, manifest)
	require.NoError(t, err)

	ctx := t.Context()
	require.ErrorIs(t, registrar.Heartbeat(ctx, "invalid-token", p.Incarnation, 2), unauthenticated)
	require.Error(t, registrar.Heartbeat(ctx, "bound-token", "previous-container", 2))
	require.Error(t, registrar.Heartbeat(ctx, "bound-token", p.Incarnation, 3))
	identity.Instance = "other-instance"
	require.Error(t, registrar.Heartbeat(ctx, "bound-token", p.Incarnation, 2))
	identity.Instance = fenceInstance
	identity.Process.State = Terminating
	require.Error(t, registrar.Heartbeat(ctx, "bound-token", p.Incarnation, 2))
	identity.Process.State = Running
	identity.Process.ImageDigest = oldDigest
	manifest[eventArea][oldDigest] = 2
	require.Error(t, registrar.Heartbeat(ctx, "bound-token", p.Incarnation, 2))

	var count int64
	require.NoError(t, db.Model(&advertisementRow{}).Count(&count).Error)
	require.Zero(t, count)

	identity.Process.ImageDigest = releaseDigest
	require.NoError(t, registrar.Heartbeat(ctx, "bound-token", p.Incarnation, 2))
	var row advertisementRow
	require.NoError(t, db.Take(&row).Error)
	now, err := databaseMillis(db)
	require.NoError(t, err)
	require.Greater(t, row.LastSeen, now-time.Minute.Milliseconds())
	require.LessOrEqual(t, row.LastSeen, now)
	require.Equal(t, fenceInstance, row.Instance)
	require.Equal(t, p.Area, row.Area)
	require.Equal(t, p.PodUID, row.PodUID)
	require.Equal(t, p.Incarnation, row.Incarnation)
	require.Equal(t, p.ImageDigest, row.ImageDigest)
	require.EqualValues(t, 2, row.Level)
}

func TestExistingIncarnationCannotChangeItsRelease(t *testing.T) {
	db, ledger := openLedger(t)
	p := process(eventArea, "pod")
	verify := func(context.Context, string) (Identity, error) {
		return Identity{Instance: fenceInstance, Process: p}, nil
	}
	registrar, err := NewRegistrar(ledger, verify, Manifest{eventArea: {releaseDigest: 2, oldDigest: 1}})
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, registrar.Heartbeat(ctx, "token", p.Incarnation, 2))
	expire(t, db, p)
	p.ImageDigest = oldDigest
	require.Error(t, registrar.Heartbeat(ctx, "token", p.Incarnation, 1))

	var row advertisementRow
	require.NoError(t, db.Take(&row).Error)
	require.EqualValues(t, 1, row.LastSeen)
	require.Equal(t, releaseDigest, row.ImageDigest)
	require.EqualValues(t, 2, row.Level)
}

func TestParticipantStartsImmediatelyAndRetriesFailedHeartbeat(t *testing.T) {
	_, ledger := openLedger(t)
	p := process(eventArea, "pod")
	verify := func(context.Context, string) (Identity, error) {
		return Identity{Instance: fenceInstance, Process: p}, nil
	}
	registrar, err := NewRegistrar(ledger, verify, Manifest{eventArea: {releaseDigest: 2}})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	transient := errors.New("heartbeat unavailable")
	attempts := 0
	var reported []error
	reader := ledger.NewReader()
	err = reader.RunParticipant(ctx, 100*time.Millisecond, func(attempt context.Context) error {
		attempts++
		if attempts == 1 {
			require.NotNil(t, reader.current.Load(), "refresh on startup")
			return transient
		}
		err := registrar.Heartbeat(attempt, "bound-token", p.Incarnation, 2)
		cancel()
		return err
	}, func(err error) { reported = append(reported, err) })

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []error{transient}, reported)
	require.Equal(t, 2, attempts)
	require.NoError(t, ledger.Raise(t.Context(), map[string]int64{eventArea: 2}, observed(p)))
}

func TestExpiredFloorSnapshotCannotAuthorize(t *testing.T) {
	_, ledger := openLedger(t)
	reader := ledger.NewReader()
	floors := map[string]int64{eventArea: 2}
	reader.current.Store(&snapshot{floors: floors, expiresAt: time.Now().Add(-time.Second)})
	require.False(t, reader.Allows(floors))
}
