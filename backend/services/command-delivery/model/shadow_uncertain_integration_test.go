// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func shadowUncertainApi(t *testing.T, database string) (*Api, *gorm.DB) {
	t.Helper()
	api := newPostgresApiOn(t, database)
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec("TRUNCATE command_dispatch_reservations, control_handoff_receipts, command_shadow_boots CASCADE").Error)
	boot := cj.ShadowBoot{BootID: uuid.NewString(), PodUID: "pod", PodName: "cd"}
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: boot, NodeName: "node", ProcessKeyID: boot.BootID, StartedAt: time.Now()}).Error)
	api.shadow.boot = boot
	api.Dispatch = &DispatchStore{API: api}
	return api, sys
}

// An uncertain SHADOW publish is sent again, and the first nonce's answer cannot
// settle the second send. The publish barrier still pins the boot.
func TestShadowUncertainPublishIsSentAgainPG(t *testing.T) {
	api, sys := shadowUncertainApi(t, "dcshadowresend")
	ctx := core.WithTenant(t.Context(), "acme")
	cmd := pgCommand(t, api, ctx, uuid.NewString(), "pump", CommandQueued, time.Time{}, time.Time{}, "")
	send := func() (context.Context, string) {
		claim, leave, err := api.enterShadowSend(ctx, true)
		require.NoError(t, err)
		t.Cleanup(leave)
		nonce, won, err := api.MarkSent(claim, cmd.ID)
		require.NoError(t, err)
		require.True(t, won)
		open, err := SettleShadowPublish(claim, cmd.ID, nonce, context.DeadlineExceeded, false)
		require.NoError(t, err)
		require.False(t, open)
		ShadowPublishFailed(claim, messaging.PublishBarrier{})
		leave()
		return claim, nonce
	}
	_, first := send()
	status, moved, err := api.ReleaseClaim(ctx, cmd.ID, first)
	require.NoError(t, err)
	require.True(t, moved)
	require.Equal(t, CommandQueued, status)
	var row Command
	require.NoError(t, api.RDB.DB(ctx).Take(&row, cmd.ID).Error)
	require.EqualValues(t, 1, row.DispatchFailures)

	claim, leave, err := api.enterShadowSend(ctx, true)
	require.NoError(t, err)
	second, won, err := api.MarkSent(claim, cmd.ID)
	require.NoError(t, err)
	require.True(t, won, "the uncertain first attempt still holds the command")
	require.NotEqual(t, first, second)
	_, err = api.MarkResponse(ctx, cmd.Token, "pump", first, true, ReachAnswered, nil, nil)
	require.Error(t, err, "an answer to the first send")
	assertStatus(t, api, ctx, cmd.Token, CommandSent)
	open, err := SettleShadowPublish(claim, cmd.ID, second, nil, true)
	require.NoError(t, err)
	require.False(t, open)
	leave()
	_, err = api.MarkResponse(ctx, cmd.Token, "pump", second, true, ReachAnswered, nil, nil)
	require.NoError(t, err)
	assertStatus(t, api, ctx, cmd.Token, CommandSuccessful)

	// Nothing is unresolved, yet the first message may still be on its way.
	var pending int64
	require.NoError(t, unresolved(api.RDB.DB(ctx), "acme").Count(&pending).Error)
	require.Zero(t, pending)
	require.ErrorContains(t, api.shadowClear(ctx, nil), "unresolved SHADOW")
	require.ErrorContains(t, api.stopShadowSends(t.Context(), true), "cannot confirm that publish")
	require.NoError(t, sys.Take(&shadowBoot{}).Error, "the barrier no longer pins the boot")
}

// A barrier one tenant can never clear keeps the row, and only that.
func TestShadowUnprovenTenantDoesNotHoldAnotherPG(t *testing.T) {
	api, sys := shadowUncertainApi(t, "dcshadowisolate")
	acme, leave, err := api.enterShadowSend(core.WithTenant(t.Context(), "acme"), true)
	require.NoError(t, err)
	ShadowPublishFailed(acme, messaging.PublishBarrier{})
	leave()
	other := core.WithTenant(t.Context(), "other")
	_, leave, err = api.enterShadowSend(other, true)
	require.NoError(t, err)
	cmd := pgCommand(t, api, other, uuid.NewString(), "pump", CommandSent, time.Time{}, time.Time{}, "")
	require.NoError(t, (shadowDispatch{api, api.shadow.boot}).record(api.RDB.DB(other), cmd, uuid.NewString()))
	leave()
	require.ErrorContains(t, api.stopShadowSends(t.Context(), true), "cannot confirm that publish")
	var pending int64
	require.NoError(t, unresolved(api.RDB.DB(other), "other").Count(&pending).Error)
	require.Zero(t, pending)
	require.NoError(t, sys.Take(&shadowBoot{}).Error)
}

// The same uncertain answer under ENFORCE stays unknown and is not re-sent, and
// the SHADOW settlement cannot touch it.
func TestEnforcedUncertainPublishIsNotSentAgainPG(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcshadowenforced", "unsure")
	f.request = requests[0]
	request := f.request.Body
	p, _, _, _ := brokerBoot(t, f, request.Binding)
	client, err := cmddownlink.NewReservationClient(f.DispatchStore, p, BrokerSettlementOutbox{Store: f.DispatchStore})
	require.NoError(t, err)
	reserved, err := client.Reserve(f.ctx, request)
	require.NoError(t, err)
	a := reserved.Attempt()
	require.Error(t, reserved.Send(f.ctx, h.Digest{1}, func(time.Time) (h.Outcome, h.Digest, error) {
		return h.Indeterminate, h.Digest{}, context.DeadlineExceeded
	}))
	late := context.WithValue(f.ctx, shadowDispatchKey{}, shadowDispatch{f.API, cj.ShadowBoot{BootID: a.Holder.BootID}})
	open, err := SettleShadowPublish(late, a.CommandID, a.WinningNonce, context.DeadlineExceeded, false)
	require.Error(t, err)
	require.True(t, open)
	stored, err := storedAttempt(f.db, request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.Unknown, stored.State)
	_, moved, err := f.API.ReleaseClaim(f.ctx, a.CommandID, a.WinningNonce)
	require.NoError(t, err)
	require.False(t, moved)
}
