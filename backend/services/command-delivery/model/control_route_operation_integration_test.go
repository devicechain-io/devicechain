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
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The owner serves an ENFORCE activation only with its routes, and stages it only while it
// holds the closures and the CLEAN history the manifest names. This build qualifies no
// transport, so the test does, and shows the refusal without it.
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
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	// A single database records its closures at generation 0, whatever the placement table says.
	op.PlacementEpoch = 1
	o := ownerqual.New(t, op.Boot)
	o.Table.Generation = 1
	api.PlacementMirror = o.Mirror
	qualified := adapterEvidence(key, true)
	require.NoError(t, commandRouteEvidence(sys, &qualified, key))
	own := qualified.RouteComponents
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

	shipped := buildCapability
	t.Cleanup(func() { buildCapability = shipped })
	buildCapability = capabilityOf(false)
	require.ErrorIs(t, step(round, j.ReceiptStaged), errControlDeferred, "a build that cannot enforce qualifies no transport")
	buildCapability = qualified
	api.ControlJournal = j.New(nil, api.RDB, j.StageCommandEnqueue, nil)
	closeJournalAtCleanup(t, api.ControlJournal)
	full, err := api.ControlReadiness(ctx, op.TenantId)
	bound := op
	require.NoError(t, api.CheckRelease(o.Bind(t, ctx, &bound)), "a release is renewed on the same capability")
	api.ControlJournal = nil
	require.NoError(t, err)
	require.Equal(t, ReadinessProbe(op.TenantId).Transports, full.Transports)
	require.Equal(t, own, full.RouteComponents, "the full read and the locked reread judge one capability")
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

	// The stage relies on this record, so a close may not replace it, even a damaged one.
	closing := `UPDATE control_route_exclusions SET closing_at = closing_at + ? * interval '1 second' WHERE route = ?`
	require.NoError(t, sys.Exec(closing, -1, RouteMarkCommandSent).Error)
	_, err = api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "again")
	require.ErrorIs(t, err, ErrCommandRouteFenced)
	owner := sys.Begin()
	defer owner.Rollback()
	require.NoError(t, owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", op.TenantId).Error)
	_, err = api.CloseCommandRoute(ctx, RouteMarkCommandSent, "ops", "again")
	require.True(t, rdb.IsLockNotAvailable(err), "a close waits for the activation's own transaction: %v", err)
	require.NoError(t, owner.Rollback().Error)
	require.NoError(t, sys.Exec(closing, 1, RouteMarkCommandSent).Error)
	require.NoError(t, step(second, j.ReceiptWritersIdle))

	// One old adapter grant exposes the history. Only ABORT still answers.
	require.NoError(t, sys.Exec(`UPDATE control_external_route_history SET state = 'EXPOSED', generation = generation + 1`).Error)
	require.ErrorIs(t, step(second, j.ReceiptWritersIdle), errControlDeferred)
	require.ErrorIs(t, step(second, j.ReceiptAck), errControlDeferred)
	recovery := second
	recovery.Recovery = true
	require.ErrorIs(t, step(recovery, j.ReceiptAck), errControlDeferred, "this owner holds no delivery")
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

// The history is exposed after COMMIT. Only the recovery steps, under this owner's own delivery
// hold, finish the activation, and only a completed return to SHADOW opens delivery again.
func TestClaimsV20CDHeldRouteRecoveryPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimsrouterec")
	require.NoError(t, sys.Exec(`TRUNCATE command_dispatch_gates, control_activation_rounds, control_activation_aborts, control_activation_undo, control_delivery_holds`).Error)
	ownerqual.RaiseWriterFloor(t, sys, j.CommandDelivery)
	key := historyKey(t, api, ctx)
	require.NoError(t, initializeCleanHistory(api.RDB.DB(ctx), key))
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch, RouteHTTPPull} {
		_, err := api.CloseCommandRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		_, err = api.SettleCommandRoute(ctx, route)
		require.NoError(t, err)
	}
	qualified := adapterEvidence(key, true)
	require.NoError(t, commandRouteEvidence(sys, &qualified, key))
	shipped := buildCapability
	t.Cleanup(func() { buildCapability = shipped })
	buildCapability = qualified
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	o := ownerqual.New(t, op.Boot)
	api.PlacementMirror = o.Mirror
	round := o.NewRound(t, j.CommandDelivery, op.ActivationProof, qualified.RouteComponents, 1)
	recovery := round
	recovery.Recovery = true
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
	require.NoError(t, step(round, j.ReceiptStaged))
	require.NoError(t, sys.Exec(`UPDATE control_external_route_history SET state = 'EXPOSED', generation = generation + 1`).Error)
	require.ErrorIs(t, step(round, j.ReceiptAck), errControlDeferred, "the parts are gone")
	require.ErrorIs(t, step(recovery, j.ReceiptAck), errControlDeferred, "no hold, no recovery")
	deliver := func(msg j.DeliveryOperation, proof j.ActivationProof) error {
		return ownerqual.Deliver(t, api, ctx, &api.PlacementMirror, msg, proof, time.Now().UTC().Add(20*time.Second))
	}
	held := round.Proof
	hold := j.DeliveryOperation{Held: held.ActivationBinding, Boot: op.Boot, Deadline: time.Now().UTC().Truncate(time.Microsecond).Add(10 * time.Second)}
	require.NoError(t, deliver(hold, held))
	api.PlacementMirror = o.Mirror
	require.Error(t, step(recovery, j.ReceiptStaged), "recovery stages nothing")
	require.ErrorIs(t, step(round, j.ReceiptAck), errControlDeferred, "an ordinary step still needs the parts")
	for _, kind := range []j.ReceiptKind{j.ReceiptAck, j.ReceiptAck, j.ReceiptReleased, j.ReceiptReleased} {
		require.NoError(t, step(recovery, kind), kind)
		require.Error(t, j.RequireDeliveryOpen(sys, op.TenantId))
	}

	back := op
	back.Target, back.RequestID, back.Epoch, back.Revision = control.ModeShadow, "return", op.Epoch+1, op.Revision+1
	for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptWritersIdle, j.ReceiptGrantsClear, j.ReceiptAck, j.ReceiptReleased} {
		step := back
		step.Action = kind
		if kind == j.ReceiptAck || kind == j.ReceiptReleased {
			step.DeviceErasureEpoch = new(int64)
		}
		if kind == j.ReceiptReleased {
			step.Release = commandReleaseFor(t, back.ActivationProof)
		}
		require.NoError(t, o.Plain(t, api, ctx, step), kind)
		require.Error(t, j.RequireDeliveryOpen(sys, op.TenantId), "closed until the lift")
	}
	hold.Return, hold.Release = &back.ActivationProof, commandReleaseFor(t, back.ActivationProof)
	require.NoError(t, deliver(hold, back.ActivationProof))
	require.NoError(t, j.RequireDeliveryOpen(sys, op.TenantId))
	active, err := api.commandActivation(api.RDB.DB(ctx))
	require.NoError(t, err)
	require.False(t, active.Verified)
}

type movingShard struct{ generation uint64 }

func (s *movingShard) ShardGroup(string) (int, error)             { return 0, nil }
func (s *movingShard) ShardPlacement(string) (int, uint64, error) { return 0, s.generation, nil }

// Another tenant's move advances the placement table. This tenant's closures and history
// stay where its activation pinned them, so its release is still renewed.
func TestClaimsV20CDReleaseOutlivesAnotherTenantsMovePostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimsmove")
	ownerqual.RaiseWriterFloor(t, sys, j.CommandDelivery)
	shard := &movingShard{1}
	unused, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, api.RDB.EnableSharding(shard, map[int]*gorm.DB{1: unused}))
	key := historyKey(t, api, ctx)
	require.NoError(t, initializeCleanHistory(api.RDB.DB(ctx), key))
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch, RouteHTTPPull} {
		_, err := api.CloseCommandRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		_, err = api.SettleCommandRoute(ctx, route)
		require.NoError(t, err)
	}
	shipped := buildCapability
	t.Cleanup(func() { buildCapability = shipped })
	buildCapability = adapterEvidence(key, true)
	api.ControlJournal = j.New(nil, api.RDB, j.StageCommandEnqueue, nil)
	closeJournalAtCleanup(t, api.ControlJournal)
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	op.PlacementEpoch = 1
	o := ownerqual.New(t, op.Boot)
	shard.generation, o.Table.Generation = 2, 2
	api.PlacementMirror = o.Mirror
	bound := o.Bind(t, ctx, &op)
	require.NoError(t, api.CheckRelease(bound))
	full, err := api.ControlReadiness(bound, op.TenantId)
	require.NoError(t, err)
	require.Len(t, full.RouteComponents, 7)
}
