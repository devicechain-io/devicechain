// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package react

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeResolver returns a canned rule / not-found / error.
type fakeResolver struct {
	rule  rules.Rule
	found bool
	err   error
}

func (f fakeResolver) Resolve(context.Context, string) (rules.Rule, bool, error) {
	return f.rule, f.found, f.err
}

// fakeSink records the command requests it received and can fail a bounded number of times.
// attempted records EVERY call, failed or not, so a test can see that a failing sink was reached
// and what it was sent.
type fakeSink struct {
	sent      []CommandRequest
	attempted []CommandRequest
	failFirst int // fail this many Send calls (transient), then succeed
	calls     int
}

func (s *fakeSink) Send(_ context.Context, req CommandRequest) error {
	s.calls++
	s.attempted = append(s.attempted, req)
	if s.calls <= s.failFirst {
		return errors.New("command-delivery unreachable")
	}
	s.sent = append(s.sent, req)
	return nil
}

// fakeAlarmSink records alarm requests (raise and clear) and can fail.
type fakeAlarmSink struct {
	raised    []AlarmRequest // every dispatched request, both edges — the name is historical
	attempted []AlarmRequest // every call, failed or not
	fail      bool
}

func (s *fakeAlarmSink) Dispatch(_ context.Context, req AlarmRequest) error {
	s.attempted = append(s.attempted, req)
	if s.fail {
		return errors.New("alarm dispatch failed")
	}
	s.raised = append(s.raised, req)
	return nil
}

// fakeMetrics counts dispatcher outcomes.
type fakeMetrics struct {
	dispatched    map[string]int
	orphan        int
	notEnabled    map[string]int
	connectorShed map[string]int
	permanent     map[string]int
	dropped       map[string]int
}

func newFakeMetrics() *fakeMetrics {
	return &fakeMetrics{dispatched: map[string]int{}, notEnabled: map[string]int{},
		connectorShed: map[string]int{}, permanent: map[string]int{}, dropped: map[string]int{}}
}

func (m *fakeMetrics) RecordDispatched(a string)          { m.dispatched[a]++ }
func (m *fakeMetrics) RecordOrphan()                      { m.orphan++ }
func (m *fakeMetrics) RecordNotEnabled(a string)          { m.notEnabled[a]++ }
func (m *fakeMetrics) RecordConnectorShed(a string)       { m.connectorShed[a]++ }
func (m *fakeMetrics) RecordCommandRefused(reason string) { m.dropped[reason]++ }

func (m *fakeMetrics) RecordPermanentlyRejected(a string) { m.permanent[a]++ }
func (m *fakeMetrics) RecordDropped(reason string)        { m.dropped[reason]++ }

func evt() runtime.DerivedEvent {
	return runtime.DerivedEvent{
		RuleID: "acme/p@1/r1", Tenant: "acme", Kind: "threshold", Series: "device-1",
		OccurredTime: time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC),
	}
}

func sendCmdRule(cmd, payload string) rules.Rule {
	return rules.Rule{ID: "acme/p@1/r1", Name: "r", Type: rules.TypeThreshold,
		Actions: []rules.Action{{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: cmd, Payload: payload}}}}
}

// TestDispatchSendCommand proves a sendCommand action reaches the sink with the device from the
// event series, the command/payload from the rule, and a deterministic token; and it is Done.
func TestDispatchSendCommand(t *testing.T) {
	sink := &fakeSink{}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: sendCmdRule("setMode", `{"mode":"eco"}`), found: true}, sink, nil, nil, nil, m)

	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("want Done, got %v", out)
	}
	if len(sink.sent) != 1 {
		t.Fatalf("want 1 command, got %d", len(sink.sent))
	}
	got := sink.sent[0]
	if got.DeviceToken != "device-1" || got.Command != "setMode" || got.Payload != `{"mode":"eco"}` || got.Tenant != "acme" {
		t.Fatalf("command request wrong: %+v", got)
	}
	if got.Token == "" {
		t.Fatalf("command must carry a deterministic idempotency token")
	}
	if m.dispatched["sendCommand"] != 1 {
		t.Fatalf("dispatched metric not recorded: %+v", m.dispatched)
	}
}

// TestIdempotencyTokenDeterministic proves the token is CONTENT-addressed: the same detection +
// action content always yields the same token (so a redelivery/replay/reorder dedups), while a
// different action content or a different detection differs.
func TestIdempotencyTokenDeterministic(t *testing.T) {
	ev := evt()
	a := rules.Action{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "setMode", Payload: `{"m":1}`}}
	b := rules.Action{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "reboot"}}
	if idempotencyToken(ev, a) == idempotencyToken(ev, b) {
		t.Fatal("token must differ per action content")
	}
	// A different detection (later time) yields a different token for the same action.
	ev2 := ev
	ev2.OccurredTime = ev.OccurredTime.Add(time.Second)
	if idempotencyToken(ev, a) == idempotencyToken(ev2, a) {
		t.Fatal("token must differ per detection time")
	}
	ev = resolvedEvt()
	action := raiseAlarmRule("hot").Actions[0]
	token := alarmToken(ev, action)
	ev.PreviousClearedTime = ev.OccurredTime.Add(-2 * time.Second)
	ev.RaisedTime = ev.OccurredTime.Add(-time.Second)
	if alarmToken(ev, action) != token {
		t.Fatal("predecessor stamps changed the alarm token")
	}
}

type dedupCommandSink struct {
	tokens map[string]bool
	last   string
}

func (s *dedupCommandSink) Send(_ context.Context, req CommandRequest) error {
	s.last = req.Token
	s.tokens[req.Token] = true
	return nil
}

// A delivery retried across an upgrade must reuse the identity already stored by
// v1.16.0. These literals were computed independently from its NUL-separated inputs.
func TestDispatchPreservesV116Tokens(t *testing.T) {
	for _, tc := range []struct{ name, guard, token string }{
		{"unguarded", "", "b213c685ba8f784a5ced5cf52ddd592d9ececbe47d717f4309b47bfdcab5dcca"},
		{"guarded", "true", "c90eb58319d2c4527658926a9c746a946f4b7c54a6a124b8dd6b43f7507de9b2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := sendCmdRule("setMode", `{"m":1}`)
			rule.Actions[0].Guard = tc.guard
			sink := &dedupCommandSink{tokens: map[string]bool{tc.token: true}}
			d := NewDispatcher(fakeResolver{rule: rule, found: true}, sink, nil, nil, nil, newFakeMetrics())
			require.Equal(t, Done, d.Dispatch(context.Background(), evt()).Outcome)
			assert.Equal(t, tc.token, sink.last)
			assert.Len(t, sink.tokens, 1, "retry created a second logical command")
		})
	}

	rule := raiseAlarmRule("hot")
	rule.Actions = append(rule.Actions,
		publishRule(rules.PublishAction{ConnectorRef: "mqtt-out"}).Actions[0],
		httpCallRule(rules.HTTPCallAction{URL: "https://example.com"}).Actions[0])
	alarms, connectors := &fakeAlarmSink{}, &fakeConnectorSink{}
	d := NewDispatcher(fakeResolver{rule: rule, found: true}, nil, alarms, connectors, nil, newFakeMetrics())
	ev := evt()
	require.Equal(t, Done, d.Dispatch(context.Background(), ev).Outcome)
	ev.Edge = runtime.EdgeResolved
	require.Equal(t, Done, d.Dispatch(context.Background(), ev).Outcome)
	require.Len(t, alarms.raised, 2)
	assert.Equal(t, "237265774253907ce08d5546f3a0b6992994eb1f383e6478bc485eed1b1d3206", alarms.raised[0].Token)
	assert.Equal(t, "8e8c2ca5acb2b2171fc1a1ef1dfcbcca71d00961e7ef50e8905d11c104e9c681", alarms.raised[1].Token)
	require.Len(t, connectors.got, 2)
	assert.Equal(t, "4486d16eb2d940719d16aeae6c1800a5a855cab0d03e5df9c13d0d038f383f21", connectors.got[0].Token)
	assert.Equal(t, "baadfccd7989ad0c85f9f3cac846d91ab512a29f01220e027f7d406b84ec8282", connectors.got[1].Token)
}

// TestDispatchOrphanRule proves a missing rule drops the event (no dispatch) and counts an orphan.
func TestDispatchOrphanRule(t *testing.T) {
	sink := &fakeSink{}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{found: false}, sink, nil, nil, nil, m)
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("orphan must be Done, got %v", out)
	}
	if len(sink.sent) != 0 || m.orphan != 1 {
		t.Fatalf("orphan should dispatch nothing and count: sent=%d orphan=%d", len(sink.sent), m.orphan)
	}
}

// TestDispatchResolverErrorRetries proves a transient store failure is a Retry (no drop).
func TestDispatchResolverErrorRetries(t *testing.T) {
	d := NewDispatcher(fakeResolver{err: errors.New("db down")}, &fakeSink{}, nil, nil, nil, newFakeMetrics())
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Retry {
		t.Fatalf("a resolver error must Retry, got %v", out)
	}
}

// TestDispatchSinkErrorRetries proves a sink failure is a Retry and nothing is counted dispatched.
func TestDispatchSinkErrorRetries(t *testing.T) {
	sink := &fakeSink{failFirst: 1}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: sendCmdRule("setMode", ""), found: true}, sink, nil, nil, nil, m)
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Retry {
		t.Fatalf("a sink error must Retry, got %v", out)
	}
	if m.dispatched["sendCommand"] != 0 {
		t.Fatalf("a failed send must not count as dispatched")
	}
	// A retry (redelivery) succeeds and dispatches with the SAME token.
	first := ""
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("retry should succeed, got %v", out)
	}
	first = sink.sent[0].Token
	setMode := rules.Action{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "setMode"}}
	if want := idempotencyToken(evt(), setMode); first != want {
		t.Fatalf("retry must reuse the deterministic token: got %s want %s", first, want)
	}
}

// raiseAlarmRule builds a threshold rule with a single raiseAlarm action and the given authored key.
func raiseAlarmRule(alarmKey string) rules.Rule {
	return rules.Rule{ID: "acme/p@1/r1", Name: "r", Type: rules.TypeThreshold, Severity: rules.SeverityMajor,
		When:    rules.Condition{Metric: "temperature", Op: rules.OpGt, Threshold: ptrF(30)},
		Actions: []rules.Action{{Type: rules.ActionRaiseAlarm, RaiseAlarm: &rules.RaiseAlarmAction{AlarmKey: alarmKey}}}}
}

func ptrF(v float64) *float64 { return &v }

// TestDispatchRaiseAlarmNotEnabled proves a raiseAlarm action with a NIL alarm sink is
// recognized-but-inert (no dispatch), counted as not-enabled, and does not block the (Done) event.
func TestDispatchRaiseAlarmNotEnabled(t *testing.T) {
	sink := &fakeSink{}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: raiseAlarmRule(""), found: true}, sink, nil, nil, nil, m)
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("raiseAlarm-only rule must be Done, got %v", out)
	}
	if len(sink.sent) != 0 || m.notEnabled["raiseAlarm"] != 1 {
		t.Fatalf("raiseAlarm must be inert+counted: sent=%d notEnabled=%+v", len(sink.sent), m.notEnabled)
	}
}

// TestDispatchRaiseAlarmEnabled proves that with an alarm sink wired, a raiseAlarm action raises with
// the rule's severity, the rule's watched metric, and the detection's series+time; and an empty
// authored key defaults to the rule id.
func TestDispatchRaiseAlarmEnabled(t *testing.T) {
	alarms := &fakeAlarmSink{}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: raiseAlarmRule(""), found: true}, nil, alarms, nil, nil, m)
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("want Done, got %v", out)
	}
	if len(alarms.raised) != 1 {
		t.Fatalf("want 1 raise, got %d", len(alarms.raised))
	}
	r := alarms.raised[0]
	// The default alarm key is the VERSION-FREE stable identity "{profileToken}/{ruleToken}" derived
	// from the rule id "acme/p@1/r1", so it survives a profile re-publish (p@2, …).
	if r.DeviceToken != "device-1" || r.Severity != "major" || r.MetricKey != "temperature" || r.AlarmKey != "p/r1" || r.Tenant != "acme" {
		t.Fatalf("raise request wrong: %+v", r)
	}
	// The contributor identity is the VERSION-FREE stable rule key ("{profileToken}/{ruleToken}" from
	// the composed "acme/p@1/r1"), NOT the versioned id — so a republish updates ONE contributor rather
	// than stranding one per version (D6). An explicit raised edge is carried for the integrator.
	if r.RuleID != "p/r1" || r.Edge != runtime.EdgeRaised {
		t.Fatalf("raise must carry the STABLE contributor id + raised edge: ruleID=%q edge=%q", r.RuleID, r.Edge)
	}
	if !r.OccurredTime.Equal(evt().OccurredTime) {
		t.Fatalf("raise occurred time wrong: %v", r.OccurredTime)
	}
	if m.dispatched["raiseAlarm"] != 1 {
		t.Fatalf("raiseAlarm dispatched metric not recorded: %+v", m.dispatched)
	}

	// An authored alarm key is used verbatim.
	alarms2 := &fakeAlarmSink{}
	d2 := NewDispatcher(fakeResolver{rule: raiseAlarmRule("over-temp"), found: true}, nil, alarms2, nil, nil, newFakeMetrics())
	d2.Dispatch(context.Background(), evt())
	if alarms2.raised[0].AlarmKey != "over-temp" {
		t.Fatalf("authored alarm key must be used verbatim, got %q", alarms2.raised[0].AlarmKey)
	}
}

// TestDispatchRaiseAlarmCarriesValue proves slice 6a's value passes through to the alarm request:
// a value-bearing derived event stamps its triggering scalar (so the alarm's last value is real),
// while a value-less event (silence-driven absence/duration) leaves it nil for the sink to collapse.
func TestDispatchRaiseAlarmCarriesValue(t *testing.T) {
	v := 42.5
	ev := evt()
	ev.Value = &v
	ev.TriggeredAt = ev.OccurredTime
	alarms := &fakeAlarmSink{}
	rule := raiseAlarmRule("")
	rule.Type = rules.TypeThreshold
	rule.When.Metric = "temperature"
	d := NewDispatcher(fakeResolver{rule: rule, found: true}, nil, alarms, nil, nil, newFakeMetrics())
	d.Dispatch(context.Background(), ev)
	if alarms.raised[0].Value == nil || *alarms.raised[0].Value != 42.5 {
		t.Fatalf("value must flow to the alarm request; got %v", alarms.raised[0].Value)
	}
	if got := alarms.raised[0].DisplaySource; got == nil || got.ProfileVersionToken != "p@1" ||
		got.ValueMetricKey != "temperature" || !got.UsesMetricUnit || !got.TriggeredAt.Equal(ev.TriggeredAt) {
		t.Fatalf("wrong display source for the crossing sample: %+v", got)
	}

	// A value-less event carries a nil value through (an absence/duration fire has none).
	alarms2 := &fakeAlarmSink{}
	d2 := NewDispatcher(fakeResolver{rule: raiseAlarmRule(""), found: true}, nil, alarms2, nil, nil, newFakeMetrics())
	d2.Dispatch(context.Background(), evt())
	if alarms2.raised[0].Value != nil {
		t.Fatalf("a value-less event must carry a nil value; got %v", *alarms2.raised[0].Value)
	}
}

// resolvedEvt returns a derived event carrying a RESOLVED (falling) edge.
func resolvedEvt() runtime.DerivedEvent {
	ev := evt()
	ev.Edge = runtime.EdgeResolved
	return ev
}

// TestDispatchResolvedEdgeClearsAlarm proves a raiseAlarm action on a RESOLVED edge dispatches the
// structural clearAlarm: the SAME alarm request but carrying the resolved edge + contributor rule id,
// counted as "clearAlarm" (ADR-057). The alarm object removes this rule's contribution.
func TestDispatchResolvedEdgeClearsAlarm(t *testing.T) {
	alarms := &fakeAlarmSink{}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: raiseAlarmRule("over-temp"), found: true}, nil, alarms, nil, nil, m)
	if out := d.Dispatch(context.Background(), resolvedEvt()).Outcome; out != Done {
		t.Fatalf("want Done, got %v", out)
	}
	if len(alarms.raised) != 1 {
		t.Fatalf("a resolved raiseAlarm must dispatch one clear, got %d", len(alarms.raised))
	}
	r := alarms.raised[0]
	// The clear carries the SAME stable contributor id as the raise ("p/r1"), so the resolve removes
	// exactly the contributor the raise added — across versions.
	if r.Edge != runtime.EdgeResolved || r.RuleID != "p/r1" || r.AlarmKey != "over-temp" {
		t.Fatalf("clear request wrong: %+v", r)
	}
	if m.dispatched["clearAlarm"] != 1 || m.dispatched["raiseAlarm"] != 0 {
		t.Fatalf("a resolved edge must count clearAlarm, not raiseAlarm: %+v", m.dispatched)
	}
}

// TestDispatchContributorStableAcrossVersions is the D6 regression: a raise under profile version v1
// and a resolve under v2 (DIFFERENT composed rule ids, SAME version-free stable key) must map to the
// SAME contributor id — so a routine republish updates one contributor and its resolve clears it,
// rather than the versioned key stranding the v1 contributor ACTIVE forever.
func TestDispatchContributorStableAcrossVersions(t *testing.T) {
	dispatch := func(composedID string, edge string) AlarmRequest {
		alarms := &fakeAlarmSink{}
		rule := raiseAlarmRule("over-temp")
		rule.ID = composedID
		ev := runtime.DerivedEvent{RuleID: composedID, Tenant: "acme", Kind: "threshold", Series: "device-1",
			Edge: edge, OccurredTime: time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)}
		d := NewDispatcher(fakeResolver{rule: rule, found: true}, nil, alarms, nil, nil, newFakeMetrics())
		if out := d.Dispatch(context.Background(), ev).Outcome; out != Done {
			t.Fatalf("want Done, got %v", out)
		}
		return alarms.raised[0]
	}
	raise := dispatch("acme/prof@1/r1", runtime.EdgeRaised)   // version 1
	clear := dispatch("acme/prof@2/r1", runtime.EdgeResolved) // version 2 — same rule, republished
	if raise.RuleID != clear.RuleID {
		t.Fatalf("a raise@v1 and resolve@v2 of one rule must share the contributor id; got raise=%q clear=%q", raise.RuleID, clear.RuleID)
	}
	if raise.RuleID != "prof/r1" {
		t.Fatalf("the contributor id must be the version-free stable key; got %q", raise.RuleID)
	}
}

// TestDispatchResolvedEdgeSkipsSendCommand is the load-bearing correctness test for enabling Resolved
// on the wire: a command is a one-shot side effect with no falling-edge twin, so a RESOLVED edge must
// NOT re-send it (which would double-fire the live send-command path). The event is still Done.
func TestDispatchResolvedEdgeSkipsSendCommand(t *testing.T) {
	sink := &fakeSink{}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: sendCmdRule("setMode", `{"mode":"eco"}`), found: true}, sink, nil, nil, nil, m)
	if out := d.Dispatch(context.Background(), resolvedEvt()).Outcome; out != Done {
		t.Fatalf("want Done, got %v", out)
	}
	if len(sink.sent) != 0 {
		t.Fatalf("a resolved edge must NOT send a command, got %d", len(sink.sent))
	}
	if m.dispatched["sendCommand"] != 0 {
		t.Fatalf("no sendCommand should be dispatched on a resolved edge: %+v", m.dispatched)
	}
}

// TestDispatchResolvedRaiseAlarmNotEnabled proves a resolved raiseAlarm with a NIL alarm sink is inert
// and counted as clearAlarm-not-enabled (symmetric with the raised not-enabled path).
func TestDispatchResolvedRaiseAlarmNotEnabled(t *testing.T) {
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: raiseAlarmRule(""), found: true}, nil, nil, nil, nil, m)
	if out := d.Dispatch(context.Background(), resolvedEvt()).Outcome; out != Done {
		t.Fatalf("want Done, got %v", out)
	}
	if m.notEnabled["clearAlarm"] != 1 {
		t.Fatalf("a resolved raiseAlarm with nil sink must count clearAlarm-not-enabled: %+v", m.notEnabled)
	}
}

// TestDispatchRaiseAlarmSinkErrorRetries proves a raise-alarm publish failure is a Retry.
func TestDispatchRaiseAlarmSinkErrorRetries(t *testing.T) {
	d := NewDispatcher(fakeResolver{rule: raiseAlarmRule(""), found: true}, nil, &fakeAlarmSink{fail: true}, nil, nil, newFakeMetrics())
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Retry {
		t.Fatalf("a raise-alarm failure must Retry, got %v", out)
	}
}

// TestDispatchSendCommandDisabled proves a sendCommand action with a NIL command sink is inert
// (counted not-enabled), not a panic.
func TestDispatchSendCommandDisabled(t *testing.T) {
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: sendCmdRule("setMode", ""), found: true}, nil, nil, nil, nil, m)
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("want Done, got %v", out)
	}
	if m.notEnabled["sendCommand"] != 1 || m.dispatched["sendCommand"] != 0 {
		t.Fatalf("sendCommand with nil sink must be inert+counted: %+v", m.notEnabled)
	}
}

// TestDispatchMultiActionPartialRetry proves that when the FIRST action fails, the action after it is
// still dispatched on the same attempt, the event Retries, and the failure names the action that
// failed. On the redelivery the already-sent action reuses its deterministic token (command-delivery
// collapses it) and the failed one is attempted again.
func TestDispatchMultiActionPartialRetry(t *testing.T) {
	rule := rules.Rule{ID: "acme/p@1/r1", Name: "r", Type: rules.TypeThreshold,
		Actions: []rules.Action{
			{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "a"}},
			{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "b"}},
		}}
	actionA := rules.Action{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "a"}}
	actionB := rules.Action{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "b"}}
	failing := &failOnCallSink{failCall: 1} // the FIRST action's send fails
	d := NewDispatcher(fakeResolver{rule: rule, found: true}, failing, nil, nil, nil, newFakeMetrics())

	res := d.Dispatch(context.Background(), evt())
	if res.Outcome != Retry {
		t.Fatalf("a failed 1st action must Retry the whole event, got %v", res.Outcome)
	}
	if len(failing.sent) != 1 || failing.sent[0].Command != "b" || failing.sent[0].Token != idempotencyToken(evt(), actionB) {
		t.Fatalf("action b must be dispatched on the SAME attempt its sibling failed on: %+v", failing.sent)
	}
	if want := []FailedAction{{Kind: "sendCommand", Token: idempotencyToken(evt(), actionA)}}; !reflect.DeepEqual(res.Failed, want) {
		t.Fatalf("Failed = %+v, want %+v", res.Failed, want)
	}
	// Redelivery: both are attempted again — a succeeds now, b re-sends under its own token.
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("redelivery should complete, got %v", out)
	}
	if len(failing.sent) != 3 || failing.sent[1].Token != idempotencyToken(evt(), actionA) ||
		failing.sent[2].Token != failing.sent[0].Token {
		t.Fatalf("the redelivery must re-send both actions under their own tokens: %+v", failing.sent)
	}
}

// failOnCallSink fails exactly the Nth Send call, recording the rest.
type failOnCallSink struct {
	failCall int
	calls    int
	sent     []CommandRequest
}

func (s *failOnCallSink) Send(_ context.Context, req CommandRequest) error {
	s.calls++
	if s.calls == s.failCall {
		return errors.New("transient")
	}
	s.sent = append(s.sent, req)
	return nil
}

// TestDispatchUnknownActionKindIsCountedNotSilent: an action whose type no case handles (a
// forged or hand-edited definition) is skipped without wedging the event, but the skip must be
// visible as a counted drop, not a silent return.
func TestDispatchUnknownActionKindIsCountedNotSilent(t *testing.T) {
	rule := rules.Rule{ID: "acme/p@1/r1", Name: "r", Type: rules.TypeThreshold,
		Actions: []rules.Action{{Type: rules.ActionType("teleport")}}}
	m := newFakeMetrics()
	d := NewDispatcher(fakeResolver{rule: rule, found: true}, &fakeSink{}, nil, nil, nil, m)
	res := d.Dispatch(context.Background(), evt())
	if res.Outcome != Done {
		t.Fatalf("an unknown action must not wedge the event: %v", res.Outcome)
	}
	if m.dropped["unknown_kind"] != 1 {
		t.Fatalf("an unknown action kind must be counted as dropped: %+v", m.dropped)
	}
}

// TestDispatchSendCommandExpiry proves the dispatcher stamps ExpiresAt = enqueue-time wall clock +
// expiresAfter, sends none when the field is absent, and drops (never clamps or sends unbounded)
// a stored rule whose value is out of range.
func TestDispatchSendCommandExpiry(t *testing.T) {
	pinned := time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC)
	run := func(expiresAfter string) (*fakeSink, Result) {
		sink := &fakeSink{}
		r := sendCmdRule("setMode", "")
		r.Actions[0].SendCommand.ExpiresAfter = expiresAfter
		d := NewDispatcher(fakeResolver{rule: r, found: true}, sink, nil, nil, nil, newFakeMetrics())
		d.now = func() time.Time { return pinned }
		return sink, d.Dispatch(context.Background(), evt())
	}
	sink, _ := run("15m")
	if len(sink.sent) != 1 || !sink.sent[0].ExpiresAt.Equal(pinned.Add(15*time.Minute)) {
		t.Fatalf("want ExpiresAt = now+15m, got %+v", sink.sent)
	}
	sink, _ = run("")
	if len(sink.sent) != 1 || !sink.sent[0].ExpiresAt.IsZero() {
		t.Fatalf("absent expiresAfter must send no expiry, got %+v", sink.sent)
	}
	m := newFakeMetrics()
	sink = &fakeSink{}
	r := sendCmdRule("setMode", "")
	r.Actions[0].SendCommand.ExpiresAfter = "30s"
	d := NewDispatcher(fakeResolver{rule: r, found: true}, sink, nil, nil, nil, m)
	if out := d.Dispatch(context.Background(), evt()).Outcome; out != Done {
		t.Fatalf("an invalid stored expiry is a drop, not a retry: %v", out)
	}
	if len(sink.attempted) != 0 {
		t.Fatalf("an out-of-range stored expiry must be dropped, not sent: %+v", sink.attempted)
	}
	if m.dropped[DropInvalidAction] != 1 {
		t.Fatalf("an invalid stored expiry must be counted as dropped: %+v", m.dropped)
	}
}
