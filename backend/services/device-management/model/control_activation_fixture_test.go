// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"bytes"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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
	releaseForTest(t, e.api, e.ctx, op)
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
