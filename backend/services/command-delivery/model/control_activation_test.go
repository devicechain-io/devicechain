// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func commandActivationFixture(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api := newCampaignTestApi(t)
	ctx := as(tenantCtx(), personClaims())
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.ActivationStage{}, &rdb.PurgedTenant{},
		&commandControlFloor{}, &commandControlVerdict{}, &controljournal.Row{}))
	require.NoError(t, db.Exec("ALTER TABLE control_admission_policies ADD COLUMN activation_epoch bigint").Error)
	require.NoError(t, db.Create(&controljournal.Policy{TenantId: "acme", Requested: control.ModeShadow, Effective: control.ModeEnforce, Revision: 3}).Error)
	require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").UpdateColumn("activation_epoch", 17).Error)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&commandControlFloor{TenantId: "acme", Generation: 7, CoverageEpoch: 4,
		Presence: control.FloorPresent, ObservedAt: now, SyncedAt: &now}).Error)
	api.commandBoundary = func(row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) control.Action {
		require.True(t, active.Verified)
		require.Equal(t, control.ModeEnforce, active.Mode)
		require.Equal(t, active.PolicyStamp, stamp)
		require.Equal(t, row.TenantId, stamp.Tenant)
		api.ControlJournal.BoundaryFor(row, active, stamp)
		row.Mode = active.Mode
		switch row.Decision.Result {
		case control.OutcomeAdmitted:
			return control.ActionContinue
		case control.OutcomeWouldRefuse:
			return control.ActionRefuse
		default:
			return control.ActionDefer
		}
	}
	api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
		decisions := make(map[string]control.Decision)
		for _, device := range devices {
			now := time.Now().UTC()
			v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(time.Second), Generation: 7, CoverageEpoch: 4,
				Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
			stampReadinessDecision(&v)
			if device == "held" {
				v.Decision.Result, v.Decision.Reason, v.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
			}
			decisions[device] = v.Decision
		}
		return ControlEvidenceAnswer{Decisions: decisions}, nil
	})
	return api, ctx
}

func TestControlBeforeEnqueue(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	var refusal *EnqueueRejected
	req := &CommandCreateRequest{Token: "one", DeviceToken: "held", Name: "reboot"}
	_, err := api.CreateCommand(ctx, req)
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, control.CodeControlHold, string(refusal.Code))
	req.Cause = ruleCause()
	_, err = api.CreateCommand(as(tenantCtx(), serviceSubjectClaims()), req)
	require.ErrorAs(t, err, &refusal)
	_, err = api.CreateCommandBatch(ctx, batchRequest("bulk", []string{"free", "held"}))
	require.ErrorAs(t, err, &refusal)

	api.ServiceWriter = "service:command-delivery"
	api.GroupTargetResolver = &pagingResolver{members: []string{"held"}}
	_, err = api.CreateCampaign(ctx, cronRequest("nightly", "0 20 * * *"))
	require.NoError(t, err)
	tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
	tick(t, api, at("2026-06-22T00:00:30Z"), "fire")
	require.Equal(t, string(ElementRefused), elementOf(t, api, "nightly", "held").Status)
	var count int64
	for _, model := range []any{&Command{}, &CommandBatch{}} {
		require.NoError(t, api.RDB.DB(ctx).Model(model).Count(&count).Error)
		require.Zero(t, count)
	}
	req.Cause, req.DeviceToken = nil, "free"
	_, err = api.CreateCommand(ctx, req)
	require.NoError(t, err)
	api.ControlEvidence = nil
	req.Token = "missing"
	_, err = api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestControlActivationRaceAndPrepare(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	reader := api.ControlEvidence
	api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
		require.NoError(t, db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme").UpdateColumn("revision", 4).Error)
		return reader.ReadControlEvidence(ctx, devices, "reboot", ControlEffect{})
	})
	req := &CommandCreateRequest{Token: "race", DeviceToken: "pump", Name: "reboot"}
	_, err := api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	_, err = api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestStampedDispatchClaims(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "test", DeviceToken: "pump", Name: "reboot"})
	require.NoError(t, err)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	db := api.RDB.DB(ctx)
	refresh := func(epoch, revision int64) {
		t.Helper()
		current := loadOrFail(t, api, ctx, cmd.ID)
		api.syncDispatchGroup(ctx, "acme", current.Name, dispatchControlEffect(*current), []Command{*current},
			dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now().UTC()})
		var v commandControlVerdict
		require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&v).Error)
		require.Equal(t, &epoch, v.ActivationEpoch)
		require.Equal(t, &revision, v.PolicyRevision)
		require.Equal(t, current.DispatchNonce, v.DispatchNonce)
	}
	_, won, err := api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	_, won, err = api.MarkSentByToken(ctx, cmd.Token)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	claimed, err := api.claimForPull(ctx, cmd, cmd.DeviceToken)
	require.ErrorIs(t, err, errControlDeferred)
	require.Nil(t, claimed)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
	refresh(17, 3)
	// A different point on this device can observe newer group membership
	// while the floor is unchanged.
	var peer commandControlVerdict
	require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&peer).Error)
	peer.CommandId++
	peer.Point = "other"
	peer.Decision.DeviceCoverage.Generation++
	require.NoError(t, db.Create(&peer).Error)
	_, won, err = api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	require.NoError(t, db.Where("command_id = ?", peer.CommandId).Delete(&commandControlVerdict{}).Error)
	policy := db.Model(&controljournal.Policy{}).Where("tenant_id = ?", "acme")
	require.NoError(t, policy.UpdateColumn("activation_epoch", 18).Error)
	_, won, err = api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	refresh(18, 3)
	require.NoError(t, policy.UpdateColumn("revision", 4).Error)
	_, won, err = api.MarkSentByToken(ctx, cmd.Token)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	refresh(18, 4)
	var held commandControlVerdict
	require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&held).Error)
	held.Decision.Result, held.Decision.Reason, held.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
	require.NoError(t, db.Model(&held).Where("command_id = ?", cmd.ID).Select("decision").Updates(&held).Error)
	_, won, err = api.MarkSentByToken(ctx, cmd.Token)
	var refused *EnqueueRejected
	require.ErrorAs(t, err, &refused)
	require.False(t, won)
	refresh(18, 4)
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, api.CheckDispatchHandoff(ctx, cmd, nonce))
	require.ErrorIs(t, api.CheckDispatchHandoff(ctx, cmd, "stale"), errControlDeferred)
	_, won, err = api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.ErrorIs(t, err, errControlDeferred, "a queued verdict cannot rotate a SENT nonce")
	require.False(t, won)
	refresh(18, 4)
	next, won, err := api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEqual(t, nonce, next)
	_, won, err = api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.False(t, won)
	sent := loadOrFail(t, api, ctx, cmd.ID)
	claimed, err = api.claimForPull(ctx, sent, sent.DeviceToken)
	require.ErrorIs(t, err, errControlDeferred)
	require.Nil(t, claimed)
	require.Equal(t, sent.DeliveryAttempts, loadOrFail(t, api, ctx, cmd.ID).DeliveryAttempts)
	refresh(18, 4)
	claimed, err = api.claimForPull(ctx, sent, sent.DeviceToken)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.NotEqual(t, next, claimed.DispatchNonce.String)
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	var rows []controljournal.Row
	require.NoError(t, db.Where("stage = ?", controljournal.StageCommandDispatch).Find(&rows).Error)
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.EqualValues(t, 4, row.PolicyRevision)
		require.Equal(t, "DECISION", row.PolicyRevisionSource)
	}
}

func TestPreparedCommandGrantsMustSettle(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	api.commandBoundary = nil // a previous-release writer
	cmd := enqueueFor(t, api, ctx, "outstanding", "pump")
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4}
	require.NoError(t, api.RDB.DB(ctx).Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	clear, err := api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.False(t, clear)
	_, won, err = api.ParkClaim(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	clear, err = api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.True(t, clear)
	stamp.Epoch--
	clear, err = api.CommandGrantsClear(ctx, stamp)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, clear)
}
