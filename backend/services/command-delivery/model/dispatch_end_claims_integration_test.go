// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestEndDispatchesPG(t *testing.T) {
	expiry := time.Now().Add(time.Hour)
	f, sys, requests := pgDispatchFixtureSeeded(t, "dcenddispatch", func(f *dispatchFixture) {
		require.NoError(t, f.db.Model(&Command{}).Where("token = ?", "unknown").UpdateColumn("expires_at", expiry).Error)
	}, "unknown", "reserved", "begun", "peer")
	var sends []h.Envelope[h.Send]
	for i, req := range requests {
		f.request = req
		f.request.Certificate.Producer.PodUID = "pod"
		f.request.Certificate.Producer.KeyID = "key"
		f.request.Certificate.Producer.Release = "before"
		if i == 3 {
			f.request.Certificate.Producer.BootID = "restart"
		}
		send := f.reserve(t)
		sends = append(sends, send)
		if i == 0 || i == 2 {
			right, err := f.BeginSend(f.ctx, send)
			require.NoError(t, err)
			if i == 0 {
				require.NoError(t, right.Consume(func(time.Time) error { return nil }))
			}
		}
	}
	send := sends[0]
	a := send.Body.Attempts[0]
	b := a.Request.Binding
	proof := stoppedBoot{holder: a.Holder, digest: h.Digest{7}}
	proof.holder.Release = "renewed"
	end := func(t *testing.T) {
		t.Helper()
		more, err := f.endDispatches(f.ctx, b, proof)
		require.NoError(t, err)
		require.False(t, more)
	}
	read := func() h.Status {
		out, err := f.GetDispatchAttempt(f.ctx, h.Envelope[h.Binding]{Certificate: send.Certificate, Body: b})
		require.NoError(t, err)
		return out.Body
	}
	_, err := f.endDispatches(f.ctx, b, stoppedBoot{})
	require.ErrorIs(t, err, errControlDeferred)
	_, err = f.endDispatches(f.ctx, b, stoppedBoot{holder: a.Holder})
	require.ErrorIs(t, err, errControlDeferred)
	require.Equal(t, h.Unknown, read().State)
	require.NoError(t, sys.Exec("TRUNCATE command_shadow_boots CASCADE").Error)
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: a.Holder.BootID, PodUID: a.Holder.PodUID}, NodeName: "node", ProcessKeyID: a.Holder.BootID, StartedAt: time.Now()}).Error)
	for field, change := range map[string]func(*h.Producer){
		"PodUID":   func(p *h.Producer) { p.PodUID = "other" },
		"KeyID":    func(p *h.Producer) { p.KeyID = "other" },
		"Workload": func(p *h.Producer) { p.Workload = shadowBrokerWorkload },
	} {
		t.Run(field, func(t *testing.T) {
			wrong := proof
			change(&wrong.holder)
			_, err := f.endDispatches(f.ctx, b, wrong)
			require.NoError(t, err)
			require.Equal(t, h.Unknown, read().State)
		})
	}

	// A receipt conflict must roll back the whole batch, including repairs.
	last := sends[2].Body.Attempts[0].Request.Binding
	require.NoError(t, saveReceipt(f.db, last, string(h.HolderStopped), a.Holder, h.NotSent, proof.digest))
	_, err = f.endDispatches(f.ctx, b, proof)
	require.Error(t, err)
	require.Equal(t, h.Unknown, read().State)
	require.NoError(t, requestAt(f.db, last).Where("phase = ?", string(h.HolderStopped)).Delete(&handoffReceipt{}).Error)
	end(t)
	receipt, err := receiptAt(f.db, b, string(h.HolderStopped))
	require.NoError(t, err)
	require.Equal(t, a.Holder, receipt.Producer)
	got := read()
	require.Equal(t, h.HandedOff, got.State)
	require.True(t, got.Valid())
	require.False(t, got.MayFollow())
	require.Equal(t, h.Disposition{Kind: h.HolderStopped, DecisionHash: proof.digest}, got.Disposition)
	for _, other := range sends[1:3] {
		r, err := storedAttempt(f.db, other.Body.Attempts[0].Request.Binding)
		require.NoError(t, err)
		require.Equal(t, h.NotSent, r.State)
		require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, r.CommandID).Status)
	}
	peer, err := storedAttempt(f.db, sends[3].Body.Attempts[0].Request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.Reserved, peer.State)

	t.Run("replay", func(t *testing.T) {
		end(t)
		_, err := f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
			Attempt: a, SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}})
		require.Error(t, err)
		require.Equal(t, got, read())
	})
	t.Run("predecessor", func(t *testing.T) {
		f.request = requests[0]
		f.request.Body.PreviousNonce = a.WinningNonce
		f.request.Body.Binding.RequestID = uuid.NewString()
		f.at(h.LwM2M, h.SiteLwM2MLive)
		_, err := f.ReserveDispatch(f.ctx, f.request)
		require.ErrorIs(t, err, errControlDeferred)
	})
	t.Run("requeue", func(t *testing.T) {
		_, won, err := f.API.ReleaseClaim(f.ctx, a.CommandID, a.WinningNonce)
		require.NoError(t, err)
		require.False(t, won)
		require.Equal(t, CommandSent.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
	})
	_, _, err = f.API.ExpireStale(f.ctx, expiry.Add(time.Second))
	require.NoError(t, err)
	cmd := loadOrFail(t, f.API, f.ctx, a.CommandID)
	require.Equal(t, CommandTimeout.String(), cmd.Status)
	require.Equal(t, OutcomeUnknown.String(), cmd.Outcome.String)
}

func TestEndDrainPG(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcenddrain", "held")
	f.request = requests[0]
	f.request.Certificate.Producer.PodUID = "pod"
	f.request.Certificate.Producer.KeyID = "key"
	// Even an empty batch must refuse a missing proof before declaring completion.
	_, err := f.endDispatches(f.ctx, f.seal.Body.Binding, stoppedBoot{holder: f.request.Certificate.Producer})
	require.ErrorIs(t, err, errControlDeferred)
	send := f.reserve(t)
	_, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	_, err = f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, ErrDrainPending)
	lock := sys.Begin()
	defer lock.Rollback()
	require.NoError(t, lock.Exec("SELECT 1 FROM command_dispatch_gates FOR UPDATE").Error)
	done := make(chan error, 1)
	go func() {
		_, err := f.endDispatches(f.ctx, f.seal.Body.Binding, stoppedBoot{holder: send.Certificate.Producer, digest: h.Digest{1}})
		done <- err
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, lock.Rollback().Error)
	require.NoError(t, <-done)
	_, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
}
