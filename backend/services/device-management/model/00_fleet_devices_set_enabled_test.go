// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

func enabledFleetRequest(token string, enabled bool, devices ...string) *FleetOperationCreateRequest {
	return &FleetOperationCreateRequest{Token: token, Name: token, Kind: FleetKindDevicesSetEnabled, DeviceTokens: devices,
		DevicesSetEnabled: &FleetDevicesSetEnabledIntent{Enabled: enabled}}
}

func TestEnabledFleetAdmissionAndReplay(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	db := api.RDB.DB(ctx)
	require.True(t, ledger.Executable("devices.setEnabled"))
	req := enabledFleetRequest("off", false, " d1 ", "d1", "other1", "missing")
	plan, err := api.PlanFleetOperation(ctx, req)
	require.NoError(t, err)
	require.Equal(t, `{"enabled":false}`, plan.Intent)
	require.Equal(t, 1, plan.Admitted)
	require.Equal(t, []FleetPlanRefusal{{2, "other1", FleetLineTargetNotFound}, {3, "missing", FleetLineTargetNotFound}}, plan.Refusals)
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeNotActivated)
	armed(t)
	orphan := &AttributeGeneration{DeviceId: 999999, Scope: "SHARED", AttrKey: "k", Generation: 1}
	require.NoError(t, db.Create(orphan).Error)
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeNotActivated)
	var count int64
	require.NoError(t, db.Model(&FleetOperation{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Where("device_id = ?", orphan.DeviceId).Delete(&AttributeGeneration{}).Error)
	op, err := api.CreateFleetOperation(ctx, req, "creator")
	require.NoError(t, err)
	require.Equal(t, plan.ContractDigest, op.ContractDigest)
	require.Equal(t, plan.RequestDigest, op.RequestDigest)
	require.Equal(t, int32(2), op.DriverProtocol)
	require.Equal(t, fleetTargetKindDeviceList, op.TargetKind)
	// Replaying a sealed request must not readmit or resolve the targets again.
	require.NoError(t, db.Where("token = ?", "d1").Delete(&Device{}).Error)
	require.NoError(t, db.Create(&AttributeGeneration{DeviceId: 999998, Scope: "SHARED", AttrKey: "k", Generation: 1}).Error)
	replayed, err := api.CreateFleetOperation(ctx, req, "creator")
	require.NoError(t, err)
	require.Equal(t, op.ID, replayed.ID)
	require.Equal(t, op.ContractDigest, replayed.ContractDigest)
	req.DevicesSetEnabled.Enabled = true
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeConflict)
}

func TestEnabledFleetOnlyAcceptsItsOwnIntent(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	for _, kind := range []string{FleetKindConfigSet, FleetKindFacetsSet, FleetKindDevicesSetEnabled} {
		for _, other := range []*FleetOperationCreateRequest{setReq("c", "d1"), facetFleetRequest("f", "site", "STRING", "a", "d1")} {
			if kind != FleetKindDevicesSetEnabled && kind != other.Kind {
				continue
			}
			other.Kind = kind
			other.DevicesSetEnabled = &FleetDevicesSetEnabledIntent{Enabled: true}
			_, err := api.PlanFleetOperation(ctx, other)
			requireFleetCode(t, err, FleetCodeInvalidRequest)
		}
	}
	req := enabledFleetRequest("missing", false, "d1")
	req.DevicesSetEnabled = nil
	_, err := api.PlanFleetOperation(ctx, req)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
}

func TestEnabledFleetPostAndReplay(t *testing.T) {
	base := postFixture(t, "config", false)
	require.Equal(t, FleetPosted, base.post(t).Outcome)
	e := startFacetFleet(t, base, enabledFleetRequest("off", false, base.dev.Token))
	db := e.api.RDB.DB(e.ctx)
	_, candidates, drive, err := prevReleaseFleetSelections(db, e.op.Token, time.Now())
	require.NoError(t, err)
	require.Empty(t, candidates)
	require.Empty(t, drive)
	// Freeze the previous protocol-2 build's allowlist too. A ceiling alone is insufficient.
	var old, current []uint
	require.NoError(t, db.Model(&FleetOperation{}).Where("target_kind = ? AND ((kind = ? AND driver_protocol = ?) OR (kind = ? AND driver_protocol = ?))",
		"DEVICE_LIST", "config.set", 1, "facets.set", 2).Pluck("id", &old).Error)
	require.Equal(t, []uint{base.op.ID}, old)
	require.NoError(t, db.Model(&FleetOperation{}).Scopes(fleetDrivableScope).Pluck("id", &current).Error)
	require.ElementsMatch(t, []uint{base.op.ID, e.op.ID}, current)
	kicker := &recordingKicker{err: errors.New("offline")}
	evictions, roster, desired := &captureEvictor{}, &captureRoster{}, &recordingDesired{}
	e.api.SessionKicker, e.api.CacheEvictor = kicker, evictions
	e.api.DeviceRosterPublisher, e.api.DeviceDesiredPublisher = roster, desired
	var off Device
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.NoError(t, db.First(&off, e.dev.ID).Error)
	require.True(t, off.IsDisabled())
	require.True(t, off.ExpectedSince.Valid)
	require.EqualValues(t, 2, off.StateGeneration.Int64)
	require.Len(t, kicker.calls, 1)
	require.Equal(t, e.op.TenantId, kicker.calls[0].tenant)
	require.Equal(t, []string{off.Token}, kicker.calls[0].tokens)
	var pending int64
	require.NoError(t, db.Model(&PendingSessionKick{}).Count(&pending).Error)
	require.EqualValues(t, 1, pending)
	require.Len(t, evictions.credentialEvicts, 1)
	require.Equal(t, []string{off.Token}, evictions.deviceTokenEvicts)
	require.Len(t, roster.events, 1)
	require.True(t, roster.events[0].Disabled)
	require.EqualValues(t, off.ID, roster.events[0].DeviceIncarnation)
	require.Equal(t, &off.StateGeneration.Int64, roster.events[0].StateGeneration)
	require.Empty(t, desired.snapshot())

	line := e.reload(t)
	require.Equal(t, "SERVER_APPLIED", line.Settlement.String)
	require.True(t, line.SettledAt.Valid)
	// One UPDATE stamps both, but PostgreSQL's clock_timestamp() reads the clock for each column,
	// so settled_at can be the later one, by no more than the post's 3 s statement timeout.
	require.False(t, line.SettledAt.Time.Before(line.PostedAt.Time))
	require.WithinDuration(t, line.PostedAt.Time, line.SettledAt.Time, 3*time.Second)
	require.False(t, line.PostedRevision.Valid || line.SettleBy.Valid || line.EvidenceRevision.Valid)
	require.JSONEq(t, `{"present":true,"valueType":"BOOLEAN","value":"true","generation":1}`, line.Prior.String)
	require.JSONEq(t, `{"present":true,"valueType":"BOOLEAN","value":"false","generation":2}`, line.PostedValue.String)
	progress, err := e.api.FleetOperationProgressOf(e.ctx, e.op)
	require.NoError(t, err)
	require.Equal(t, &FleetOperationProgress{Posted: 1, ServerApplied: 1}, progress)
	done, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.True(t, done.Dispatched)
	closed, err := e.api.FleetOperationByToken(e.ctx, e.op.Token)
	require.NoError(t, err)
	require.Equal(t, fleetEvidenceClosedText, closed.Evidence)

	same := startFacetFleet(t, base, enabledFleetRequest("still-off", false, off.Token))
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: FleetLineEnabledUnchanged}, same.post(t))
	skipped := same.reload(t)
	require.Equal(t, string(ledger.PostingSkipped), skipped.Posting)
	require.False(t, skipped.Settlement.Valid || skipped.Prior.Valid || skipped.PostedValue.Valid)
	var unchanged Device
	require.NoError(t, db.First(&unchanged, off.ID).Error)
	require.Equal(t, off.DisabledAt, unchanged.DisabledAt)
	require.Equal(t, off.StateGeneration, unchanged.StateGeneration)
	require.Len(t, kicker.calls, 1)
	_, err = e.api.AbortFleetOperation(e.ctx, same.op.Token, alice.Name)
	require.NoError(t, err)

	on := startFacetFleet(t, base, enabledFleetRequest("on", true, off.Token))
	require.Equal(t, FleetPosted, on.post(t).Outcome)
	var enabled Device
	require.NoError(t, db.First(&enabled, off.ID).Error)
	require.False(t, enabled.IsDisabled())
	require.True(t, enabled.ExpectedSince.Time.After(off.ExpectedSince.Time))
	require.EqualValues(t, 3, enabled.StateGeneration.Int64)
	require.NoError(t, db.Model(&PendingSessionKick{}).Count(&pending).Error)
	require.Zero(t, pending)
	require.Len(t, roster.events, 2)
	require.True(t, roster.events[1].Enabled)
	require.EqualValues(t, enabled.ID, roster.events[1].DeviceIncarnation)
	require.Equal(t, &enabled.StateGeneration.Int64, roster.events[1].StateGeneration)
	require.Len(t, desired.snapshot(), 1)
	require.Len(t, evictions.credentialEvicts, 2)
	require.Equal(t, []string{off.Token, off.Token}, evictions.deviceTokenEvicts)
	aborted, err := e.api.AbortFleetOperation(e.ctx, on.op.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, fleetEvidenceClosedText, aborted.Evidence)
}

func TestEnabledFleetLostClaimRollsBackDeviceAndKick(t *testing.T) {
	base := postFixture(t, "config", false)
	e := startFacetFleet(t, base, enabledFleetRequest("off", false, base.dev.Token))
	kicker, roster, evictions := &recordingKicker{}, &captureRoster{}, &captureEvictor{}
	e.api.SessionKicker, e.api.DeviceRosterPublisher, e.api.CacheEvictor = kicker, roster, evictions
	cancelFromInside(e, "claim")
	t.Cleanup(func() { fleetPostHook = nil })
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	var dev Device
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.First(&dev, e.dev.ID).Error)
	require.False(t, dev.IsDisabled())
	require.Equal(t, e.dev.StateGeneration, dev.StateGeneration)
	var count int64
	require.NoError(t, db.Model(&PendingSessionKick{}).Count(&count).Error)
	require.Zero(t, count)
	require.Empty(t, kicker.calls)
	require.Empty(t, roster.events)
	require.Empty(t, evictions.deviceTokenEvicts)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
}

func TestEnabledFleetRejectsCorruptIntentAndForeignTarget(t *testing.T) {
	base := postFixture(t, "config", false)
	e := startFacetFleet(t, base, enabledFleetRequest("off", false, base.dev.Token))
	db := e.api.RDB.DB(e.ctx)
	for _, raw := range []string{`{}`, `null`, `{"enabled":null}`, `{"enabled":true,"enabled":false}`, `{"enabled":false,"other":true}`} {
		require.NoError(t, db.Model(e.op).Update("intent", raw).Error)
		_, err := e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
		require.Error(t, err, raw)
		require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
	}
	require.NoError(t, db.Model(e.op).Update("intent", `{"enabled":false}`).Error)
	foreign := e.api.RDB.DB(core.WithTenant(e.ctx, "other"))
	other := &Device{DeviceTypeId: e.dev.DeviceTypeId}
	other.Token = e.dev.Token
	require.NoError(t, foreign.Create(other).Error)
	require.NoError(t, db.Model(&e.line).Update("target_id", other.ID).Error)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: FleetLineTargetGone}, e.post(t))
	require.NoError(t, foreign.First(other, other.ID).Error)
	require.False(t, other.IsDisabled())
	var local Device
	require.NoError(t, db.First(&local, e.dev.ID).Error)
	require.False(t, local.IsDisabled())
}

// A devices.setEnabled line is settled by the server when it posts, so its plans add no open
// evidence: a tenant at its evidence budget can still start one.
func TestEnabledBulkStartAddsNoEvidenceExposure(t *testing.T) {
	restoreAdmissionBudgets(t)
	base := postFixture(t, "config", false)
	fleetAdmissionBudgets.tenantEvidenceOpen = 0
	fleetAdmissionBudgets.instanceEvidenceOpen = 0
	e := startFacetFleet(t, base, enabledFleetRequest("off", false, base.dev.Token))
	require.Equal(t, FleetDispatchRunning, e.op.Dispatch)
	open, err := fleetEvidenceOpenCount(e.api.RDB.DB(e.ctx), e.op)
	require.NoError(t, err)
	require.Zero(t, open)
}

// Retention reaches the kind only while it stays in the drivable predicate.
func TestEnabledFleetIsInRetentionScope(t *testing.T) {
	base := postFixture(t, "config", false)
	e := startFacetFleet(t, base, enabledFleetRequest("off", false, base.dev.Token))
	var ids []uint
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FleetOperation{}).Scopes(fleetRetentionProtocol).Pluck("id", &ids).Error)
	require.Contains(t, ids, e.op.ID)
}
