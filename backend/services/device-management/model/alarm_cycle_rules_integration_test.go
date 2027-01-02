// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

type cycleRuleFact struct {
	RuleID         string
	Role           string
	ProfileVersion string
}

func (r scopeAlarmRig) cycleRules(t *testing.T, cycle string) []cycleRuleFact {
	t.Helper()
	var rows []cycleRuleFact
	require.NoError(t, r.api.RDB.DB(r.operator).Raw(`SELECT rule_id, role, profile_version
		FROM "device-management".alarm_cycle_rules
		WHERE tenant_id = ? AND cycle_id = ? ORDER BY rule_id`, r.tenant, cycle).Scan(&rows).Error)
	return rows
}

func TestAlarmCycleRuleEdges(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.suppressAlarmEventKickForTest = true
	ctx := core.WithTenant(t.Context(), r.tenant)
	db := r.api.RDB.DB(r.operator)
	edge := func(rule, kind, version string, at int) {
		t.Helper()
		req := &contract.RaiseAlarmRequest{
			AlarmKey: "hot", MetricKey: "temp", RuleID: rule, Edge: kind,
			OccurredTime: tsec(at), RequiresPosition: new(bool),
		}
		if version != "" {
			req.DisplaySource = &contract.AlarmDisplaySource{ProfileVersionToken: version, TriggeredAt: tsec(at)}
		}
		require.NoError(t, r.api.ApplyRaiseAlarmRequest(ctx, r.devices["acme-pump"], req, "MAJOR"))
	}
	current := func() string {
		t.Helper()
		var id string
		require.NoError(t, db.Raw(`SELECT current_cycle_id FROM "device-management".alarm_cycle_owners
			WHERE tenant_id = ? AND alarm_id = ?`, r.tenant, r.alarm(t, "hot").ID).Scan(&id).Error)
		require.NotEmpty(t, id)
		return id
	}
	edge("pump/high", AlarmEdgeRaised, "pump@1", 1)
	first := current()
	raised := cycleRuleFact{"pump/high", "RAISED", "pump@1"}
	require.Equal(t, []cycleRuleFact{raised}, r.cycleRules(t, first))

	edge("pump/low", AlarmEdgeRaised, "pump@2", 2)
	want := []cycleRuleFact{raised, {"pump/low", "JOINED", "pump@2"}}
	require.Equal(t, want, r.cycleRules(t, first))
	edge("pump/low", AlarmEdgeResolved, "", 3)
	edge("pump/low", AlarmEdgeRaised, "pump@3", 4)
	require.Equal(t, want, r.cycleRules(t, first))

	// The resolve changes only low. High survives the operator clear and
	// keeps the alarm active without having raised this second cycle.
	_, err := r.api.ClearAlarm(r.operator, r.alarm(t, "hot").Token)
	require.NoError(t, err)
	edge("pump/low", AlarmEdgeResolved, "", 5)
	second := current()
	require.NotEqual(t, first, second)
	require.Equal(t, []cycleRuleFact{{"pump/high", "HELD", ""}}, r.cycleRules(t, second))
	require.Equal(t, want, r.cycleRules(t, first))

	n, err := r.api.expireAlarmCycles(r.operator, time.Now().Add(time.Hour), 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Empty(t, r.cycleRules(t, first))
	require.Len(t, r.cycleRules(t, second), 1)
}

func TestAlarmCycleRuleRepairedRaise(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.suppressAlarmEventKickForTest = true
	rise := time.Now().UTC().Add(time.Minute)
	req := &contract.RaiseAlarmRequest{
		AlarmKey: "hot", MetricKey: "temp", RuleID: "pump/high", Edge: AlarmEdgeResolved,
		RaisedTime: rise, OccurredTime: rise.Add(time.Second), RequiresPosition: new(bool),
	}
	require.NoError(t, r.api.ApplyRaiseAlarmRequest(core.WithTenant(t.Context(), r.tenant),
		r.devices["acme-pump"], req, "MAJOR"))
	require.Equal(t, string(AlarmStateCleared), r.alarm(t, "hot").State)
	var rows []cycleRuleFact
	require.NoError(t, r.api.RDB.DB(r.operator).Raw(`SELECT rule_id, role, profile_version
		FROM "device-management".alarm_cycle_rules WHERE tenant_id = ?`, r.tenant).Scan(&rows).Error)
	require.Equal(t, []cycleRuleFact{{"pump/high", "RAISED", ""}}, rows)
}

func TestAlarmCycleRuleMalformedContributors(t *testing.T) {
	r := newScopeAlarmRig(t)
	db := r.api.RDB.DB(r.operator)
	a := alarmOutboxSeed(t, r.api, r.operator, "bad-input")
	for _, payload := range []string{
		`null`, `["raise"]`, `42`, `"hot"`, `{"empty":null,"wrong":{"active":"true"},"array":[1]}`,
		`{"valid":{"active":true,"decisionTs":[],"tier":{},"displayRaise":{"profileVersionToken":42}}}`,
	} {
		require.NoError(t, db.Exec(`UPDATE "device-management".alarms SET contributors = ?::jsonb
			WHERE tenant_id = ? AND id = ?`, payload, r.tenant, a.ID).Error)
	}
	var rows []cycleRuleFact
	require.NoError(t, db.Raw(`SELECT rule_id, role, profile_version FROM "device-management".alarm_cycle_rules
		WHERE tenant_id = ?`, r.tenant).Scan(&rows).Error)
	require.Equal(t, []cycleRuleFact{{"valid", "JOINED", ""}}, rows)
}

func TestAlarmCycleRuleReplayAndImmutability(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.suppressAlarmEventKickForTest = true
	db := r.api.RDB.Database.WithContext(core.WithSystemContext(t.Context()))
	index := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270715000201" })
	require.Positive(t, index)
	r.raise(t, "acme-pump", "hot", tsec(1))
	for range 2 {
		for _, m := range schema.Migrations[index : index+2] {
			require.NoError(t, m.Migrate(db))
		}
	}
	require.ErrorContains(t, db.Exec(`UPDATE "device-management".alarm_cycle_rules SET role = 'JOINED'
		WHERE tenant_id = ?`, r.tenant).Error, "alarm history cannot be rewritten")
	r.raise(t, "acme-pump", "cold", tsec(2))
	var ids []string
	require.NoError(t, db.Raw(`SELECT rule_id FROM "device-management".alarm_cycle_rules
		WHERE tenant_id = ?`, r.tenant).Scan(&ids).Error)
	require.ElementsMatch(t, []string{"rule-hot", "rule-cold"}, ids)
}
