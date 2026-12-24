// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The owner serves an ENFORCE activation only with its routes, and stages it only while it
// holds the closures and the CLEAN history the manifest names. This build proves no HTTP
// response cleared, so the test supplies that part and shows the refusal without it.
func TestClaimsV20CDRouteOperationPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimsrouteop")
	require.NoError(t, sys.Exec(`TRUNCATE command_dispatch_gates, control_activation_rounds, control_activation_aborts, control_activation_undo`).Error)
	ownerqual.RaiseWriterFloor(t, sys, j.CommandDelivery)
	key := historyKey(t, api, ctx)
	require.NoError(t, initializeCleanHistory(api.RDB.DB(ctx), key))
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch, RouteHTTPPull} {
		_, err := api.CloseCommandRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		_, err = api.SettleCommandRoute(ctx, route)
		require.NoError(t, err)
	}
	shipped := ownRouteParts
	t.Cleanup(func() { ownRouteParts = shipped })
	responses := true
	qualified := func(tx *gorm.DB, b j.ActivationBinding) ([]j.RouteComponentEvidence, error) {
		out := adapterEvidence(key, true)
		err := commandRouteEvidence(tx, &out, key)
		parts := out.RouteComponents
		if i := slices.IndexFunc(parts, func(c j.RouteComponentEvidence) bool { return c.Part == "CLAIMS_CLOSED" }); responses && i >= 0 {
			clear := parts[i]
			clear.Part = "RESPONSES_CLEAR"
			parts = append(parts, clear)
		}
		return parts, err
	}
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	o := ownerqual.New(t, op.Boot)
	api.PlacementMirror = o.Mirror
	own, err := qualified(sys, op.ActivationBinding)
	require.NoError(t, err)
	require.Len(t, own, 7)
	round := o.NewRound(t, j.CommandDelivery, op.ActivationProof, own, 1)
	step := func(r ownerqual.Round, kind j.ReceiptKind) error {
		op := op
		op.Action, op.ActivationProof = kind, r.Proof
		if kind == j.ReceiptAck || kind == j.ReceiptReleased {
			op.DeviceErasureEpoch = new(int64)
		}
		if kind == j.ReceiptReleased {
			op.Release = commandReleaseFor(t, r.Proof)
		}
		return o.Route(t, api, ctx, r, op)
	}
	rounds := func() (rows []j.ActivationRound) {
		t.Helper()
		require.NoError(t, sys.Find(&rows).Error)
		return rows
	}

	legacy := op
	legacy.Action = j.ReceiptStaged
	require.ErrorIs(t, o.Plain(t, api, ctx, legacy), errControlDeferred, "no legacy ENFORCE")

	require.ErrorIs(t, step(round, j.ReceiptStaged), errControlDeferred, "the shipped build proves no response cleared")
	ownRouteParts = qualified
	responses = false
	require.ErrorIs(t, step(round, j.ReceiptStaged), errControlDeferred, "RESPONSES_CLEAR has no evidence")
	responses = true
	for i := range own {
		wrong := slices.Clone(own)
		wrong[i].Digest = slices.Repeat([]byte{9}, 32)
		if own[i].Part == "CLEAN" { // the three adapters share one history row
			for k := range wrong {
				if wrong[k].Part == "CLEAN" {
					wrong[k].Digest = wrong[i].Digest
				}
			}
		}
		require.ErrorIs(t, step(o.NewRound(t, j.CommandDelivery, op.ActivationProof, wrong, 1), j.ReceiptStaged), errControlDeferred, own[i])
	}
	require.Empty(t, rounds())

	for range 2 {
		require.NoError(t, step(round, j.ReceiptStaged))
	}
	require.Equal(t, []j.ActivationRound{{TenantId: op.TenantId, Incarnation: op.Incarnation, Epoch: op.Epoch, ProofRound: 1,
		RequestID: op.RequestID, CensusHash: round.Proof.CensusHash, Manifest: round.Routes.Manifest}}, rounds())
	changed := o.NewRound(t, j.CommandDelivery, op.ActivationProof, own, 2)
	require.Error(t, step(changed, j.ReceiptStaged))
	require.Error(t, step(changed, j.ReceiptWritersIdle))
	next := op.ActivationProof
	next.ProofRound++
	second := o.NewRound(t, j.CommandDelivery, next, own, 2)
	require.Error(t, step(second, j.ReceiptWritersIdle), "not staged in this round")
	require.NoError(t, step(second, j.ReceiptStaged))
	require.Error(t, step(round, j.ReceiptStaged), "a delayed request of the round before")
	require.NoError(t, step(second, j.ReceiptWritersIdle))

	// One old adapter grant exposes the history. Only ABORT still answers.
	require.NoError(t, sys.Exec(`UPDATE control_external_route_history SET state = 'EXPOSED', generation = generation + 1`).Error)
	require.ErrorIs(t, step(second, j.ReceiptWritersIdle), errControlDeferred)
	require.ErrorIs(t, step(second, j.ReceiptAck), errControlDeferred)
	next.ProofRound++
	third := o.NewRound(t, j.CommandDelivery, next, own, 3)
	abort := op
	abort.ActivationProof = third.Proof
	abort = abortRequest(t, abort, "lost a route")
	for range 2 {
		require.NoError(t, o.Plain(t, api, ctx, abort), "an owner that missed the last round still aborts")
	}
	require.Error(t, step(third, j.ReceiptStaged))
}
