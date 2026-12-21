// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ownerFixture is the operation an owner has opened. ownerStep turns it into one request.
func ownerFixture(ctx context.Context, epoch, revision int64, target control.Mode) controljournal.OwnerOperation {
	tenant, _ := core.TenantFromContext(ctx)
	now := fleetClock().UTC().Truncate(time.Microsecond)
	b := controljournal.ActivationBinding{TenantId: tenant, Incarnation: 5, ErasureEpoch: new(int64), Epoch: epoch, Revision: revision, RequestID: fmt.Sprint("request-", epoch), Target: target}
	return controljournal.OwnerOperation{ActivationProof: controljournal.ActivationProof{ActivationBinding: b, ProofRound: 1, CensusHash: make([]byte, 32)},
		Owner: controljournal.DeviceManagement, Subject: controljournal.StoreSubject, Deadline: now.Add(10 * time.Minute),
		Boot: controljournal.OwnerBoot{Instance: "i", Namespace: "n", ServiceAccount: "s", AccountUID: "a", PodName: "p", PodUID: "u", Area: controljournal.DeviceManagement,
			Release: "r", ImageDigest: "d", ContainerID: "c", StartedAt: now.Add(-time.Hour), KeyID: "k"}}
}

// ownerRelease is user-management's decision. The same call always gives the same bytes.
func ownerRelease(proof controljournal.ActivationProof, by string) []byte {
	proof.ErasureEpoch = nil
	payload, _ := json.Marshal(controljournal.ActivationReceipt{ActivationProof: proof, Owner: controljournal.UserManagement, Kind: controljournal.ReceiptRelease,
		Subject: controljournal.StoreSubject, ObservedAt: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)})
	seed := sha256.Sum256([]byte(by))
	evidence, _ := controljournal.SignActivationEvidence(controljournal.PurposeReleaseAuthorization, ed25519.NewKeyFromSeed(seed[:]), payload)
	return evidence
}

func ownerStep(api *Api, ctx context.Context, step controljournal.ReceiptKind, op controljournal.OwnerOperation) error {
	op.Action = step
	switch step {
	case ownerCommit:
		op.Action = controljournal.ReceiptAck
	case controljournal.ReceiptReleased:
		if op.Release == nil {
			op.Release = ownerRelease(op.ActivationProof, "issuer")
		}
	}
	_, err := api.applyControlOwner(ctx, step, op)
	return err
}

func activateFixture(t *testing.T, api *Api, ctx context.Context, epoch, revision int64, target control.Mode) {
	t.Helper()
	op := ownerFixture(ctx, epoch, revision, target)
	for _, step := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle, ownerCommit, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
		for range 2 {
			require.NoError(t, ownerStep(api, ctx, step, op), "%s", step)
		}
	}
}

func activationForTest(e *postEnv) (control.Activation, error) {
	var active control.Activation
	err := e.api.RDB.DB(e.ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		active, err = attributeActivation(tx, e.api.RDB.EvidencePlacementOf(e.ctx))
		return err
	})
	return active, err
}

func TestOwnerRequiresDurableRelease(t *testing.T) {
	for _, plant := range []string{"identity", "projection", "release", "binding", "authorization", "epoch", "incarnation", "placement", "erasure", "revision", "prepared"} {
		t.Run(plant, func(t *testing.T) {
			e := claimsPost(t)
			db := e.api.RDB.DB(e.ctx).Where("tenant_id = ?", "acme")
			var err error
			switch plant {
			case "identity":
				err = db.Delete(&controlOwner{}).Error
			case "projection":
				err = db.Delete(&controlProjection{}).Error
			case "release":
				err = db.Delete(&controlRelease{}).Error
			case "binding":
				err = db.Model(&controlRelease{}).Update("binding_hash", make([]byte, 32)).Error
			case "authorization":
				err = db.Model(&controlRelease{}).Update("authorization", []byte("changed")).Error
			case "epoch":
				err = db.Model(&controlProjection{}).Update("activation_epoch", nil).Error
			case "incarnation":
				err = db.Model(&controlRelease{}).Update("incarnation", 6).Error
			case "placement", "erasure":
				col := "placement_epoch"
				if plant == "erasure" {
					col = "erasure_epoch"
				}
				for _, row := range []any{&controlOwner{}, &controlRelease{}} {
					require.NoError(t, e.api.RDB.DB(e.ctx).Model(row).Where("tenant_id = ?", "acme").Update(col, 1).Error)
				}
			case "revision":
				err = db.Model(&controlProjection{}).Update("revision", 4).Error
			case "prepared":
				err = db.Model(&controlOwner{}).Update("state", controljournal.OwnerPrepared).Error
			}
			require.NoError(t, err)
			_, err = activationForTest(e)
			require.ErrorIs(t, err, errControlDeferred)
		})
	}
}

func TestOwnerStageAndReturn(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
	run := func(step controljournal.ReceiptKind) error { return ownerStep(e.api, e.ctx, step, op) }
	require.Error(t, run(ownerCommit))
	require.NoError(t, run(controljournal.ReceiptStaged))
	require.Error(t, run(controljournal.ReceiptReleased))
	later := ownerFixture(e.ctx, 19, 5, control.ModeShadow)
	later.RequestID = "next"
	require.ErrorIs(t, ownerStep(e.api, e.ctx, controljournal.ReceiptStaged, later), errControlDeferred, "a later operation replaced a stage that was never released")
	require.NoError(t, run(ownerCommit))
	require.NoError(t, run(controljournal.ReceiptAck))
	_, err := activationForTest(e)
	require.ErrorIs(t, err, errControlDeferred)
	require.NoError(t, run(controljournal.ReceiptReleased))
	op.Release = ownerRelease(op.ActivationProof, "another issuer")
	require.ErrorIs(t, run(controljournal.ReceiptReleased), errControlDeferred, "a replay with another authorization")
	active, err := activationForTest(e)
	require.NoError(t, err)
	require.False(t, active.Verified)
	op = ownerFixture(e.ctx, 17, 5, control.ModeEnforce)
	require.Error(t, run(controljournal.ReceiptStaged))
	var n int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&controlRelease{}).Count(&n).Error)
	require.EqualValues(t, 2, n)
}

// The owner opens its own transaction. Inside a caller's, its fence would be
// a savepoint's, a REPEATABLE READ snapshot would predate the lock wait, and an
// outer rollback would undo a proof already returned.
func TestOwnerRefusesACallersTransaction(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
	err := e.api.RDB.ReadSnapshot(e.ctx, rdb.SnapshotOptions{}, func(ctx context.Context, _ *gorm.DB) error {
		return ownerStep(e.api, ctx, controljournal.ReceiptStaged, op)
	})
	require.ErrorIs(t, err, errControlDeferred)
	var stages int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&controljournal.ActivationStage{}).Count(&stages).Error)
	require.Zero(t, stages)
	require.NoError(t, ownerStep(e.api, e.ctx, controljournal.ReceiptStaged, op))
}

// The served form of the same steps, as OwnerProcess.Answer calls it.
func TestApplyControlOperation(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
	apply := func(kind controljournal.ReceiptKind, change func(*controljournal.OwnerOperation)) (time.Time, error) {
		r := op
		r.Action = kind
		if kind == controljournal.ReceiptReleased {
			r.Release = ownerRelease(r.ActivationProof, "issuer")
		}
		if change != nil {
			change(&r)
		}
		return ownerqual.Apply(t, e.api, e.ctx, r)
	}
	_, err := apply(controljournal.ReceiptWritersIdle, nil)
	require.ErrorIs(t, err, errControlDeferred, "nothing is staged")
	for name, change := range map[string]func(*controljournal.OwnerOperation){
		"past its deadline": func(r *controljournal.OwnerOperation) {
			r.Deadline = time.Now().UTC().Add(-time.Millisecond).Truncate(time.Microsecond)
		},
		"another tenant": func(r *controljournal.OwnerOperation) { r.TenantId = "other" },
		"another floor":  func(r *controljournal.OwnerOperation) { f := int64(1); r.ErasureEpoch = &f },
		"another group":  func(r *controljournal.OwnerOperation) { r.PlacementGroup++ },
		"another area": func(r *controljournal.OwnerOperation) {
			r.Owner, r.Boot.Area = controljournal.CommandDelivery, controljournal.CommandDelivery
		},
		"malformed": func(r *controljournal.OwnerOperation) { r.Boot.PodUID = "" },
	} {
		_, err := apply(controljournal.ReceiptStaged, change)
		require.ErrorIs(t, err, errControlDeferred, name)
	}
	attributeClaimsEnabled = false
	_, err = apply(controljournal.ReceiptStaged, nil)
	attributeClaimsEnabled = true
	require.ErrorIs(t, err, errControlDeferred, "enforcement is off")
	var stages int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&controljournal.ActivationStage{}).Count(&stages).Error)
	require.Zero(t, stages, "a refusal staged something")

	started := time.Now().Truncate(time.Microsecond)
	_, err = apply(controljournal.ReceiptAck, nil)
	require.ErrorIs(t, err, errControlDeferred, "ACK before STAGED")
	for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
		for range 2 {
			at, err := apply(kind, nil)
			require.NoError(t, err, "%s", kind)
			require.False(t, at.Before(started) || at.After(time.Now()), "%s was observed at %s", kind, at)
			require.Zero(t, at.Nanosecond()%1000)
		}
		if kind == controljournal.ReceiptStaged {
			staged := op
			staged.Action = kind
			_, err = e.api.applyControlOwner(e.ctx, ownerCommit, staged)
			require.ErrorIs(t, err, errControlDeferred, "a step the request does not name")
		}
		// A later round of the same operation finds the same stage.
		op.ProofRound++
		op.CensusHash = bytes.Repeat([]byte{byte(op.ProofRound)}, 32)
		if kind == controljournal.ReceiptAck {
			_, err = activationForTest(e)
			require.ErrorIs(t, err, errControlDeferred, "ACK opened the stage")
		}
	}
	active, err := activationForTest(e)
	require.NoError(t, err)
	require.False(t, active.Verified)
}

// The answer to RELEASED is lost and the operation moves on to another round. Only the
// original release, under its own round, reads the result back.
func TestOwnerLostReleasedAnswer(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 18, 4, control.ModeEnforce)
	released := func(change func(*controljournal.OwnerOperation)) error {
		r := op
		r.Action, r.Release = controljournal.ReceiptReleased, ownerRelease(op.ActivationProof, "issuer")
		if change != nil {
			change(&r)
		}
		_, err := ownerqual.Apply(t, e.api, e.ctx, r)
		return err
	}
	for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptAck} {
		r := op
		r.Action = kind
		_, err := ownerqual.Apply(t, e.api, e.ctx, r)
		require.NoError(t, err)
	}
	require.NoError(t, released(nil))
	require.ErrorIs(t, released(func(r *controljournal.OwnerOperation) {
		r.ProofRound++
		require.False(t, r.Valid(), "the request itself is malformed")
	}), errControlDeferred, "a release under another round")
	require.ErrorIs(t, released(func(r *controljournal.OwnerOperation) {
		r.ProofRound++
		r.Release = ownerRelease(r.ActivationProof, "issuer")
		require.True(t, r.Valid(), "only the stored release can refuse this one")
	}), errControlDeferred, "a second release")
	// It may come to a later process, under a fresh deadline.
	require.NoError(t, released(func(r *controljournal.OwnerOperation) {
		r.Boot.ContainerID, r.Deadline = "restart", r.Deadline.Add(time.Minute)
	}))
	active, err := activationForTest(e)
	require.NoError(t, err)
	require.True(t, active.Verified)
}

// ACK reads the commit back in a second transaction.
func TestOwnerAckReadsTheCommitBack(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
	require.NoError(t, ownerStep(e.api, e.ctx, controljournal.ReceiptStaged, op))
	reads := 0
	require.NoError(t, e.api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:ack_read", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*controlOwner); ok {
			if reads++; reads == 2 {
				require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&controlProjection{}).Where("tenant_id = ?", op.TenantId).Update("revision", 3).Error)
			}
		}
	}))
	op.Action = controljournal.ReceiptAck
	_, err := ownerqual.Apply(t, e.api, e.ctx, op)
	require.ErrorIs(t, err, errControlDeferred)
	require.Equal(t, 2, reads)
}

// A cleanup carries its caller's placement and defers on a stale or unknown
// one exactly as a configuration write does.
func TestCleanupRequiresCurrentPlacement(t *testing.T) {
	e := claimsPost(t)
	run := func(route rdb.EvidencePlacement) error {
		return e.api.RDB.DB(e.ctx).Transaction(func(tx *gorm.DB) error { return markAttributeCleanup(tx, route) })
	}
	require.NoError(t, run(e.api.RDB.EvidencePlacementOf(e.ctx)))
	for name, route := range map[string]rdb.EvidencePlacement{
		"moved":   {Known: true, Generation: 1},
		"group":   {Known: true, Group: 1},
		"unknown": {},
	} {
		require.ErrorIs(t, run(route), errControlDeferred, name)
	}
}

type holderAnswer struct {
	standingAnswer
	allowed bool
	failure error
}

func (a *holderAnswer) ControlHoldAccess(context.Context, string, []string) (bool, error) {
	return a.allowed, a.failure
}

func TestOwnerHolderLossSweep(t *testing.T) {
	e := claimsPost(t)
	claim, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
	answer := &holderAnswer{failure: errControlDeferred}
	e.api.PrincipalStanding = answer
	require.Error(t, e.api.SweepAllExpiredControlClaims(t.Context()))
	answer.failure = nil
	answer.allowed = true
	require.NoError(t, e.api.SweepAllExpiredControlClaims(t.Context()))
	current, err := e.api.ControlClaimByToken(e.ctx, claim.Token)
	require.NoError(t, err)
	require.Equal(t, claim.HolderRef, current.HolderRef)
	answer.allowed = false
	require.NoError(t, e.api.SweepAllExpiredControlClaims(t.Context()))
	current, err = e.api.ControlClaimByToken(e.ctx, claim.Token)
	require.NoError(t, err)
	require.Equal(t, "tenant:acme", current.HolderRef)
	require.Equal(t, claim.AcquiredGeneration, current.AcquiredGeneration)
	require.True(t, claim.LeaseUntil.Equal(current.LeaseUntil))
}

// holderAnswers answers per principal and counts the calls made.
type holderAnswers struct {
	standingAnswer
	allowed map[string]bool
	failing map[string]error
	calls   map[string]int
}

func (a *holderAnswers) ControlHoldAccess(_ context.Context, principal string, _ []string) (bool, error) {
	a.calls[principal]++
	return a.allowed[principal], a.failing[principal]
}

// A malformed holder and a failed answer, both earlier in id order, must not
// shield a revoked principal's holds after them, and one holder is asked once.
func TestOwnerHolderSweepSurvivesABadHold(t *testing.T) {
	e := claimsPost(t)
	placed, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
	db := e.api.RDB.DB(e.ctx)
	var row ControlClaim
	require.NoError(t, db.Where("token = ?", placed.Token).Take(&row).Error)
	revoked := row.HolderRef
	clone := func(token, holder string) {
		c := row
		c.ID, c.Token, c.HolderRef = 0, token, holder
		require.NoError(t, db.Create(&c).Error)
	}
	// id order: malformed, failing, revoked, revoked again.
	require.NoError(t, db.Model(&ControlClaim{}).Where("token = ?", placed.Token).Update("holder_ref", "device:no-principal").Error)
	clone("failing-hold", control.WriterPrincipalPrefix+"unreachable")
	clone("revoked-1", revoked)
	clone("revoked-2", revoked)
	principal, _ := strings.CutPrefix(revoked, control.WriterPrincipalPrefix)
	answers := &holderAnswers{allowed: map[string]bool{}, calls: map[string]int{},
		failing: map[string]error{"unreachable": errors.New("standing unavailable")}}
	e.api.PrincipalStanding = answers

	require.Error(t, e.api.SweepAllExpiredControlClaims(t.Context()), "the bad holds still fail the tenant's pass")
	for _, token := range []string{"revoked-1", "revoked-2"} {
		current, err := e.api.ControlClaimByToken(e.ctx, token)
		require.NoError(t, err)
		require.Equal(t, "tenant:acme", current.HolderRef, token)
	}
	for token, holder := range map[string]string{placed.Token: "device:no-principal", "failing-hold": control.WriterPrincipalPrefix + "unreachable"} {
		current, err := e.api.ControlClaimByToken(e.ctx, token)
		require.NoError(t, err)
		require.Equal(t, holder, current.HolderRef, token)
	}
	require.Equal(t, map[string]int{"unreachable": 1, principal: 1}, answers.calls)
}

// A protocol-1 reservation made before activation must consult the current
// policy at posting. A return to SHADOW reopens the legacy line, with audit.
func TestOwnerReturnToShadowDoesNotRefuseAHeldDevice(t *testing.T) {
	e := postFixture(t, "old", false)
	claimsWriter(t, e)
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
	active, err := e.api.ControlEnforced(e.ctx)
	require.NoError(t, err)
	require.True(t, active)
	activateFixture(t, e.api, e.ctx, 18, 4, control.ModeShadow)
	active, err = e.api.ControlEnforced(e.ctx)
	require.NoError(t, err)
	require.False(t, active)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	_, found := attrOf(t, e)
	require.True(t, found)
}

// A writer from the previous release does not take the stage interlock: during a rolling upgrade
// it can copy user-management's committed SHADOW return into the projection before this owner
// commits. The stage still fences every write, so the owner finishes the return instead of
// refusing COMMIT on every retry. Anything else ahead of the stage still refuses.
func TestOwnerCommitsAReturnAnOldWriterAlreadyCopied(t *testing.T) {
	for _, plant := range []string{"copied", "enforce", "ahead"} {
		t.Run(plant, func(t *testing.T) {
			e := claimsPost(t)
			op := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
			require.NoError(t, ownerStep(e.api, e.ctx, controljournal.ReceiptStaged, op))
			copied := map[string]any{"effective": control.ModeShadow, "requested": control.ModeShadow, "revision": 4, "activation_epoch": nil}
			switch plant {
			case "enforce":
				copied = map[string]any{"revision": 4}
			case "ahead":
				copied["revision"] = 5
			}
			require.NoError(t, e.api.RDB.DB(e.ctx).Model(&controlProjection{}).Where("tenant_id = ?", "acme").Updates(copied).Error)
			err := ownerStep(e.api, e.ctx, ownerCommit, op)
			if plant != "copied" {
				require.ErrorIs(t, err, errControlDeferred)
				return
			}
			require.NoError(t, err)
			require.NoError(t, ownerStep(e.api, e.ctx, ownerCommit, op), "a retry")
			require.NoError(t, ownerStep(e.api, e.ctx, controljournal.ReceiptAck, op))
			require.NoError(t, ownerStep(e.api, e.ctx, controljournal.ReceiptReleased, op))
			active, err := activationForTest(e)
			require.NoError(t, err)
			require.False(t, active.Verified)
		})
	}
}
