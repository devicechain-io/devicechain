// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestSignedDeliveryHoldAndReturn(t *testing.T) {
	f := newOperationFixture(t)
	op := DeliveryOperation{Continuity: f.op.Continuity, Held: f.op.ActivationBinding, Boot: f.op.Boot, Deadline: f.op.Deadline}
	roundtrip := func(o DeliveryOperation) []byte {
		raw, err := o.Encode()
		require.NoError(t, err)
		request := signed(t, PurposeActivationBinding, f.issuer, raw)
		_, err = f.p.Answer(request, func(OwnerOperation) (time.Time, error) { t.Fatal("delivery decoded as activation"); return f.now, nil })
		require.Error(t, err)
		apply := func(got DeliveryOperation) (time.Time, error) { require.Equal(t, o, got); return f.now, nil }
		answer, err := f.p.AnswerDelivery(request, apply)
		require.NoError(t, err)
		at, err := o.VerifyAnswer(request, answer, f.keys(), f.now)
		require.NoError(t, err)
		require.Equal(t, f.now, at)
		_, err = f.p.AnswerDelivery(request, func(DeliveryOperation) (time.Time, error) { return f.now, ErrOwnerProof })
		require.Error(t, err)
		o.Deadline = o.Deadline.Add(time.Second)
		_, err = o.VerifyAnswer(request, answer, f.keys(), f.now)
		require.Error(t, err)
		return answer
	}
	held := roundtrip(op)
	f.op.PlacementEpoch++
	f.op.Epoch++
	f.op.Revision++
	f.op.RequestID = "return"
	f.op.Target = control.ModeShadow
	op.Return = &f.op.ActivationProof
	_, err := op.Encode()
	require.Error(t, err)
	op.Release = f.release(t, nil)
	op.Continuity = f.statement(t)
	raw, err := op.Encode()
	require.NoError(t, err)
	_, err = op.VerifyAnswer(signed(t, PurposeActivationBinding, f.issuer, raw), held, f.keys(), f.now)
	require.Error(t, err)
	roundtrip(op)
	for _, fault := range []string{"missing", "new interval", "new route", "wrong proof", "wrong floor"} {
		t.Run(fault, func(t *testing.T) {
			bad := op
			s, err := openContinuity(op.Continuity, f.keys().Live, f.now)
			require.NoError(t, err)
			switch fault {
			case "new interval":
				s.FirstEpoch = op.Return.Epoch
			case "new route":
				s.FromGeneration = op.Return.PlacementEpoch
			case "wrong proof":
				s.ProofRound++
			case "wrong floor":
				s.Floors.Device++
			}
			raw, err := s.Encode()
			require.NoError(t, err)
			bad.Continuity = signed(t, PurposeContinuity, f.issuer, raw)
			if fault == "missing" {
				bad.Continuity = nil
			}
			raw, err = bad.Encode()
			require.NoError(t, err)
			_, err = f.p.AnswerDelivery(signed(t, PurposeActivationBinding, f.issuer, raw), func(DeliveryOperation) (time.Time, error) {
				t.Fatal("invalid statement reached delivery")
				return f.now, nil
			})
			require.ErrorIs(t, err, ErrOwnerProof)
		})
	}
	op.Return.Epoch--
	_, err = op.Encode()
	require.Error(t, err)
}
