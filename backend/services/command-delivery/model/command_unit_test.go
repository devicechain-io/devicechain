// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type resolvedTarget struct {
	unitswap.ResolvedUnit
	beforeReturn func()
}

func (v resolvedTarget) ValidateUnitEnqueue(context.Context, string, string, []byte) (unitswap.ResolvedUnit, error) {
	if v.beforeReturn != nil {
		v.beforeReturn()
	}
	return v.ResolvedUnit, nil
}

func TestDirectUnitAdmission(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "A")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	req := &CommandCreateRequest{Token: "one", DeviceToken: "device", Name: "reset"}
	v := resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: "A", DeviceID: 17}}
	api.Replacement = v
	first, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	binding := func(id uint) CommandUnit {
		var row CommandUnit
		require.NoError(t, db.Where("command_id = ?", id).Take(&row).Error)
		return row
	}
	require.Equal(t, sql.NullInt64{Valid: true}, binding(first.ID).UnitGeneration)

	require.NoError(t, db.Model(&unitswap.Gate{}).Where("device_id = ?", 17).Update("generation", 42).Error)
	replay, err := api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first.ID, replay.ID)
	req.Token = "second"
	_, err = api.CreateCommand(ctx, req)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	v.Generation = 42
	api.Replacement = v
	_, err = api.CreateCommand(ctx, req)
	require.NoError(t, err)
	second := commandRow(t, api, ctx, req.Token)
	require.EqualValues(t, 17, second.DeviceIncarnation.Int64)
	require.Equal(t, sql.NullInt64{Int64: 42, Valid: true}, binding(second.ID).UnitGeneration)
	require.False(t, binding(second.ID).ClosureReason.Valid || binding(second.ID).ClosingOperation.Valid)

	// A second caller wins the token between the initial lookup and our
	// stale admission. It still owns the only effect.
	req.Token = "race"
	winner := *api
	v.Generation = 0
	v.beforeReturn = func() {
		_, err := winner.CreateCommand(ctx, req)
		require.NoError(t, err)
	}
	api.Replacement = v
	replay, err = api.CreateCommand(ctx, req)
	require.NoError(t, err)
	require.Equal(t, binding(second.ID).UnitGeneration, binding(replay.ID).UnitGeneration)
	require.Equal(t, sql.NullInt64{Valid: true}, binding(first.ID).UnitGeneration)

	require.NoError(t, db.Delete(first).Error)
	require.NoError(t, db.Unscoped().Where("id = ?", second.ID).Delete(&Command{}).Error)
	var rows []CommandUnit
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, replay.ID, rows[0].CommandID)
}

func TestDirectUnitAdmissionRollsBackWithInsert(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "A")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	api.Replacement = resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: "A", DeviceID: 17}}
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:fail-insert", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_units" {
			tx.AddError(gorm.ErrInvalidData)
		}
	}))
	_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "fail", DeviceToken: "device", Name: "reset"})
	require.ErrorIs(t, err, gorm.ErrInvalidData)
	var n int64
	require.NoError(t, db.Model(&unitswap.Gate{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, db.Model(&Command{}).Count(&n).Error)
	require.Zero(t, n)
}

// A detection with no single known unit binds to the unit in service only when nothing from a
// replaced unit can be what fired it.
func TestUnknownSourceUnitAdmission(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	require.NoError(t, api.RDB.DB(ctx).AutoMigrate(&unitswap.Gate{}))
	react := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Username: "event-processing"})
	since := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	text := func(at time.Time) *string { s := at.Format(time.RFC3339Nano); return &s }
	n := 0
	kind := "correlation"
	send := func(ctx context.Context, generation uint, unitSince time.Time, cause bool, triggered *string) error {
		n++
		device := uint(100 + n)
		api.Replacement = resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: "acme", DeviceID: device, Generation: generation, Since: unitSince}}
		require.NoError(t, api.RDB.DB(ctx).Create(&unitswap.Gate{TenantId: "acme", DeviceID: device, Generation: generation}).Error)
		req := &CommandCreateRequest{Token: fmt.Sprint("c", n), DeviceToken: "dev", Name: "reboot",
			SourceUnit: &CommandSourceUnitInput{DeviceID: "0", Generation: "0"}}
		if cause {
			req.Cause = &CommandCauseInput{Kind: CauseKindRule, RuleId: "acme/p@1/r1", DetectionKind: kind,
				DetectedAt: *text(since), TriggeredAt: triggered}
		}
		_, err := api.CreateCommand(ctx, req)
		return err
	}
	later := text(since.Add(time.Nanosecond))
	require.NoError(t, send(react, 0, time.Time{}, true, nil), "a device never replaced")
	require.NoError(t, send(react, 7, since, true, later), "fired after the unit went into service")
	// An ordinary MQTT threshold rule carries no unit either: it sends for the original unit,
	// and for a replacement an hour in service.
	// None of these events names a unit. command-delivery is not told the transport, so what
	// matters for each is that a device never replaced takes the command.
	for name, detection := range map[string]string{
		"broker-authenticated MQTT": "threshold",
		"LwM2M":                     "threshold",
		"Sparkplug":                 "threshold",
		"gateway child":             "threshold",
		"webhook":                   "threshold",
		"connect event":             "connectivity",
		"disconnect event":          "connectivity",
	} {
		kind = detection
		require.NoError(t, send(react, 0, time.Time{}, true, text(since)), name)
	}
	kind = "threshold"
	require.NoError(t, send(react, 0, time.Time{}, true, text(since)), "threshold, original unit")
	require.NoError(t, send(react, 7, since, true, text(since.Add(time.Hour))), "threshold, replaced an hour ago")
	for name, err := range map[string]error{
		"equal time": send(react, 7, since, true, text(since)),
		"before":     send(react, 7, since, true, text(since.Add(-time.Second))),
		// Read before the swap and processed two minutes later: the trigger time is when the
		// platform received it, not when the rule ran.
		"read before the swap": send(react, 7, since, true, text(since.Add(-2*time.Minute))),
		"no trigger time":      send(react, 7, since, true, nil),
		"no service time":      send(react, 7, time.Time{}, true, later),
		"no cause":             send(react, 0, time.Time{}, false, nil),
		"not the processor":    send(ctx, 0, time.Time{}, true, later),
	} {
		var refusal *EnqueueRejected
		require.ErrorAs(t, err, &refusal, name)
		require.Equal(t, RejectDeviceReplaced, refusal.Code, name)
	}

	// With replacement not installed the marker changes nothing.
	api.Replacement = nil
	_, err := api.CreateCommand(react, &CommandCreateRequest{Token: "off", DeviceToken: "dev", Name: "reboot",
		SourceUnit: &CommandSourceUnitInput{DeviceID: "0", Generation: "0"}})
	require.NoError(t, err)
}

func TestReactActionUnitAdmission(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	unit := unitswap.ResolvedUnit{Tenant: "acme", DeviceID: 42}
	api.Replacement = resolvedTarget{ResolvedUnit: unit}
	react := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Username: "event-processing"})
	req := &CommandCreateRequest{Token: "first", DeviceToken: "dev", Name: "reboot",
		SourceUnit: &CommandSourceUnitInput{DeviceID: "42", Generation: "0"}}
	first, err := api.CreateCommand(react, req)
	require.NoError(t, err)
	require.NoError(t, db.Model(&unitswap.Gate{}).Where("device_id = ?", unit.DeviceID).Update("generation", 88).Error)
	replay, err := api.CreateCommand(react, req)
	require.NoError(t, err)
	require.Equal(t, first.ID, replay.ID)

	req.Token = "delayed"
	refused := func(t *testing.T) {
		t.Helper()
		_, err := api.CreateCommand(react, req)
		var refusal *EnqueueRejected
		require.ErrorAs(t, err, &refusal)
		require.Equal(t, RejectDeviceReplaced, refusal.Code)
		var count int64
		require.NoError(t, db.Model(&Command{}).Count(&count).Error)
		require.EqualValues(t, 1, count)
		require.NoError(t, db.Model(&CommandUnit{}).Count(&count).Error)
		require.EqualValues(t, 1, count)
	}
	t.Run("gate after lookup", refused)
	unit.Generation = 88
	api.Replacement = resolvedTarget{ResolvedUnit: unit}
	t.Run("generation", refused)
	req.SourceUnit.Generation, req.SourceUnit.DeviceID = "88", "41"
	t.Run("row", refused)
	req.SourceUnit = nil
	t.Run("old action", refused)

	req.SourceUnit = &CommandSourceUnitInput{DeviceID: "42", Generation: "88"}
	current, err := api.CreateCommand(react, req)
	require.NoError(t, err)
	replayed, err := api.CreateCommand(react, req)
	require.NoError(t, err)
	require.Equal(t, current.ID, replayed.ID)
	var count int64
	require.NoError(t, db.Model(&CommandUnit{}).Count(&count).Error)
	require.EqualValues(t, 2, count)

	api.Replacement, req.SourceUnit, req.Token = nil, nil, "legacy"
	_, err = api.CreateCommand(react, req)
	require.NoError(t, err)
}

// Automation is a request with a cause, a source unit, or the event-processing service token.
// Once the unit has been replaced, none of them may run without the unit it was frozen to, while
// an operator's fresh command still reaches the incoming unit.
func TestAutomationWithoutFrozenUnitIsRefused(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	api.Replacement = resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: "acme", DeviceID: 42, Generation: 88}}
	service := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Username: "event-processing"})
	operator := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Username: "operator", Tenant: "acme"})
	cause := ruleCause()
	cause.RuleId = "acme/profile@1/overheat"
	for name, c := range map[string]struct {
		ctx   context.Context
		cause *CommandCauseInput
	}{
		"a cause from an operator token":    {operator, cause},
		"a cause from the service token":    {service, cause},
		"the service token without a cause": {service, nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := api.CreateCommand(c.ctx, &CommandCreateRequest{Token: "t-" + name, DeviceToken: "dev", Name: "reboot", Cause: c.cause})
			var refusal *EnqueueRejected
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, RejectDeviceReplaced, refusal.Code)
		})
	}
	var count int64
	require.NoError(t, db.Model(&Command{}).Count(&count).Error)
	require.Zero(t, count, "a refused automation request wrote a command")
	require.NoError(t, db.Create(&unitswap.Gate{TenantId: "acme", DeviceID: 42, Generation: 88}).Error)
	_, err := api.CreateCommand(operator, &CommandCreateRequest{Token: "fresh", DeviceToken: "dev", Name: "reboot"})
	require.NoError(t, err, "a fresh operator command can target the incoming unit")
}

func TestOldAgentProposalRefusedAfterReplacement(t *testing.T) {
	for _, replaced := range []string{"journal", "gate"} {
		t.Run(replaced, func(t *testing.T) {
			rig := newCommandRig(t)
			proposal := rig.pending(t)
			db := rig.api.RDB.DB(rig.ctx)
			require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
			unit := unitswap.ResolvedUnit{Tenant: "acme", DeviceID: 42}
			if replaced == "journal" {
				unit.Generation = 88 // A replacement predating the local gate.
			} else {
				// Replacement advanced the gate after the caller read generation zero.
				require.NoError(t, db.Create(&unitswap.Gate{TenantId: unit.Tenant, DeviceID: unit.DeviceID, Generation: 88}).Error)
			}
			rig.api.Replacement = resolvedTarget{ResolvedUnit: unit}
			out, err := rig.approve(proposal)
			require.NoError(t, err)
			require.Equal(t, string(actiongate.StateRefused), out.State)
			require.JSONEq(t, `["DEVICE_REPLACED"]`, string(out.Reasons))
			require.Empty(t, rig.commands(t))
		})
	}
}

func TestBoundAgentProposalRefusedAfterReplacement(t *testing.T) {
	for _, change := range []string{"generation", "gate after lookup", "device row"} {
		t.Run(change, func(t *testing.T) {
			rig := newCommandRig(t)
			rig.dec.act.RequiredApprovals = 2
			rig.dec.exec = execApprove(2, "boss", "second")
			db := rig.api.RDB.DB(rig.ctx)
			require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
			unit := unitswap.ResolvedUnit{Tenant: "acme", DeviceID: 42}
			rig.api.Replacement = resolvedTarget{ResolvedUnit: unit}
			proposal := rig.pending(t)
			form, err := verifyCommandProposal(proposal)
			require.NoError(t, err)
			require.Equal(t, "42", form.Effective.Incarnation)
			require.Equal(t, new(uint), form.Effective.UnitGeneration)
			first, err := rig.approve(proposal)
			require.NoError(t, err)
			require.Equal(t, string(actiongate.StateProposed), first.State)

			if change == "device row" {
				unit.DeviceID = 43
				rig.targets.target.Incarnation = 43
			} else {
				// Owner state after closing generation zero and releasing journal entry 88.
				now := time.Now().UTC()
				require.NoError(t, db.Create(&unitswap.Gate{TenantId: unit.Tenant, DeviceID: unit.DeviceID,
					Expected: unit.Generation, Generation: 88, Operation: uuid.NewString(), ClosedAt: &now, ReleasedAt: &now}).Error)
				if change == "generation" {
					unit.Generation = 88
				}
			}
			rig.api.Replacement = resolvedTarget{ResolvedUnit: unit}
			replay := rig.propose(t, commandReq("one"))
			require.Equal(t, proposal.Digest, replay.Digest)
			second := approver("second", time.Now())
			ctx := auth.WithBearer(auth.WithClaims(rig.ctx, second.Claims), "second-bearer")
			out, err := rig.api.ApproveAgentProposal(ctx, second, proposal.Token, proposal.Digest)
			require.NoError(t, err)
			require.Equal(t, string(actiongate.StateRefused), out.State)
			require.JSONEq(t, `["DEVICE_REPLACED"]`, string(out.Reasons))
			var count int64
			require.NoError(t, db.Unscoped().Model(&Command{}).Count(&count).Error)
			require.Zero(t, count)
			require.NoError(t, db.Model(&CommandUnit{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestBoundAgentProposalExecutesCurrentUnit(t *testing.T) {
	rig := newCommandRig(t)
	db := rig.api.RDB.DB(rig.ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	unit := unitswap.ResolvedUnit{Tenant: "acme", DeviceID: 42, Generation: 88}
	require.NoError(t, db.Create(&unitswap.Gate{TenantId: unit.Tenant, DeviceID: unit.DeviceID, Generation: unit.Generation}).Error)
	rig.api.Replacement = resolvedTarget{ResolvedUnit: unit}
	proposal := rig.pending(t)
	nudger := &visibleNudger{t: t, r: rig, token: proposal.EffectToken}
	rig.api.Nudger = nudger

	out, err := rig.approve(proposal)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExecuted), out.State)
	require.Equal(t, proposal.EffectToken, *out.ResultRef)
	command := rig.commands(t)
	require.Len(t, command, 1)
	require.EqualValues(t, unit.DeviceID, command[0].DeviceIncarnation.Int64)
	var row CommandUnit
	require.NoError(t, db.Where("command_id = ?", command[0].ID).Take(&row).Error)
	require.Equal(t, sql.NullInt64{Int64: 88, Valid: true}, row.UnitGeneration)

	decisions := len(rig.dec.execReqs)
	_, err = rig.approve(proposal)
	require.Len(t, rig.dec.execReqs, decisions, "replay must stop before asking for another execution decision")
	require.ErrorIs(t, err, actiongate.ErrNotPending)
	require.Equal(t, 1, nudger.calls)
	require.Len(t, rig.commands(t), 1)
}

func TestHTTPPullReplacement(t *testing.T) {
	api, ctx := pullApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&unitswap.Gate{}))
	owner := resolvedTarget{ResolvedUnit: unitswap.ResolvedUnit{Tenant: "A", DeviceID: 17}}
	api.Replacement = owner
	a := WithPullUnit(ctx, owner.ResolvedUnit)
	enqueuePull(t, api, ctx, "old", nil, nil)
	rows, err := api.PullCommands(a, "d", 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	ok, err := api.AcknowledgeDelivery(a, "old", "d")
	require.NoError(t, err)
	require.True(t, ok)
	enqueuePull(t, api, ctx, "old-queued", nil, nil)
	stale := commandRow(t, api, ctx, "old-queued")

	// A's authentication and a candidate read both preceded CD's release to B.
	require.NoError(t, db.Model(&unitswap.Gate{}).Where("device_id = ?", 17).Update("generation", 42).Error)
	owner.Generation = 42
	api.Replacement = owner
	b := WithPullUnit(ctx, owner.ResolvedUnit)
	enqueuePull(t, api, ctx, "new", nil, nil)
	rows, err = api.PullCommands(a, "d", 1)
	require.NoError(t, err)
	require.Empty(t, rows)
	won, err := api.claimForPull(a, stale, "d")
	require.NoError(t, err)
	require.Nil(t, won)
	won, err = api.claimForPull(b, stale, "d")
	require.NoError(t, err)
	require.Nil(t, won)
	rows, err = api.PullCommands(b, "d", 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "new", rows[0].Command.Token)
	_, err = api.AcknowledgeDelivery(b, "old", "d")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "B must not receive an idempotent ACK for A")
	_, err = api.RecordPulledResponse(b, "old", "d", true, nil, nil)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "B must not answer A's command")
}
