// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"context"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	j "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

	if kind == j.ReceiptReleased {
		op.Release = ownerRelease(op.ActivationProof, "issuer")
	}
	require.True(t, op.Valid())
	_, err := ownerqual.Apply(t, api, ctx, op)
	return err
}

func TestClaimsV20DMAbortRecovery(t *testing.T) {
	for _, mode := range []string{"staged", "never staged", "pristine"} {
		t.Run(mode, func(t *testing.T) {
			e := claimsPost(t)
			api, ctx := e.api, e.ctx
			op := ownerFixture(ctx, 18, 4, control.ModeShadow)
			db := api.RDB.DB(ctx)
			if mode == "pristine" {
				for _, row := range []any{&controlOwner{}, &controlRelease{}, &j.Policy{}} {
					require.NoError(t, db.Where("tenant_id = ?", op.TenantId).Delete(row).Error)
				}
			}

			var before, after controlOwner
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

func TestClaimsV20DMAbortFailsClosed(t *testing.T) {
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
			e := claimsPost(t)
			api, ctx := e.api, e.ctx
			op := ownerFixture(ctx, 18, 4, control.ModeShadow)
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
			var current controlOwner
			require.NoError(t, db.Take(&current).Error)
			require.Equal(t, j.OwnerPrepared, current.State)
		})
	}
}

func exerciseDeliveryHold(t *testing.T, api *Api, ctx context.Context, op j.OwnerOperation) {
	t.Helper()
	db := api.RDB.DB(ctx)
	op.Target = control.ModeEnforce
	// An earlier ENFORCE of this tenant may still hold the route pins, which only its
	// return to SHADOW frees; a new request cannot be staged over them.
	require.NoError(t, releaseRoutePins(db, op.TenantId))
	closeRoutesForTest(t, api, ctx)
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
	lift.Release = ownerRelease(next.ActivationProof, "issuer")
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

func TestClaimsV20DMDeliveryHold(t *testing.T) {
	e := claimsPost(t)
	api, ctx := e.api, e.ctx
	op := ownerFixture(ctx, 18, 4, control.ModeShadow)
	exerciseDeliveryHold(t, api, ctx, op)
}

func TestClaimsV20DMHoldStopsExistingRevision(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 17, 3, control.ModeEnforce)
	recorder := &recordingDesired{}
	e.api.DeviceDesiredPublisher = recorder
	// Under a verified ENFORCE sendDesiredConfiguration also refuses the route outright, so this
	// drives the hold check it shares with every delivery on its own.
	send := func() error {
		return e.api.RDB.DB(e.ctx).Transaction(func(tx *gorm.DB) error {
			if _, _, err := lockAttributeActivation(tx, true); err != nil {
				return err
			}
			recorder.PublishDesiredConfiguration(e.ctx, e.dev.Token, &DeviceConfigurationRevision{Revision: 1})
			return nil
		})
	}
	require.NoError(t, send())
	req := deviceHold(e.dev.Token)
	req.RequestID = uuid.NewString()
	fake := installHoldFake(e.api)
	fake.onSeal = blockSeal
	_, pendingErr := e.api.PlaceControlHold(e.ctx, req)
	require.ErrorContains(t, pendingErr, req.RequestID)
	err := ownerqual.Deliver(t, e.api, e.ctx, &e.api.PlacementMirror, j.DeliveryOperation{Held: op.ActivationBinding, Boot: op.Boot, Deadline: op.Deadline}, op.ActivationProof, time.Now().UTC().Add(20*time.Second))
	require.NoError(t, err)
	require.Error(t, send())
	require.Len(t, recorder.snapshot(), 1)
	pod := NewApi(e.api.RDB)
	sharePlacement(e.api, pod)
	installHoldFake(pod)
	_, err = pod.PlaceControlHold(e.ctx, req)
	require.NoError(t, err, "a pending claim must still settle")
	require.Error(t, send(), "reopening the claim seal must leave the delivery hold intact")
}

func TestClaimsV20DMContinuity(t *testing.T) {
	_, err := new(Api).AnswerControlFloor(t.Context(), nil, nil)
	refused := error(errControlDeferred)
	if control.Enforced { // A build that checks control refuses the missing process by its proof.
		refused = j.ErrOwnerProof
	}
	require.ErrorIs(t, err, refused)
	e := claimsPost(t)
	api, ctx := e.api, e.ctx
	op := ownerFixture(ctx, 18, 4, control.ModeShadow)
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
	e := claimsPost(t)
	api, ctx := e.api, e.ctx
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	next := op
	next.RequestID = "return"
	next.Epoch++
	next.PlacementEpoch++
	next.Revision++
	next.Target = control.ModeShadow
	for _, kind := range []j.ReceiptKind{j.ReceiptStaged, j.ReceiptAck, j.ReceiptReleased} {
		require.NoError(t, recoveryStep(t, api, ctx, next, kind))
	}
	lift := j.DeliveryOperation{Held: op.ActivationBinding, Return: &next.ActivationProof, Boot: op.Boot, Deadline: op.Deadline, Release: ownerRelease(next.ActivationProof, "issuer")}
	apply := func() error {
		return ownerqual.Deliver(t, api, ctx, &api.PlacementMirror, lift, next.ActivationProof, time.Now().UTC().Add(20*time.Second))
	}
	require.NoError(t, apply())
	lift.Held.RequestID = "different"
	require.Error(t, apply())
}
