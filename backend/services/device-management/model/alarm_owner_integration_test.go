// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAlarmOwnerScopePG(t *testing.T) {
	r := newScopeAlarmRig(t)
	require.NoError(t, RegisterPositionWithholding(r.api.RDB.Database))
	r.api.suppressAlarmEventKickForTest = true
	at := time.Now().UTC().Truncate(time.Microsecond)
	r.raise(t, "acme-pump", "hot", at)
	a := r.alarm(t, "hot")
	take := func(a *Alarm) {
		t.Helper()
		_, err := r.api.SetAlarmAssignment(r.operator, takeRequest(t, r.api, r.operator, a))
		require.NoError(t, err)
	}
	take(a)
	r.resolve(t, "acme-pump", "hot", at.Add(time.Second))
	_, err := r.api.RemoveEntityRelationship(r.operator, "acme-pump-to-acme")
	require.NoError(t, err)
	r.assign(t, "acme-pump", "globex")
	require.NoError(t, r.api.ApplyAlarmContributorEdge(core.WithTenant(t.Context(), r.tenant),
		a.OriginatorId, "hot", "temp", "new-rule", AlarmEdgeRaised, "MAJOR", nil, at, new(bool)))
	globex := r.member("customer:globex")
	page, err := r.api.Alarms(globex, AlarmSearchCriteria{Owner: &AlarmOwnerFilter{Mode: AlarmOwnerNobody}})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	take(a)
	r.raise(t, "globex-pump", "hidden", at)
	hidden := r.alarm(t, "hidden")
	take(hidden)
	geo := true
	require.NoError(t, r.api.ApplyAlarmContributorEdge(core.WithTenant(t.Context(), r.tenant),
		hidden.OriginatorId, "hidden", "temp", "fence", AlarmEdgeRaised, "MAJOR", nil, at.Add(time.Second), &geo))
	owner := &AlarmOwnerFilter{Mode: AlarmOwnerMember, MembershipID: 11}
	counts, err := r.api.AlarmCountsByDeviceType(globex, AlarmCountCriteria{Owner: owner})
	require.NoError(t, err)
	require.Len(t, counts, 1)
	require.Equal(t, 1, counts[0].Count)
	history, err := r.api.AlarmAssignmentHistory(globex, a.Token, "", 50)
	require.NoError(t, err)
	require.Len(t, history.Results, 1)
	history, err = r.api.AlarmAssignmentHistory(r.member("customer:acme"), a.Token, "", 50)
	require.NoError(t, err)
	require.Empty(t, history.Results)
	history, err = r.api.AlarmAssignmentHistory(r.operator, a.Token, "", 50)
	require.NoError(t, err)
	require.Len(t, history.Results, 2)
}

func TestAlarmOwnerPlanPG(t *testing.T) {
	r := newScopeAlarmRig(t)
	db := r.api.RDB.DB(r.operator)
	// Most rows belong to another tenant. With one tenant alone, reading the whole table is the right plan.
	for tenant, count := range map[string]int{r.tenant: 1000, r.tenant + "-other": 49000} {
		require.NoError(t, db.Exec(`
INSERT INTO alarms (created_at, updated_at, tenant_id, token, alarm_key, originator_type, originator_id,
  metric_key, state, severity, acknowledged, raised_time, contributor_version, position_derived)
SELECT now(), now(), ?, 'owner-' || g, 'owner-' || g, 'device', ?, 'temp', 'ACTIVE', 'MINOR', false, now(), 0, false
FROM generate_series(1, ?) g`, tenant, r.devices["acme-pump"], count).Error)
		require.NoError(t, db.Exec(`
INSERT INTO alarm_assignment_changes (tenant_id, cycle_id, revision, actor_membership_id, new_membership_id, changed_at)
SELECT tenant_id, current_cycle_id, 1, 11, 11, now() FROM alarm_cycle_owners WHERE tenant_id = ?`, tenant).Error)
	}
	for _, table := range []string{"alarms", "alarm_cycle_owners", "alarm_assignment_changes"} {
		require.NoError(t, db.Exec("ANALYZE "+table).Error)
	}
	owner := &AlarmOwnerFilter{Mode: AlarmOwnerMine, MembershipID: 11}
	filter, _, ok, err := (alarmFacets{owner: owner}).resolve(r.operator, r.api)
	require.NoError(t, err)
	require.True(t, ok)
	page, err := r.api.Alarms(r.operator, AlarmSearchCriteria{Owner: owner, After: new(string)})
	require.NoError(t, err)
	require.EqualValues(t, 1000, page.Pagination.TotalRecords)
	for _, count := range []bool{false, true} {
		query := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
			q := filter(tx.Model(&Alarm{}))
			if count {
				return q.Count(new(int64))
			}
			return q.Order((&Alarm{}).DefaultOrder()).Limit(51).Find(&[]Alarm{})
		})
		var plan []string
		require.NoError(t, db.Raw("EXPLAIN (ANALYZE, COSTS OFF) "+query).Scan(&plan).Error)
		trace := strings.Join(plan, "\n")
		t.Logf("%s\n%s", query, trace)
		require.Contains(t, trace, "alarm_assignment_changes_pkey")
		require.Regexp(t, `(Index (Only )?|Bitmap Heap )Scan.* on alarm_cycle_owners `, trace)
		require.NotContains(t, trace, "Seq Scan on alarm_assignment_changes")
	}
}
