// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
)

// The continuity statement covers the proof and the floors. The action and the deadline are
// covered only by the signature on the request, so changing one after the request was opened
// must stop it before the store is written.
func TestApplyControlOperationRequiresAuthenticatedOperation(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
	o := ownerqual.New(t, op.Boot)
	bound := o.Bind(t, e.ctx, &op)
	answer := func(kind controljournal.ReceiptKind, change func(*controljournal.OwnerOperation)) error {
		r := op
		r.Action = kind
		raw, err := r.Encode()
		require.NoError(t, err)
		_, err = o.Answer(o.Sign(t, controljournal.PurposeActivationBinding, raw), func(opened controljournal.OwnerOperation) (time.Time, error) {
			change(&opened)
			require.True(t, opened.Valid() && opened.CheckContinuity(bound))
			return e.api.ApplyControlOperation(bound, opened)
		})
		return err
	}
	require.ErrorIs(t, answer(controljournal.ReceiptWritersIdle, func(r *controljournal.OwnerOperation) {
		r.Action = controljournal.ReceiptStaged
	}), errControlDeferred, "signed WRITERS_IDLE must not authorize STAGED")
	require.ErrorIs(t, answer(controljournal.ReceiptStaged, func(r *controljournal.OwnerOperation) {
		r.Deadline = r.Deadline.Add(time.Second)
	}), errControlDeferred, "a later deadline must not be accepted")
	var stages int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&controljournal.ActivationStage{}).Count(&stages).Error)
	require.Zero(t, stages)
	require.NoError(t, answer(controljournal.ReceiptStaged, func(*controljournal.OwnerOperation) {}))
}

// A request may be opened in time and reach the store late. The store refuses it by its own clock.
func TestApplyControlOperationRefusesAnOpenedOperationPastItsDeadline(t *testing.T) {
	e := claimsPost(t)
	op := ownerFixture(e.ctx, 18, 4, control.ModeShadow)
	op.Action = controljournal.ReceiptStaged
	op.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(500 * time.Millisecond)
	o := ownerqual.New(t, op.Boot)
	bound := o.Bind(t, e.ctx, &op)
	opened := o.Open(t, op)
	<-time.After(time.Until(op.Deadline))
	require.True(t, opened.Authenticated() && opened.CheckContinuity(bound))
	_, err := e.api.ApplyControlOperation(bound, opened)
	require.ErrorIs(t, err, errControlDeferred)
	var stages int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&controljournal.ActivationStage{}).Count(&stages).Error)
	require.Zero(t, stages)
}
