// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestAlarmOwnerPaging(t *testing.T) {
	api, ctx, first, req := assignmentRig(t)
	db := api.RDB.DB(ctx)
	_, err := api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	seed := func(token string) *Alarm {
		a := alarmOutboxSeed(t, api, ctx, token)
		require.NoError(t, db.Exec("INSERT INTO alarm_cycle_owners VALUES (?, ?, ?, ?)", "t1", a.ID, a.ID, token).Error)
		return a
	}
	free := seed("free")
	second := seed("second")
	req.Token, req.CycleID = second.Token, second.Token
	_, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	released := seed("released")
	req.Token, req.CycleID = released.Token, released.Token
	_, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	req.ExpectedRevision, req.TargetMembershipID = 1, nil
	_, err = api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	alarmOutboxSeed(t, api, core.WithTenant(ctx, "other"), "foreign")
	// Cycle identifiers are tenant-local. A foreign release with a later
	// revision must have no effect on the local latest assignment.
	require.NoError(t, api.RDB.DB(core.WithTenant(ctx, "other")).Create(&alarmAssignmentChange{
		CycleID: "cycle", Revision: 2, ActorMembershipID: 11, ChangedAt: tsec(20),
	}).Error)

	for _, tc := range []struct {
		filter AlarmOwnerFilter
		want   []uint
	}{
		{AlarmOwnerFilter{Mode: AlarmOwnerMine, MembershipID: 11}, []uint{second.ID, first.ID}},
		{AlarmOwnerFilter{Mode: AlarmOwnerMember, MembershipID: 11}, []uint{second.ID, first.ID}},
		{AlarmOwnerFilter{Mode: AlarmOwnerNobody}, []uint{released.ID, free.ID}},
	} {
		t.Run(string(tc.filter.Mode), func(t *testing.T) {
			for _, after := range []*string{nil, new(string)} {
				c := AlarmSearchCriteria{Owner: &tc.filter, After: after, Pagination: rdb.Pagination{PageNumber: 1, PageSize: 1}}
				for i, id := range tc.want {
					page, err := api.Alarms(ctx, c)
					require.NoError(t, err)
					require.EqualValues(t, 2, page.Pagination.TotalRecords)
					require.Len(t, page.Results, 1)
					require.Equal(t, id, page.Results[0].ID)
					if after != nil {
						require.Equal(t, i == 0, *page.Pagination.HasMore)
						c.After = page.EndCursor
					} else {
						c.PageNumber++
					}
				}
			}
			counts, err := api.AlarmCountsBySeverity(ctx, AlarmCountCriteria{Owner: &tc.filter}, nil)
			require.NoError(t, err)
			require.Equal(t, []AlarmSeverityCount{{Severity: "MAJOR", Count: 2}}, counts)
		})
	}
}

func TestAlarmOwnerNobody(t *testing.T) {
	api, ctx, a, _ := assignmentRig(t)
	b := alarmOutboxSeed(t, api, ctx, "pending")
	c := AlarmSearchCriteria{Owner: &AlarmOwnerFilter{Mode: AlarmOwnerNobody}}
	check := func(n int) {
		t.Helper()
		got, err := api.Alarms(ctx, c)
		require.NoError(t, err)
		require.Len(t, got.Results, n)
		require.EqualValues(t, n, got.Pagination.TotalRecords)
	}
	check(1)
	require.NoError(t, api.RDB.DB(ctx).Model(a).Update("state", AlarmStateCleared).Error)
	// Keep a live pointer on the cleared row, and a NULL pointer on the active one.
	require.NoError(t, api.RDB.DB(ctx).Exec("INSERT INTO alarm_cycle_owners VALUES (?, ?, ?, NULL)", "t1", b.ID, b.ID).Error)
	check(0)
}

func TestAlarmOwnerCursor(t *testing.T) {
	api, ctx, _, req := assignmentRig(t)
	_, err := api.SetAlarmAssignment(ctx, req)
	require.NoError(t, err)
	c := AlarmSearchCriteria{After: new(string)}
	raw, err := json.Marshal(alarmCursorFilters(c, nil, nil, nil))
	require.NoError(t, err)
	require.Equal(t, `{"Suppression":null,"OriginatorID":null,"OriginatorType":null,"OriginatorToken":null,"State":null,"Severity":null,"AlarmKey":null,"DeviceType":null,"Acknowledged":null,"Start":null,"End":null,"Anchor":null}`, string(raw))
	c.Owner = &AlarmOwnerFilter{Mode: AlarmOwnerMine, MembershipID: 11}
	page, err := api.Alarms(ctx, c)
	require.NoError(t, err)
	require.NotNil(t, page.EndCursor)
	c.After = page.EndCursor
	for _, other := range []*AlarmOwnerFilter{nil, {Mode: AlarmOwnerMine, MembershipID: 22},
		{Mode: AlarmOwnerMember, MembershipID: 11}, {Mode: AlarmOwnerNobody}} {
		c.Owner = other
		_, err = api.Alarms(ctx, c)
		require.ErrorContains(t, err, "cursor")
	}
	c.After = nil
	for _, bad := range []AlarmOwnerFilter{{}, {Mode: AlarmOwnerMine}, {Mode: AlarmOwnerMember, MembershipID: -1},
		{Mode: AlarmOwnerNobody, MembershipID: 11}, {Mode: "OTHER", MembershipID: 11}} {
		c.Owner = &bad
		_, err = api.Alarms(ctx, c)
		require.Error(t, err)
	}
}

func TestAssignmentHistoryVisibility(t *testing.T) {
	api, ctx, a, req := assignmentRig(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec("CREATE TABLE alarm_cycles (tenant_id TEXT, cycle_id TEXT, alarm_id INTEGER, alarm_token TEXT, scope_anchors TEXT, position_derived BOOLEAN)").Error)
	require.NoError(t, db.Model(a).Update("position_derived", false).Error)
	for i, flag := range []any{true, nil, false, false} {
		id := fmt.Sprint(i)
		require.NoError(t, db.Exec("INSERT INTO alarm_cycles VALUES (?, ?, ?, ?, NULL, ?)", "t1", id, a.ID, a.Token, flag).Error)
		for revision := 1; revision <= 26; revision++ {
			require.NoError(t, db.Create(&alarmAssignmentChange{CycleID: id, Revision: int64(revision),
				ActorMembershipID: 11, ChangedAt: tsec(10)}).Error)
		}
	}
	viewer := caller(auth.AlarmRead)
	page, err := api.AlarmAssignmentHistory(viewer, req.Token, "", 100)
	require.NoError(t, err)
	require.Len(t, page.Results, 50)
	require.True(t, page.HasMore)
	foreign, err := api.AlarmAssignmentHistory(core.WithTenant(ctx, "other"), a.Token, "", 50)
	require.NoError(t, err)
	require.Empty(t, foreign.Results)
	require.Equal(t, "3", page.Results[0].CycleID)
	require.EqualValues(t, 26, page.Results[0].Revision)
	rest, err := api.AlarmAssignmentHistory(viewer, req.Token, *page.EndCursor, 50)
	require.NoError(t, err)
	require.Len(t, rest.Results, 2)
	require.False(t, rest.HasMore)
	require.Equal(t, "2", rest.Results[0].CycleID)
	require.EqualValues(t, 2, rest.Results[0].Revision)
	_, err = api.AlarmAssignmentHistory(viewer, "elsewhere", *page.EndCursor, 50)
	require.Error(t, err)
	all, err := api.AlarmAssignmentHistory(ctx, a.Token, "", 1)
	require.NoError(t, err)
	require.Len(t, all.Results, 1)
	require.NoError(t, db.Model(a).Update("position_derived", true).Error)
	hidden, err := api.AlarmAssignmentHistory(viewer, a.Token, "", 50)
	require.NoError(t, err)
	require.Empty(t, hidden.Results)
}
