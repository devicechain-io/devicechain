// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package edgerules_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/edgerules"
)

var probe = contract.EdgePair{Child: "probe", Rule: "hot"}

func fixture() contract.EdgeProfile {
	return contract.EdgeProfile{
		Tenant:              "fixture",
		ProfileVersionToken: "demo@2",
		Rules:               map[string]contract.EdgeRule{"hot": {Enabled: true, Definition: hot}},
		Metrics:             map[string]contract.EdgeMetric{"heat": {Double: true}},
	}
}

func checkSelection(p contract.EdgeProfile, pairs ...contract.EdgePair) edgerules.Selection {
	return edgerules.Explain("fixture", pairs, map[string]contract.EdgeProfile{"probe": p}, definition().Lateness)
}

func TestEdgeRefusals(t *testing.T) {
	for _, tc := range []struct{ reason, from, to string }{
		{"raw_expression", `"metric":"heat","op":"gt","threshold":10`, `"cel":"true"`},
		{"attribute_bound", `"threshold":10`, `"thresholdAttr":"limit"`},
		{"missing_literal", `,"threshold":10`, ""},
		{"unsupported_kind", `"threshold",`, `"duration","hold":"1s",`},
		{"guard", `"type":"raiseAlarm"`, `"type":"raiseAlarm","guard":"true"`},
		{"key_template", `"raiseAlarm":{}`, `"raiseAlarm":{"alarmKeyTemplate":"series"}`},
		{"unsupported_action", `"type":"raiseAlarm","raiseAlarm":{}`, `"type":"sendCommand","sendCommand":{}`},
		{"action_count", `"actions":[`, `"actions":[{"type":"raiseAlarm","raiseAlarm":{"alarmKey":"extra"}},`},
		{"invalid_definition", "10", "1e999"},
		{"invalid_definition", `"gt"`, `"invalid"`},
		{"rule_too_large", "Fixture", strings.Repeat("a", 12289)},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			p := fixture()
			p.Rules["hot"] = contract.EdgeRule{Enabled: true, Definition: strings.Replace(hot, tc.from, tc.to, 1)}
			assertRefused(t, p, tc.reason)
		})
	}
}

func assertRefused(t *testing.T, p contract.EdgeProfile, reason string) {
	t.Helper()
	got := checkSelection(p, probe)
	if got.Reason != "ineligible_pairs" || got.Definitions != nil || !slices.Equal(got.Pairs, []edgerules.Assessment{{EdgePair: probe, Reason: reason}}) {
		t.Fatalf("want %s, got %s %+v", reason, got.Reason, got.Pairs)
	}
}

func TestEdgeHistoryPreset(t *testing.T) {
	p := fixture()
	p.Rules["hot"] = contract.EdgeRule{Enabled: true, Definition: `{"name":"Unusual temp reading","type":"threshold","severity":"warning","when":{"metric":"temp_gap","op":"gt","threshold":5},"actions":[{"type":"raiseAlarm","raiseAlarm":{"alarmKey":"unusual-temp"}}]}`}
	p.Metrics["temp_gap"] = contract.EdgeMetric{Double: true, Calculated: true}
	assertRefused(t, p, "calculated_metric")
	p.Metrics["temp_gap"] = contract.EdgeMetric{Double: true}
	if got := checkSelection(p, probe); len(got.Definitions) != 1 {
		t.Fatalf("measured double and literal key: %+v", got)
	}
}

func TestEdgeMetricLimits(t *testing.T) {
	p := fixture()
	p.Metrics["heat"] = contract.EdgeMetric{Double: true, Validated: true}
	assertRefused(t, p, "metric_limits")
}

func TestEdgeSnapshotRefusals(t *testing.T) {
	p := fixture()
	p.Metrics["heat"] = contract.EdgeMetric{}
	assertRefused(t, p, "metric_type")
	delete(p.Metrics, "heat")
	assertRefused(t, p, "metric_missing")
	p.Rules["hot"] = contract.EdgeRule{Enabled: true, Scoped: true, Definition: hot}
	assertRefused(t, p, "group_scope")
	p.Rules["hot"] = contract.EdgeRule{Definition: hot}
	assertRefused(t, p, "rule_disabled")
	p.ProfileVersionToken = ""
	assertRefused(t, p, "no_active_profile")
	p.Disabled = true
	assertRefused(t, p, "child_disabled")
	p = fixture()
	p.Tenant = "other"
	assertRefused(t, p, "child_unavailable")
}

func TestEdgeOmittedRuleAndOrder(t *testing.T) {
	p := fixture()
	p.Rules["parked"] = contract.EdgeRule{Definition: hot}
	want := []edgerules.Assessment{
		{EdgePair: probe},
		{EdgePair: contract.EdgePair{Child: "probe", Rule: "missing"}, Reason: "rule_missing"},
		{EdgePair: contract.EdgePair{Child: "lost", Rule: "hot"}, Reason: "child_unavailable"},
		{EdgePair: contract.EdgePair{Child: "probe", Rule: "parked"}, Reason: "rule_disabled"},
	}
	for range 2 {
		got := checkSelection(p, want[0].EdgePair, want[1].EdgePair, want[2].EdgePair, want[3].EdgePair)
		if got.Reason != "ineligible_pairs" || got.Definitions != nil || !slices.Equal(got.Pairs, want) {
			t.Fatalf("mixed result %+v", got)
		}
		slices.Reverse(want)
	}
}

func TestEdgeSelectionLimits(t *testing.T) {
	p := fixture()
	if got := checkSelection(p); got.Reason != "empty_selection" || got.Definitions != nil {
		t.Fatal(got)
	}
	if got := checkSelection(p, probe, probe); got.Definitions != nil || len(got.Pairs) != 2 ||
		got.Pairs[0].Reason != "duplicate_pair" || got.Pairs[1].Reason != "duplicate_pair" {
		t.Fatal(got)
	}
	var pairs []contract.EdgePair
	for i := range 17 {
		token := fmt.Sprintf("hot%d", i)
		p.Rules[token] = p.Rules["hot"]
		pairs = append(pairs, contract.EdgePair{Child: "probe", Rule: token})
	}
	if got := checkSelection(p, pairs...); got.Reason != "too_many_pairs" || len(got.Pairs) != 0 || got.Definitions != nil {
		t.Fatal(got)
	}
	if got := checkSelection(p, pairs[:16]...); len(got.Definitions) != 16 {
		t.Fatal(got)
	}
	data, err := json.Marshal([]edgerules.Definition{definition()})
	if err != nil {
		t.Fatal(err)
	}
	padding := strings.Repeat(" ", 12*1024-len(data))
	for _, extra := range []string{"", " "} {
		p.Rules["hot"] = contract.EdgeRule{Enabled: true, Definition: hot + padding + extra}
		got := checkSelection(p, probe)
		if extra == "" && len(got.Definitions) != 1 || extra != "" && (got.Reason != "selection_too_large" || got.Definitions != nil) {
			t.Fatalf("size %d: %s, %+v", len(data)+len(padding)+len(extra), got.Reason, got.Pairs)
		}
	}
}
