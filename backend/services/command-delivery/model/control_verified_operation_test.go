// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
)

// The continuity statement covers the proof and the floors. The action, deadline and cleared
// boots are covered only by the signature on the request, so changing one after the request was
// opened must stop it before the store is read or written.
func TestApplyControlOperationRequiresAuthenticatedOperation(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	o := ownerqual.New(t, op.Boot)
	api.PlacementMirror = o.Mirror
	bound := o.Bind(t, ctx, &op)
	answer := func(kind controljournal.ReceiptKind, apply func(controljournal.OwnerOperation) (time.Time, error)) error {
		r := op
		r.Action = kind
		raw, err := r.Encode()
		require.NoError(t, err)
		_, err = o.Answer(o.Sign(t, controljournal.PurposeActivationBinding, raw), apply)
		return err
	}
	served := func(opened controljournal.OwnerOperation) (time.Time, error) {
		return api.ApplyControlOperation(bound, opened)
	}

	err := answer(controljournal.ReceiptWritersIdle, func(opened controljournal.OwnerOperation) (time.Time, error) {
		opened.Action = controljournal.ReceiptStaged
		require.True(t, opened.Valid() && opened.CheckContinuity(bound))
		return served(opened)
	})
	require.ErrorIs(t, err, errControlDeferred, "signed WRITERS_IDLE must not authorize STAGED")
	var stages int64
	require.NoError(t, api.RDB.DB(ctx).Model(&controljournal.ActivationStage{}).Count(&stages).Error)
	require.Zero(t, stages)

	require.NoError(t, answer(controljournal.ReceiptStaged, served))
	require.NoError(t, answer(controljournal.ReceiptWritersIdle, func(opened controljournal.OwnerOperation) (time.Time, error) {
		changed := opened
		changed.Deadline = changed.Deadline.Add(time.Second)
		require.True(t, changed.Valid() && changed.CheckContinuity(bound))
		boots, err := api.RegisteredShadowBoots(bound, changed)
		require.ErrorIs(t, err, errControlDeferred, "altered deadline must not authorize inventory")
		require.Nil(t, boots)
		_, err = api.RegisteredShadowBoots(bound, opened)
		require.NoError(t, err)
		return served(opened)
	}))
	require.NoError(t, answer(controljournal.ReceiptGrantsClear, func(opened controljournal.OwnerOperation) (time.Time, error) {
		changed := opened
		changed.ClearedBoots = []string{"never-verified"}
		require.True(t, changed.Valid() && changed.CheckContinuity(bound))
		_, err := served(changed)
		require.ErrorIs(t, err, errControlDeferred, "added cleared boots must not authorize clearance")
		return served(opened)
	}))
}

// A request may be opened in time and reach the store late. The store refuses it by its own clock.
func TestApplyControlOperationRefusesAnOpenedOperationPastItsDeadline(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action = controljournal.ReceiptStaged
	op.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(2 * time.Second) // Open has to get in first.
	o := ownerqual.New(t, op.Boot)
	bound := o.Bind(t, ctx, &op)
	opened := o.Open(t, op)
	<-time.After(time.Until(op.Deadline))
	require.True(t, opened.Authenticated() && opened.CheckContinuity(bound))
	_, err := api.ApplyControlOperation(bound, opened)
	require.ErrorIs(t, err, errControlDeferred)
	var stages int64
	require.NoError(t, api.RDB.DB(ctx).Model(&controljournal.ActivationStage{}).Count(&stages).Error)
	require.Zero(t, stages)
}

func TestRegisteredAnswerBindsExactInventory(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	a, o := registerQualifiedBoot(t, api, "a", "v2")
	b := registerTestBoot(t, NewApi(api.RDB), "b", "v2")
	api.PlacementMirror = o.Mirror
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	bound := o.Bind(t, ctx, &op)
	op.Action = controljournal.ReceiptStaged
	_, err := api.ApplyControlOperation(bound, o.Open(t, op))
	require.NoError(t, err)
	op.Action = controljournal.ReceiptWritersIdle
	raw, err := op.Encode()
	require.NoError(t, err)
	request := o.Sign(t, controljournal.PurposeActivationBinding, raw)
	answer, err := api.AnswerRegistered(t.Context(), o.OwnerProcess, request)
	require.NoError(t, err)
	verify := func(answer []byte) ([]controljournal.ShadowBoot, error) {
		return op.VerifyRegistered(request, answer, controljournal.CollectorKeys{Live: o.Live}, time.Now())
	}
	boots, err := verify(answer)
	require.NoError(t, err)
	require.ElementsMatch(t, []controljournal.ShadowBoot{a, b}, boots)
	full, _ := json.Marshal(boots)
	for _, list := range [][]controljournal.ShadowBoot{boots[:1], {boots[0], boots[0]}, {boots[1], boots[0]}} {
		altered, _ := json.Marshal(list)
		damaged := bytes.Replace(answer, full, altered, 1)
		require.NotEqual(t, answer, damaged)
		_, err = verify(damaged)
		require.Error(t, err, "valid receipt accepted altered publisher membership")
	}
	op.Deadline = op.Deadline.Add(time.Second)
	_, err = verify(answer)
	require.Error(t, err)
}
