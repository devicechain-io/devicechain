// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const windowedVersion = "p@1"

// windowedRules is a version with three windowed metrics, a threshold over one of them, and a rule
// that counts every reading.
func windowedRules(t testing.TB, version string) []ScopedRule {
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
	scoped, failed := CompilePublishedRules("acme", version, []dmcontract.PublishedDetectionRule{entry,
		{Token: "hot", Definition: `{"name":"hot","type":"threshold","when":{"metric":"rise","op":"gt","threshold":3}}`},
		{Token: "busy", Definition: `{"name":"busy","type":"repeating","count":1,"window":"1h","when":{"cel":"true"}}`}})
	require.Zero(t, failed)
	require.Len(t, scoped, 3)
	return scoped
}

// storeRig is a store over that version.
type storeRig struct {
	t        testing.TB
	reg      *RuleRegistry
	store    *WindowStore
	outcomes map[string]int
	late     int
}

func newStoreRig(t testing.TB, tenantLimit int) *storeRig {
	r := &storeRig{t: t, reg: NewRuleRegistry(append(windowedRules(t, windowedVersion), windowedRules(t, "p@2")...)), outcomes: map[string]int{}}
	r.store = NewWindowStore(r.reg, tenantLimit, func(o string) { r.outcomes[o]++ }, func() { r.late++ })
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

// apply gives ev to the store and returns the values it computed.
func (r *storeRig) apply(ev *resolvedevent.ResolvedEvent) map[string]string {
	out := r.store.Apply("acme", ev, ev.ProcessedTime)
	if out == nil {
		return nil
	}
	got, err := resolvedevent.UnmarshalResolvedEvent(out.Payload)
	require.NoError(r.t, err)
	return valuesOf(got)
}

func from(device string, at time.Duration, kv ...string) *resolvedevent.ResolvedEvent {
	ev := reading(at, kv...)
	ev.SourceDeviceToken = device
	return ev
}

func valuesOf(ev *resolvedevent.ResolvedEvent) map[string]string {
	out := map[string]string{}
	for _, mx := range ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries {
		out[mx.Name] = mx.Value
	}
	return out
}

func TestWindowedMetricsAreWrittenAsAReadingOfTheSameDevice(t *testing.T) {
	r := newStoreRig(t, 0)
	assert.Equal(t, map[string]string{"rise": "0", "floor": "10"}, r.apply(reading(0, "temp", "10")))
	assert.Nil(t, r.apply(reading(time.Minute, "hum", "70")), "without temp none of the formulas has a value")
	plain := reading(90*time.Second, "battery", "3")
	assert.Nil(t, r.apply(plain))

	in := reading(2*time.Minute, "temp", "20", "battery", "3")
	out := r.store.Apply("acme", in, in.ProcessedTime)
	require.NotNil(t, out)
	assert.Equal(t, map[string]string{"temp": "20", "battery": "3", "rise": "5", "damp": "1", "floor": "10"}, valuesOf(in),
		"the rules are given the reading with its values")
	got, err := resolvedevent.UnmarshalResolvedEvent(out.Payload)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"rise": "5", "damp": "1", "floor": "10"}, valuesOf(got))
	assert.Equal(t, in.SourceDeviceToken, got.SourceDeviceToken)
	assert.Equal(t, in.DeviceIncarnation, got.DeviceIncarnation)
	assert.Equal(t, in.Anchors, got.Anchors)
	assert.Equal(t, in.ProfileVersionToken, got.ProfileVersionToken)
	assert.True(t, in.OccurredTime.Equal(got.OccurredTime))
	assert.True(t, in.ProcessedTime.Equal(got.ProcessedTime))
	assert.True(t, got.Computed)
	assert.Equal(t, out.DedupID, *got.AltId)
	assert.Contains(t, out.DedupID, "calc:42:")
	for _, mx := range got.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries {
		assert.True(t, mx.Derived)
		if mx.Name == "rise" {
			assert.EqualValues(t, 7, *mx.Classifier)
			assert.Equal(t, "Cel", *mx.Unit)
			assert.Equal(t, "DOUBLE", *mx.DataType)
		}
	}
	assert.Equal(t, map[string]int{WindowedComputed: 5, "missing_input": 2}, r.outcomes)
}

// A reading that arrives late gets a value of its own time and counts in what is computed from then
// on. Over a whole window late it does neither.
func TestALateReadingCountsFromThenOn(t *testing.T) {
	r := newStoreRig(t, 0)
	r.apply(reading(0, "temp", "10"))
	assert.Equal(t, "5", r.apply(reading(5*time.Minute, "temp", "20"))["rise"])
	assert.Equal(t, "15", r.apply(reading(2*time.Minute, "temp", "40"))["rise"], "40 less the average of 10 and 40")
	assert.Equal(t, "-2.5", r.apply(reading(6*time.Minute, "temp", "20"))["rise"], "20 less the average of 10, 40, 20 and 20")
	assert.Zero(t, r.late)
	r.apply(reading(3*time.Hour, "temp", "10"))
	values := r.apply(reading(0, "temp", "10"))
	assert.NotContains(t, values, "rise")
	assert.NotContains(t, values, "floor")
	assert.Equal(t, 1, r.late)
}

// Two messages of one time are two readings, and the second sees the first.
func TestTwoReadingsOfOneTime(t *testing.T) {
	r := newStoreRig(t, 0)
	assert.Equal(t, "0", r.apply(reading(0, "temp", "10"))["rise"])
	assert.Equal(t, "5", r.apply(reading(0, "temp", "20"))["rise"])
}

func TestADeviceThatMovesToAnotherVersionStartsAgain(t *testing.T) {
	r := newStoreRig(t, 0)
	r.apply(reading(0, "temp", "10"))
	ev := reading(time.Minute, "temp", "20")
	ev.ProfileVersionToken = "p@2"
	assert.Equal(t, "0", r.apply(ev)["rise"])
	assert.Equal(t, 1, r.store.order.Len())
}

// Over a limit a new device gets no value, and one already held keeps its windows.
func TestTheLimitsAdmitNoNewDevice(t *testing.T) {
	r := newStoreRig(t, 3*newStoreRig(t, 0).reservedFor("dev-1")+1)
	for i := range 5 {
		values := r.apply(from("dev-"+strconv.Itoa(i), time.Duration(i)*time.Second, "temp", "10"))
		assert.Equal(t, i < 3, values != nil, "device %d", i)
	}
	assert.Equal(t, 6, r.outcomes[WindowOverLimit], "three metrics of two devices")
	assert.Equal(t, "5", r.apply(from("dev-0", time.Minute, "temp", "20"))["rise"])
	refused := from("dev-4", time.Minute, "temp", "20")
	assert.Nil(t, r.apply(refused))
	assert.Equal(t, map[string]string{"temp": "20"}, valuesOf(refused), "its rules still get the reading")

	// A device silent for a day gives its place up.
	assert.NotNil(t, r.apply(from("dev-9", 25*time.Hour, "temp", "10")))
	assert.Equal(t, 1, r.store.order.Len())

	// The partition's own limit holds whatever the tenants' are.
	r.store.size = WindowBytesPerPartition
	assert.Nil(t, r.apply(from("dev-10", 25*time.Hour, "temp", "10")))
	assert.NotNil(t, r.apply(from("dev-9", 25*time.Hour, "temp", "10")))
}

func (r *storeRig) reservedFor(device string) int {
	sr := r.reg.windowedFor("acme", windowedVersion)
	d := deviceWindows{Rule: sr.id(), Device: device, Incarnation: 42}
	d.reserve(sr)
	return d.size
}

// What is reserved for a device covers what it takes in the snapshot, with its windows full of the
// numbers that take most.
func TestTheReservedSizeCoversTheSnapshot(t *testing.T) {
	r := newStoreRig(t, 0)
	for i := range 90 {
		for d := range 4 {
			ev := from(fmt.Sprintf("device-with-a-long-name-%d", d), time.Duration(i)*time.Minute, "temp", strconv.FormatFloat(1.0/float64(i+3), 'g', -1, 64), "hum", "77")
			ev.DeviceIncarnation = 1<<64 - 1
			r.apply(ev)
		}
	}
	snap, err := r.store.AppendSnapshot([]byte(`{}`))
	require.NoError(t, err)
	assert.LessOrEqual(t, len(snap), r.store.size)
	assert.Greater(t, len(snap), r.store.size/3, "the reservation is not far above what is used")
}

func TestTheSnapshotRestoresTheWindows(t *testing.T) {
	r := newStoreRig(t, 0)
	engine := []byte(`{"a":1}`)
	same, err := r.store.AppendSnapshot(engine)
	require.NoError(t, err)
	assert.Equal(t, string(engine), string(same))

	r.apply(from("a", 0, "temp", "10"))
	r.apply(from("b", time.Minute, "temp", "10", "hum", "3"))
	snap, err := r.store.AppendSnapshot(engine)
	require.NoError(t, err)
	require.True(t, json.Valid(snap))

	next := newStoreRig(t, 0)
	require.NoError(t, next.store.Restore(snap))
	again, err := next.store.AppendSnapshot(engine)
	require.NoError(t, err)
	assert.Equal(t, string(snap), string(again))
	assert.Equal(t, r.store.size, next.store.size)
	assert.Equal(t, "5", next.apply(from("a", 2*time.Minute, "temp", "20"))["rise"])

	// The windows of a version that is gone, or whose formulas changed, are left out.
	gone := NewWindowStore(NewRuleRegistry(nil), 0, func(string) {}, func() {})
	require.NoError(t, gone.Restore(snap))
	assert.Zero(t, gone.order.Len())

	assert.Error(t, newStoreRig(t, 0).store.Restore([]byte(`{"windows":{"v":2}}`)))
	assert.Error(t, newStoreRig(t, 0).store.Restore([]byte(`{"windows":{"v":1,"devices":"AA"}}`)))
	cut := newStoreRig(t, 0)
	require.NoError(t, cut.store.Restore(regexp.MustCompile(`"kept":"[^"]*"`).ReplaceAll(snap, []byte(`"kept":"AA=="`))))
	assert.Zero(t, cut.store.order.Len(), "windows that cannot be read are left out")
}

func TestWindowsAreDroppedByDeviceAndByEntry(t *testing.T) {
	r := newStoreRig(t, 0)
	for _, d := range []string{"a", "b"} {
		r.apply(from(d, 0, "temp", "10"))
	}
	assert.Zero(t, r.store.DropSeries("a", func(_ string, _ time.Time, raised bool) bool { return raised }))
	assert.Equal(t, 1, r.store.DropSeries("a", func(string, time.Time, bool) bool { return true }))
	var left []string
	r.store.Devices(func(tenant, device string) { left = append(left, tenant+"/"+device) })
	assert.Equal(t, []string{"acme/b"}, left)
	assert.Equal(t, 1, r.store.RemoveMatching(func(id string) bool {
		return id == PublishedRuleID("acme", windowedVersion, dmcontract.WindowedMetricsToken)
	}))
	assert.Zero(t, r.store.size)
	assert.Empty(t, r.store.byTenant)
}

func TestABrokenWindowedEntryLeavesTheRulesRunning(t *testing.T) {
	scoped, failed := CompilePublishedRules("acme", windowedVersion, []dmcontract.PublishedDetectionRule{
		{Token: dmcontract.WindowedMetricsToken, Definition: `{"type":"windowedMetrics","metrics":[{"key":"x","expression":"nope","dataType":"DOUBLE"}]}`},
		{Token: "hot", Definition: `{"name":"hot","type":"threshold","when":{"metric":"rise","op":"gt","threshold":3}}`}})
	assert.Equal(t, 1, failed)
	require.Len(t, scoped, 1)
	assert.Zero(t, NewRuleRegistry(windowedRules(t, windowedVersion)[:1]).RuleCountsByTenant()["acme"])
}
