// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestProposalControlAdmission(t *testing.T) {
	rig := newCommandRig(t)
	db := rig.api.RDB.DB(rig.ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(rig.ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.ActivationStage{}, &rdb.PurgedTenant{},
		&commandControlFloor{}, &controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{},
		&commandIdentity{}, &commandRelease{}))
	exerciseProposalControlAdmission(t, rig)
}

type proposalClaimReader struct {
	held, unavailable bool
}

func (r *proposalClaimReader) ReadControlEvidence(_ context.Context, devices []string, _ string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	if r.unavailable {
		return ControlEvidenceAnswer{}, controljournal.ErrStoreUnavailable
	}
	now := time.Now().UTC()
	var claims []control.Claim
	if r.held {
		claims = []control.Claim{{Token: "hold", Holder: "principal:boss", Class: control.ClassManual, Purpose: control.PurposeHold, LeaseUntil: now.Add(time.Hour)}}
	}
	v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(5 * time.Second), Generation: 7, CoverageEpoch: 4,
		Decision: control.DecisionFromVerdict(control.Admit(control.Effect{
			Stamp: control.Stamp{Class: effect.Class, Writer: effect.Writer}, Kind: effect.Kind,
		}, claims, now))}
	stampReadinessDecision(&v)
	legacy := ControlEvidence{Generation: v.Generation, WouldRefuse: string(v.Decision.Result)}
	if v.Decision.Result == control.OutcomeWouldRefuse {
		legacy.WouldRefuse = string(v.Decision.Reason)
	}
	return ControlEvidenceAnswer{Decisions: map[string]control.Decision{devices[0]: v.Decision}, Evidence: map[string]ControlEvidence{devices[0]: legacy}}, nil
}

func exerciseProposalControlAdmission(t *testing.T, rig *commandRig) {
	t.Helper()
	api := rig.api
	db := api.RDB.DB(rig.ctx)
	boundary := func(row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) control.Action {
		require.True(t, active.Verified)
		require.Equal(t, active.PolicyStamp, stamp)
		require.Equal(t, control.ClassOptimization, row.Class)
		require.Equal(t, principalWriter(rigAgent.Principal), row.Writer)
		switch row.Decision.Result {
		case control.OutcomeWouldRefuse:
			return control.ActionRefuse
		case control.OutcomeAdmitted:
			return control.ActionContinue
		default:
			return control.ActionDefer
		}
	}
	reader := &proposalClaimReader{}
	api.ControlEvidence = reader
	check := func(p *AgentProposal, want actiongate.State, hints int) *AgentProposal {
		t.Helper()
		nudger := &visibleNudger{t: t, r: rig, token: p.EffectToken}
		api.Nudger = nudger
		got, err := rig.approve(p)
		require.NoError(t, err)
		require.Equal(t, string(want), got.State)
		require.Equal(t, hints, nudger.calls)
		var count int64
		require.NoError(t, db.Model(&Command{}).Where("token = ?", p.EffectToken).Count(&count).Error)
		require.EqualValues(t, hints, count)
		return got
	}
	propose := func(id string) *AgentProposal { return rig.propose(t, commandReq(id)).Proposal }
	// Before activation a hold is only recorded.
	reader.held = true
	shadow := propose("shadow")
	check(shadow, actiongate.StateExecuted, 1)
	var stored Command
	require.NoError(t, db.Where("token = ?", shadow.EffectToken).Take(&stored).Error)
	require.Equal(t, control.CodeControlHold, stored.ControlWouldRefuse.String)

	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies
(tenant_id, requested, effective, revision, activation_epoch) VALUES ('acme', 'ENFORCE', 'ENFORCE', 3, 17)`).Error)
	installReleasedCommandOwner(t, db, 17, 3)
	releaseForTest(t, api, 17, 3)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&commandControlFloor{TenantId: "acme", Generation: 7, CoverageEpoch: 4,
		Presence: control.FloorPresent, ObservedAt: now, SyncedAt: &now}).Error)
	api.commandBoundary = boundary
	reader.held = false
	check(propose("free"), actiongate.StateExecuted, 1)
	reader.held = true
	refused := check(propose("held"), actiongate.StateRefused, 0)
	require.JSONEq(t, `["CONTROL_HOLD"]`, string(refused.Reasons))

	reader.held, reader.unavailable = false, true
	pending := propose("retry")
	nudger := &visibleNudger{t: t, r: rig, token: pending.EffectToken}
	api.Nudger = nudger
	_, err := rig.approve(pending)
	var unavailable *actiongate.Error
	require.ErrorAs(t, err, &unavailable)
	require.True(t, unavailable.Retryable)
	storedProposal := rig.stored(t, pending)
	require.Equal(t, string(actiongate.StateProposed), storedProposal.State)
	require.Equal(t, pending.Revision, storedProposal.Revision)
	require.Zero(t, nudger.calls)
	var count int64
	require.NoError(t, db.Model(&Command{}).Where("token = ?", pending.EffectToken).Count(&count).Error)
	require.Zero(t, count)
	reader.unavailable = false
	check(pending, actiongate.StateExecuted, 1)
}
