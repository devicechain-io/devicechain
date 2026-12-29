// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// newerConfigProtocol is the lowest driver protocol at which this build does not
// drive an explicit-list config.set: 2, or 3 once claims are enforced.
func newerConfigProtocol() int32 {
	if control.Enforced {
		return 3
	}
	return 2
}

// insertProtocol2OperationForTest copies a fixture header into a newer operation.
// Callers can seed its lines with vocabulary this build understands (or future vocabulary).
func insertProtocol2OperationForTest(t *testing.T, db *gorm.DB, template FleetOperation) *FleetOperation {
	t.Helper()
	template.ID = 0
	template.Token += "-protocol2"
	template.DriverProtocol = newerConfigProtocol()
	require.NoError(t, db.Create(&template).Error)
	t.Cleanup(func() {
		// The control API deliberately cannot abort a newer protocol. This is a
		// hand-made copy, so remove only its own journal rows and header instead.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(db.Statement.Context), 30*time.Second)
		defer cancel()
		cleanupDB := db.WithContext(ctx)
		for _, model := range []any{&FleetOperationLine{}, &FleetOperationEvent{}, &FleetOperationContract{}, &FleetOperationRuntime{}} {
			require.NoError(t, cleanupDB.Where("operation_id = ?", template.ID).Delete(model).Error)
		}
		require.NoError(t, cleanupDB.Where("id = ?", template.ID).Delete(&FleetOperation{}).Error)
	})
	require.NoError(t, db.Create(&FleetOperationRuntime{OperationId: int64(template.ID)}).Error)
	return &template
}

func protocolLinesForTest(t *testing.T, db *gorm.DB, op *FleetOperation) []byte {
	t.Helper()
	var lines []FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	b, err := json.Marshal(lines)
	require.NoError(t, err)
	return b
}

func TestProtocol2DriveIsEntirelyUntouched(t *testing.T) {
	e := driveFixture(t, 2, FleetSafetyRequest{})
	db := e.api.RDB.DB(e.ctx)
	op := insertProtocol2OperationForTest(t, db, *e.op)
	var line FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", e.op.ID).First(&line).Error)
	line.ID, line.OperationId = 0, int64(op.ID)
	require.NoError(t, db.Create(&line).Error)
	before := protocolLinesForTest(t, db, op)
	runtimeBefore, err := e.api.FleetOperationRuntimeOf(e.ctx, op)
	require.NoError(t, err)

	r, err := e.api.DriveFleetOperation(e.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, &FleetDriveResult{}, r)
	require.Zero(t, e.standing.asked, "a newer operation does not even ask for a lease")
	runtimeAfter, err := e.api.FleetOperationRuntimeOf(e.ctx, op)
	require.NoError(t, err)
	require.Equal(t, runtimeBefore, runtimeAfter, "no heartbeat, hold or permits")
	require.Equal(t, before, protocolLinesForTest(t, db, op))
	got, err := e.api.FleetOperationByToken(e.ctx, op.Token)
	require.NoError(t, err)
	require.Equal(t, op.ExecutionEpoch, got.ExecutionEpoch)
	// Negative control: the protocol-1 operation in the same database still runs.
	require.Equal(t, 2, e.drive(t).Posted)
}

func TestProtocol2PostAndRefusalAreFenced(t *testing.T) {
	for _, refusal := range []bool{false, true} {
		t.Run(map[bool]string{false: "post", true: "refusal"}[refusal], func(t *testing.T) {
			e := postFixture(t, "v1", false)
			db := e.api.RDB.DB(e.ctx)
			require.NoError(t, db.Model(e.op).Update("driver_protocol", newerConfigProtocol()).Error)
			before := protocolLinesForTest(t, db, e.op)
			var r FleetPostResult
			var err error
			if refusal {
				r, err = e.api.recordFleetRefusal(e.ctx, e.op.TenantId, e.op.ID, e.line.ID, e.lease,
					fleetDecision{FleetPostingRefused, FleetLineKeyUndeclared, "undeclared"})
			} else {
				r, err = e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
			}
			require.NoError(t, err)
			require.Equal(t, FleetPostFenceRefused, r.Outcome)
			require.Equal(t, before, protocolLinesForTest(t, db, e.op))
			_, present := attrOf(t, e)
			require.False(t, present, "the effect did not run")
		})
	}
}

func TestProtocol2ControlsOnlyAllowPause(t *testing.T) {
	for _, action := range []string{"start", "abort", "resume", "pause"} {
		t.Run(action, func(t *testing.T) {
			armed(t)
			api, ctx := fleetFixture(t, 2)
			op := readyOp(t, api, ctx, "newer", FleetSafetyRequest{}, "d1", "d2")
			if action != "start" {
				var err error
				op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
				require.NoError(t, err)
			}
			if action == "resume" {
				var err error
				op, err = api.PauseFleetOperation(ctx, op.Token, alice.Name)
				require.NoError(t, err)
			}
			db := api.RDB.DB(ctx)
			require.NoError(t, db.Model(op).Update("driver_protocol", newerConfigProtocol()).Error)
			if action != "start" {
				require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = ?", op.ID, 2).
					Updates(map[string]any{"posting": FleetPostingPosted, "settlement": "CONFIRMED"}).Error)
			}
			before := protocolLinesForTest(t, db, op)
			beforeEvents := events(t, api, ctx, op)
			var err error
			switch action {
			case "start":
				_, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
			case "abort":
				_, err = api.AbortFleetOperation(ctx, op.Token, alice.Name)
			case "resume":
				_, err = api.ResumeFleetOperation(ctx, op.Token, op.ContractDigest, nil, alice)
			case "pause":
				_, err = api.PauseFleetOperation(ctx, op.Token, alice.Name)
			}
			// Check lines first so allowing abort is killed by the cancelled-line recount.
			require.Equal(t, before, protocolLinesForTest(t, db, op))
			got, readErr := api.FleetOperationByToken(ctx, op.Token)
			require.NoError(t, readErr, "newer headers remain readable")
			if action == "pause" {
				require.NoError(t, err)
				require.Equal(t, FleetDispatchPaused, got.Dispatch)
				require.Equal(t, op.ExecutionEpoch+1, got.ExecutionEpoch)
			} else {
				requireFleetCode(t, err, "OPERATION_NEWER_THAN_SERVER")
				require.Equal(t, "this bulk change was created by a newer release; retry, or pause it", err.Error())
				require.Equal(t, op.ExecutionEpoch, got.ExecutionEpoch)
				require.Equal(t, beforeEvents, events(t, api, ctx, op))
			}
		})
	}
}

func TestProtocolScopeAndExpirySkipNewerOperations(t *testing.T) {
	armed(t)
	api, ctx := fleetFixture(t, 1)
	db := api.RDB.DB(ctx)
	op := readyOp(t, api, ctx, "expires", FleetSafetyRequest{}, "d1")
	now := time.Now()
	op.ExpiresAt = sql.NullTime{Time: now.Add(-time.Hour), Valid: true}
	op = insertProtocol2OperationForTest(t, db, *op)
	n, err := api.ExpireFleetOperations(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	got, err := api.FleetOperationByToken(ctx, op.Token)
	require.NoError(t, err)
	require.Equal(t, op.ExecutionEpoch, got.ExecutionEpoch)
}

func TestFleetNewKindsAreStampedAtCreation(t *testing.T) {
	armed(t)
	api, ctx := fleetFixture(t, 1)
	req := setReq("legacy", "d1")
	n, err := normalizeFleetRequest(req)
	require.NoError(t, err)
	plan, err := api.planNormalized(ctx, n)
	require.NoError(t, err)
	for _, tc := range []struct {
		kind     string
		protocol int32
	}{
		{FleetKindConfigSet, 1},
		{FleetKindFacetsSet, 2},
		{FleetKindDevicesSetEnabled, 2},
		{FleetKindGroupsMembership, 2},
	} {
		n.kind, req.Token = tc.kind, tc.kind
		op, err := api.fleetCreateStepOne(ctx, "acme", req, n, plan, "creator")
		require.NoError(t, err)
		var stored FleetOperation
		require.NoError(t, api.RDB.DB(ctx).First(&stored, op.ID).Error)
		require.Equal(t, tc.protocol, stored.DriverProtocol, tc.kind)
		require.Equal(t, tc.kind, stored.Kind)
		if tc.kind == FleetKindGroupsMembership {
			_, err := api.fleetCreateStepTwo(ctx, "acme", op, plan, "creator")
			requireFleetCode(t, err, FleetCodeNewerThanServer)
		}
		db := api.RDB.DB(ctx)
		require.NoError(t, db.Model(&stored).Update("dispatch", FleetDispatchRunning).Error)
		_, _, oldSelection, err := prevReleaseFleetSelections(db, stored.Token, time.Now())
		require.NoError(t, err)
		if tc.kind == FleetKindConfigSet {
			require.Equal(t, []int64{int64(stored.ID)}, oldSelection)
		} else {
			require.Empty(t, oldSelection)
		}
	}
}

func TestFleetDriverRequiresImplementedCombination(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	db := e.api.RDB.DB(e.ctx)
	now := time.Now()
	for _, tc := range []struct {
		kind     string
		protocol int32
		target   string
	}{
		{FleetKindFacetsSet, 2, fleetTargetKindSnapshot},
		{FleetKindDevicesSetEnabled, 2, fleetTargetKindSnapshot},
		{FleetKindDevicesSetEnabled, 1, fleetTargetKindDeviceList},
		{FleetKindOTAAssign, 4, fleetTargetKindDeviceList},
		{FleetKindOTAAssign, 2, fleetTargetKindDeviceList},
		{FleetKindOTAAssign, 4, fleetTargetKindSnapshot},
		{FleetKindGroupsMembership, 1, fleetTargetKindDeviceList},
		{FleetKindGroupsMembership, 2, fleetTargetKindDeviceList},
		{FleetKindGroupsMembership, 3, fleetTargetKindDeviceList},
		{FleetKindGroupsMembership, 2, fleetTargetKindSnapshot},
		// Also cover each field independently from the other two.
		{"config.set", newerConfigProtocol(), fleetTargetKindDeviceList},
		{"config.set", int32(ledger.OutcomeProtocol), fleetTargetKindDeviceList},
		{FleetKindFacetsSet, 1, fleetTargetKindDeviceList},
		{"config.set", 1, fleetTargetKindSnapshot},
		// A newer kind must be skipped even with protocol and target values this build drives.
		{"devices.import", 1, fleetTargetKindDeviceList},
		{"devices.import", 2, fleetTargetKindDeviceList},
		{"unknown.kind", 2, fleetTargetKindDeviceList},
	} {
		token := tc.kind + "-" + tc.target + "-" + fmt.Sprint(tc.protocol)
		op := seedExpiryOperation(t, e.api, e.ctx, token, FleetDispatchRunning, now)
		require.NoError(t, db.Model(op).Updates(map[string]any{
			"kind": tc.kind, "driver_protocol": tc.protocol, "target_kind": tc.target,
		}).Error)
		before := protocolLinesForTest(t, db, op)
		runtimeBefore, err := e.api.FleetOperationRuntimeOf(e.ctx, op)
		require.NoError(t, err)
		res, err := e.api.DriveFleetOperation(e.ctx, token, DefaultFleetCaps)
		require.NoError(t, err)
		require.Equal(t, &FleetDriveResult{}, res, token)
		require.Equal(t, before, protocolLinesForTest(t, db, op), token)
		runtimeAfter, err := e.api.FleetOperationRuntimeOf(e.ctx, op)
		require.NoError(t, err)
		require.Equal(t, runtimeBefore, runtimeAfter, "driver touched %s", token)
	}
	candidates, err := e.api.fleetDriverCandidates(e.ctx)
	require.NoError(t, err)
	require.Equal(t, []fleetDriverCandidate{{TenantID: e.op.TenantId, Token: e.op.Token}}, candidates)
	require.Zero(t, e.standing.asked)
	require.Equal(t, 1, e.drive(t).Posted)
}

func TestFleetDormantMembershipControlsAndPosting(t *testing.T) {
	e := postFixture(t, "v1", false)
	db := e.api.RDB.DB(e.ctx)
	// Simulate a newer pod's READY and RUNNING operations with a valid lease.
	ready := readyOp(t, e.api, e.ctx, "ready", FleetSafetyRequest{}, e.dev.Token)
	for _, op := range []*FleetOperation{ready, e.op} {
		require.NoError(t, db.Model(op).Updates(map[string]any{
			"kind": FleetKindGroupsMembership, "driver_protocol": 2, "intent": `{"action":"ADD","groupToken":"north"}`,
		}).Error)
	}
	_, err := e.api.StartFleetOperation(e.ctx, ready.Token, ready.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	before := protocolLinesForTest(t, db, e.op)
	require.Equal(t, FleetPostFenceRefused, e.post(t).Outcome)
	paused, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchPaused, paused.Dispatch)
	require.Equal(t, e.op.ExecutionEpoch+1, paused.ExecutionEpoch)
	_, err = e.api.PreviewFleetOperationResume(e.ctx, e.op.Token, nil)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	_, err = e.api.ResumeFleetOperation(e.ctx, e.op.Token, e.op.ContractDigest, nil, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.Equal(t, before, protocolLinesForTest(t, db, e.op))
	_, err = e.api.DeleteDevice(e.ctx, e.dev.Token)
	require.NoError(t, err)
	require.True(t, e.reload(t).RedactedAt.Valid)
}

func TestFleetUnsupportedKindCannotPostOrControlButCanPauseAndErase(t *testing.T) {
	e := postFixture(t, "v1", false)
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Model(e.op).Update("target_kind", fleetTargetKindSnapshot).Error)
	result, err := e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, result.Outcome)
	// Protocol 1 alone must not make a differently named effect executable.
	require.NoError(t, db.Model(e.op).Updates(map[string]any{
		"kind": FleetKindDevicesSetEnabled, "target_kind": fleetTargetKindDeviceList,
	}).Error)
	before := protocolLinesForTest(t, db, e.op)
	result, err = e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, result.Outcome)
	result, err = e.api.recordFleetRefusal(e.ctx, e.op.TenantId, e.op.ID, e.line.ID, e.lease,
		fleetDecision{FleetPostingRefused, FleetLineKeyUndeclared, "undeclared"})
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, result.Outcome)
	require.NoError(t, e.api.RecordFleetLineRetry(e.ctx, e.line.ID, "fixture", time.Now()))
	_, err = e.api.AbortFleetOperation(e.ctx, e.op.Token, "operator")
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	paused, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, "operator")
	require.NoError(t, err)
	require.Equal(t, FleetDispatchPaused, paused.Dispatch)
	require.Equal(t, e.op.ExecutionEpoch+1, paused.ExecutionEpoch)
	_, err = e.api.PreviewFleetOperationResume(e.ctx, e.op.Token, nil)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.Equal(t, before, protocolLinesForTest(t, db, e.op))
	_, present := attrOf(t, e)
	require.False(t, present)

	require.NoError(t, db.Model(e.op).Update("driver_protocol", 2).Error)
	_, err = e.api.DeleteDevice(e.ctx, e.dev.Token)
	require.NoError(t, err)
	var erased FleetOperationLine
	require.NoError(t, db.First(&erased, e.line.ID).Error)
	require.True(t, erased.RedactedAt.Valid)
	require.Empty(t, erased.TargetKey)
	require.Equal(t, string(ledger.PostingSkipped), erased.Posting)
}

func TestFleetPostingFenceRefusesImportKind(t *testing.T) {
	e := postFixture(t, "v1", false)
	db := e.api.RDB.DB(e.ctx)
	// Change only the kind on a valid, leased operation to exercise the fence after discovery.
	require.NoError(t, db.Model(e.op).Update("kind", "devices.import").Error)
	before := protocolLinesForTest(t, db, e.op)
	result, err := e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, result.Outcome)
	result, err = e.api.recordFleetRefusal(e.ctx, e.op.TenantId, e.op.ID, e.line.ID, e.lease,
		fleetDecision{FleetPostingRefused, FleetLineKeyUndeclared, "undeclared"})
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, result.Outcome)
	require.Equal(t, before, protocolLinesForTest(t, db, e.op))
	_, present := attrOf(t, e)
	require.False(t, present)

	require.NoError(t, db.Model(e.op).Update("kind", FleetKindConfigSet).Error)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
}

func TestFleetSettlementRequiresImplementedCombination(t *testing.T) {
	api, ctx, _ := settlementFixture(t)
	db := api.RDB.DB(ctx)
	legacy := settlementRawOp(t, api, ctx, 900001, FleetDispatchDispatched, settlementGoodValue)
	badKind := settlementRawOp(t, api, ctx, 900002, FleetDispatchDispatched, settlementGoodValue)
	membership := settlementRawOp(t, api, ctx, 900004, FleetDispatchDispatched, settlementGoodValue)
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", membership.OperationId).Updates(map[string]any{"kind": FleetKindGroupsMembership, "driver_protocol": 2}).Error)
	badTarget := settlementRawOp(t, api, ctx, 900003, FleetDispatchDispatched, settlementGoodValue)
	importLine := settlementRawOp(t, api, ctx, 900005, FleetDispatchDispatched, settlementGoodValue)
	// Keep a complete candidate to model a verdict reaching the write boundary.
	importRows, err := fleetSettlementRead(db, importLine.TenantId, importLine.ID-1, 1, false, false)
	require.NoError(t, err)
	require.Len(t, importRows, 1)
	importOp := db.Model(&FleetOperation{}).Where("id = ?", importLine.OperationId)
	require.NoError(t, importOp.Update("kind", "devices.import").Error)
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", badKind.OperationId).Updates(map[string]any{"kind": FleetKindFacetsSet, "driver_protocol": 2}).Error)
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", badTarget.OperationId).Update("target_kind", fleetTargetKindSnapshot).Error)
	for _, pass := range []struct{ fast, due bool }{{true, false}, {false, false}, {false, true}} {
		rows, err := fleetSettlementRead(db, legacy.TenantId, legacy.ID-1, 10, pass.fast, pass.due)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, legacy.ID, rows[0].ID)
	}
	_, err = api.ReconcileFleetLines(ctx, false)
	require.NoError(t, err)
	require.NoError(t, db.First(legacy, legacy.ID).Error)
	require.Equal(t, "CONFIRMED", legacy.Settlement.String)
	verdict := ledger.Verdict{Decided: true, Settlement: ledger.SettlementConfirmed, Revision: 5, Basis: "REPORT_LOG"}
	for _, line := range []*FleetOperationLine{badKind, membership, badTarget} {
		// Recheck at the write even if the candidate was selected earlier.
		n, err := applyFleetSettlement(db, &fleetSettlementRow{FleetOperationLine: *line}, verdict, false)
		require.NoError(t, err)
		require.Zero(t, n)
		require.NoError(t, db.First(line, line.ID).Error)
		require.False(t, line.Settlement.Valid)
		require.False(t, line.EvidenceRevision.Valid)
	}
	n, err := applyFleetSettlement(db, &importRows[0], verdict, false)
	require.NoError(t, err)
	require.Zero(t, n)
	require.NoError(t, db.First(importLine, importLine.ID).Error)
	require.False(t, importLine.EvidenceRevision.Valid)
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", importLine.OperationId).Update("kind", FleetKindConfigSet).Error)
	n, err = applyFleetSettlement(db, &importRows[0], verdict, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestFleetMaintenanceOnlyTouchesImplementedPlanShapes(t *testing.T) {
	api, ctx := fleetFixture(t, 0)
	db := api.RDB.DB(ctx)
	now := time.Now()
	legacy := seedExpiryOperation(t, api, ctx, "legacy", FleetDispatchReady, now)
	importOp := seedExpiryOperation(t, api, ctx, "import", FleetDispatchReady, now)
	require.NoError(t, db.Model(importOp).Updates(map[string]any{"kind": "devices.import", "driver_protocol": 2}).Error)
	newKind := seedExpiryOperation(t, api, ctx, "new-kind", FleetDispatchReady, now)
	future := seedExpiryOperation(t, api, ctx, "future", FleetDispatchReady, now)
	require.NoError(t, db.Model(future).Updates(map[string]any{"kind": FleetKindGroupsMembership, "driver_protocol": 3}).Error)
	foreignPlan := seedExpiryOperation(t, api, ctx, "foreign-snapshot", FleetDispatchReady, now)
	require.NoError(t, db.Model(newKind).Update("kind", FleetKindGroupsMembership).Error)
	require.NoError(t, db.Model(foreignPlan).Updates(map[string]any{
		"kind": FleetKindGroupsMembership, "driver_protocol": 2, "target_kind": fleetTargetKindSnapshot, "snapshot_id": 1,
	}).Error)
	_, _, err := api.fleetSnapshotPlanStep(ctx, foreignPlan.TenantId, foreignPlan.ID, nil, nil)
	requireFleetCode(t, err, FleetCodeConflict)
	var expiryIDs []uint
	require.NoError(t, fleetExpiryCandidates(db.Model(&FleetOperation{}), now).Pluck("id", &expiryIDs).Error)
	require.Contains(t, expiryIDs, legacy.ID)
	require.NotContains(t, expiryIDs, importOp.ID)
	count, err := api.ExpireFleetOperations(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.NoError(t, db.First(legacy, legacy.ID).Error)
	require.Equal(t, FleetDispatchAborted, legacy.Dispatch)
	require.NoError(t, db.First(importOp, importOp.ID).Error)
	require.Equal(t, FleetDispatchReady, importOp.Dispatch)
	_, err = api.AbortFleetOperation(ctx, importOp.Token, alice.Name)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.NoError(t, db.Model(importOp).Updates(map[string]any{
		"dispatch": FleetDispatchAborted, "lines_purged_at": now.Add(-2 * fleetTombstoneRetention),
	}).Error)
	_, err = api.AbortFleetOperation(ctx, future.Token, alice.Name)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.NoError(t, db.Model(future).Update("dispatch", FleetDispatchAborted).Error)
	require.NoError(t, db.Model(newKind).Update("dispatch", FleetDispatchAborted).Error)
	require.NoError(t, db.Model(foreignPlan).Updates(map[string]any{
		"dispatch": FleetDispatchAborted, "lines_purged_at": now.Add(-2 * fleetTombstoneRetention),
	}).Error)
	var retentionIDs []uint
	require.NoError(t, fleetRetentionProtocol(db.Model(&FleetOperation{})).Pluck("id", &retentionIDs).Error)
	require.Contains(t, retentionIDs, legacy.ID)
	require.NotContains(t, retentionIDs, importOp.ID)
	require.NoError(t, api.RetainFleetOperations(ctx, now))
	for _, op := range []*FleetOperation{newKind, future, foreignPlan, importOp} {
		require.NoError(t, db.First(op, op.ID).Error)
		var line FleetOperationLine
		require.NoError(t, db.Where("operation_id = ?", op.ID).First(&line).Error)
		require.Equal(t, FleetPostingPlanned, line.Posting)
	}
}

// A kind is drivable only at the driver protocol that stamps it: protocol-1 workers must never
// select a facets.set row, and a facets.set row is not drivable at any other protocol.
func TestFleetCanDriveMatchesKindToProtocol(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		protocol ledger.DriverProtocol
		want     bool
	}{
		{FleetKindConfigSet, 1, true},
		{FleetKindConfigSet, 2, control.Enforced},
		{FleetKindConfigSet, 3, false},
		{FleetKindFacetsSet, 2, true},
		{FleetKindFacetsSet, 1, false},
		{FleetKindFacetsSet, 0, false},
		{FleetKindFacetsSet, 3, false},
		{FleetKindDevicesSetEnabled, 2, true},
		{FleetKindDevicesSetEnabled, 1, false},
		{FleetKindDevicesSetEnabled, 3, false},
		{FleetKindGroupsMembership, 2, false},
		{FleetKindGroupsMembership, 1, false},
		{FleetKindGroupsMembership, 3, false},
	} {
		require.Equal(t, tc.want, fleetCanDrive(tc.kind, tc.protocol, fleetTargetKindDeviceList), "%s at protocol %d", tc.kind, tc.protocol)
	}
	require.False(t, fleetCanDrive(FleetKindFacetsSet, 2, fleetTargetKindSnapshot))
	require.False(t, fleetCanDrive(FleetKindGroupsMembership, 2, fleetTargetKindSnapshot))
}
