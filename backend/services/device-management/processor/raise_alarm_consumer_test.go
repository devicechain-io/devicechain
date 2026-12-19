// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/prometheus/client_golang/prometheus"
)

// fakeAlarmApi implements DeviceManagementApi by embedding a (nil) MockApi to satisfy the whole
// interface, overriding only the two methods the raise-alarm consumer calls with plain, inspectable
// behavior — so the test needs no testify expectation plumbing for the unused methods.
type fakeAlarmApi struct {
	*dmtest.MockApi
	devices   []*model.Device
	devErr    error
	edgeErr   error
	edgeCalls int
	lastEdge  edgeArgs
}

type edgeArgs struct {
	deviceId                    uint
	alarmKey, metricKey, ruleID string
	edge, severity              string
	value                       *float64
	occurredTime                time.Time
	requiresPosition            *bool
	displaySource               *contract.AlarmDisplaySource
}

func fptr(v float64) *float64 { return &v }

func (f *fakeAlarmApi) DevicesByToken(_ context.Context, _ []string) ([]*model.Device, error) {
	return f.devices, f.devErr
}

func (f *fakeAlarmApi) ApplyRaiseAlarmRequest(_ context.Context, deviceId uint, req *model.RaiseAlarmRequest, severity string) error {
	f.edgeCalls++
	f.lastEdge = edgeArgs{deviceId, req.AlarmKey, req.MetricKey, req.RuleID, req.Edge, severity, req.Value, req.OccurredTime, req.RequiresPosition, req.DisplaySource}
	return f.edgeErr
}

// fakeAck records how many times a message was acked. There is no Nak: a transient
// failure is retried by leaving the message UNACKED (acks stays 0), so acks==0 is the
// assertion that a message was left for AckWait-paced redelivery (ADR-030).
type fakeAck struct {
	acks int
}

func (a *fakeAck) Ack() error { a.acks++; return nil }

func newTestConsumer(api model.DeviceManagementApi) *RaiseAlarmConsumer {
	// An empty RaiseAlarmMetrics leaves every instrument nil, and no sink: the RED metrics are
	// nil-safe, and a nil sink is the disabled shape, which drops. A test that asserts on
	// dead-lettering builds through the constructor instead (consumerWithDeadLetters).
	rc := &RaiseAlarmConsumer{Api: api}
	rc.procCtx = context.Background()
	return rc
}

func raiseMsg(t *testing.T, tenant string, req model.RaiseAlarmRequest, numDelivered int, ack messaging.Acknowledger) messaging.Message {
	t.Helper()
	b, err := model.MarshalRaiseAlarmRequest(&req)
	if err != nil {
		t.Fatal(err)
	}
	// Attributable the way the raise-alarm durable reader makes it: the dead-letter arm derives
	// the letter's kind and dedup id from this origin.
	return messaging.NewConsumedMessage("dc."+tenant+".raise-alarm", b, numDelivered, nil, ack).
		WithOrigin(messaging.Origin{Suffix: streams.RaiseAlarm, Stream: "dc_raise-alarm",
			Consumer: "dc_device-management_raise-alarm", Seq: 23})
}

func validReq() model.RaiseAlarmRequest {
	return model.RaiseAlarmRequest{
		DeviceToken: "device-1", AlarmKey: "acme/p@1/r1", RuleID: "acme/p@1/r1", MetricKey: "temperature",
		Edge: model.AlarmEdgeRaised, Severity: "critical", Value: fptr(91),
		OccurredTime: time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC),
	}
}

// TestRaiseAlarmConsumerApplies proves a valid raised request resolves the device, maps severity to
// the UPPERCASE tier, applies the RAISED contributor edge with the rule id, and acks.
func TestRaiseAlarmConsumerApplies(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}}
	api.devices[0].ID = 42
	rc := newTestConsumer(api)
	ack := &fakeAck{}
	request := validReq()
	request.DisplaySource = &contract.AlarmDisplaySource{
		ProfileVersionToken: "p@1", TriggeredAt: request.OccurredTime, ValueMetricKey: "temperature", UsesMetricUnit: true,
	}
	rc.handle(context.Background(), raiseMsg(t, "acme", request, 0, ack))

	if api.edgeCalls != 1 {
		t.Fatalf("expected one alarm fold, got %d", api.edgeCalls)
	}
	e := api.lastEdge
	if e.deviceId != 42 || e.severity != "CRITICAL" || e.alarmKey != "acme/p@1/r1" || e.ruleID != "acme/p@1/r1" || e.edge != model.AlarmEdgeRaised {
		t.Fatalf("edge args wrong: %+v", e)
	}
	if e.value == nil || *e.value != 91 {
		t.Fatalf("the triggering value must flow through; got %v", e.value)
	}
	if e.displaySource == nil || *e.displaySource != *request.DisplaySource {
		t.Fatalf("display source must flow through: %+v", e.displaySource)
	}
	if ack.acks != 1 {
		t.Fatalf("a successful apply must ack once: acks=%d", ack.acks)
	}

	// A value-less request (a silence-driven fire) carries a nil value through unchanged.
	apiNil := &fakeAlarmApi{devices: []*model.Device{{}}}
	rcNil := newTestConsumer(apiNil)
	req := validReq()
	req.Value = nil
	rcNil.handle(context.Background(), raiseMsg(t, "acme", req, 0, &fakeAck{}))
	if apiNil.edgeCalls != 1 || apiNil.lastEdge.value != nil {
		t.Fatalf("a value-less request must apply with a nil value; got calls=%d value=%v", apiNil.edgeCalls, apiNil.lastEdge.value)
	}
}

// TestRaiseAlarmConsumerCarriesPositionDependency: the wire's requiresPosition reaches the
// integrator on both edges, from the real wire bytes, and ABSENT (a producer older than the
// field) reaches it as absent, not as false: the integrator then classifies the alarm itself.
func TestRaiseAlarmConsumerCarriesPositionDependency(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		edge string
		set  *bool
	}{{model.AlarmEdgeRaised, &yes}, {model.AlarmEdgeResolved, &yes}, {model.AlarmEdgeRaised, &no}, {model.AlarmEdgeRaised, nil}} {
		api := &fakeAlarmApi{devices: []*model.Device{{}}}
		req := validReq()
		req.Edge, req.RequiresPosition = c.edge, c.set
		newTestConsumer(api).handle(context.Background(), raiseMsg(t, "acme", req, 0, &fakeAck{}))
		got := api.lastEdge.requiresPosition
		if api.edgeCalls != 1 || (got == nil) != (c.set == nil) || (got != nil && *got != *c.set) {
			t.Fatalf("%s edge, requiresPosition=%v: calls=%d got %v", c.edge, c.set, api.edgeCalls, got)
		}
	}
	// The wire itself: a producer that predates the field sends no key, which decodes as absent.
	req, err := model.UnmarshalRaiseAlarmRequest([]byte(`{"deviceToken":"d","alarmKey":"k","ruleId":"p/r","severity":"major","occurredTime":"2026-07-11T12:00:00Z"}`))
	if err != nil || req.RequiresPosition != nil {
		t.Fatalf("an older producer's request must decode with the flag absent: %v %v", req.RequiresPosition, err)
	}
}

// TestRaiseAlarmConsumerRoutesResolvedEdge proves a RESOLVED edge now reaches the integrator carrying
// edge=resolved (6d-pre-2c) — where the contributor is removed — rather than being dropped. It
// marshals the real wire bytes and compares the shared AlarmEdgeResolved constant, pinning the
// producer/consumer edge spelling against fail-open drift. A resolve needs no severity.
func TestRaiseAlarmConsumerRoutesResolvedEdge(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}}
	rc := newTestConsumer(api)
	ack := &fakeAck{}
	req := validReq()
	req.Edge = model.AlarmEdgeResolved
	req.Severity = "" // a resolve does not require a tier
	req.Value = nil
	rc.handle(context.Background(), raiseMsg(t, "acme", req, 0, ack))
	if api.edgeCalls != 1 || api.lastEdge.edge != model.AlarmEdgeResolved {
		t.Fatalf("a resolved edge must reach the integrator with edge=resolved; got calls=%d edge=%q", api.edgeCalls, api.lastEdge.edge)
	}
	if ack.acks != 1 {
		t.Fatalf("a successful resolve must ack: acks=%d", ack.acks)
	}
}

// TestRaiseAlarmConsumerPoison sweeps the drop-and-ack cases: empty device/key/rule, unknown RAISE
// severity, an unknown edge token, and a device that no longer exists — none apply an edge, all ack.
func TestRaiseAlarmConsumerPoison(t *testing.T) {
	cases := []struct {
		name    string
		req     model.RaiseAlarmRequest
		devices []*model.Device
	}{
		{"empty device", func() model.RaiseAlarmRequest { r := validReq(); r.DeviceToken = ""; return r }(), []*model.Device{{}}},
		{"empty alarm key", func() model.RaiseAlarmRequest { r := validReq(); r.AlarmKey = ""; return r }(), []*model.Device{{}}},
		{"empty rule id", func() model.RaiseAlarmRequest { r := validReq(); r.RuleID = ""; return r }(), []*model.Device{{}}},
		{"unknown raise severity", func() model.RaiseAlarmRequest { r := validReq(); r.Severity = "catastrophic"; return r }(), []*model.Device{{}}},
		{"zero time", func() model.RaiseAlarmRequest { r := validReq(); r.OccurredTime = time.Time{}; return r }(), []*model.Device{{}}},
		{"unknown edge", func() model.RaiseAlarmRequest { r := validReq(); r.Edge = "sideways"; return r }(), []*model.Device{{}}},
		{"device gone", validReq(), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeAlarmApi{devices: tc.devices}
			rc := newTestConsumer(api)
			ack := &fakeAck{}
			rc.handle(context.Background(), raiseMsg(t, "acme", tc.req, 0, ack))
			if api.edgeCalls != 0 {
				t.Fatalf("poison request must not apply an edge")
			}
			if ack.acks != 1 {
				t.Fatalf("poison must ack-drop: acks=%d", ack.acks)
			}
		})
	}
}

// TestRaiseAlarmConsumerLegacyEmptyEdgeRaises proves an empty edge (a legacy/pre-edge request) is
// treated as a RAISE, never a resolve — so an unstamped request can't be mis-routed to a clear.
func TestRaiseAlarmConsumerLegacyEmptyEdgeRaises(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}}
	rc := newTestConsumer(api)
	req := validReq()
	req.Edge = ""
	rc.handle(context.Background(), raiseMsg(t, "acme", req, 0, &fakeAck{}))
	if api.edgeCalls != 1 || api.lastEdge.edge != model.AlarmEdgeRaised {
		t.Fatalf("an empty edge must apply as raised; got calls=%d edge=%q", api.edgeCalls, api.lastEdge.edge)
	}
}

// TestRaiseAlarmConsumerUndecodable proves a non-JSON body is dropped-and-acked.
func TestRaiseAlarmConsumerUndecodable(t *testing.T) {
	api := &fakeAlarmApi{}
	rc := newTestConsumer(api)
	ack := &fakeAck{}
	rc.handle(context.Background(), messaging.NewConsumedMessage("dc.acme.raise-alarm", []byte("not json"), 0, nil, ack))
	if api.edgeCalls != 0 || ack.acks != 1 {
		t.Fatalf("undecodable must ack-drop without applying: edgeCalls=%d acks=%d", api.edgeCalls, ack.acks)
	}
}

// TestRaiseAlarmConsumerTransientRetry proves a store failure below the cap is left UNACKED (retry via
// AckWait, never an immediate nak that would burn MaxDeliver in ~1.4ms), and at the cap acks (drops).
func TestRaiseAlarmConsumerTransientRetry(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}, edgeErr: errors.New("db down")}
	rc := newTestConsumer(api)

	below := &fakeAck{}
	rc.handle(context.Background(), raiseMsg(t, "acme", validReq(), 1, below))
	if below.acks != 0 {
		t.Fatalf("a transient failure below the cap must be left unacked (AckWait-paced retry), not acked: acks=%d", below.acks)
	}

	atcap := &fakeAck{}
	rc.handle(context.Background(), raiseMsg(t, "acme", validReq(), messaging.MaxDeliver, atcap))
	if atcap.acks != 1 {
		t.Fatalf("at the redelivery cap a failing request must ack-drop: acks=%d", atcap.acks)
	}
}

// TestRaiseAlarmConsumerResolveErrorRetries proves a device-resolution STORE error is left UNACKED
// (retry via AckWait) — distinct from a device-gone (empty result), which drops.
func TestRaiseAlarmConsumerResolveErrorRetries(t *testing.T) {
	api := &fakeAlarmApi{devErr: errors.New("db down")}
	rc := newTestConsumer(api)
	ack := &fakeAck{}
	rc.handle(context.Background(), raiseMsg(t, "acme", validReq(), 0, ack))
	if ack.acks != 0 || api.edgeCalls != 0 {
		t.Fatalf("a resolve error must be left unacked (retry): acks=%d edgeCalls=%d", ack.acks, api.edgeCalls)
	}
}

// deadRecorder captures what the arm writes, and records the context's tenant — the real
// writer scopes the subject from it and is fail-closed without one, so an arm handed the
// wrong context writes nothing and looks identical to one that succeeded.
type deadRecorder struct {
	msgs    []messaging.Message
	tenants []string
}

func (d *deadRecorder) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	tenant, _ := core.TenantFromContext(ctx)
	for range msgs {
		d.tenants = append(d.tenants, tenant)
	}
	d.msgs = append(d.msgs, msgs...)
	return nil
}

// consumerWithDeadLetters builds the consumer the way main.go does: through
// NewRaiseAlarmConsumer, with metrics from NewRaiseAlarmMetrics and the sink from a
// dead-letter producer on the same Microservice, then initialized so its read context
// exists.
//
// 🔴 THROUGH THE CONSTRUCTOR, NOT A STRUCT LITERAL. A literal sets the sink itself, so a
// constructor that dropped the one it was handed would leave every dead-letter test here
// green while the consumer main.go builds dead-lettered nothing: a nil sink is the
// DISABLED shape by design, and it drops the edge without a word.
func consumerWithDeadLetters(t *testing.T, api model.DeviceManagementApi, dead *deadRecorder) *RaiseAlarmConsumer {
	t.Helper()
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "device-management"}
	rc := NewRaiseAlarmConsumer(ms, nil, core.NewNoOpLifecycleCallbacks(), api,
		deadletter.NewProducer(ms).NewSink(dead), NewRaiseAlarmMetrics(ms), 1)
	if err := rc.Initialize(context.Background()); err != nil {
		t.Fatalf("initializing the consumer: %v", err)
	}
	return rc
}

// 🔴 THIS CONSUMER IS THE HOP AFTER REACT, which is why it needed an arm as much as REACT
// did. REACT dead-lettering a detection it could not dispatch covers one hop; an edge REACT
// dispatched successfully could still die here, with the same consequence — a raise that
// does not re-emit until the condition re-breaches, a resolve that strands its alarm.
func TestARaiseAlarmEdgeThatCannotBeAppliedIsDeadLettered(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}, edgeErr: errors.New("the database is away")}
	dead := &deadRecorder{}
	rc := consumerWithDeadLetters(t, api, dead)
	ack := &fakeAck{}

	rc.handle(context.Background(), raiseMsg(t, "acme", validReq(), messaging.MaxDeliver+1, ack))

	if len(dead.msgs) != 1 {
		t.Fatalf("wrote %d dead letters at the cap, want 1", len(dead.msgs))
	}
	e, err := deadletter.Unmarshal(dead.msgs[0].Value)
	if err != nil {
		t.Fatalf("the written letter does not read back: %v", err)
	}
	if e.Kind != deadletter.KindDetectionAction || e.Source != "device-management" {
		t.Fatalf("the letter does not say what it is or who wrote it: %+v", e)
	}
	if e.Attempts != messaging.MaxDeliver+1 {
		t.Fatalf("attempts = %d, want the message's own count", e.Attempts)
	}
	if got, want := dead.msgs[0].DedupID, "mdl.dc_raise-alarm.dc_device-management_raise-alarm.23"; got != want {
		t.Fatalf("dedup id = %q, want %q: the id the max-delivery recorder derives for the same delivery", got, want)
	}
	if dead.tenants[0] != "acme" {
		t.Fatalf("the letter was written under tenant %q", dead.tenants[0])
	}
	if ack.acks != 1 {
		t.Fatalf("a dead-lettered edge must still be acked: acks=%d", ack.acks)
	}
}

// 🔴 A DELETED TENANT'S EDGE IS DROPPED AT ONCE, NOT RETRIED AND LETTERED. The erasure fence
// refuses the write on every delivery, so retrying spends the whole redelivery budget and then
// files a letter about a tenant whose data is being erased — at the cap here, which is the
// delivery the letter would be written on.
func TestARaiseAlarmEdgeForADeletedTenantIsDroppedNotLettered(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}, edgeErr: fmt.Errorf("applying the edge: %w", rdb.ErrTenantPurged)}
	dead := &deadRecorder{}
	reg := prometheus.NewRegistry()
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(reg)
	rc := NewRaiseAlarmConsumer(ms, nil, core.NewNoOpLifecycleCallbacks(), api,
		deadletter.NewProducer(ms).NewSink(dead), NewRaiseAlarmMetrics(ms), 1)
	if err := rc.Initialize(context.Background()); err != nil {
		t.Fatalf("initializing the consumer: %v", err)
	}
	// Read back from the registry, so the assertion is on what the service EXPORTS: a drop for a
	// deleted tenant is counted erased, never as a success or as a retry still pending.
	defer func() {
		if got := loopResults(t, reg, "raise_alarm", core.ResultErased); got != 2 {
			t.Errorf("raise_alarm results{erased} = %v, want 2", got)
		}
		for _, other := range []string{core.ResultOK, core.ResultRetry, core.ResultFailed} {
			if got := loopResults(t, reg, "raise_alarm", other); got != 0 {
				t.Errorf("raise_alarm results{%s} = %v, want 0", other, got)
			}
		}
	}()

	first := &fakeAck{}
	rc.handle(context.Background(), raiseMsg(t, "acme", validReq(), 1, first))
	if first.acks != 1 {
		t.Fatalf("an edge the fence refuses must be acked on its first delivery: acks=%d", first.acks)
	}
	atcap := &fakeAck{}
	rc.handle(context.Background(), raiseMsg(t, "acme", validReq(), messaging.MaxDeliver, atcap))
	if atcap.acks != 1 || len(dead.msgs) != 0 {
		t.Fatalf("an edge for a deleted tenant must be dropped, never lettered: acks=%d letters=%d", atcap.acks, len(dead.msgs))
	}
}

// 🔴 AND NOT BELOW THE CAP — an edge still being retried has not been given up on.
func TestARaiseAlarmEdgeBelowTheCapIsNotDeadLettered(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}, edgeErr: errors.New("the database is away")}
	dead := &deadRecorder{}
	rc := consumerWithDeadLetters(t, api, dead)

	rc.handle(context.Background(), raiseMsg(t, "acme", validReq(), 1, &fakeAck{}))

	if len(dead.msgs) != 0 {
		t.Fatalf("wrote %d dead letters below the cap, want 0", len(dead.msgs))
	}
}

// 🔴 A POISON REQUEST STAYS A DROP. It is not work that failed to finish — it is a request
// the consumer can never apply, and recording it would fill the operator's list of things
// to investigate with things there is nothing to do about.
func TestAPoisonRaiseAlarmRequestIsNotDeadLettered(t *testing.T) {
	api := &fakeAlarmApi{devices: []*model.Device{{}}}
	dead := &deadRecorder{}
	rc := consumerWithDeadLetters(t, api, dead)
	req := validReq()
	req.AlarmKey = ""

	rc.handle(context.Background(), raiseMsg(t, "acme", req, messaging.MaxDeliver, &fakeAck{}))

	if len(dead.msgs) != 0 {
		t.Fatal("a request that can never be applied was filed as one that failed to finish")
	}
}
