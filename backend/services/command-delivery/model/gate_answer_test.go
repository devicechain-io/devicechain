// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/stretchr/testify/require"
)

func TestGateAnswersServeTheStore(t *testing.T) {
	f := newDispatchFixture(t)
	api := f.API
	api.DispatchGate = f.DispatchStore
	bare := context.Background() // the listener carries no tenant of its own
	wire := func(v any) []byte { b, err := json.Marshal(v); require.NoError(t, err); return b }

	// A nil store is unavailable, which the caller retries, never an answer.
	api.DispatchGate = nil
	_, err := api.AnswerSeal(bare, wire(f.seal))
	require.ErrorIs(t, err, controljournal.ErrStoreUnavailable)
	api.DispatchGate = f.DispatchStore

	// What arrives over the wire is what a direct call answers, and a replay answers the same.
	want, err := f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	got, err := api.AnswerSeal(bare, wire(f.seal))
	require.NoError(t, err)
	require.JSONEq(t, string(wire(want)), string(got))
	again, err := api.AnswerSeal(bare, wire(f.seal))
	require.NoError(t, err)
	require.JSONEq(t, string(got), string(again))

	commit := f.decision(h.Committed)
	commit.Body.Generation, commit.Body.CoverageEpoch, commit.Body.ClaimToken = 8, 5, "claim"
	commit.Body.DrainedHash = testDigest(want)
	for i := 0; i < 2; i++ { // the lost reply retried
		ack, err := api.AnswerReopen(bare, wire(commit))
		require.NoError(t, err)
		require.JSONEq(t, `{}`, string(ack))
	}

	// An owner operation, a second value or an unknown field is not an envelope.
	for _, raw := range [][]byte{[]byte(`{"op":"registered"}`), append(wire(f.seal), wire(f.seal)...), []byte(`{"extra":1}`)} {
		_, err = api.AnswerSeal(bare, raw)
		require.ErrorIs(t, err, controljournal.ErrGateRequest)
		_, err = api.AnswerReopen(bare, raw)
		require.ErrorIs(t, err, controljournal.ErrGateRequest)
	}
}

func TestGateAnswersRefuseTheWrongPrincipal(t *testing.T) {
	f := newDispatchFixture(t)
	f.API.DispatchGate = f.DispatchStore
	bare := context.Background()
	wire := func(v any) []byte { b, err := json.Marshal(v); require.NoError(t, err); return b }

	wrongService := f.seal
	wrongService.Certificate.Producer.Workload = "user-management"
	_, err := f.API.AnswerSeal(bare, wire(wrongService))
	require.Error(t, err)

	wrongTenant := f.seal
	wrongTenant.Body.Binding.Activation.Tenant = "other"
	_, err = f.API.AnswerSeal(bare, wire(wrongTenant))
	require.Error(t, err)

	old := f.seal
	old.Body.Binding.Incarnation = 0
	_, err = f.API.AnswerSeal(bare, wire(old))
	require.Error(t, err)

	var g dispatchGate
	require.NoError(t, f.db.Take(&g).Error)
	require.Equal(t, h.GateOpen, g.State, "a refused envelope drained the gate")
}
