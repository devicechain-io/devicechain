// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	j "github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
)

func abortRequest(t *testing.T, op j.OwnerOperation, reason string) j.OwnerOperation {
	t.Helper()
	proof := op.ActivationProof
	proof.ErasureEpoch = nil
	decision := j.AbortAuthorization{ActivationReceipt: j.ActivationReceipt{ActivationProof: proof, Owner: j.UserManagement, Kind: j.ReceiptAbort, Subject: j.StoreSubject, ObservedAt: op.Deadline.Add(-time.Minute)}, Actor: "alice", Reason: reason, DeviceFloor: *op.ErasureEpoch, CommandFloor: *op.ErasureEpoch}
	raw, err := decision.Encode()
	require.NoError(t, err)
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	signed, err := j.SignActivationEvidence(j.PurposeAbortAuthorization, key, raw)
	require.NoError(t, err)
	op.Action = j.ReceiptAborted
	require.NoError(t, op.BindAbort(signed, func(string) (ed25519.PublicKey, error) { return key.Public().(ed25519.PublicKey), nil }))
	return op
}

func recoveryStep(t *testing.T, api *Api, ctx context.Context, op j.OwnerOperation, kind j.ReceiptKind) error {
	t.Helper()
	op.Action = kind
	if kind == j.ReceiptAck || kind == j.ReceiptReleased {
		op.DeviceErasureEpoch = new(int64)
	}
	if kind == j.ReceiptReleased {
		op.Release = commandReleaseFor(t, op.ActivationProof)
	}
	require.True(t, op.Valid())
	_, err := ownerqual.Apply(t, api, ctx, op)
	return err
}

func TestClaimsV20CDAbortRecovery(t *testing.T) {
	for _, mode := range []string{"staged", "never staged", "pristine"} {
		t.Run(mode, func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
			db := api.RDB.DB(ctx)
			if mode == "pristine" {
				for _, row := range []any{&commandIdentity{}, &commandRelease{}, &j.Policy{}} {
					require.NoError(t, db.Where("tenant_id = ?", op.TenantId).Delete(row).Error)
				}
			}
			gate := dispatchGate{TenantId: op.TenantId, Incarnation: 1, Epoch: 17, Revision: 3, State: h.GateOpen, Sequence: 7}
			if mode != "pristine" {
				require.NoError(t, db.Create(&gate).Error)
			}
			var before, after commandIdentity
			require.NoError(t, db.Limit(1).Find(&before).Error)
			if mode != "never staged" {
				require.NoError(t, recoveryStep(t, api, ctx, op, j.ReceiptStaged))
				op.ProofRound++
				op.CensusHash[0]++
				require.NoError(t, recoveryStep(t, api, ctx, op, j.ReceiptStaged))
			}
			abort := abortRequest(t, op, "cancel")
			_, err := ownerqual.Apply(t, api, ctx, abort)
			require.NoError(t, err)
			require.NoError(t, db.Limit(1).Find(&after).Error)
			require.Equal(t, before, after, "earlier release changed")
			if mode != "pristine" {
				var got dispatchGate
				require.NoError(t, db.Take(&got).Error)
				require.Equal(t, gate, got)
			}
			var tomb j.ActivationAbort
			require.NoError(t, db.Take(&tomb).Error)
			require.Equal(t, abort.Abort, tomb.Authorization)
			for _, row := range []any{&j.ActivationUndo{}, &j.ActivationStage{}} {
				var n int64
				require.NoError(t, db.Model(row).Count(&n).Error)
				require.Zero(t, n)
			}
			_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, op, "different"))
			require.Error(t, err)
			for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptWritersIdle, j.ReceiptAck, j.ReceiptReleased} {
				require.Error(t, recoveryStep(t, api, ctx, op, kind), kind)
			}
			next := op
			next.Epoch++
			next.RequestID = "newer"
			require.NoError(t, recoveryStep(t, api, ctx, next, j.ReceiptStaged))
			// Lost answer on the original boot. A fresh envelope reads only the tombstone.
			abort.Deadline = abort.Deadline.Add(time.Minute)
			abort.Boot.ContainerID = "replacement"
			_, err = ownerqual.Apply(t, api, ctx, abort)
			require.NoError(t, err)
			require.Error(t, recoveryStep(t, api, ctx, op, j.ReceiptAck), "late COMMIT")
			require.NoError(t, recoveryStep(t, api, ctx, next, j.ReceiptAck))
			_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, next, "committed"))
			require.Error(t, err)
			require.NoError(t, recoveryStep(t, api, ctx, next, j.ReceiptReleased))
			_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, next, "released"))
			require.Error(t, err)
		})
	}
}

func TestClaimsV20CDAbortFailsClosed(t *testing.T) {
	for _, damage := range []string{
		"DELETE FROM control_activation_undo",
		"DELETE FROM control_activation_stages",
		"UPDATE control_activation_stages SET prepared_epoch = 19",
		"UPDATE control_activation_identities SET binding_hash = zeroblob(32)",
		"DELETE FROM control_activation_releases",
		"CREATE TRIGGER fail_undo BEFORE DELETE ON control_activation_stages BEGIN SELECT RAISE(ABORT, 'late failure'); END",
		"purge between stage and abort", "recreated tenant",
		// A projection-mismatch control, set by hand: a SHADOW row with no
		// activation epoch at the staged revision. No tagged release writes it (a
		// v1.18 refresh leaves activation_epoch set, which the v2.0 constraint
		// refuses for SHADOW). ABORT would restore an ENFORCE release that no
		// longer matches the projection, and every send would then refuse, so
		// the abort is refused instead.
		"UPDATE control_admission_policies SET requested = 'SHADOW', effective = 'SHADOW', revision = 4, activation_epoch = NULL",
	} {
		t.Run(damage, func(t *testing.T) {
			api, ctx := commandActivationFixture(t)
			op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
			db := api.RDB.DB(ctx)
			require.NoError(t, recoveryStep(t, api, ctx, op, j.ReceiptStaged))
			switch damage {
			case "purge between stage and abort":
				at := time.Now().UTC().Add(-time.Hour)
				require.NoError(t, db.Create(&rdb.PurgedTenant{Token: op.TenantId, Epoch: at, PlantedAt: at, CompletedAt: &at}).Error)
			case "recreated tenant":
				op.Incarnation++
			default:
				require.NoError(t, db.Exec(damage).Error)
			}
			_, err := ownerqual.Apply(t, api, ctx, abortRequest(t, op, "cancel"))
			require.Error(t, err)
			if strings.HasPrefix(damage, "UPDATE control_admission_policies") {
				require.ErrorIs(t, err, errAbortProjectionMismatch, "refused for the projection, not for another reason")
			} else {
				require.NotErrorIs(t, err, errAbortProjectionMismatch)
			}
			var n int64
			require.NoError(t, db.Model(&j.ActivationAbort{}).Count(&n).Error)
			require.Zero(t, n)
			var current commandIdentity
			require.NoError(t, db.Take(&current).Error)
			require.Equal(t, j.OwnerPrepared, current.State)
		})
	}
}

func exerciseDeliveryHold(t *testing.T, api *Api, ctx context.Context, op j.OwnerOperation) {
	t.Helper()
	db := api.RDB.DB(ctx)
	op.Target = control.ModeEnforce
	require.NoError(t, recoveryStep(t, api, ctx, op, j.ReceiptStaged))
	hold := j.DeliveryOperation{Held: op.ActivationBinding, Boot: op.Boot, Deadline: op.Deadline}
	apply := func(msg j.DeliveryOperation) error {
		proof := op.ActivationProof
		if msg.Return != nil {
			proof = *msg.Return
		}
		return ownerqual.Deliver(t, api, ctx, &api.PlacementMirror, msg, proof, time.Now().UTC().Add(20*time.Second))
	}
	// The coordinator has committed, but this owner has yet to ACK.
	require.NoError(t, apply(hold))
	require.Error(t, j.RequireDeliveryOpen(db, op.TenantId))
	_, err := ownerqual.Apply(t, api, ctx, abortRequest(t, op, "too late"))
	require.Error(t, err)
	for _, kind := range []j.ReceiptKind{j.ReceiptAck, j.ReceiptReleased, j.ReceiptReleased} {
		require.NoError(t, recoveryStep(t, api, ctx, op, kind))
		require.NoError(t, apply(hold))
	}
	next := op
	next.RequestID = "return"
	next.Epoch++
	next.Revision++
	require.Error(t, recoveryStep(t, api, ctx, next, j.ReceiptStaged), "hold permits only SHADOW")
	next.Target = control.ModeShadow
	next.PlacementEpoch++ // separately admitted after an unrelated move
	lift := hold
	lift.Return = &next.ActivationProof
	lift.Release = commandReleaseFor(t, next.ActivationProof)
	require.Error(t, apply(lift))
	for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptAck, j.ReceiptReleased} {
		require.NoError(t, recoveryStep(t, api, ctx, next, kind))
		require.Error(t, j.RequireDeliveryOpen(db, op.TenantId))
	}
	wrong := lift
	wrong.Release = append([]byte(nil), lift.Release...)
	wrong.Release[20] ^= 1
	require.Error(t, apply(wrong))
	require.Error(t, j.RequireDeliveryOpen(db, op.TenantId))
	require.Error(t, ownerqual.Deliver(t, api, ctx, &api.PlacementMirror, lift, next.ActivationProof, time.Now().UTC().Add(-time.Second)))
	require.Error(t, j.RequireDeliveryOpen(db, op.TenantId))
	require.NoError(t, apply(lift))
	require.NoError(t, apply(lift))
	require.NoError(t, j.RequireDeliveryOpen(db, op.TenantId))
	require.Error(t, apply(hold))
}

func TestClaimsV20CDDeliveryHold(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	exerciseDeliveryHold(t, api, ctx, op)
}

func TestClaimsV20CDHoldAllowsSettlement(t *testing.T) {
	for _, begun := range []bool{false, true} {
		f := newDispatchFixture(t)
		send := f.reserve(t)
		var right h.SendOnce
		var hash h.Digest
		if begun {
			var err error
			right, err = f.BeginSend(f.ctx, send)
			require.NoError(t, err)
			hash = testDigest(send)
		}
		o := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
		o.Epoch, o.Revision, o.RequestID = 17, 3, "17"
		err := ownerqual.Deliver(t, f.API, f.ctx, &f.API.PlacementMirror, j.DeliveryOperation{Held: o.ActivationBinding, Boot: o.Boot, Deadline: o.Deadline}, o.ActivationProof, time.Now().UTC().Add(20*time.Second))
		require.NoError(t, err)
		_, err = f.ReserveDispatch(f.ctx, f.request)
		require.Error(t, err)
		if begun {
			require.Error(t, right.Consume(func(time.Time) error { t.Fatal("held wire"); return nil }))
		} else {
			_, err = f.BeginSend(f.ctx, send)
			require.Error(t, err)
		}
		f.settle(t, send, h.DefinitiveNoSend, hash)
	}
}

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

func TestClaimsV20CDContinuity(t *testing.T) {
	_, err := new(Api).AnswerControlFloor(t.Context(), nil, nil)
	require.ErrorIs(t, err, errControlDeferred)
	api, ctx := commandActivationFixture(t)
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	db := api.RDB.DB(ctx)
	op.Action = j.ReceiptStaged
	ownerqual.CheckDiscovery(t, api, ctx, &api.PlacementMirror, op, func() {
		var undo j.ActivationUndo
		require.NoError(t, db.Take(&undo).Error)
		require.NoError(t, db.Where("tenant_id = ?", op.TenantId).Delete(&j.ActivationUndo{}).Error)
	})
}

// A normal SHADOW return must be able to confirm absence of a hold, but
// never confirm an unrelated previous release.
func TestDeliveryReturnWithoutLocalHold(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	op.Epoch, op.Revision, op.RequestID = 17, 3, "17"
	next := op
	next.RequestID = "return"
	next.Epoch++
	next.PlacementEpoch++
	next.Revision++
	next.Target = control.ModeShadow
	for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptAck, j.ReceiptReleased} {
		require.NoError(t, recoveryStep(t, api, ctx, next, kind))
	}
	lift := j.DeliveryOperation{Held: op.ActivationBinding, Return: &next.ActivationProof, Boot: op.Boot, Deadline: op.Deadline, Release: commandReleaseFor(t, next.ActivationProof)}
	apply := func() error {
		return ownerqual.Deliver(t, api, ctx, &api.PlacementMirror, lift, next.ActivationProof, time.Now().UTC().Add(20*time.Second))
	}
	require.NoError(t, apply())
	lift.Held.RequestID = "different"
	require.Error(t, apply())
}
