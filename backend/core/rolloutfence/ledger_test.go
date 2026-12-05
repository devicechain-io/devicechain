// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	fenceInstance = "instance-a"
	eventArea     = "event-management"
	deviceArea    = "device-management"
	releaseDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	oldDigest     = "sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
)

func openLedger(t *testing.T) (*gorm.DB, *Ledger) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&floorRow{}, &advertisementRow{}))
	ledger, err := NewLedger(db, fenceInstance, time.Minute)
	require.NoError(t, err)
	return db, ledger
}

func process(area, uid string) Process {
	return Process{Area: area, PodUID: uid, Incarnation: "container-1", ImageDigest: releaseDigest, State: Running}
}

func observed(pods ...Process) Observe {
	return func(context.Context, string, []string) ([]Process, error) { return pods, nil }
}

func register(t *testing.T, ledger *Ledger, p Process, level int64) {
	t.Helper()
	registrar, err := NewRegistrar(ledger, func(_ context.Context, token string) (Identity, error) {
		require.Equal(t, p.PodUID, token)
		return Identity{Instance: fenceInstance, Process: p}, nil
	}, Manifest{p.Area: {p.ImageDigest: level}})
	require.NoError(t, err)
	require.NoError(t, registrar.Heartbeat(t.Context(), p.PodUID, p.Incarnation, level))
}

func expire(t *testing.T, db *gorm.DB, p Process) {
	t.Helper()
	result := db.Exec("UPDATE rollout_protocol_advertisements SET last_seen = 1 WHERE instance = ? AND area = ? AND pod_uid = ? AND incarnation = ?",
		fenceInstance, p.Area, p.PodUID, p.Incarnation)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected)
}

func TestNonAdvertisingProcessOnOldReplicaSetBlocksRaise(t *testing.T) {
	_, ledger := openLedger(t)
	current, legacy := process(eventArea, "new-replicaset-pod"), process(eventArea, "old-replicaset-pod")
	legacy.ImageDigest = oldDigest
	register(t, ledger, current, 2)
	target := map[string]int64{eventArea: 2}
	status, err := ledger.Status(t.Context(), target, observed(current, legacy))
	require.NoError(t, err)
	require.Equal(t, []Blocker{{Area: eventArea, PodUID: legacy.PodUID, Incarnation: legacy.Incarnation, Reason: MissingAdvertisement}}, status.Blockers)
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(current, legacy)), ErrBlocked)
	reader := ledger.NewReader()
	require.NoError(t, reader.Refresh(t.Context()))
	require.False(t, reader.Allows(target))
}

func TestStaleHeartbeatOfObservedProcessBlocksUntilRenewed(t *testing.T) {
	db, ledger := openLedger(t)
	p := process(eventArea, "pod")
	register(t, ledger, p, 2)
	expire(t, db, p)
	target := map[string]int64{eventArea: 2}
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(p)), ErrBlocked)
	status, err := ledger.Status(t.Context(), target, observed(p))
	require.NoError(t, err)
	require.Len(t, status.Blockers, 1)
	require.Equal(t, StaleAdvertisement, status.Blockers[0].Reason)

	register(t, ledger, p, 2)
	require.NoError(t, ledger.Raise(t.Context(), target, observed(p)))
}

func TestTerminatedProcessBlocksUntilItsHeartbeatExpiresAndWorkIsDrained(t *testing.T) {
	db, ledger := openLedger(t)
	current, old := process(eventArea, "current"), process(eventArea, "old")
	register(t, ledger, current, 2)
	register(t, ledger, old, 1)
	target := map[string]int64{eventArea: 2}

	old.State = Terminating
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(current, old)), ErrBlocked)
	old.State = Drained
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(current, old)), ErrBlocked)
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(current)), ErrBlocked, "a recent unseen advertisement still represents possible work")
	expire(t, db, old)
	old.State = Terminating
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(current, old)), ErrBlocked, "expiry does not account for work")
	old.State = Drained
	require.NoError(t, ledger.Raise(t.Context(), target, observed(current, old)))
}

func TestReplacementContainerMustAdvertiseForItsOwnIncarnation(t *testing.T) {
	db, ledger := openLedger(t)
	before := process(eventArea, "same-pod")
	register(t, ledger, before, 2)
	after := before
	after.Incarnation = "container-2"
	target := map[string]int64{eventArea: 2}
	status, err := ledger.Status(t.Context(), target, observed(after))
	require.NoError(t, err)
	require.Contains(t, status.Blockers, Blocker{Area: eventArea, PodUID: after.PodUID, Incarnation: after.Incarnation, Reason: MissingAdvertisement})
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(after)), ErrBlocked)
	expire(t, db, before)
	register(t, ledger, after, 2)
	require.NoError(t, ledger.Raise(t.Context(), target, observed(after)))
}

func TestRaiseIsAtomicMonotonicAndScopedToInstance(t *testing.T) {
	db, ledger := openLedger(t)
	events, devices := process(eventArea, "events"), process(deviceArea, "devices")
	register(t, ledger, events, 3)
	register(t, ledger, devices, 1)
	target := map[string]int64{eventArea: 3, deviceArea: 2}
	reader := ledger.NewReader()
	require.False(t, reader.Allows(target))
	require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(events, devices)), ErrBlocked)
	require.NoError(t, reader.Refresh(t.Context()))
	require.False(t, reader.Allows(map[string]int64{eventArea: 3}))
	emptyArea := map[string]int64{eventArea: 3, "event-sources": 1}
	require.ErrorIs(t, ledger.Raise(t.Context(), emptyArea, observed(events)), ErrBlocked, "an enabled area with no observed process blocks")

	expire(t, db, devices)
	devices.ImageDigest = oldDigest
	devices.Incarnation = "container-2"
	register(t, ledger, devices, 2)
	require.NoError(t, ledger.Raise(t.Context(), target, observed(events, devices)))
	require.NoError(t, reader.Refresh(t.Context()))
	require.True(t, reader.Allows(target))
	require.NoError(t, ledger.Raise(t.Context(), target, observed(events, devices)))

	err := ledger.Raise(t.Context(), map[string]int64{eventArea: 1}, observed(events))
	require.ErrorIs(t, err, ErrLowerFloor)
	require.NoError(t, reader.Refresh(t.Context()))
	require.True(t, reader.Allows(target))

	other, err := NewLedger(db, "instance-b", time.Minute)
	require.NoError(t, err)
	require.ErrorIs(t, other.Raise(t.Context(), target, observed(events, devices)), ErrBlocked)
	otherReader := other.NewReader()
	require.NoError(t, otherReader.Refresh(t.Context()))
	require.False(t, otherReader.Allows(target))

	require.NoError(t, db.Migrator().DropTable("rollout_protocol_floors"))
	require.Error(t, reader.Refresh(t.Context()))
	require.False(t, reader.Allows(target))
}

func TestRaiseFailsClosedWhenInventoryCannotBeRead(t *testing.T) {
	_, ledger := openLedger(t)
	p := process(eventArea, "pod")
	register(t, ledger, p, 2)
	unavailable := errors.New("inventory unavailable")
	observe := func(context.Context, string, []string) ([]Process, error) { return nil, unavailable }
	require.ErrorIs(t, ledger.Raise(t.Context(), map[string]int64{eventArea: 2}, observe), unavailable)
}

func TestProcessStateBlocksEvenWithMatchingAdvertisement(t *testing.T) {
	_, ledger := openLedger(t)
	p := process(eventArea, "pod")
	register(t, ledger, p, 2)
	target := map[string]int64{eventArea: 2}
	for _, state := range []ProcessState{Pending, Terminating} {
		p.State = state
		require.ErrorIs(t, ledger.Raise(t.Context(), target, observed(p)), ErrBlocked)
	}
}

func TestChangedImageBlocksEvenWithFreshHeartbeat(t *testing.T) {
	_, ledger := openLedger(t)
	p := process(eventArea, "pod")
	register(t, ledger, p, 2)
	p.ImageDigest = oldDigest
	require.ErrorIs(t, ledger.Raise(t.Context(), map[string]int64{eventArea: 2}, observed(p)), ErrBlocked)
}

func TestRaiseRollsBackAnEarlierAreaOnWriteFailure(t *testing.T) {
	db, ledger := openLedger(t)
	events, devices := process(eventArea, "events"), process(deviceArea, "devices")
	register(t, ledger, events, 2)
	register(t, ledger, devices, 2)
	require.NoError(t, db.Exec(`CREATE TRIGGER refused_raise BEFORE INSERT ON rollout_protocol_floors
		WHEN NEW.area = 'event-management' BEGIN SELECT RAISE(ABORT, 'planted write failure'); END`).Error)

	err := ledger.Raise(t.Context(), map[string]int64{deviceArea: 2, eventArea: 2}, observed(events, devices))
	require.ErrorContains(t, err, "planted write failure")
	reader := ledger.NewReader()
	require.NoError(t, reader.Refresh(t.Context()))
	require.False(t, reader.Allows(map[string]int64{deviceArea: 2}))
}

func TestStoredFloorRejectsAStaleWrite(t *testing.T) {
	db, ledger := openLedger(t)
	require.NoError(t, ledger.advance(db, eventArea, 3))
	require.NoError(t, ledger.advance(db, eventArea, 2))
	reader := ledger.NewReader()
	require.NoError(t, reader.Refresh(t.Context()))
	require.True(t, reader.Allows(map[string]int64{eventArea: 3}))
}
