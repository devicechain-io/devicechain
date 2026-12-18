// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func ownerFixture(ctx context.Context, epoch, revision int64, target control.Mode) verifyOwnerOperation {
	tenant, _ := core.TenantFromContext(ctx)
	erasure := int64(0)
	b := controljournal.ActivationBinding{TenantId: tenant, Incarnation: 5, ErasureEpoch: &erasure, Epoch: epoch, Revision: revision, RequestID: fmt.Sprint("request-", epoch), Target: target}
	return func(_ context.Context, step controljournal.ReceiptKind, env []byte) (controljournal.ActivationProof, []byte, error) {
		if string(env) != string(step) {
			return controljournal.ActivationProof{}, nil, errControlDeferred
		}
		return controljournal.ActivationProof{ActivationBinding: b, ProofRound: 1, CensusHash: make([]byte, 32)}, []byte(b.RequestID), nil
	}
}
func activateFixture(t *testing.T, api *Api, ctx context.Context, epoch, revision int64, target control.Mode) {
	t.Helper()
	verify := ownerFixture(ctx, epoch, revision, target)
	for _, step := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle, ownerCommit, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
		for range 2 {
			_, err := api.applyControlOwner(ctx, step, []byte(step), verify)
			require.NoError(t, err, "%s", step)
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
	verify := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
	run := func(step controljournal.ReceiptKind) error {
		_, err := e.api.applyControlOwner(e.ctx, step, []byte(step), verify)
		return err
	}
	require.Error(t, run(ownerCommit))
	require.NoError(t, run(controljournal.ReceiptStaged))
	require.Error(t, run(controljournal.ReceiptReleased))
	require.NoError(t, run(ownerCommit))
	require.NoError(t, run(controljournal.ReceiptAck))
	_, err := e.api.applyControlOwner(e.ctx, controljournal.ReceiptReleased, []byte("bad"), verify)
	require.Error(t, err)
	_, err = activationForTest(e)
	require.ErrorIs(t, err, errControlDeferred)
	require.NoError(t, run(controljournal.ReceiptReleased))
	active, err := activationForTest(e)
	require.NoError(t, err)
	require.False(t, active.Verified)
	verify = ownerFixture(e.ctx, 17, 5, control.ModeEnforce)
	require.Error(t, run(controljournal.ReceiptStaged))
	var n int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&controlRelease{}).Count(&n).Error)
	require.EqualValues(t, 2, n)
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
