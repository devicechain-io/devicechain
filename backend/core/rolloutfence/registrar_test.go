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
	verifyPod := func(_ context.Context, token string) (Identity, error) {
		if token != "bound-token" {
			return identity, unauthenticated
		}
		return identity, nil
	}
	verifyStartup := func(_ context.Context, proof string) (Identity, error) {
		if proof != "startup-proof" {
			return Identity{}, unauthenticated
		}
		return identity, nil
	}
	registrar, err := NewRegistrar(ledger, verifyPod, verifyStartup, manifest)
	require.NoError(t, err)

	ctx := t.Context()
	require.ErrorIs(t, registrar.Heartbeat(ctx, "invalid-token"), unauthenticated)
	require.ErrorIs(t, registrar.Register(ctx, "bound-token"), unauthenticated)
	identity.Instance = "other-instance"
	require.Error(t, registrar.Register(ctx, "startup-proof"))
	identity.Instance = fenceInstance
	identity.Process.State = Terminating
	require.Error(t, registrar.Register(ctx, "startup-proof"))
	identity.Process.State = Running
	identity.Process.ImageDigest = oldDigest
	manifest[eventArea][oldDigest] = 2
	require.Error(t, registrar.Register(ctx, "startup-proof"))

	var count int64
	require.NoError(t, db.Model(&advertisementRow{}).Count(&count).Error)
	require.Zero(t, count)

	identity.Process.ImageDigest = releaseDigest
	require.NoError(t, registrar.Register(ctx, "startup-proof"))
	expire(t, db, p)
	require.NoError(t, registrar.Heartbeat(ctx, "bound-token"))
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
	registrar, err := NewRegistrar(ledger, verify, verify, Manifest{eventArea: {releaseDigest: 2, oldDigest: 1}})
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, registrar.Register(ctx, "startup-proof"))
	expire(t, db, p)
	p.ImageDigest = oldDigest
	require.Error(t, registrar.Register(ctx, "startup-proof"))
	require.Error(t, registrar.Heartbeat(ctx, "token"))

	var row advertisementRow
	require.NoError(t, db.Take(&row).Error)
	require.EqualValues(t, 1, row.LastSeen)
	require.Equal(t, releaseDigest, row.ImageDigest)
	require.EqualValues(t, 2, row.Level)
}

func TestPodTokenCannotHeartbeatAnUnregisteredReplacement(t *testing.T) {
	db, ledger := openLedger(t)
	p := process(eventArea, "same-pod")
	verifyPod := func(_ context.Context, token string) (Identity, error) {
		require.Equal(t, "pod-token", token)
		return Identity{Instance: fenceInstance, Process: p}, nil
	}
	invalidProof := errors.New("startup proof does not bind the running incarnation")
	verifyStartup := func(_ context.Context, proof string) (Identity, error) {
		if proof != "start-"+p.Incarnation {
			return Identity{}, invalidProof
		}
		return Identity{Instance: fenceInstance, Process: p}, nil
	}
	registrar, err := NewRegistrar(ledger, verifyPod, verifyStartup, Manifest{eventArea: {releaseDigest: 2}})
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, registrar.Register(ctx, "start-container-1"))
	expire(t, db, p)

	p.Incarnation = "container-2"
	require.Error(t, registrar.Heartbeat(ctx, "pod-token"))
	var rows []advertisementRow
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "container-1", rows[0].Incarnation)
	require.EqualValues(t, 1, rows[0].LastSeen)

	_, err = ledger.Status(ctx, map[string]int64{eventArea: 2}, observed(p))
	require.NoError(t, err)
	require.Error(t, registrar.Heartbeat(ctx, "pod-token"), "observation alone is insufficient to register")
	require.ErrorIs(t, registrar.Register(ctx, "start-container-1"), invalidProof)
	require.ErrorIs(t, registrar.Register(ctx, "pod-token"), invalidProof)
	require.NoError(t, registrar.Register(ctx, "start-container-2"))
	expire(t, db, p)
	require.NoError(t, registrar.Heartbeat(ctx, "pod-token"))

	var renewed advertisementRow
	require.NoError(t, db.Where("last_seen > ?", 1).Take(&renewed).Error)
	require.Equal(t, p.PodUID, renewed.PodUID)
	require.Equal(t, p.Incarnation, renewed.Incarnation)
	require.Equal(t, p.ImageDigest, renewed.ImageDigest)
	require.EqualValues(t, 2, renewed.Level)
}

func TestParticipantStartsImmediatelyAndRetriesFailedHeartbeat(t *testing.T) {
	_, ledger := openLedger(t)
	p := process(eventArea, "pod")
	verify := func(context.Context, string) (Identity, error) {
		return Identity{Instance: fenceInstance, Process: p}, nil
	}
	registrar, err := NewRegistrar(ledger, verify, verify, Manifest{eventArea: {releaseDigest: 2}})
	require.NoError(t, err)
	require.NoError(t, registrar.Register(t.Context(), "startup-proof"))
	expire(t, ledger.db, p)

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
		err := registrar.Heartbeat(attempt, "bound-token")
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
