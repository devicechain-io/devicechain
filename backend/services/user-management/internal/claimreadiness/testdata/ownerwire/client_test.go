// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package ownerwire is the UM client binary launched by both model fixtures.
package ownerwire

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"testing"
	"time"

	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

func TestOwnerTLS(t *testing.T) {
	ctx := t.Context()
	var fixture ownerqual.TLSCase
	require.NoError(t, json.Unmarshal([]byte(os.Args[len(os.Args)-1]), &fixture))
	op, addr := fixture.Operation, fixture.Address
	b := op.Boot
	o := ownerqual.New(t, b)
	sign := func(_ context.Context, p j.ActivationPurpose, raw []byte) ([]byte, error) {
		return o.Sign(t, p, raw), nil
	}
	keys := j.CollectorKeys{Live: o.Live, Stored: o.Live}
	client, w := cr.OwnerClientForTest(t, b, addr, sign, keys)
	target, err := client.Identify(ctx, b.Area, w)
	require.NoError(t, err, "identify")
	require.Equal(t, b, target.Boot)

	proof := op.ActivationProof
	proof.ErasureEpoch = nil
	until := time.Now().UTC().Add(j.ContinuityLifetime)
	floor := o.Challenge(t, b, o.Statement(t, proof, nil, until))
	answer, err := client.Probe(ctx, b, floor)
	require.NoError(t, err, "floor")
	epoch, err := j.VerifyFloor(b, target.Endorsement, floor, answer, proof, o.Live, time.Now())
	require.NoError(t, err)
	require.Zero(t, epoch)

	t.Run("TLS", func(t *testing.T) {
		// Demand refusal before HTTP. A later boot check must not mask a
		// handshake that disclosed the signed request to the wrong process.
		impostor, _ := cr.OwnerClientForTest(t, b, fixture.Other, sign, keys)
		spoof, err := impostor.Probe(ctx, b, floor)
		require.ErrorIs(t, err, j.ErrOwnerProof, "substituted leaf")
		require.Empty(t, spoof)
		for name, change := range map[string]func(*j.OwnerBoot){
			"area": func(x *j.OwnerBoot) {
				x.Area = j.CommandDelivery
				if b.Area == x.Area {
					x.Area = j.DeviceManagement
				}
			},
			"boot":        func(x *j.OwnerBoot) { x.ContainerID += "restart" },
			"pod UID":     func(x *j.OwnerBoot) { x.PodUID += "new" },
			"certificate": func(x *j.OwnerBoot) { x.KeyID = o.Boot.KeyID },
		} {
			pin := b
			change(&pin)
			reply, peer, err := j.CallOwnerForTest(ctx, addr, pin, keys, "floor", floor)
			require.ErrorIs(t, err, j.ErrOwnerProof, name)
			require.Empty(t, reply, name)
			require.Zero(t, peer, name)
		}
	})

	t.Run("challenge", func(t *testing.T) {
		challenge := func(boot j.OwnerBoot, end time.Time) []byte {
			raw, err := j.NewOwnerChallenge(boot, end, nil)
			require.NoError(t, err)
			return raw
		}
		raw := challenge(b, until)
		first := o.Sign(t, j.PurposeIdentify, raw)
		ack, peer, err := j.CallOwnerForTest(ctx, addr, b, keys, "identify", first)
		require.NoError(t, err)
		next := o.Sign(t, j.PurposeIdentify, challenge(b, until))
		_, err = j.VerifyOwnerChallenge(peer, false, next, ack, o.Live, time.Now())
		require.ErrorIs(t, err, j.ErrOwnerProof, "replayed answer")
		_, foreign, err := ed25519.GenerateKey(nil)
		require.NoError(t, err)
		bad, err := j.SignActivationEvidence(j.PurposeIdentify, foreign, raw)
		require.NoError(t, err)
		other := b
		other.ServiceAccount += "other"
		for name, request := range map[string][]byte{
			"service account": o.Sign(t, j.PurposeIdentify, challenge(other, until)),
			"signer":          bad,
			"audience":        o.Sign(t, j.PurposeRenew, raw),
			"stale":           o.Sign(t, j.PurposeIdentify, challenge(b, time.Now().UTC().Add(-time.Second))),
		} {
			reply, peer, err := j.CallOwnerForTest(ctx, addr, b, keys, "identify", request)
			require.ErrorIs(t, err, j.ErrOwnerProof, name)
			require.Equal(t, b, peer, name)
			require.Empty(t, reply, name)
		}
	})

	t.Run("unavailable", func(t *testing.T) {
		stopped, _ := cr.OwnerClientForTest(t, b, fixture.Unavailable, sign, keys)
		response, err := stopped.Probe(ctx, b, floor)
		require.ErrorIs(t, err, j.ErrStoreUnavailable)
		require.Empty(t, response)
	})

	t.Run("deadline", func(t *testing.T) {
		slow, _ := cr.OwnerClientForTest(t, b, fixture.Delayed, sign, keys)
		budget, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		got, err := slow.Probe(budget, b, floor)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Empty(t, got)
	})

	op.Continuity = o.Statement(t, proof, &j.ErasureFloors{}, until)
	data, err := j.VerifyActivationEvidence(j.PurposeContinuity, op.Continuity, o.Live)
	require.NoError(t, err)
	// A pass does not report a refused tenant. The owner side of the test reads what was installed.
	pass := client.OpenPass(ctx, map[string][]cr.Writer{b.Area: {w}}, 1)
	pass.Send(o.Sign(t, j.PurposeReleasedContinuity, data))
	require.NoError(t, pass.Close(), "renew")

	send := func(step j.OwnerOperation) ([]byte, error) {
		raw, err := step.Encode()
		require.NoError(t, err)
		return client.Send(ctx, b, o.Sign(t, j.PurposeActivationBinding, raw))
	}
	op.Action = j.ReceiptStaged
	wrong := op
	wrong.TenantId += "-other"
	_, err = send(wrong)
	require.ErrorIs(t, err, j.ErrOwnerProof, "another tenant")
	wrong = op
	wrong.Incarnation++
	_, err = send(wrong)
	require.ErrorIs(t, err, j.ErrOwnerProof, "tenant incarnation")
	stale := op
	stale.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(-time.Second)
	_, err = send(stale)
	require.ErrorIs(t, err, j.ErrOwnerProof, "expired operation")
	receipt, err := send(op)
	require.NoError(t, err, "stage")
	encoded, err := op.Encode()
	require.NoError(t, err)
	_, err = op.VerifyReceipt(o.Sign(t, j.PurposeActivationBinding, encoded), receipt, keys, time.Now())
	require.NoError(t, err)
	op.Action = j.ReceiptWritersIdle
	_, err = send(op)
	require.NoError(t, err, "stage readback")
	if b.Area == j.CommandDelivery {
		boots, err := client.Registered(ctx, cr.Census{Writers: map[string][]cr.Writer{b.Area: {w}}, Continuity: op.Continuity}, proof)
		require.NoError(t, err, "registered")
		require.Equal(t, fixture.Registry, boots)
	}
	msg := j.DeliveryOperation{Held: op.ActivationBinding, Boot: b, Deadline: op.Deadline, Continuity: op.Continuity}
	payload, err := msg.Encode()
	require.NoError(t, err)
	request := o.Sign(t, j.PurposeActivationBinding, payload)
	reply, err := client.Deliver(ctx, b, request)
	require.Error(t, err, "lost commit answer")
	require.Empty(t, reply)
	reply, err = client.Deliver(ctx, b, request)
	require.NoError(t, err, "retry hold")
	_, err = msg.VerifyAnswer(request, reply, keys, time.Now())
	require.NoError(t, err)
}
