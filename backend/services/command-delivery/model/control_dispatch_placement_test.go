// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"testing"
	"time"

	j "github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

type livePrimary struct{ *dispatchFixture }

func (p livePrimary) ReadDispatch(ctx context.Context, r h.ReserveRequest, c Command) (DispatchObservation, error) {
	out, err := p.dispatchFixture.ReadDispatch(ctx, r, c)
	out.Floor.Placement = 11
	out.Floor.Incarnation = 123
	return out, err
}

// A peer advanced the placement table. Neither owner moved and their
// two purge epochs need not have any relationship to each other.
func TestReservationAcrossPlacementAdvance(t *testing.T) {
	f := newDispatchFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	completed := now.Add(-time.Hour)
	require.NoError(t, f.db.Create(&rdb.PurgedTenant{Token: "acme", Epoch: completed, PlantedAt: completed, CompletedAt: &completed}).Error)
	var owner commandIdentity
	require.NoError(t, f.db.Take(&owner).Error)
	owner.PlacementEpoch = 10
	*owner.ErasureEpoch = completed.UnixMicro()
	binding, err := owner.ActivationBinding.Canonical()
	require.NoError(t, err)
	hash := sha256.Sum256(binding)
	for _, row := range []any{&commandIdentity{}, &commandRelease{}} {
		require.NoError(t, f.db.Model(row).Where("tenant_id = ?", "acme").UpdateColumns(map[string]any{
			"placement_epoch": 10, "erasure_epoch": completed.UnixMicro(), "binding_hash": hash[:]}).Error)
	}
	f.gate.PlacementEpoch, f.gate.DMErasureEpoch, f.gate.CDErasureEpoch = 10, 123, completed.UnixMicro()
	require.NoError(t, f.db.Model(&dispatchGate{}).Where("tenant_id = ?", "acme").UpdateColumns(map[string]any{
		"placement_epoch": 10, "dm_erasure_epoch": 123, "cd_erasure_epoch": completed.UnixMicro()}).Error)
	f.request.Body.Binding = f.gate.binding(f.request.Body.Binding.RequestID)
	f.Primary = livePrimary{f}
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.Error(t, err, "no proof of the logical placement")
	table := partition.NewTable(1)
	table.Generation = 11
	proof := j.ActivationProof{ActivationBinding: owner.ActivationBinding, ProofRound: 1, CensusHash: make([]byte, 32)}
	proof.ErasureEpoch = nil
	s := j.Continuity{ActivationProof: proof, Instance: "instance", FirstEpoch: 17, FromGeneration: 10, Generation: 11,
		IssuedAt: now, Deadline: now.Add(20 * time.Second), Floors: &j.ErasureFloors{Device: 123, Command: completed.UnixMicro()}}
	raw, err := s.Encode()
	require.NoError(t, err)
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	evidence, err := j.SignActivationEvidence(j.PurposeContinuity, key, raw)
	require.NoError(t, err)
	f.ctx = j.WithContinuity(f.ctx, "instance", func() partition.Table { return table },
		func(string) (ed25519.PublicKey, error) { return key.Public().(ed25519.PublicKey), nil }, evidence)
	send := f.reserve(t)
	var floor commandControlFloor
	require.NoError(t, f.db.Where("incarnation = ?", completed.UnixMicro()).Take(&floor).Error)
	require.EqualValues(t, 123, floor.SourceEpoch)
	require.EqualValues(t, 10, floor.PlacementEpoch)
	var verdict commandControlVerdict
	require.NoError(t, f.db.Take(&verdict).Error)
	require.EqualValues(t, 10, verdict.PlacementEpoch)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	table.Generation++
	require.Error(t, right.Consume(func(time.Time) error { t.Fatal("stale binding reached wire"); return nil }))
}
