// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func membershipRequest(token, action string, devices ...string) *FleetOperationCreateRequest {
	return &FleetOperationCreateRequest{Token: token, Name: token, Kind: FleetKindGroupsMembership, DeviceTokens: devices,
		GroupsMembership: &FleetGroupsMembershipIntent{GroupToken: "north", Action: action}}
}

func seedFleetGroup(t *testing.T, db *gorm.DB, token string) *EntityGroup {
	t.Helper()
	group := &EntityGroup{MembershipMode: "static", MemberType: "device"}
	group.Token = token
	require.NoError(t, db.Create(group).Error)
	return group
}

func TestFleetMembershipAdmissionAndReplay(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	require.True(t, ledger.Executable(FleetKindGroupsMembership))
	require.Contains(t, FleetOperationKindAvailability(ledger.ExecutableKinds(), false), FleetKindAvailability{FleetKindGroupsMembership, 2, true})
	require.False(t, fleetCanDrive(FleetKindGroupsMembership, 1, fleetTargetKindDeviceList))
	require.False(t, fleetCanDrive(FleetKindGroupsMembership, 3, fleetTargetKindDeviceList))
	require.False(t, fleetCanDrive(FleetKindGroupsMembership, 2, fleetTargetKindSnapshot))
	api, ctx := fleetFixture(t, 1)
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.AutoMigrate(&EntityGroup{}, &EntityRelationshipType{}))
	req := membershipRequest("join", "ADD", " d1 ", "d1", "other1", "missing", "")
	seedFleetGroup(t, api.RDB.DB(core.WithTenant(ctx, "globex")), "north")
	_, err := api.PlanFleetOperation(ctx, req)
	requireFleetCode(t, err, FleetLineGroupUnavailable)
	_, err = api.PlanFleetOperation(core.WithSystemContext(ctx), req)
	require.ErrorIs(t, err, core.ErrNoTenant)
	group := seedFleetGroup(t, db, "north")
	req.GroupsMembership.GroupToken = " north "
	plan, err := api.PlanFleetOperation(ctx, req)
	require.NoError(t, err)
	require.Equal(t, `{"action":"ADD","groupToken":"north"}`, plan.Intent)
	require.Equal(t, 1, plan.Admitted)
	require.Equal(t, []FleetPlanRefusal{{2, "other1", FleetLineTargetNotFound}, {3, "missing", FleetLineTargetNotFound}, {4, "", FleetLineTargetNotFound}}, plan.Refusals)
	for _, model := range []any{&EntityRelationshipType{}, &FleetOperation{}} {
		var n int64
		require.NoError(t, db.Model(model).Count(&n).Error)
		require.Zero(t, n)
	}
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeNotActivated)
	armed(t)
	req.GroupsMembership.GroupToken = "north"
	op, err := api.CreateFleetOperation(ctx, req, "creator")
	require.NoError(t, err)
	require.Equal(t, int32(2), op.DriverProtocol)
	require.Equal(t, fleetTargetKindDeviceList, op.TargetKind)
	require.Equal(t, plan.ContractDigest, op.ContractDigest)
	require.Equal(t, plan.PlanDigest, op.PlanDigest)
	require.Equal(t, plan.RequestDigest, op.RequestDigest)

	// Interrupt a second create between the reservation and writing its lines.
	req.Token = "interrupted"
	n, err := normalizeFleetRequest(req)
	require.NoError(t, err)
	reservation, err := api.fleetCreateStepOne(ctx, "acme", req, n, plan, "creator")
	require.NoError(t, err)
	require.NoError(t, db.Delete(group).Error)
	for _, original := range []*FleetOperation{reservation, op} {
		req.Token = original.Token
		replay, err := api.CreateFleetOperation(ctx, req, "creator")
		require.NoError(t, err)
		require.Equal(t, original.ID, replay.ID)
		require.Equal(t, FleetDispatchReady, replay.Dispatch)
		require.Equal(t, plan.ContractDigest, replay.ContractDigest)
	}
	req.GroupsMembership.Action = "REMOVE"
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeConflict)
	req.Token = "fresh"
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetLineGroupUnavailable)
}

func TestFleetMembershipRejectsInvalidIntents(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	req := membershipRequest("join", "ADD", "d1")
	for _, other := range []*FleetOperationCreateRequest{setReq("c", "d1"), facetFleetRequest("f", "a", "STRING", "b", "d1"), enabledFleetRequest("e", false, "d1")} {
		other.GroupsMembership = req.GroupsMembership
		for _, kind := range []string{other.Kind, FleetKindGroupsMembership} {
			other.Kind = kind
			_, err := normalizeFleetRequest(other)
			requireFleetCode(t, err, FleetCodeInvalidRequest)
		}
	}
	for _, intent := range []*FleetGroupsMembershipIntent{nil, {"", "ADD"}, {"  ", "REMOVE"}, {"n\x00", "ADD"}, {"\xff", "ADD"},
		{strings.Repeat("a", 129), "ADD"}, {"north", ""}, {"north", "add"}, {"north", "TOGGLE"}} {
		req.GroupsMembership = intent
		_, err := normalizeFleetRequest(req)
		requireFleetCode(t, err, FleetCodeInvalidRequest)
	}
	_, err := normalizeFleetRequest(membershipRequest("none", "ADD"))
	requireFleetCode(t, err, FleetCodeInvalidRequest)
}

func membershipFixture(t *testing.T) (*postEnv, *EntityGroup) {
	t.Helper()
	e := postFixture(t, "config", false)
	// Release the fixture's dispatch slot before running ADD and REMOVE together.
	_, err := e.api.AbortFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	require.NoError(t, e.api.RDB.DB(core.WithSystemContext(e.ctx)).AutoMigrate(&EntityRelationshipType{}, &StaticMembershipGeneration{}))
	return e, seedFleetGroup(t, e.api.RDB.DB(e.ctx), "north")
}

func assertFleetMembership(t *testing.T, e *postEnv, group *EntityGroup, edges, generation int64) {
	t.Helper()
	db := e.api.RDB.DB(e.ctx)
	var count int64
	require.NoError(t, db.Model(&EntityRelationship{}).Where("source_id = ? AND target_id = ?", group.ID, e.dev.ID).Count(&count).Error)
	require.Equal(t, edges, count)
	got, err := staticDeviceMembershipGeneration(db, group.ID, e.dev.ID)
	require.NoError(t, err)
	require.Equal(t, generation, got)
}

func TestFleetMembershipPostEvidenceAndRetention(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	restoreAdmissionBudgets(t)
	base, group := membershipFixture(t)
	fleetAdmissionBudgets.tenantEvidenceOpen = 0
	fleetAdmissionBudgets.instanceEvidenceOpen = 0
	attrs, desired := &captureAttr{}, &recordingDesired{}
	base.api.DeviceAttributePublisher, base.api.DeviceDesiredPublisher = attrs, desired
	start := func(token, action string) *postEnv {
		return startFacetFleet(t, base, membershipRequest(token, action, base.dev.Token))
	}
	add := start("join", "ADD")
	require.False(t, fleetUsesDeviceReports(add.op))
	open, err := fleetEvidenceOpenCount(add.api.RDB.DB(add.ctx), add.op)
	require.NoError(t, err)
	require.Zero(t, open)
	settled := bulkMetrics.settled.WithLabelValues(string(ledger.SettlementServerApplied), bulkChangeNoBasis)
	before := testutil.ToFloat64(settled)
	require.Equal(t, FleetPosted, add.post(t).Outcome)
	require.Equal(t, FleetPostLostRace, add.post(t).Outcome)
	require.Equal(t, before+1, testutil.ToFloat64(settled))
	assertFleetMembership(t, add, group, 1, 1)
	line := add.reload(t)
	require.Equal(t, FleetPostingPosted, line.Posting)
	require.Equal(t, string(ledger.SettlementServerApplied), line.Settlement.String)
	require.True(t, line.SettledAt.Valid)
	require.Equal(t, line.PostedAt, line.SettledAt)
	require.False(t, line.PostedRevision.Valid || line.SettleBy.Valid || line.EvidenceRevision.Valid)
	require.JSONEq(t, `{"present":true,"valueType":"BOOLEAN","value":"false","generation":0}`, line.Prior.String)
	require.JSONEq(t, `{"present":true,"valueType":"BOOLEAN","value":"true","generation":1}`, line.PostedValue.String)
	done, err := add.api.DriveFleetOperation(add.ctx, add.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.True(t, done.Dispatched)
	closed, err := add.api.FleetOperationByToken(add.ctx, add.op.Token)
	require.NoError(t, err)
	require.Equal(t, fleetEvidenceClosedText, closed.Evidence)

	same := start("again", "ADD")
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: FleetLineMembershipUnchanged}, same.post(t))
	skipped := same.reload(t)
	require.False(t, skipped.Prior.Valid || skipped.PostedValue.Valid || skipped.Settlement.Valid)
	assertFleetMembership(t, same, group, 1, 1)
	_, err = same.api.AbortFleetOperation(same.ctx, same.op.Token, alice.Name)
	require.NoError(t, err)

	remove := start("leave", "REMOVE")
	require.Equal(t, FleetPosted, remove.post(t).Outcome)
	assertFleetMembership(t, remove, group, 0, 2)
	removed := remove.reload(t)
	require.JSONEq(t, line.PostedValue.String, removed.Prior.String)
	require.JSONEq(t, `{"present":true,"valueType":"BOOLEAN","value":"false","generation":2}`, removed.PostedValue.String)
	aborted, err := remove.api.AbortFleetOperation(remove.ctx, remove.op.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, fleetEvidenceClosedText, aborted.Evidence)
	require.Empty(t, attrs.events)
	require.Empty(t, desired.snapshot())
	require.Equal(t, before+2, testutil.ToFloat64(settled))
	require.NoError(t, add.api.RetainFleetOperations(add.ctx, closed.ClosedAt.Time.Add(fleetClosedRetention+time.Hour)))
	var count int64
	require.NoError(t, add.api.RDB.DB(add.ctx).Model(&FleetOperationLine{}).Where("operation_id = ?", add.op.ID).Count(&count).Error)
	require.Zero(t, count)
}

func TestFleetMembershipRollback(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	base, group := membershipFixture(t)
	e := startFacetFleet(t, base, membershipRequest("join", "ADD", base.dev.Token))
	cancelFromInside(e, "claim")
	t.Cleanup(func() { fleetPostHook = nil })
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
	assertFleetMembership(t, e, group, 0, 0)
	fleetPostHook = nil
	require.Equal(t, FleetPosted, e.post(t).Outcome)

	remove := startFacetFleet(t, base, membershipRequest("leave", "REMOVE", base.dev.Token))
	remove.lease.Deadline = time.Now().Add(1200 * time.Millisecond)
	fleetPostHook = func(stage string, tx *gorm.DB) {
		if stage == "claimed" {
			time.Sleep(time.Until(remove.lease.Deadline) + time.Millisecond)
		}
	}
	require.Equal(t, FleetPostLeaseExpired, remove.post(t).Outcome)
	require.Equal(t, FleetPostingPlanned, remove.reload(t).Posting)
	assertFleetMembership(t, remove, group, 1, 1)
}

func TestFleetMembershipGroupRevalidated(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	for name, update := range map[string]map[string]any{
		"deleted": {"deleted_at": time.Now()},
		"dynamic": {"membership_mode": "dynamic"},
		"scope":   {"access_scope_at": time.Now()},
		"area":    {"member_type": "area"},
	} {
		t.Run(name, func(t *testing.T) {
			base, group := membershipFixture(t)
			req := membershipRequest("join", "ADD", base.dev.Token)
			e := startFacetFleet(t, base, req)
			require.NoError(t, e.api.RDB.DB(e.ctx).Model(group).Updates(update).Error)
			_, err := e.api.PlanFleetOperation(e.ctx, req)
			requireFleetCode(t, err, FleetLineGroupUnavailable)
			require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: FleetLineGroupUnavailable}, e.post(t))
			require.Equal(t, FleetPostingRefused, e.reload(t).Posting)
			assertFleetMembership(t, e, group, 0, 0)
		})
	}
}

func TestFleetMembershipCorruptIntentAndReversal(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	base, group := membershipFixture(t)
	e := startFacetFleet(t, base, membershipRequest("join", "ADD", base.dev.Token))
	db := e.api.RDB.DB(e.ctx)
	check := func() {
		t.Helper()
		_, err := e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
		require.Error(t, err)
		require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
		assertFleetMembership(t, e, group, 0, 0)
	}
	original := e.op.Intent
	for _, raw := range []string{`{}`, `{"action":"OTHER","groupToken":"north"}`, `{"action":"ADD","groupToken":"north","other":1}`,
		`{"action":"REMOVE","action":"ADD","groupToken":"north"}`} {
		require.NoError(t, db.Model(e.op).Update("intent", raw).Error)
		check()
	}
	require.NoError(t, db.Model(e.op).Updates(map[string]any{"intent": original, "reversal_of": base.op.ID}).Error)
	check()
	require.NoError(t, db.Model(e.op).Update("reversal_of", nil).Error)
	require.NoError(t, db.Model(&e.line).Update("reverses_line_id", base.line.ID).Error)
	check()
}

func TestFleetMembershipDeviceErasure(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	for _, repair := range []bool{false, true} {
		base, group := membershipFixture(t)
		e := startFacetFleet(t, base, membershipRequest("join", "ADD", base.dev.Token))
		require.Equal(t, FleetPosted, e.post(t).Outcome)
		next := startFacetFleet(t, base, membershipRequest("leave", "REMOVE", base.dev.Token))
		e.api.skipFleetErasureForOldPodTest = repair
		deleted, err := e.api.DeleteDevice(e.ctx, e.dev.Token)
		require.NoError(t, err)
		require.True(t, deleted)
		if repair {
			require.False(t, e.reload(t).RedactedAt.Valid)
			require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: FleetLineTargetGone}, next.post(t))
			require.NoError(t, e.api.RepairFleetErasure(e.ctx))
		}
		line := e.reload(t)
		require.True(t, line.RedactedAt.Valid)
		require.Empty(t, line.TargetKey)
		require.False(t, line.Prior.Valid || line.PostedValue.Valid)
		require.Equal(t, "SERVER_APPLIED", line.Settlement.String)
		require.True(t, next.reload(t).RedactedAt.Valid)
		require.Equal(t, string(ledger.PostingSkipped), next.reload(t).Posting)
		assertFleetMembership(t, e, group, 0, 2)
	}
}

func TestFleetMembershipUnsupportedWorkerCanPauseAndErase(t *testing.T) {
	if !inFleetMembershipPreview(t) {
		return
	}
	base, group := membershipFixture(t)
	e := startFacetFleet(t, base, membershipRequest("join", "ADD", base.dev.Token))
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Model(e.op).Update("driver_protocol", 3).Error)
	require.Equal(t, FleetPostFenceRefused, e.post(t).Outcome)
	assertFleetMembership(t, e, group, 0, 0)
	paused, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchPaused, paused.Dispatch)
	_, err = e.api.PreviewFleetOperationResume(e.ctx, e.op.Token, nil)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	_, err = e.api.DeleteDevice(e.ctx, e.dev.Token)
	require.NoError(t, err)
	require.True(t, e.reload(t).RedactedAt.Valid)
}
