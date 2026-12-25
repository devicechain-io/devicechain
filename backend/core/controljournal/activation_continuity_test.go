// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestContinuityChallenge(t *testing.T) {
	f := newOperationFixture(t)
	b := f.op.Boot
	f.op.PlacementGroup = 0
	proof := f.op.ActivationProof
	proof.ErasureEpoch = nil
	s := Continuity{ActivationProof: proof, FirstEpoch: 2, FromGeneration: 1, Generation: 4, Instance: b.Instance, IssuedAt: f.now, Deadline: f.now.Add(20 * time.Second)}
	payload, err := s.Encode()
	require.NoError(t, err)
	statement := signed(t, PurposeContinuity, f.issuer, payload)
	challenge := func() []byte {
		q, err := NewFloorChallenge(b, statement, nil)
		require.NoError(t, err)
		return signed(t, PurposeFloorChallenge, f.issuer, q)
	}
	request := challenge()
	mirror := partition.NewTable(1)
	mirror.Generation = 4
	route := rdb.EvidencePlacement{Known: true}
	answer, err := f.p.AnswerFloor(t.Context(), DeviceManagement, request, func() partition.Table { return mirror }, func(ctx context.Context, got Continuity, abort []byte) (rdb.TenantIncarnation, time.Time, error) {
		require.Equal(t, s, got)
		check := func(at time.Time) error {
			_, err := CheckPlacement(ctx, DeviceManagement, f.op.ActivationBinding, route, at, false)
			return err
		}
		require.NoError(t, check(f.now))
		require.Error(t, check(s.Deadline))
		mirror.Generation--
		require.Error(t, check(f.now))
		mirror.Generation++
		return rdb.TenantIncarnation{Known: true, Epoch: f.now.Add(-time.Hour)}, f.now, nil
	})
	require.NoError(t, err)
	verify := func(q, r []byte, at time.Time) (int64, error) {
		return VerifyFloor(b, f.p.evidence, q, r, proof, f.keys().Live, at)
	}
	floor, err := verify(request, answer, f.now)
	require.NoError(t, err)
	require.Equal(t, f.now.Add(-time.Hour).UnixMicro(), floor)
	_, err = verify(challenge(), answer, f.now)
	require.Error(t, err)
	_, err = verify(request, answer, s.Deadline)
	require.Error(t, err)
	var r FloorResponse
	raw, err := VerifyActivationEvidence(PurposeFloorResponse, answer, registryOf(f.p.key.Public().(ed25519.PublicKey)))
	require.NoError(t, err)
	require.NoError(t, decodeOwner(raw, &r))
	for _, change := range []func(*FloorResponse){
		func(r *FloorResponse) { r.Floor = 0 },
		func(r *FloorResponse) { r.Undoable = false },
		func(r *FloorResponse) { r.CatalogVerified = false },
	} {
		bad := r
		change(&bad)
		payload, err := ownerBytes(bad)
		require.NoError(t, err)
		_, err = verify(request, signed(t, PurposeFloorResponse, f.p.key, payload), f.now)
		require.Error(t, err)
	}
}

// A continuity statement is good for ContinuityLifetime at most, and an owner
// operation that carries one is refused as soon as the statement expires, even
// while the operation's own (much longer) deadline is still open.
func TestContinuityExpiryRefusesOwnerOperation(t *testing.T) {
	f := newOperationFixture(t)
	o := f.op
	o.PlacementGroup = 0
	*o.ErasureEpoch = 77
	proof := o.ActivationProof
	proof.ErasureEpoch = nil
	s := Continuity{ActivationProof: proof, FirstEpoch: 2, FromGeneration: 1, Generation: 4, Instance: o.Boot.Instance,
		IssuedAt: f.now, Deadline: f.now.Add(ContinuityLifetime), Floors: &ErasureFloors{Device: 77, Command: 88}}
	payload, err := s.Encode()
	require.NoError(t, err)
	o.Continuity = signed(t, PurposeContinuity, f.issuer, payload)
	require.True(t, s.Deadline.Before(o.Deadline), "the operation outlives its statement")
	auth := f.authorize(t, o)
	live := registryOf(f.issuer.Public().(ed25519.PublicKey))
	open := func(at time.Time) error {
		_, err := openOperation(auth, o.Boot, live, at)
		return err
	}
	require.NoError(t, open(f.now))
	require.NoError(t, open(s.Deadline.Add(-time.Microsecond)))
	require.ErrorIs(t, open(s.Deadline), ErrOwnerProof)
	require.ErrorIs(t, open(s.Deadline.Add(10*time.Second)), ErrOwnerProof)

	// Under the owner fence the same statement routes nothing once expired.
	mirror := partition.NewTable(1)
	mirror.Generation = 4
	ctx := WithContinuity(t.Context(), o.Boot.Instance, func() partition.Table { return mirror }, live, o.Continuity)
	route := rdb.EvidencePlacement{Known: true}
	_, err = CheckPlacement(ctx, DeviceManagement, o.ActivationBinding, route, s.Deadline.Add(-time.Microsecond), false)
	require.NoError(t, err)
	_, err = CheckPlacement(ctx, DeviceManagement, o.ActivationBinding, route, s.Deadline, false)
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = FloorRoute(ctx, DeviceManagement, o.TenantId, 77, route, s.Deadline)
	require.ErrorIs(t, err, ErrOwnerProof)

	// A statement issued beyond the clock-skew allowance is not yet valid,
	// and no signer can stretch one past the lifetime.
	_, err = openContinuity(o.Continuity, live, f.now.Add(-OwnerClockSkew-time.Microsecond))
	require.ErrorIs(t, err, ErrOwnerProof)
	long := s
	long.Deadline = s.IssuedAt.Add(ContinuityLifetime + time.Microsecond)
	_, err = long.Encode()
	require.ErrorIs(t, err, ErrOwnerProof)
}

// The route follows the enrolled boot. A renewal for the same boot keeps it. Another boot
// loses it, although the same issuer endorses both and still signs for the statement.
func TestContinuityFloorRouteRefusesAReplacedBoot(t *testing.T) {
	f := newOperationFixture(t)
	f.op.PlacementGroup = 0
	mirror := partition.NewTable(1)
	mirror.Generation = uint64(f.op.PlacementEpoch)
	ctx := f.p.WithPlacement(t.Context(), f.op.Boot, func() partition.Table { return mirror }, f.statement(t))
	route := func() error {
		_, err := FloorRoute(ctx, DeviceManagement, f.op.TenantId, 0, rdb.EvidencePlacement{Known: true}, f.now)
		return err
	}
	require.NoError(t, route())
	f.enrol(t, f.op.Boot, f.issuer)
	require.NoError(t, route())
	replaced := f.op.Boot
	replaced.ContainerID = "restart"
	f.enrol(t, replaced, f.issuer)
	require.ErrorIs(t, route(), ErrOwnerProof)
}
