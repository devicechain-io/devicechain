// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type placementUpdate struct {
	nats.KeyValueEntry
	data []byte
	op   nats.KeyValueOp
}

func (e placementUpdate) Key() string                { return partition.TableKey }
func (e placementUpdate) Value() []byte              { return e.data }
func (e placementUpdate) Operation() nats.KeyValueOp { return e.op }

func TestOwnerPlacementWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := NewOwnerTransport(nil, nil)
		updates := make(chan nats.KeyValueEntry)
		connected := true
		go tr.consume(t.Context(), updates, partition.NewRouter("i"), func() bool { return connected })
		push := func(e nats.KeyValueEntry) { updates <- e; synctest.Wait() }
		table := partition.NewTable(2)
		put := func() { raw, err := partition.Encode(table); require.NoError(t, err); push(placementUpdate{data: raw}) }
		put()
		require.Zero(t, tr.Mirror(), "snapshot not complete")
		push(nil)
		require.Equal(t, 2, tr.Mirror().P)
		tr.Mirror().Groups[0] = 1
		require.Zero(t, tr.Mirror().Groups[0])
		table.Groups[0] = 1
		put()
		require.Zero(t, tr.Mirror(), "divergent")
		table.Generation++
		put()
		require.Equal(t, 1, tr.Mirror().Groups[0])
		push(placementUpdate{op: nats.KeyValueDelete})
		require.Zero(t, tr.Mirror())
		put()
		connected = false
		require.Zero(t, tr.Mirror(), "disconnected")
		close(updates)
		synctest.Wait()
		connected = true
		require.Zero(t, tr.Mirror(), "closed")
	})
}

func TestReleasedContinuityKeepsPin(t *testing.T) {
	f := newOperationFixture(t)
	b := f.op.Boot
	f.op.PlacementGroup = 0
	proof := f.op.ActivationProof
	proof.ErasureEpoch = nil
	ctx := core.WithTenant(t.Context(), proof.TenantId)
	tr := NewOwnerTransport(f.p, &wireAPI{})
	table := partition.NewTable(2)
	table.Generation = 2
	tr.snapshot.Store(&placementSnapshot{table, func() bool { return true }})
	place := rdb.EvidencePlacement{Known: true}
	_, err := tr.Released(ctx)
	require.Error(t, err)
	_, err = RequireFloorRoute(ctx, DeviceManagement, proof.TenantId, 0, place, f.now)
	require.Error(t, err)
	_, err = RequirePlacement(ctx, DeviceManagement, f.op.ActivationBinding, rdb.EvidencePlacement{Known: true, Generation: 2}, f.now)
	require.Error(t, err, "the exact physical route is insufficient")
	s := Continuity{ActivationProof: proof, Instance: b.Instance, FirstEpoch: 1, Generation: 2, VPartition: table.VPartition(b.Instance, proof.TenantId), IssuedAt: f.now, Deadline: f.now.Add(25 * time.Second), Floors: &ErasureFloors{Command: 7}}
	renew := func(s Continuity) error {
		data, err := s.Encode()
		if err != nil {
			return err
		}
		raw, err := NewOwnerChallenge(b, s.Deadline, signed(t, PurposeReleasedContinuity, f.issuer, data))
		require.NoError(t, err)
		_, err = tr.challenge(ctx, signed(t, PurposeRenew, f.issuer, raw), true)
		return err
	}
	require.NoError(t, renew(s))
	table.Generation++
	table.Groups[1-s.VPartition] = 1
	tr.snapshot.Store(&placementSnapshot{table, func() bool { return true }})
	_, err = tr.Released(ctx)
	require.Error(t, err, "stale statement")
	s.Generation++
	s.IssuedAt = s.IssuedAt.Add(time.Microsecond)
	require.NoError(t, renew(s))
	bound, err := tr.Released(ctx)
	require.NoError(t, err)
	route, err := RequireFloorRoute(bound, DeviceManagement, proof.TenantId, 0, place, f.now)
	require.NoError(t, err)
	require.EqualValues(t, 2, route.Pin)
	require.EqualValues(t, 3, route.Live)
	release, err := tr.CurrentRelease(ctx, DeviceManagement, place, f.now)
	require.NoError(t, err)
	require.Equal(t, s.Deadline, release.Deadline)
	// Two user-management pods renewed at once and the older statement arrived last.
	older := s
	older.IssuedAt, older.Deadline = s.IssuedAt.Add(-time.Microsecond), s.Deadline.Add(-time.Second)
	require.ErrorIs(t, renew(older), ErrOwnerProof)
	release, err = tr.CurrentRelease(ctx, DeviceManagement, place, f.now)
	require.NoError(t, err)
	require.Equal(t, s.Deadline, release.Deadline, "the newer release stays")
	_, err = tr.CurrentRelease(ctx, DeviceManagement, place, s.Deadline)
	require.Error(t, err)
	_, err = RequirePlacement(bound, DeviceManagement, f.op.ActivationBinding, place, s.Deadline)
	require.Error(t, err, "statement expired at its deadline")
	_, err = RequireFloorRoute(bound, DeviceManagement, proof.TenantId, 1, place, f.now)
	require.Error(t, err)
	bad := s
	bad.IssuedAt = bad.IssuedAt.Add(time.Microsecond)
	bad.Floors = &ErasureFloors{Command: 8}
	require.Error(t, renew(bad), "source floor changed")
	table.Generation++
	table.Groups[s.VPartition] = 1
	tr.snapshot.Store(&placementSnapshot{table, func() bool { return true }})
	s.Generation = table.Generation
	s.IssuedAt = bad.IssuedAt
	require.Error(t, renew(s), "matching generation on a different group")
	table.Generation++
	table.Groups[s.VPartition] = 0
	tr.snapshot.Store(&placementSnapshot{table, func() bool { return true }})
	s.Generation = table.Generation
	s.IssuedAt = s.IssuedAt.Add(time.Microsecond)
	s.FirstEpoch++
	require.Error(t, renew(s), "a return home cannot replace the original interval")
}

func (f *operationFixture) renewalFixture(t *testing.T, lifetime time.Duration) (*OwnerTransport, []byte) {
	f.op.PlacementGroup = 0
	tr := NewOwnerTransport(f.p, &wireAPI{})
	table := partition.NewTable(1)
	table.Generation = 2
	tr.snapshot.Store(&placementSnapshot{table, func() bool { return true }})
	statement := signed(t, PurposeReleasedContinuity, f.issuer, f.statement(t)[activationEvidenceHeader:])
	q, err := NewOwnerChallenge(f.op.Boot, f.now.Add(lifetime), statement)
	require.NoError(t, err)
	return tr, signed(t, PurposeRenew, f.issuer, q)
}

func TestRenewalExpiresWaitingForLock(t *testing.T) {
	tr, request := newOperationFixture(t).renewalFixture(t, time.Second)
	tr.mu.RLock()
	done := make(chan error, 1)
	go func() {
		_, err := tr.challenge(t.Context(), request, true)
		done <- err
	}()
	// A second reader can enter until the writer queues. Once it cannot,
	// the live request has reached install and is waiting on our read lock.
	limit := time.After(2 * time.Second)
	for tr.mu.TryRLock() {
		tr.mu.RUnlock()
		select {
		case <-limit:
			tr.mu.RUnlock()
			t.Fatal("renewal never waited for the write lock")
		default:
			runtime.Gosched()
		}
	}
	<-time.After(time.Second)
	tr.mu.RUnlock()
	require.ErrorIs(t, <-done, ErrOwnerProof)
	require.Zero(t, tr.releaseCount(), "expired challenge installed a release after the mutex wait")
}

func TestExpiredRenewalIsEvictedWithoutTraffic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, request := newOperationFixture(t).renewalFixture(t, time.Second)
		_, err := tr.challenge(t.Context(), request, true)
		require.NoError(t, err)
		require.Equal(t, 1, tr.releaseCount())
		<-time.After(ContinuityLifetime)
		synctest.Wait()
		require.Zero(t, tr.releaseCount(), "expired tenant retained")
	})
}

func (tr *OwnerTransport) releaseCount() int {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return len(tr.releases)
}
