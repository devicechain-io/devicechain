// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const windowedVersion = "p@1"

// windowedRules is a version with two windowed metrics, a threshold over one of them, and a rule
// that counts every reading.
func windowedRules(t testing.TB) []ScopedRule {
	t.Helper()
	unit, lo := "Cel", 0.0
	entry, err := dmcontract.WindowedMetrics{
		Inputs: []dmcontract.WindowedMetricInput{{Key: "temp", DataType: "DOUBLE"}, {Key: "hum", DataType: "INT"}},
		Metrics: []dmcontract.WindowedMetric{
			{Key: "rise", Expression: `temp - window.avg(temp, "10m")`, DataType: "DOUBLE", Unit: &unit, Classifier: 7},
			{Key: "damp", Expression: `double(window.last(hum, "10m")) > 60.0 && temp > 5.0`, DataType: "BOOLEAN", Classifier: 8},
			{Key: "floor", Expression: `window.min(temp, "1h")`, DataType: "DOUBLE", Min: &lo, Classifier: 9},
		},
	}.PublishedRule()
	require.NoError(t, err)
	scoped, failed := CompilePublishedRules("acme", windowedVersion, []dmcontract.PublishedDetectionRule{entry,
		{Token: "hot", Definition: `{"name":"hot","type":"threshold","when":{"metric":"rise","op":"gt","threshold":3}}`},
		{Token: "busy", Definition: `{"name":"busy","type":"repeating","count":1,"window":"1h","when":{"cel":"true"}}`}})
	require.Zero(t, failed)
	require.Len(t, scoped, 3)
	return scoped
}

// windowedRig runs the loop's steps: plan, engine, publish.
type windowedRig struct {
	t        *testing.T
	reg      *RuleRegistry
	engine   *core.Engine
	pub      *Publisher
	metrics  *fakeMetrics
	resolved *fakeWriter
	derived  *fakeWriter
	seq      uint64
}

func newWindowedRig(t *testing.T) *windowedRig {
	r := &windowedRig{t: t, reg: NewRuleRegistry(windowedRules(t)), metrics: newFakeMetrics(), resolved: &fakeWriter{}, derived: &fakeWriter{}}
	r.engine = core.NewEngine(r.reg.Cores(), 5*time.Second)
	r.pub = NewPublisher(r.derived, r.reg, r.metrics)
	r.pub.SetResolvedWriter(r.resolved)
	return r
}

var windowedStart = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func reading(at time.Duration, kv ...string) *resolvedevent.ResolvedEvent {
	alt := "sent-by-device"
	s := resolvedevent.ResolvedMeasurementsEntry{OccurredTime: windowedStart.Add(at)}
	for i := 0; i < len(kv); i += 2 {
		s.Entries = append(s.Entries, resolvedevent.ResolvedMeasurementEntry{Name: kv[i], Value: kv[i+1]})
	}
	return &resolvedevent.ResolvedEvent{Source: "mqtt", AltId: &alt, DeviceIncarnation: 42, SourceDeviceToken: "dev-1",
		DeviceTypeToken: "meter", ProfileVersionToken: windowedVersion, ExternalId: "ext",
		Anchors:      []resolvedevent.ResolvedAnchor{{AnchorType: "customer", AnchorToken: "c1", EntityId: 3}},
		OccurredTime: s.OccurredTime, ProcessedTime: s.OccurredTime.Add(time.Second), EventType: eventtype.Measurement,
		Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{s}}}
}

func (r *windowedRig) feed(ev *resolvedevent.ResolvedEvent) PlanResult {
	r.seq++
	plan := r.reg.Plan(r.seq, "acme", ev, ev.OccurredTime, nil, nil)
	require.Zero(r.t, plan.EvalErrors)
	r.engine.ProcessReceived(r.seq, ev.OccurredTime, core.Receipt{Received: ev.ProcessedTime, Stored: ev.ProcessedTime}, plan.Events)
	r.publish(ev.ProcessedTime)
	return plan
}

func (r *windowedRig) publish(at time.Time) {
	for _, d := range r.engine.Drain() {
		require.NoError(r.t, r.pub.Publish(context.Background(), d, at))
	}
}

func (r *windowedRig) outputs() []*resolvedevent.ResolvedEvent {
	var out []*resolvedevent.ResolvedEvent
	for _, w := range r.resolved.writes {
		assert.Equal(r.t, "acme", w.tenant)
		ev, err := resolvedevent.UnmarshalResolvedEvent(w.payload)
		require.NoError(r.t, err)
		out = append(out, ev)
	}
	return out
}

func valuesOf(ev *resolvedevent.ResolvedEvent) map[string]string {
	out := map[string]string{}
	for _, mx := range ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries {
		out[mx.Name] = mx.Value
	}
	return out
}

func TestWindowedMetricsAreWrittenAsAReadingOfTheSameDevice(t *testing.T) {
	r := newWindowedRig(t)
	r.feed(reading(0, "temp", "10"))
	r.feed(reading(time.Minute, "hum", "70"))
	r.feed(reading(2*time.Minute, "temp", "20", "battery", "3"))
	r.feed(reading(3*time.Minute, "battery", "3")) // no input of any formula
	r.engine.Advance(windowedStart.Add(time.Hour))
	r.publish(windowedStart.Add(time.Hour))

	out := r.outputs()
	require.Len(t, out, 2, "a humidity reading has no temp, which every one of the formulas needs")
	assert.Equal(t, map[string]string{"rise": "0", "floor": "10"}, valuesOf(out[0]))
	assert.Equal(t, map[string]string{"rise": "5", "damp": "1", "floor": "10"}, valuesOf(out[1]))

	got := out[1]
	in := reading(2 * time.Minute)
	assert.Equal(t, in.SourceDeviceToken, got.SourceDeviceToken)
	assert.Equal(t, in.DeviceIncarnation, got.DeviceIncarnation)
	assert.Equal(t, in.Anchors, got.Anchors)
	assert.Equal(t, in.ProfileVersionToken, got.ProfileVersionToken)
	assert.True(t, in.OccurredTime.Equal(got.OccurredTime))
	assert.Nil(t, got.AltId)
	for _, mx := range got.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries {
		assert.True(t, mx.Derived)
		require.NotNil(t, mx.Classifier)
		if mx.Name == "rise" {
			assert.EqualValues(t, 7, *mx.Classifier)
			assert.Equal(t, "Cel", *mx.Unit)
			assert.Equal(t, "DOUBLE", *mx.DataType)
		}
	}
	assert.Contains(t, r.metrics.windowed, WindowedComputed)
	assert.Contains(t, r.metrics.windowed, "missing_input", "damp has no humidity at first")
}

func TestARuleReadsAWindowedMetricAndNoOtherRuleCountsItTwice(t *testing.T) {
	r := newWindowedRig(t)
	r.feed(reading(0, "temp", "10"))
	r.feed(reading(time.Minute, "temp", "20"))
	r.feed(reading(2*time.Minute, "temp", "20"))
	out := r.outputs()
	require.Len(t, out, 2)
	derivedBefore := len(r.derived.writes)

	plan := r.feed(out[1])
	require.Len(t, plan.Events, 1, "only the rule that reads the value is fed")
	assert.Equal(t, "acme/p@1/hot", plan.Events[0].Key.Rule)
	assert.Len(t, r.derived.writes, derivedBefore+1, "its reading is behind the frontier, and it still fires")
}

func TestAReplayWritesTheSameWindowedValues(t *testing.T) {
	live := newWindowedRig(t)
	var evs []*resolvedevent.ResolvedEvent
	for i := range 40 {
		evs = append(evs, reading(time.Duration(i)*17*time.Second, "temp", strconv.Itoa(i*i%23)))
	}
	var snap []byte
	for i, ev := range evs {
		live.feed(ev)
		if i == 20 {
			var err error
			snap, err = live.engine.Snapshot()
			require.NoError(t, err)
			live.resolved.writes = nil
		}
	}
	replay := newWindowedRig(t)
	var err error
	replay.engine, err = core.Restore(replay.reg.Cores(), 5*time.Second, snap)
	require.NoError(t, err)
	replay.seq = 21
	for _, ev := range evs[21:] {
		replay.feed(ev)
	}
	require.Len(t, live.resolved.writes, 19)
	assert.Equal(t, live.resolved.writes, replay.resolved.writes)
}

func TestAFullEventStreamDropsAWindowedValueAndHoldsNothingBack(t *testing.T) {
	r := newWindowedRig(t)
	r.resolved.err = messaging.ErrStreamBackpressure
	r.feed(reading(0, "temp", "10"))
	r.feed(reading(time.Minute, "temp", "20"))
	assert.Equal(t, 1, r.metrics.rejected[RejectBackpressure])
}

func TestValuesResolvedEventsNeverAcceptsAreRetriedThenDropped(t *testing.T) {
	r := newWindowedRig(t)
	r.resolved.err = errors.New("no response")
	r.feed(reading(0, "temp", "10"))
	r.engine.Advance(windowedStart.Add(time.Hour))
	det := r.engine.Drain()[0]
	require.Error(t, r.pub.Publish(context.Background(), det, windowedStart), "a short outage is retried")

	r.pub.outage.since = time.Now().Add(-resolvedPatience)
	require.NoError(t, r.pub.Publish(context.Background(), det, windowedStart), "a long one stops holding detections back")
	r.resolved.err = nil
	require.NoError(t, r.pub.Publish(context.Background(), det, windowedStart))
	assert.Empty(t, r.resolved.writes, "nothing is tried until the pause is over")
	assert.Equal(t, 2, r.metrics.rejected[RejectUnpublished])

	r.pub.outage.until = time.Now()
	require.NoError(t, r.pub.Publish(context.Background(), det, windowedStart))
	assert.Len(t, r.resolved.writes, 1)
	assert.False(t, r.pub.outage.failed(time.Now()), "a success starts the patience again")
}

func TestABrokenWindowedEntryLeavesTheRulesRunning(t *testing.T) {
	scoped, failed := CompilePublishedRules("acme", windowedVersion, []dmcontract.PublishedDetectionRule{
		{Token: dmcontract.WindowedMetricsToken, Definition: `{"type":"windowedMetrics","metrics":[{"key":"x","expression":"nope","dataType":"DOUBLE"}]}`},
		{Token: "hot", Definition: `{"name":"hot","type":"threshold","when":{"metric":"rise","op":"gt","threshold":3}}`}})
	assert.Equal(t, 1, failed)
	require.Len(t, scoped, 1)
	assert.Zero(t, NewRuleRegistry(windowedRules(t)[:1]).RuleCountsByTenant()["acme"])
}
