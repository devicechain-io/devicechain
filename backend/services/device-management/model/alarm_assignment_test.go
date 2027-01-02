// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// SQLite has no cycle triggers. Supply the pointer independently so a missing
// companion, a retained cleared cycle and a prepared alarm are all testable.
func assignmentRig(t *testing.T) (*Api, context.Context, *Alarm, AlarmAssignmentRequest) {
	t.Helper()
	api := newWithholdingTestApi(t)
	ctx := tenantCtx("t1")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec("CREATE TABLE alarm_cycle_owners (tenant_id TEXT, alarm_id INTEGER, live_alarm_id INTEGER, current_cycle_id TEXT)").Error)
	require.NoError(t, db.AutoMigrate(&alarmAssignmentChange{}))
	a := alarmOutboxSeed(t, api, ctx, "pump")
	require.NoError(t, db.Exec("INSERT INTO alarm_cycle_owners VALUES (?, ?, ?, ?)", "t1", a.ID, a.ID, "cycle").Error)
	actor := int64(11)
	return api, ctx, a, AlarmAssignmentRequest{Token: a.Token, CycleID: "cycle", ActorMembershipID: actor, TargetMembershipID: &actor}
}

func TestAlarmAssignmentHistory(t *testing.T) {
	api, ctx, a, req := assignmentRig(t)
	db := api.RDB.DB(ctx)
	before := new(Alarm)
	require.NoError(t, db.First(before, a.ID).Error)
	rev, err := api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 1, rev)
	req.ExpectedRevision = rev
	next := int64(22)
	req.TargetMembershipID = &next
	rev, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 2, rev)
	current, err := api.AlarmAssignmentsFor(ctx, []uint{a.ID})
	require.NoError(t, err)
	require.Equal(t, AlarmAssignment{AlarmID: a.ID, CycleID: "cycle", Revision: rev, MembershipID: &next}, current[a.ID])

	req.ExpectedRevision = rev
	req.TargetMembershipID = nil
	rev, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 3, rev)
	current, err = api.AlarmAssignmentsFor(ctx, []uint{a.ID})
	require.NoError(t, err)
	require.Equal(t, AlarmAssignment{AlarmID: a.ID, CycleID: "cycle", Revision: rev}, current[a.ID])

	var changes []alarmAssignmentChange
	require.NoError(t, db.Order("revision").Find(&changes).Error)
	require.Len(t, changes, 3)
	var owner *int64
	for i, change := range changes {
		require.Equal(t, int64(i+1), change.Revision)
		require.Equal(t, req.ActorMembershipID, change.ActorMembershipID)
		require.Equal(t, owner, change.PreviousMembershipID)
		require.Equal(t, []*int64{&req.ActorMembershipID, &next, nil}[i], change.NewMembershipID)
		require.False(t, change.ChangedAt.IsZero())
		owner = change.NewMembershipID
	}
	var after Alarm
	require.NoError(t, db.First(&after, a.ID).Error)
	require.Equal(t, before.ContributorVersion, after.ContributorVersion)
	require.Equal(t, *before, after)
}

func TestAlarmAssignmentStaleRevision(t *testing.T) {
	api, ctx, _, req := assignmentRig(t)
	original := req
	_, err := api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	req.TargetMembershipID = nil
	_, err = api.SetAlarmAssignment(ctx, req)
	require.ErrorIs(t, err, ErrAlarmAssignmentMoved)
	req.ExpectedRevision = 1
	_, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	// Empty again, but an old take must not replay across the release.
	_, err = api.SetAlarmAssignment(ctx, original)
	require.ErrorIs(t, err, ErrAlarmAssignmentMoved)
	original.ExpectedRevision = 2
	_, err = api.SetAlarmAssignment(ctx, original)
	require.NoError(t, err)
}

func TestAlarmAssignmentNoChange(t *testing.T) {
	api, ctx, _, req := assignmentRig(t)
	other := int64(22)
	req.TargetMembershipID = &other
	_, err := api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	req.ExpectedRevision = 1
	_, err = api.SetAlarmAssignment(ctx, req)
	require.ErrorIs(t, err, ErrAlarmAssignmentUnchanged)
	req.TargetMembershipID = &req.ActorMembershipID
	_, err = api.SetAlarmAssignment(ctx, req)
	require.ErrorIs(t, err, ErrAlarmAssignmentMoved)
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&alarmAssignmentChange{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestAlarmAssignmentCleared(t *testing.T) {
	api, ctx, a, req := assignmentRig(t)
	require.NoError(t, api.RDB.DB(ctx).Model(a).Update("state", AlarmStateCleared).Error)
	_, err := api.SetAlarmAssignment(ctx, req)
	require.ErrorIs(t, err, ErrAlarmAssignmentMoved)
	rows, err := api.AlarmAssignmentsFor(ctx, []uint{a.ID})
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestAlarmAssignmentVisibility(t *testing.T) {
	api, ctx, a, req := assignmentRig(t)
	foreign := core.WithTenant(ctx, "other")
	b := alarmOutboxSeed(t, api, foreign, a.Token)
	require.NoError(t, api.RDB.DB(foreign).Exec("INSERT INTO alarm_cycle_owners VALUES (?, ?, ?, ?)", "other", b.ID, b.ID, "foreign").Error)
	req.CycleID = "foreign"
	_, err := api.SetAlarmAssignment(ctx, req)
	require.ErrorIs(t, err, ErrAlarmAssignmentMoved)
	req.CycleID = "cycle"
	_, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	ids := []uint{a.ID, b.ID}
	system := core.WithSystemContext(ctx)
	_, err = api.AlarmAssignmentsFor(system, ids)
	require.ErrorIs(t, err, core.ErrNoTenant)
	_, err = api.SetAlarmAssignment(system, req)
	require.ErrorIs(t, err, core.ErrNoTenant)
	rows, err := api.AlarmAssignmentsFor(foreign, ids)
	require.NoError(t, err)
	require.Equal(t, map[uint]AlarmAssignment{b.ID: {AlarmID: b.ID, CycleID: "foreign"}}, rows)

	hidden := caller(auth.AlarmRead)
	rows, err = api.AlarmAssignmentsFor(hidden, ids)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = api.SetAlarmAssignment(hidden, req)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	req.Token = "unknown"
	_, err = api.SetAlarmAssignment(hidden, req)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestAlarmAssignmentPreparing(t *testing.T) {
	api, ctx, a, req := assignmentRig(t)
	b := alarmOutboxSeed(t, api, ctx, "legacy")
	req.Token = b.Token
	_, err := api.SetAlarmAssignment(ctx, req)
	require.ErrorIs(t, err, ErrAlarmHistoryPreparing)
	rows, err := api.AlarmAssignmentsFor(ctx, []uint{a.ID, b.ID})
	require.NoError(t, err)
	require.Contains(t, rows, b.ID)
	require.Empty(t, rows[b.ID].CycleID)
	require.Equal(t, "cycle", rows[a.ID].CycleID)
	_, err = api.AlarmAssignmentsFor(ctx, make([]uint, rdb.MaxLookupKeys+1))
	require.Error(t, err)
}
