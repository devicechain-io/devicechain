// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"math/rand"
	"strconv"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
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

// windowedRig runs the stage beside the engine it has to keep step with.
type windowedRig struct {
	t        *testing.T
	stage    *Stage
	engine   *core.Engine
	outcomes []string
	out      []*resolvedevent.ResolvedEvent
	seq      uint64
}

func newWindowedRig(t *testing.T) *windowedRig {
	reg := NewRuleRegistry(windowedRules(t))
	r := &windowedRig{t: t, engine: core.NewEngine(reg.Cores(), 5*time.Second)}
	r.stage = NewStage(reg, 5*time.Second, func(o string) { r.outcomes = append(r.outcomes, o) })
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

func (r *windowedRig) feed(ev *resolvedevent.ResolvedEvent) Taken {
	r.seq++
	receipt := core.Receipt{Received: ev.ProcessedTime, Stored: ev.ProcessedTime}
	taken := r.stage.Take("acme", ev, receipt)
	r.take(r.stage.Advance(ev.OccurredTime, receipt))
	r.engine.ProcessReceived(r.seq, ev.OccurredTime, receipt, nil)
	require.Equal(r.t, r.engine.Watermark(), r.stage.frontier)
	return taken
}

func (r *windowedRig) advance(at time.Duration) {
	r.take(r.stage.Advance(windowedStart.Add(at), core.Receipt{}))
	r.engine.Advance(windowedStart.Add(at))
	require.Equal(r.t, r.engine.Watermark(), r.stage.frontier)
}

func (r *windowedRig) take(final []Final) {
	for _, f := range final {
		require.True(r.t, f.Reading.OccurredTime.Before(r.stage.frontier))
		if f.Output == nil {
			continue
		}
		assert.Equal(r.t, "acme", f.Output.Tenant)
		ev, err := resolvedevent.UnmarshalResolvedEvent(f.Output.Payload)
		require.NoError(r.t, err)
		r.out = append(r.out, ev)
	}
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
	r.advance(time.Hour)

	out := r.out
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
	assert.True(t, in.ProcessedTime.Equal(got.ProcessedTime), "a value computed late must not look new")
	assert.Nil(t, got.AltId)
	assert.True(t, got.Computed)
	for _, mx := range got.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries {
		assert.True(t, mx.Derived)
		require.NotNil(t, mx.Classifier)
		if mx.Name == "rise" {
			assert.EqualValues(t, 7, *mx.Classifier)
			assert.Equal(t, "Cel", *mx.Unit)
			assert.Equal(t, "DOUBLE", *mx.DataType)
		}
	}
	assert.Contains(t, r.outcomes, WindowedComputed)
	assert.Contains(t, r.outcomes, "missing_input", "damp has no humidity at first")
}

// The stage must stand where the engine stands, whatever order the readings and the wall clock come
// in: a reading it calls final too early could still be preceded, and one it calls final too late
// reaches the engine after its pane has closed.
func TestTheStageKeepsTheEnginesFrontier(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	r := newWindowedRig(t)
	for i := range 2000 {
		at := time.Duration(i)*time.Second + time.Duration(rng.Intn(20_000)-10_000)*time.Millisecond
		if i%50 == 49 {
			r.advance(at)
			continue
		}
		ev := reading(at, "temp", strconv.Itoa(rng.Intn(50)))
		ev.SourceDeviceToken = "dev-" + strconv.Itoa(i%7)
		// Stored up to 3 s before or after the device's own time: a fast clock moves no frontier past it.
		ev.ProcessedTime = ev.OccurredTime.Add(time.Duration(rng.Intn(6000)-3000) * time.Millisecond)
		r.feed(ev)
	}
	assert.Greater(t, len(r.out), 1500)
}

func TestReadingsOfOneInstantAreOneReading(t *testing.T) {
	r := newWindowedRig(t)
	r.feed(reading(0, "temp", "10"))
	r.feed(reading(0, "hum", "70", "temp", "99"))
	r.advance(time.Hour)
	require.Len(t, r.out, 1)
	assert.Equal(t, map[string]string{"rise": "0", "damp": "1", "floor": "10"}, valuesOf(r.out[0]), "the first temp counts, as in the store")
}

func TestAReadingTooLateForItsWindowIsCountedAndNotHeld(t *testing.T) {
	r := newWindowedRig(t)
	r.feed(reading(time.Hour, "temp", "10"))
	r.advance(2 * time.Hour)
	assert.Equal(t, Taken{Late: 1}, r.feed(reading(time.Hour, "temp", "11")), "the device's last final reading")
	r.advance(50 * time.Hour)
	ev := reading(20*time.Hour, "temp", "11")
	assert.Equal(t, Taken{Late: 1}, r.feed(ev), "over a day behind")
	// Held or refused, a device's windows are forgotten only when nothing accepted could see them.
	snap, err := r.stage.AppendSnapshot([]byte(`{}`), nil)
	require.NoError(t, err)
	assert.Equal(t, `{}`, string(snap))
	assert.Empty(t, r.stage.series)
}

func TestABrokenWindowedEntryLeavesTheRulesRunning(t *testing.T) {
	scoped, failed := CompilePublishedRules("acme", windowedVersion, []dmcontract.PublishedDetectionRule{
		{Token: dmcontract.WindowedMetricsToken, Definition: `{"type":"windowedMetrics","metrics":[{"key":"x","expression":"nope","dataType":"DOUBLE"}]}`},
		{Token: "hot", Definition: `{"name":"hot","type":"threshold","when":{"metric":"rise","op":"gt","threshold":3}}`}})
	assert.Equal(t, 1, failed)
	require.Len(t, scoped, 1)
	assert.Zero(t, NewRuleRegistry(windowedRules(t)[:1]).RuleCountsByTenant()["acme"])
}
