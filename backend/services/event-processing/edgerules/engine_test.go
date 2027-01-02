// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package edgerules_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/edgerules"
	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

const hot = `{
	"name":"Fixture high reading","type":"threshold",
	"when":{"metric":"heat","op":"gt","threshold":10},
	"severity":"major","actions":[{"type":"raiseAlarm","raiseAlarm":{}}]
}`

func definition() edgerules.Definition {
	return edgerules.Definition{
		Semantics:           edgerules.SemanticsV1,
		Tenant:              "fixture",
		Device:              "probe",
		ProfileVersionToken: "demo@2",
		RuleToken:           "hot",
		RuleJSON:            hot,
		Lateness:            5 * time.Second,
	}
}

var start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func at(second int) time.Time {
	return start.Add(time.Duration(second) * time.Second)
}

func sample(second int, metric, value string) resolvedevent.ResolvedMeasurementsEntry {
	return resolvedevent.ResolvedMeasurementsEntry{
		OccurredTime: at(second),
		Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: metric, Value: value}},
	}
}

func message(seq uint64, second int, value string) edgerules.Message {
	return edgerules.Message{
		Seq:      seq,
		Occurred: at(second),
		Received: at(second),
		Stored:   at(second + 1),
		Samples:  []resolvedevent.ResolvedMeasurementsEntry{sample(second, "heat", value)},
	}
}

func raise(second int, value float64) edgerules.Transition {
	return edgerules.Transition{
		RuleID: "fixture/demo@2/hot", Device: "probe", At: at(second),
		Raised: true, Value: value, HasValue: true,
	}
}

func clearAt(second int) edgerules.Transition {
	return edgerules.Transition{RuleID: "fixture/demo@2/hot", Device: "probe", At: at(second)}
}

// Exercise the published-rule consumer independently of the wrapper. Keep
// this reference running continuously even when the edge reader restarts.
type pair struct {
	edge  *edgerules.Engine
	reg   *runtime.RuleRegistry
	cloud *core.Engine
}

func newPair(t *testing.T) *pair {
	t.Helper()
	d := definition()
	scoped, failed := runtime.CompilePublishedRules(d.Tenant, d.ProfileVersionToken, []contract.PublishedDetectionRule{
		{Token: d.RuleToken, Definition: d.RuleJSON},
	})
	if failed != 0 || len(scoped) != 1 {
		t.Fatal("cloud rejected fixture")
	}
	reg := runtime.NewRuleRegistry(scoped)
	edge, err := edgerules.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	return &pair{edge: edge, reg: reg, cloud: core.NewEngine(reg.Cores(), d.Lateness)}
}

func (p *pair) check(t *testing.T, m edgerules.Message, want ...edgerules.Transition) {
	t.Helper()
	ev := &resolvedevent.ResolvedEvent{
		SourceDeviceToken:   "probe",
		ProfileVersionToken: "demo@2",
		OccurredTime:        m.Occurred,
		ProcessedTime:       m.Received,
		Payload:             &resolvedevent.ResolvedMeasurementsPayload{Entries: m.Samples},
	}
	plan := p.reg.Plan(m.Seq, "fixture", ev, ev.OccurredTime, nil, nil)
	if plan.EvalErrors != 0 {
		t.Fatal("cloud evaluation failed")
	}
	p.cloud.ProcessReceived(m.Seq, ev.OccurredTime, runtime.ReceiptOf(ev, m.Stored), plan.Events)
	var cloud []edgerules.Transition
	for _, d := range p.cloud.Drain() {
		cloud = append(cloud, edgerules.Transition{
			RuleID: d.RuleID, Device: d.Series, At: d.At,
			Raised: d.Edge == core.EdgeRaised, HasValue: d.HasValue, Value: d.Value,
		})
	}
	got, err := p.edge.Process(m)
	if err != nil {
		t.Fatal(err)
	}
	// A shared defect can make both implementations agree on the wrong edges.
	if !slices.Equal(got, cloud) || !slices.Equal(got, want) {
		t.Fatalf("seq %d: edge %+v, cloud %+v, want %+v", m.Seq, got, cloud, want)
	}
}

func TestEdgeRequiresReceiptTimes(t *testing.T) {
	p := newPair(t)
	for _, field := range []string{"received", "stored"} {
		m := message(1, 1, "11")
		if field == "received" {
			m.Received = time.Time{}
		} else {
			m.Stored = time.Time{}
		}
		if _, err := p.edge.Process(m); err == nil {
			t.Fatalf("accepted missing %s", field)
		}
	}
	p.check(t, message(1, 1, "11"), raise(1, 11))
}

func TestEdgeStorageRejectsWholeMessage(t *testing.T) {
	p := newPair(t)
	limit := fmt.Sprint(float64(calcfield.StoredMagnitude))
	for i, invalid := range []string{limit, "-" + limit, "NaN", "Inf", "bad"} {
		m := message(uint64(i+1), 120, invalid)
		m.Samples = append(m.Samples, sample(121, "heat", "12"))
		if got, err := p.edge.Process(m); err != nil || len(got) != 0 {
			t.Fatalf("invalid batch %q: %v %v", invalid, got, err)
		}
	}
	p.check(t, message(6, 1, "11"), raise(1, 11))
	m := message(7, 2, "0")
	m.Samples = append(m.Samples, sample(3, "heat", "-"+limit))
	if got, err := p.edge.Process(m); err != nil || len(got) != 0 {
		t.Fatalf("cleared on refused batch: %v %v", got, err)
	}
	p.check(t, message(8, 4, "0"), clearAt(4))
	m = message(9, 5, "11")
	other := sample(6, "battery", limit)
	declared := calcfield.Double.String()
	other.Entries[0].DataType = &declared
	m.Samples = append(m.Samples, other)
	if got, err := p.edge.Process(m); err != nil || len(got) != 0 {
		t.Fatalf("raised despite invalid sibling: %v %v", got, err)
	}
	other.Entries[0].DataType = nil // the server admits undeclared entries
	p.check(t, m, raise(5, 11))
}

func TestEdgeCompilePinsAndSize(t *testing.T) {
	for _, pin := range []string{"demo", "bad/name@1", "@1", "demo@", "demo@0", "demo@-1", "demo@abc", "demo@1@2"} {
		d := definition()
		d.ProfileVersionToken = pin
		if _, err := edgerules.Compile(d); err == nil {
			t.Errorf("accepted profile %q", pin)
		}
	}
	d := definition()
	d.RuleJSON += strings.Repeat(" ", 12<<10)
	if _, err := edgerules.Compile(d); err == nil {
		t.Fatal("accepted oversized rule")
	}
}

func TestGreaterThanEquality(t *testing.T) {
	p := newPair(t)
	p.check(t, message(1, 1, "10"))
	p.check(t, message(2, 2, "10.5"), raise(2, 10.5))
	p.check(t, message(3, 3, "10"), clearAt(3))
}

func TestMissingMetricHoldsRaise(t *testing.T) {
	p := newPair(t)
	p.check(t, message(1, 1, "11"), raise(1, 11))
	other := message(2, 2, "0")
	other.Samples = []resolvedevent.ResolvedMeasurementsEntry{sample(2, "battery", "8")}
	p.check(t, other)
	p.check(t, message(3, 3, "12"))
	p.check(t, message(4, 4, "0"), clearAt(4))
}

func TestStaleSample(t *testing.T) {
	p := newPair(t)
	p.check(t, message(1, 1, "11"), raise(1, 11))
	p.check(t, message(2, 4, "13"))
	p.check(t, message(3, 3, "9"))
	p.check(t, message(4, 5, "8"), clearAt(5))
	p.check(t, message(5, 4, "13"))
}

func TestSeveralEntriesInOneMessage(t *testing.T) {
	p := newPair(t)
	m := message(1, 30, "11")
	m.Samples = []resolvedevent.ResolvedMeasurementsEntry{
		sample(1, "heat", "11"),
		sample(2, "heat", "9"),
		sample(3, "battery", "1"),
		sample(4, "heat", "12"),
	}
	p.check(t, m, raise(1, 11), clearAt(2), raise(4, 12))
	p.check(t, message(2, 31, "9"), clearAt(31))
}

func TestRestartFromSavedState(t *testing.T) {
	p := newPair(t)
	p.check(t, message(1, 1, "12"), raise(1, 12))
	p.check(t, message(2, 5, "14"))
	state, err := p.edge.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p.edge, err = edgerules.Restore(definition(), state)
	if err != nil {
		t.Fatal(err)
	}
	p.check(t, message(2, 6, "0")) // replay must not consume a later reading
	p.check(t, message(3, 4, "9")) // stale relative to the held sample
	p.check(t, message(4, 7, "12"))
	p.check(t, message(5, 8, "9"), clearAt(8))
	p.check(t, message(6, 9, "11"), raise(9, 11))
}

func TestReceiptAndFrontier(t *testing.T) {
	p := newPair(t)
	m := message(1, 120, "0")
	m.Samples = []resolvedevent.ResolvedMeasurementsEntry{sample(120, "battery", "4")}
	p.check(t, m)
	old := message(2, 1, "11")
	old.Stored = at(121)
	// Only the possible redelivery is refused behind the frontier.
	p.check(t, old)
	p.check(t, message(3, 2, "12"), raise(2, 12))
}

func TestRejectUnsupportedDefinition(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"expression", `"metric":"heat","op":"gt","threshold":10`, `"cel":"true"`},
		{"attribute", `"threshold":10`, `"thresholdAttr":"limit"`},
		{"unknown", `"op"`, `"typo"`},
		{"invalid comparison", `"gt"`, `"unknown"`},
		{"guard", `"type":"raiseAlarm"`, `"type":"raiseAlarm","guard":"true"`},
		{"key template", `"raiseAlarm":{}`, `"raiseAlarm":{"alarmKeyTemplate":"series"}`},
		{"other kind", `"threshold",`, `"duration","hold":"1s",`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := definition()
			d.RuleJSON = strings.Replace(d.RuleJSON, tc.from, tc.to, 1)
			if _, err := edgerules.Compile(d); err == nil {
				t.Fatal("accepted unsupported rule")
			}
		})
	}
	d := definition()
	d.Semantics++
	if _, err := edgerules.Compile(d); err == nil {
		t.Fatal("accepted unknown semantics")
	}
}

func TestRestoreRejectsWrongBinding(t *testing.T) {
	p := newPair(t)
	p.check(t, message(1, 1, "12"), raise(1, 12))
	state, err := p.edge.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	d := definition()
	d.Device = "other"
	if _, err := edgerules.Restore(d, state); err == nil {
		t.Fatal("restored another child's latch")
	}
	d = definition()
	d.ProfileVersionToken = "demo@3"
	if _, err := edgerules.Restore(d, state); err == nil {
		t.Fatal("restored another profile version")
	}
	if _, err := edgerules.Restore(definition(), state[:len(state)/2]); err == nil {
		t.Fatal("restored truncated state")
	}
}
