// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

// Package ownerqual exercises the same signed owner protocol in both stores.
//
// Pattern-exempt: test instrumentation for the DM and CD claims owner endpoints.
package ownerqual

import (
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/stretchr/testify/require"
)

type Owner struct {
	*j.OwnerProcess
	Boot   j.OwnerBoot
	Table  partition.Table
	issuer ed25519.PrivateKey
}

func New(t testing.TB, boot j.OwnerBoot) *Owner {
	t.Helper()
	issuer := ed25519.NewKeyFromSeed(make([]byte, 32))
	process, boot := j.NewOwnerForTest(t, boot, issuer)
	return &Owner{process, boot, partition.NewTable(1), issuer}
}

func (o *Owner) Mirror() partition.Table { return o.Table }
func (o *Owner) Live(string) (ed25519.PublicKey, error) {
	return o.issuer.Public().(ed25519.PublicKey), nil
}

func (o *Owner) Sign(t testing.TB, purpose j.ActivationPurpose, raw []byte) []byte {
	t.Helper()
	signed, err := j.SignActivationEvidence(purpose, o.issuer, raw)
	require.NoError(t, err)
	return signed
}

func (o *Owner) Statement(t testing.TB, p j.ActivationProof, floors *j.ErasureFloors, deadline time.Time) []byte {
	t.Helper()
	p.ErasureEpoch = nil
	s := j.Continuity{ActivationProof: p, Instance: o.Boot.Instance, FirstEpoch: 1, Generation: o.Table.Generation,
		VPartition: o.Table.VPartition(o.Boot.Instance, p.TenantId), Floors: floors, IssuedAt: deadline.Add(-j.ContinuityLifetime), Deadline: deadline}
	raw, err := s.Encode()
	require.NoError(t, err)
	return o.Sign(t, j.PurposeContinuity, raw)
}

func (o *Owner) Challenge(t testing.TB, boot j.OwnerBoot, statement []byte) []byte {
	t.Helper()
	q, err := j.NewFloorChallenge(boot, statement, nil)
	require.NoError(t, err)
	return o.Sign(t, j.PurposeFloorChallenge, q)
}

func (o *Owner) Bind(t testing.TB, ctx context.Context, op *j.OwnerOperation) context.Context {
	t.Helper()
	op.Boot = o.Boot
	floors := j.ErasureFloors{Device: *op.ErasureEpoch, Command: *op.ErasureEpoch}
	if op.DeviceErasureEpoch != nil {
		floors.Device = *op.DeviceErasureEpoch
	}
	op.Continuity = o.Statement(t, op.ActivationProof, &floors, time.Now().UTC().Add(j.ContinuityLifetime))
	return o.WithPlacement(ctx, op.Boot, o.Mirror, op.Continuity)
}

type API interface {
	ApplyControlOperation(context.Context, j.OwnerOperation) (time.Time, error)
	AnswerDelivery(context.Context, *j.OwnerProcess, []byte) ([]byte, error)
	AnswerControlFloor(context.Context, *j.OwnerProcess, []byte) ([]byte, error)
	AnswerControlOperation(context.Context, *j.OwnerProcess, []byte) ([]byte, error)
}

// Apply signs a fresh statement even for retries on a replacement boot.
func Apply(t testing.TB, api API, ctx context.Context, op j.OwnerOperation) (time.Time, error) {
	t.Helper()
	if op.Valid() {
		o := New(t, op.Boot)
		o.Table.Generation = uint64(op.PlacementEpoch)
		ctx = o.Bind(t, ctx, &op)
	}
	return api.ApplyControlOperation(ctx, op)
}

// Deliver uses a new process on every attempt, including lost-answer retries.
func Deliver(t testing.TB, api API, ctx context.Context, mirror *j.PlacementMirror, msg j.DeliveryOperation, proof j.ActivationProof, deadline time.Time) error {
	t.Helper()
	o := New(t, msg.Boot)
	o.Table.Generation = uint64(proof.PlacementEpoch)
	*mirror = o.Mirror
	msg.Boot = o.Boot
	msg.Continuity = o.Statement(t, proof, &j.ErasureFloors{Device: *proof.ErasureEpoch, Command: *proof.ErasureEpoch}, deadline)
	raw, err := msg.Encode()
	if err != nil {
		return err
	}
	_, err = api.AnswerDelivery(ctx, o.OwnerProcess, o.Sign(t, j.PurposeActivationBinding, raw))
	return err
}

// CheckDiscovery drives the public floor handler with a signed, floorless
// challenge. Keep the same process and proof while varying one input at a time.
func CheckDiscovery(t testing.TB, api API, ctx context.Context, mirror *j.PlacementMirror, op j.OwnerOperation, damageUndo func()) {
	t.Helper()
	_, err := api.ApplyControlOperation(ctx, op)
	require.Error(t, err, "exact physical placement alone cannot stage")
	o := New(t, op.Boot)
	*mirror = o.Mirror
	o.Table.Generation = 11
	proof := op.ActivationProof
	proof.ErasureEpoch = nil
	deadline := time.Now().UTC().Add(20 * time.Second)
	statement := o.Statement(t, proof, nil, deadline)
	challenge := o.Challenge(t, o.Boot, statement)
	probe := func(raw []byte) error {
		answer, err := api.AnswerControlFloor(ctx, o.OwnerProcess, raw)
		if err != nil {
			return err
		}
		endorsement, err := o.Endorsement(time.Now())
		require.NoError(t, err)
		floor, err := j.VerifyFloor(o.Boot, endorsement, raw, answer, proof, o.Live, time.Now())
		require.NoError(t, err)
		require.Zero(t, floor)
		return nil
	}
	require.NoError(t, probe(challenge))
	wrong := o.Boot
	wrong.ContainerID += "replacement"
	require.Error(t, probe(o.Challenge(t, wrong, statement)))
	require.Error(t, probe(o.Challenge(t, o.Boot, nil)))
	other := proof
	other.TenantId += "other"
	require.Error(t, probe(o.Challenge(t, o.Boot, o.Statement(t, other, nil, deadline))))
	require.Error(t, probe(o.Challenge(t, o.Boot, o.Statement(t, proof, nil, time.Now().UTC().Add(-time.Second)))))
	require.Error(t, probe(o.Challenge(t, o.Boot, o.Statement(t, proof, &j.ErasureFloors{}, deadline))))
	o.Table.Generation++
	require.Error(t, probe(challenge))
	o.Table.Generation--
	apply := o.Bind(t, ctx, &op)
	_, err = api.ApplyControlOperation(ctx, op)
	require.Error(t, err, "the caller supplied no verified placement")
	missing := op
	missing.Continuity = nil
	_, err = api.ApplyControlOperation(apply, missing)
	require.Error(t, err, "ambient placement cannot replace the operation's statement")
	bad := op
	bad.ProofRound++
	_, err = api.ApplyControlOperation(apply, bad)
	require.Error(t, err, "statement for another proof")
	stage := func(op j.OwnerOperation) error {
		raw, err := op.Encode()
		require.NoError(t, err)
		_, err = api.AnswerControlOperation(ctx, o.OwnerProcess, o.Sign(t, j.PurposeActivationBinding, raw))
		return err
	}
	require.Error(t, stage(missing))
	o.Table.Generation++
	require.Error(t, stage(op))
	o.Table.Generation--
	require.NoError(t, stage(op))
	op.Action = j.ReceiptWritersIdle
	_, err = api.ApplyControlOperation(ctx, op)
	require.Error(t, err, "unauthenticated readback")
	require.NoError(t, stage(op))
	require.NoError(t, probe(o.Challenge(t, o.Boot, statement)))
	damageUndo()
	require.Error(t, probe(o.Challenge(t, o.Boot, statement)))
}

// Probe obtains and verifies the primary's signed observation.
func (o *Owner) Probe(t testing.TB, api API, ctx context.Context, proof j.ActivationProof) (int64, error) {
	t.Helper()
	proof.ErasureEpoch = nil
	request := o.Challenge(t, o.Boot, o.Statement(t, proof, nil, time.Now().UTC().Add(20*time.Second)))
	answer, err := api.AnswerControlFloor(ctx, o.OwnerProcess, request)
	if err != nil {
		return 0, err
	}
	endorsement, err := o.Endorsement(time.Now())
	require.NoError(t, err)
	return j.VerifyFloor(o.Boot, endorsement, request, answer, proof, o.Live, time.Now())
}

// WaitForExpiry issues a floorless challenge against an already held fence.
// The store observes the actual wait and releases after continuity expires
// but before the lock timeout. The transaction itself must refuse.
func (o *Owner) WaitForExpiry(t testing.TB, api API, ctx context.Context, proof j.ActivationProof, wait func(), release func() error) error {
	t.Helper()
	end := time.Now().UTC().Add(250 * time.Millisecond)
	raw := o.Challenge(t, o.Boot, o.Statement(t, proof, nil, end))
	done := make(chan error, 1)
	go func() {
		_, err := api.AnswerControlFloor(ctx, o.OwnerProcess, raw)
		done <- err
	}()
	wait()
	<-time.After(time.Until(end))
	require.NoError(t, release())
	return <-done
}
