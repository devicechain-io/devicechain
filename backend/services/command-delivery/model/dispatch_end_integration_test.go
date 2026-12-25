// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEndShadowPG(t *testing.T) {
	api := newPostgresApiOn(t, "dcendshadow")
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec("TRUNCATE command_dispatch_reservations, control_handoff_receipts, command_shadow_boots CASCADE").Error)
	ctx := core.WithTenant(t.Context(), "acme")
	boot := cj.ShadowBoot{BootID: uuid.NewString(), PodName: "cd", PodUID: "pod"}
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: boot, NodeName: "node", ProcessKeyID: boot.BootID, StartedAt: time.Now()}).Error)
	s := shadowDispatch{api, boot}
	var b h.Binding
	var holder h.Producer
	var later h.Binding
	for _, tenant := range []string{"acme", "other"} {
		c := core.WithTenant(t.Context(), tenant)
		cmd := pgCommand(t, api, c, "shadow", "pump", CommandSent, time.Time{}, time.Time{}, "")
		nonce := uuid.NewString()
		require.NoError(t, s.record(api.RDB.DB(c), cmd, nonce))
		var r dispatchReservation
		require.NoError(t, sys.Where("request_id = ?", nonce).Take(&r).Error)
		if tenant == "acme" {
			holder = r.Attempt.Holder
			b.Activation.Tenant, b.Incarnation, b.RequestID, b.GateSequence = tenant, r.Incarnation, nonce, r.Sequence
			later = b
			later.Incarnation++
			r.Incarnation = later.Incarnation
			r.RequestID = uuid.NewString()
			r.ReservationID = uuid.NewString()
			r.CommandID += 100000
			require.NoError(t, api.RDB.DB(c).Create(&r).Error)
		}
	}
	// SHADOW has no admission cap. Drop the first reply and resume by state.
	for range h.MaxPerTenant {
		cmd := pgCommand(t, api, ctx, uuid.NewString(), "pump", CommandSent, time.Time{}, time.Time{}, "")
		require.NoError(t, s.record(api.RDB.DB(ctx), cmd, uuid.NewString()))
	}
	// A SHADOW attempt already marked UNKNOWN has the same ending.
	require.NoError(t, sys.Model(&dispatchReservation{}).Where("command_id = (SELECT max(command_id) FROM command_dispatch_reservations)").Update("state", h.Unknown).Error)
	store := DispatchStore{API: api}
	proof := stoppedBoot{holder: holder, digest: h.Digest{1}}
	_, err := store.endDispatches(core.WithTenant(t.Context(), "other"), b, proof)
	require.ErrorIs(t, err, errControlDeferred)
	more, err := store.endDispatches(ctx, b, proof)
	require.NoError(t, err)
	require.True(t, more)
	var pending int64
	require.NoError(t, unresolved(api.RDB.DB(ctx), "acme").Count(&pending).Error)
	require.EqualValues(t, 2, pending)
	more, err = store.endDispatches(ctx, b, proof)
	require.NoError(t, err)
	require.False(t, more)
	require.NoError(t, sys.Model(&dispatchReservation{}).Where("state = ?", h.HandedOff).Count(&pending).Error)
	require.EqualValues(t, h.MaxPerTenant+1, pending)
	require.NoError(t, unresolved(api.RDB.DB(ctx), "acme").Where("incarnation = ?", later.Incarnation).Count(&pending).Error)
	require.EqualValues(t, 1, pending)
	var row dispatchReservation
	require.NoError(t, requestAt(sys, b).Take(&row).Error)
	require.Equal(t, h.HandedOff, row.State)
	late := context.WithValue(ctx, shadowDispatchKey{}, s)
	open, err := SettleShadowPublish(late, row.CommandID, row.WinningNonce, errControlDeferred, true)
	require.Error(t, err)
	require.True(t, open)
	status, err := attemptStatus(sys, row)
	require.NoError(t, err)
	require.Equal(t, h.HolderStopped, status.Disposition.Kind)
	require.False(t, status.MayFollow())
	var peer dispatchReservation
	require.NoError(t, sys.Where("tenant_id = ?", "other").Take(&peer).Error)
	require.Equal(t, h.InFlight, peer.State)
}

func TestFinishRestartPG(t *testing.T) {
	api := newPostgresApiOn(t, "dcfinishrestart")
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec("TRUNCATE command_dispatch_reservations, control_handoff_receipts, command_shadow_boots CASCADE").Error)
	boot := cj.ShadowBoot{BootID: uuid.NewString(), PodUID: "pod", PodName: "cd"}
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: boot, NodeName: "node", ProcessKeyID: boot.BootID, StartedAt: time.Now()}).Error)
	api.shadow.boot = boot
	api.Dispatch = &DispatchStore{API: api}
	for _, tenant := range []string{"acme", "other"} {
		ctx := core.WithTenant(t.Context(), tenant)
		api.shadow.count(tenant)
		n := 1
		if tenant == "acme" {
			n += 3 * h.MaxPerTenant
		}
		for range n {
			cmd := pgCommand(t, api, ctx, uuid.NewString(), "pump", CommandSent, time.Time{}, time.Time{}, "")
			require.NoError(t, (shadowDispatch{api, boot}).record(api.RDB.DB(ctx), cmd, uuid.NewString()))
		}
	}
	var after string
	require.NoError(t, api.finishShard(t.Context(), 0, api.RDB.Database, &after))
	var pending int64
	require.NoError(t, unresolved(api.RDB.DB(core.WithTenant(t.Context(), "acme")), "acme").Count(&pending).Error)
	require.EqualValues(t, 2*h.MaxPerTenant+1, pending, "live turn must be bounded")
	// Interrupt shutdown after a committed batch. Start over with only the durable rows.
	pages := 0
	require.NoError(t, sys.Callback().Query().Before("gorm:query").Register("test:interrupt", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]string); ok && tx.Statement.Table == "command_dispatch_reservations" {
			pages++
			if pages == 2 {
				tx.AddError(context.Canceled)
			}
		}
	}))
	require.ErrorIs(t, api.stopShadowSends(t.Context(), true), context.Canceled)
	require.NoError(t, sys.Callback().Query().Remove("test:interrupt"))
	require.NoError(t, sys.Take(&shadowBoot{}).Error)
	require.NoError(t, unresolved(api.RDB.DB(core.WithTenant(t.Context(), "acme")), "acme").Count(&pending).Error)
	require.EqualValues(t, h.MaxPerTenant+1, pending)

	require.NoError(t, api.stopShadowSends(t.Context(), true))
	require.NoError(t, sys.Model(&dispatchReservation{}).Where("state = ?", h.HandedOff).Count(&pending).Error)
	require.EqualValues(t, 3*h.MaxPerTenant+2, pending)
}

// checkFinishOwn runs under claimsfixture on the enforcing build and under
// claims_dormant on the switched-off one.
func checkFinishOwn(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcfinishown", "first", "late")
	api := f.API
	api.Dispatch = f.DispatchStore
	s := api.shadow
	s.boot = cj.ShadowBoot{BootID: "holder", PodUID: "pod"}
	s.keyID = "key"
	require.NoError(t, sys.Exec("TRUNCATE command_shadow_boots CASCADE").Error)
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: s.boot, NodeName: "node", ProcessKeyID: s.boot.BootID, StartedAt: time.Now()}).Error)
	reserve := func(i int) {
		f.request = requests[i]
		f.request.Certificate.Producer.PodUID = "pod"
		f.request.Certificate.Producer.KeyID = "key"
		f.request.Certificate.Producer.Release = "old"
		f.reserve(t)
	}
	state := func(i int) h.AttemptState {
		r, err := storedAttempt(f.db, requests[i].Body.Binding)
		require.NoError(t, err)
		return r.State
	}
	ctx, leave, err := api.enterShadowSend(f.ctx, true)
	require.NoError(t, err)
	reserve(0)
	t.Run("open", func(t *testing.T) {
		require.Error(t, api.finishTenant(f.ctx, "acme"))
		require.Equal(t, h.Reserved, state(0))
	})
	ShadowPublishFailed(ctx, messaging.PublishBarrier{})
	leave()
	t.Run("barrier", func(t *testing.T) {
		require.Error(t, api.finishTenant(f.ctx, "acme"))
		require.Equal(t, h.Reserved, state(0))
	})
	// Simulate a clean connection in the remaining schedules.
	s.count("acme").pending = nil
	t.Run("off", func(t *testing.T) {
		if control.Enforced {
			return // The switched-off build's subject: TestFinishOwnDormantPG.
		}
		var after string
		api.finishTurn(t.Context(), 0, &after)
		require.Equal(t, h.Reserved, state(0))
	})
	r, err := storedAttempt(f.db, requests[0].Body.Binding)
	require.NoError(t, err)
	proof, err := s.ownDrain(f.ctx, []dispatchReservation{r})
	require.NoError(t, err)
	require.NotZero(t, proof.digest)
	r.Attempt.Holder.Release = "new"
	renewed, err := s.ownDrain(f.ctx, []dispatchReservation{r})
	require.NoError(t, err)
	require.Equal(t, proof.digest, renewed.digest)
	r.ReservationID = uuid.NewString()
	other, err := s.ownDrain(f.ctx, []dispatchReservation{r})
	require.NoError(t, err)
	require.NotEqual(t, proof.digest, other.digest)

	var started bool
	require.NoError(t, f.db.Callback().Query().After("gorm:query").Register("test:late_send", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]dispatchReservation); !ok || started {
			return
		}
		started = true
		_, exit, err := api.enterShadowSend(f.ctx, true)
		require.NoError(t, err)
		defer exit()
		reserve(1)
	}))
	t.Cleanup(func() { require.NoError(t, f.db.Callback().Query().Remove("test:late_send")) })
	require.NoError(t, api.finishTenant(f.ctx, "acme"))
	require.True(t, started)
	require.Equal(t, h.NotSent, state(0))
	require.Equal(t, h.Reserved, state(1), "new reservation spent by an earlier proof")
	api.Dispatch = nil
	require.Error(t, api.stopShadowSends(t.Context(), true))
	var boot shadowBoot
	require.NoError(t, sys.Take(&boot).Error, "RESERVED still pins the boot")
	api.Dispatch = f.DispatchStore
	require.NoError(t, api.stopShadowSends(t.Context(), true))
	require.Equal(t, h.NotSent, state(1))
	require.ErrorIs(t, sys.Take(&shadowBoot{}).Error, gorm.ErrRecordNotFound)
}
