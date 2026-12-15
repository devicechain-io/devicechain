// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the real creation, posting and report transactions in the ordinary
// gate. Only the closed build gate and the SHADOW-only schema are substituted.
type claimsTestPolicy struct {
	controljournal.Policy
	ActivationEpoch int64
}

func claimsWriter(t *testing.T, e *postEnv) {
	t.Helper()
	require.False(t, control.Enforced)
	db := e.api.RDB.DB(core.WithSystemContext(e.ctx))
	require.NoError(t, db.AutoMigrate(&claimsTestPolicy{}, &controljournal.ActivationStage{}, &ControlClaimHead{}, &rdb.PurgedTenant{}))
	require.NoError(t, e.api.RDB.DB(e.ctx).Create(&claimsTestPolicy{Policy: controljournal.Policy{
		TenantId: "acme", Effective: control.ModeEnforce, Revision: 3}, ActivationEpoch: 17}).Error)

	forceClaimsWriter(t, "acme")
}

func forceClaimsWriter(t *testing.T, tenant string) {
	t.Helper()
	oldConfig, oldDrive, oldBoundary := fleetConfigSettlementSQL, fleetDrivableSQL, attributeBoundary
	t.Cleanup(func() {
		attributeClaimsEnabled = control.Enforced
		fleetConfigSettlementSQL, fleetDrivableSQL, attributeBoundary = oldConfig, oldDrive, oldBoundary
	})
	attributeClaimsEnabled = true
	fleetConfigSettlementSQL, fleetDrivableSQL = fleetProtocolSQL()
	attributeBoundary = func(_ *controljournal.Journal, row *controljournal.Row, active control.Activation, stamp control.PolicyStamp) control.Action {
		require.True(t, active.Verified)
		require.Equal(t, control.ModeEnforce, active.Mode)
		require.Equal(t, control.PolicyStamp{Tenant: tenant, Epoch: 17, Revision: 3}, stamp)
		require.Equal(t, active.PolicyStamp, stamp)
		require.Equal(t, row.TenantId, stamp.Tenant)
		require.Equal(t, "17:3:"+tenant, controlWriteMarker(stamp))
		row.Mode, row.PolicyRevision, row.PolicyRevisionSource = active.Mode, stamp.Revision, "DECISION"
		row.Action = control.ActionDefer
		switch row.Decision.Result {
		case control.OutcomeWouldRefuse:
			row.Action = control.ActionRefuse
		case control.OutcomeAdmitted, control.OutcomeManualOverHold:
			row.Action = control.ActionContinue
		}
		return row.Action
	}
}

func claimsPost(t *testing.T) *postEnv {
	t.Helper()
	e := postFixture(t, "old", false)
	require.EqualValues(t, 1, e.op.DriverProtocol)
	claimsWriter(t, e)
	value := "new"
	req := &FleetOperationCreateRequest{Token: "claims", Name: "claims", Kind: FleetKindConfigSet, DeviceTokens: []string{e.dev.Token},
		ConfigSet: &FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: &value}}
	e = startFacetFleet(t, e, req)
	require.EqualValues(t, 2, e.op.DriverProtocol)
	return e
}

func TestClaimsPostAndSettle(t *testing.T) {
	e := claimsPost(t)
	db := e.api.RDB.DB(e.ctx)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	line := e.reload(t)
	require.True(t, line.PostedRevision.Valid)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	queue := e.api.controlObserver().queue
	require.Len(t, queue, 1)
	rows := (<-queue).audit.controlRows
	require.Len(t, rows, 1)
	require.Equal(t, fmt.Sprintf("fleet/%d", line.ID), rows[0].EffectID)
	require.Equal(t, control.OutcomeAdmitted, rows[0].Decision.Result)
	require.Equal(t, control.ActionContinue, rows[0].Action)
	require.EqualValues(t, 3, rows[0].PolicyRevision)
	require.Equal(t, control.KindBulk, rows[0].Kind)
	settlementReport(t, db, &line, line.PostedRevision.Int64, "APPLIED", "REPORT")
	n, err := e.api.ReconcileFleetLines(e.ctx, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, string(ledger.SettlementConfirmed), e.reload(t).Settlement.String)
}

func TestClaimsRequirementByOperation(t *testing.T) {
	e := postFixture(t, "old", false)
	claimsWriter(t, e)
	require.False(t, fleetRequiresControlClaims(e.op), "legacy config.set")

	require.NoError(t, e.api.RDB.DB(core.WithSystemContext(e.ctx)).AutoMigrate(&FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
	f := seedSnapshotPlanner(t, e.api, e.ctx, 1, true)
	snapshot, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.True(t, fleetIsSnapshotPlan(snapshot))
	require.False(t, fleetRequiresControlClaims(snapshot), "snapshot config.set already needs protocol 2 for planning")

	for _, kind := range []string{FleetKindFacetsSet, "future.kind"} {
		op := &FleetOperation{Kind: kind, TargetKind: fleetTargetKindDeviceList, DriverProtocol: 2}
		require.False(t, fleetRequiresControlClaims(op), kind)
	}
	// An older writer's NULL keeps the explicit-list protocol rule; a recorded value wins over it.
	require.True(t, fleetRequiresControlClaims(&FleetOperation{Kind: FleetKindConfigSet, TargetKind: fleetTargetKindDeviceList, DriverProtocol: 2}))
	require.True(t, fleetRequiresControlClaims(&FleetOperation{Kind: FleetKindFacetsSet, TargetKind: fleetTargetKindDeviceList, DriverProtocol: 3}))
	require.False(t, fleetRequiresControlClaims(&FleetOperation{Kind: FleetKindConfigSet, TargetKind: fleetTargetKindDeviceList, DriverProtocol: 2,
		ClaimsRequired: sql.NullBool{Valid: true}}))
	require.True(t, fleetRequiresControlClaims(&FleetOperation{Kind: FleetKindConfigSet, TargetKind: fleetTargetKindSnapshot, DriverProtocol: 7,
		ClaimsRequired: sql.NullBool{Bool: true, Valid: true}}))
}

func TestClaimsDeferredDependencyClock(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	claimsWriter(t, e.postEnv)
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	start := e.now
	require.Equal(t, FleetHoldPostError, e.drive(t).Hold)
	var line FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", e.op.ID).First(&line).Error)
	require.Equal(t, "CONTROL_DEFERRED", line.LastErrorCode)
	e.now = line.NextAttemptAt.Time.Add(-time.Millisecond)
	require.Equal(t, FleetHoldPostError, e.drive(t).Hold)
	e.now = start.Add(24 * time.Hour)
	require.Equal(t, FleetPauseDependency, e.drive(t).Paused)
}

func TestClaimsFacetReservationSurvivesProjectionLoss(t *testing.T) {
	e := facetFleetFixture(t)
	_, err := e.api.AbortFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	declareFleetFacet(t, e, "score", "LONG")
	legacy := startFacetFleet(t, e, facetFleetRequest("legacy", "score", "LONG", "1", e.dev.Token))
	oldSQL := fleetDrivableSQL
	claimsWriter(t, e)
	db := e.api.RDB.DB(e.ctx)
	req := facetFleetRequest("claims", "score", "LONG", "2", e.dev.Token)
	e = startFacetFleet(t, e, req)
	_, err = e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&controljournal.Policy{}).Error)
	require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: "CONTROL_DEFERRED"}, e.post(t))
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
	replay, err := e.api.CreateFleetOperation(e.ctx, req, "creator")
	require.NoError(t, err)
	require.EqualValues(t, 3, replay.DriverProtocol)
	var ids []uint
	require.NoError(t, db.Model(&FleetOperation{}).Where("kind = ?", FleetKindFacetsSet).Where("("+oldSQL+")").Pluck("id", &ids).Error)
	require.Equal(t, []uint{legacy.op.ID}, ids)
	require.NoError(t, db.Model(&FleetOperation{}).Where("kind = ?", FleetKindFacetsSet).Scopes(fleetDrivableScope).Pluck("id", &ids).Error)
	require.ElementsMatch(t, []uint{legacy.op.ID, e.op.ID}, ids)
	require.Equal(t, FleetPosted, legacy.post(t).Outcome)
}

// A reservation an older release wrote carries no claims_required column.
// Its explicit-list claims protocol is the only record that it needed claims,
// so losing the projection must hold it exactly as it held on that release.
func TestClaimsOldWriterReservationSurvivesProjectionLoss(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) *postEnv
	}{
		{"config.set", claimsPost},
		{"facets.set", func(t *testing.T) *postEnv {
			e := facetFleetFixture(t)
			_, err := e.api.AbortFleetOperation(e.ctx, e.op.Token, alice.Name)
			require.NoError(t, err)
			declareFleetFacet(t, e, "score", "LONG")
			claimsWriter(t, e)
			e = startFacetFleet(t, e, facetFleetRequest("claims", "score", "LONG", "2", e.dev.Token))
			require.EqualValues(t, 3, e.op.DriverProtocol)
			return e
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := tc.setup(t)
			db := e.api.RDB.DB(e.ctx)
			require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", e.op.ID).Update("claims_required", nil).Error)
			var op FleetOperation
			require.NoError(t, db.Where("id = ?", e.op.ID).First(&op).Error)
			require.False(t, op.ClaimsRequired.Valid, "fixture must look like an older writer's reservation")
			require.True(t, fleetRequiresControlClaims(&op))
			require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&controljournal.Policy{}).Error)
			require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: "CONTROL_DEFERRED"}, e.post(t))
			line := e.reload(t)
			require.Equal(t, FleetPostingPlanned, line.Posting)
			require.Equal(t, "CONTROL_DEFERRED", line.LastErrorCode)
			require.False(t, line.PostedRevision.Valid)
		})
	}
}

func TestClaimsMissingActivationRetries(t *testing.T) {
	e := claimsPost(t)
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("tenant_id = ?", "acme").Delete(&controljournal.Policy{}).Error)
	require.Equal(t, FleetPostRetry, e.post(t).Outcome)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
}

func TestClaimsRefuseAndNeverSettle(t *testing.T) {
	e := claimsPost(t)
	_, err := e.api.PlaceControlHold(e.ctx, deviceHold(e.dev.Token))
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: control.CodeControlHold}, e.post(t))
	line := e.reload(t)
	require.Equal(t, FleetPostingRefused, line.Posting)
	require.Equal(t, control.CodeControlHold, line.Code)
	require.False(t, line.PostedRevision.Valid)
	_, found := attrOf(t, e)
	require.False(t, found)
	require.Empty(t, e.api.controlObserver().queue)
	db := e.api.RDB.DB(e.ctx)
	// A real refused candidate must return before issuing even a conditional UPDATE.
	recorded, calls := fleetRecordedPG(t)
	n, err := applyFleetSettlement(recorded.RDB.DB(e.ctx), &fleetSettlementRow{FleetOperationLine: line}, ledger.Verdict{}, true)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, calls.calls)
	settlementReport(t, db, &line, 1, "APPLIED", "REPORT")
	for _, pass := range []func() (int64, error){
		func() (int64, error) { return e.api.ReconcileFleetLines(e.ctx, true) },
		func() (int64, error) { return e.api.DeadlineFleetLines(e.ctx) },
		func() (int64, error) {
			// A stale candidate must also lose at the conditional UPDATE.
			line.Posting = FleetPostingPosted
			return applyFleetSettlement(db, &fleetSettlementRow{FleetOperationLine: line}, ledger.Verdict{}, true)
		},
	} {
		n, err := pass()
		require.NoError(t, err)
		require.Zero(t, n)
	}
	require.False(t, e.reload(t).Settlement.Valid)
}

func TestClaimsUncertaintyRetriesLegacyLine(t *testing.T) {
	e := postFixture(t, "old", false)
	claimsWriter(t, e)
	db := e.api.RDB.DB(e.ctx)
	stage := &controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}
	require.NoError(t, db.Create(stage).Error)
	require.Equal(t, FleetPostRetry, e.post(t).Outcome)
	require.NoError(t, db.Delete(stage).Error)
	require.NoError(t, db.Create(&ControlClaimHead{TenantId: "acme", Generation: 1, RequiredProtocol: controlClaimProtocol + 1}).Error)
	require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: "CONTROL_DEFERRED"}, e.post(t))
	line := e.reload(t)
	require.Equal(t, FleetPostingPlanned, line.Posting)
	require.EqualValues(t, 2, line.Attempts)
	_, found := attrOf(t, e)
	require.False(t, found)
	require.NoError(t, db.Model(&ControlClaimHead{}).Where("tenant_id = ?", "acme").Update("required_protocol", controlClaimProtocol).Error)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
}

func TestClaimsPatchPreflightAndHoldConversion(t *testing.T) {
	e := postFixture(t, "old", false)
	claimsWriter(t, e)
	req := deviceHold(e.dev.Token)
	req.Points = []control.Point{{Kind: control.PointKey, Name: "z"}}
	hold, err := e.api.PlaceControlHold(e.ctx, req)
	require.NoError(t, err)
	stamp := attributeStampFor(e.ctx)
	require.Equal(t, stamp.Writer, hold.HolderRef)
	principal := strings.TrimPrefix(stamp.Writer, control.WriterPrincipalPrefix)
	convert := func(name string) *ControlClaim {
		got, err := e.api.convertControlHoldOnAccessLoss(e.ctx, hold.Token, name)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, hold.HolderRef, convert("unrelated").HolderRef)
	got := convert(principal)
	require.Equal(t, "TENANT", got.HolderKind)
	require.Equal(t, "tenant:acme", got.HolderRef)
	require.Equal(t, hold.CreatedBy, got.CreatedBy)
	require.True(t, got.LiveAt(controlNow()))
	require.True(t, got.LeaseUntil.Equal(hold.LeaseUntil))
	convert(principal)
	require.Equal(t, hold.AcquiredGeneration+1, controlGeneration(t, e.api, e.ctx))

	value := "changed"
	patch := AttributePatch{{Scope: "SHARED", Key: "a", ValueType: "STRING", Value: &value, LastUpdated: time.Now()},
		{Scope: "SHARED", Key: "z", Unset: true}}
	write := func(kind control.Kind) (*AttributeReceipt, error) {
		var receipt *AttributeReceipt
		err := e.api.runDeviceAttributeTx(e.ctx, "restore", func(tx *gorm.DB) error {
			var err error
			receipt, err = e.api.applyAttributePatchTx(e.ctx, tx, "device", e.dev.ID, patch, stamp, attributeControlAttempt{kind: kind})
			if err != nil {
				var count int64
				require.NoError(t, tx.Model(&EntityAttribute{}).Where("attr_key = ?", "a").Count(&count).Error)
				require.Zero(t, count, "the earlier key must not be written even inside the transaction")
			}
			return err
		})
		return receipt, err
	}
	_, err = write(control.KindBulk)
	var refusal *ConfigurationRefusal
	require.True(t, errors.As(err, &refusal), "%v", err)
	require.Equal(t, control.CodeControlHold, refusal.Code)
	receipt, err := write(control.KindDirect)
	require.NoError(t, err)
	require.Len(t, receipt.controlRows, 2)
	require.Equal(t, control.OutcomeManualOverHold, receipt.controlRows[1].Decision.Result)
	require.Equal(t, hold.Token, receipt.controlRows[1].Decision.ClaimToken)
}
