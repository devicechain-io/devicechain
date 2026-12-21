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
