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

// One message is one reading per instant, however the device split it: each entry sees the others,
// a metric sent twice counts once with its first value, and the values are on the first entry.
func TestEntriesOfOneInstantAreOneReading(t *testing.T) {
	r := newStoreRig(t, 0)
	ev := reading(0, "temp", "10")
	p := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	for _, kv := range [][2]string{{"hum", "70"}, {"temp", "2"}} {
		p.Entries = append(p.Entries, reading(0, kv[0], kv[1]).Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries...)
	}
	p.Entries = append(p.Entries, reading(time.Minute, "temp", "20").Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries...)
	out := r.store.Apply("acme", ev, ev.ProcessedTime)
	require.NotNil(t, out)
	got, err := resolvedevent.UnmarshalResolvedEvent(out.Payload)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"rise": "0", "damp": "1", "floor": "10"}, valuesOf(got))
	in := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries
	require.Len(t, in, 4)
	assert.Equal(t, map[string]string{"temp": "10", "rise": "0", "damp": "1", "floor": "10"}, valuesOf(ev))
	assert.Len(t, in[1].Entries, 1)
	assert.Len(t, in[2].Entries, 1)
	p.Entries = in[3:]
	ev.Payload = p
	assert.Equal(t, "5", valuesOf(ev)["rise"], "20 less the average of 10 and 20")
}

func under(version string, ev *resolvedevent.ResolvedEvent) *resolvedevent.ResolvedEvent {
	ev.ProfileVersionToken = version
	return ev
}

// A reading resolved before a version was published can arrive after the first of that version. It
// gets no value and leaves the version's windows alone.
func TestAReadingInFlightAtAPublishLeavesTheNewWindowsAlone(t *testing.T) {
	r := newStoreRig(t, 0)
	r.apply(reading(0, "temp", "100"))
	assert.Equal(t, "0", r.apply(under("p@2", reading(time.Minute, "temp", "10")))["rise"], "a new version starts again")
	assert.Equal(t, "5", r.apply(under("p@2", reading(2*time.Minute, "temp", "20")))["rise"])
	assert.Nil(t, r.apply(reading(3*time.Minute, "temp", "100")))
	assert.Equal(t, 3, r.outcomes[WindowOutdated])
	assert.Equal(t, "10", r.apply(under("p@2", reading(4*time.Minute, "temp", "30")))["rise"], "30 less the average of 10, 20 and 30")
	assert.Equal(t, 1, r.store.order.Len())
}

// A rollback makes an older version active again. Its readings start again once the device has sent
// nothing under the newer one for five minutes.
func TestARollbackStartsTheOlderVersionAgain(t *testing.T) {
	r := newStoreRig(t, 0)
	r.apply(under("p@2", reading(0, "temp", "100")))
	assert.Nil(t, r.apply(reading(time.Minute, "temp", "10")))
	assert.Nil(t, r.apply(reading(5*time.Minute, "temp", "10")))
	assert.Equal(t, "0", r.apply(reading(5*time.Minute+time.Second, "temp", "10"))["rise"])
	assert.Equal(t, "5", r.apply(reading(6*time.Minute, "temp", "20"))["rise"])
}

// The unit that replaces another under the same device starts empty, and a reading of the old one
// still on its way changes nothing. A reading that does not name its unit joins what is there.
func TestAReplacementUnitStartsAgain(t *testing.T) {
	r := newStoreRig(t, 0)
	of := func(unit uint64, ev *resolvedevent.ResolvedEvent) *resolvedevent.ResolvedEvent {
		ev.UnitGeneration = &unit
		return ev
	}
	r.apply(of(0, reading(0, "temp", "100")))
	assert.Equal(t, "0", r.apply(of(1, reading(time.Minute, "temp", "10")))["rise"])
	assert.Nil(t, r.apply(of(0, reading(time.Minute, "temp", "100"))))
	assert.Equal(t, "5", r.apply(reading(2*time.Minute, "temp", "20"))["rise"])
	assert.Equal(t, "10", r.apply(of(1, reading(3*time.Minute, "temp", "30")))["rise"])
	assert.Equal(t, 1, r.store.order.Len())
}

// A version without a time function is a version the device has reported under, too.
func TestAVersionWithoutTimeFunctionsEndsTheWindows(t *testing.T) {
	r := newStoreRig(t, 0)
	r.apply(reading(0, "temp", "100"))
	assert.Nil(t, r.apply(under("p@3", reading(time.Minute, "temp", "50"))))
	assert.Nil(t, r.apply(reading(2*time.Minute, "temp", "10")), "still on its way")
	assert.Nil(t, r.apply(under("p@3", reading(4*time.Minute, "battery", "3"))))
	assert.Nil(t, r.apply(reading(8*time.Minute, "temp", "10")), "p@3 was heard four minutes before")
	assert.Equal(t, "0", r.apply(reading(9*time.Minute+time.Second, "temp", "10"))["rise"], "a rollback starts again")
	assert.Nil(t, r.apply(under("p@3", from("dev-2", 0, "temp", "10"))))
	assert.Equal(t, 1, r.store.order.Len(), "a device that never had windows is not remembered")
}

// The new unit's first reading may carry nothing a formula reads. The old unit's readings are over
// all the same.
func TestAReplacementUnitIsSeenInAnyReading(t *testing.T) {
	r := newStoreRig(t, 0)
	of := func(unit uint64, ev *resolvedevent.ResolvedEvent) *resolvedevent.ResolvedEvent {
		ev.UnitGeneration = &unit
		return ev
	}
	r.apply(of(1, reading(0, "temp", "100")))
	assert.Nil(t, r.apply(of(2, reading(time.Minute, "battery", "3"))))
	assert.Nil(t, r.apply(of(1, reading(time.Minute, "temp", "100"))))
	assert.Equal(t, "0", r.apply(of(2, reading(2*time.Minute, "temp", "10")))["rise"])
}

// A newer version whose windows do not fit still ends the older one's.
func TestAVersionWithoutRoomEndsTheOlderWindows(t *testing.T) {
	r := newStoreRig(t, 0)
	entry, err := dmcontract.WindowedMetrics{Inputs: []dmcontract.WindowedMetricInput{{Key: "temp", DataType: "DOUBLE"}},
		Metrics: []dmcontract.WindowedMetric{{Key: "low", Expression: `window.min(temp, "10m")`, DataType: "DOUBLE"}}}.PublishedRule()
	require.NoError(t, err)
	small, failed := CompilePublishedRules("acme", "p@0", []dmcontract.PublishedDetectionRule{entry})
	require.Zero(t, failed)
	r.reg.Upsert(small[0])
	assert.Equal(t, "10", r.apply(under("p@0", reading(0, "temp", "10")))["low"])
	r.store.tenantLimit = r.store.size
	assert.Nil(t, r.apply(reading(time.Minute, "temp", "20")))
	assert.Equal(t, 3, r.outcomes[WindowOverLimit])
	assert.Nil(t, r.apply(under("p@0", reading(time.Minute, "temp", "30"))), "an older version's, still on its way")
	assert.LessOrEqual(t, r.store.size, r.store.tenantLimit)
	r.store.tenantLimit = DefaultWindowBytesPerTenant
	assert.Equal(t, "0", r.apply(reading(2*time.Minute, "temp", "20"))["rise"], "it begins as soon as there is room")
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
	d := deviceWindows{Rule: sr.id(), Device: device, Incarnation: 42, Formulas: sr.Windowed.digest}
	d.reserve(sr.Windowed)
	return d.Size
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
	assert.Equal(t, r.store.byTenant, next.store.byTenant)
	assert.Equal(t, "5", next.apply(from("a", 2*time.Minute, "temp", "20"))["rise"])

	// A process that has not read the version yet keeps its windows, and they count.
	late := &storeRig{t: t, reg: NewRuleRegistry(nil), outcomes: map[string]int{}}
	late.store = NewWindowStore(late.reg, 0, func(string) {}, func() {})
	require.NoError(t, late.store.Restore(snap))
	assert.Equal(t, r.store.size, late.store.size)
	for _, sr := range windowedRules(t, windowedVersion) {
		late.reg.Upsert(sr)
	}
	assert.Equal(t, "5", late.apply(from("a", 2*time.Minute, "temp", "20"))["rise"])
	assert.NotNil(t, late.apply(from("c", 26*time.Hour, "temp", "20")))
	assert.Equal(t, 1, late.store.order.Len(), "what is never judged is dropped when idle")

	assert.Error(t, newStoreRig(t, 0).store.Restore([]byte(`{"windows":{"v":2}}`)))
	assert.Error(t, newStoreRig(t, 0).store.Restore([]byte(`{"windows":{"v":1,"devices":"AA"}}`)))
	cut := newStoreRig(t, 0)
	require.NoError(t, cut.store.Restore(regexp.MustCompile(`"kept":"([^"]*)[^"]{4}"`).ReplaceAll(snap, []byte(`"kept":"$1"`))))
	assert.Equal(t, "0", cut.apply(from("a", 2*time.Minute, "temp", "20"))["rise"], "windows that cannot be read start again")
	assert.Equal(t, 2, cut.store.order.Len())
}

func TestWindowsAreDroppedByDeviceAndByEntry(t *testing.T) {
	r := newStoreRig(t, 0)
	for _, d := range []string{"a", "b"} {
		r.apply(from(d, 0, "temp", "10"))
	}
	assert.Zero(t, r.store.DropSeries("acme", "a", func(_ string, _ time.Time, raised bool) bool { return raised }))
	all := func(string, time.Time, bool) bool { return true }
	assert.Zero(t, r.store.DropSeries("other", "a", all))
	assert.Equal(t, 1, r.store.DropSeries("acme", "a", all))
	var left []string
	r.store.Devices(func(tenant, device string) { left = append(left, tenant+"/"+device) })
	assert.Equal(t, []string{"acme/b"}, left)
	assert.Equal(t, 1, r.store.RemoveMatching(func(id string) bool {
		return id == PublishedRuleID("acme", windowedVersion, dmcontract.WindowedMetricsToken)
	}))
	assert.Zero(t, r.store.size)
	assert.Empty(t, r.store.byTenant)
}

// A term start asks this of every device held, live ones included: a scan of all for each takes
// minutes at a partition's limit. The entry planted here is of another type, so a scan panics on it.
func TestDroppingADeviceDoesNotScanTheOthers(t *testing.T) {
	r := newStoreRig(t, 0)
	r.apply(from("a", 0, "temp", "10"))
	r.store.order.PushFront("not a device")
	r.store.order.PushBack("not a device")
	live := func(string, time.Time, bool) bool { return false }
	assert.Zero(t, r.store.DropSeries("acme", "a", live))
	assert.Zero(t, r.store.DropSeries("acme", "b", live))
	assert.Equal(t, 1, r.store.DropSeries("acme", "a", func(string, time.Time, bool) bool { return true }))
}

func TestABrokenWindowedEntryLeavesTheRulesRunning(t *testing.T) {
	scoped, failed := CompilePublishedRules("acme", windowedVersion, []dmcontract.PublishedDetectionRule{
		{Token: dmcontract.WindowedMetricsToken, Definition: `{"type":"windowedMetrics","metrics":[{"key":"x","expression":"nope","dataType":"DOUBLE"}]}`},
		{Token: "hot", Definition: `{"name":"hot","type":"threshold","when":{"metric":"rise","op":"gt","threshold":3}}`}})
	assert.Equal(t, 1, failed)
	require.Len(t, scoped, 1)
	assert.Zero(t, NewRuleRegistry(windowedRules(t, windowedVersion)[:1]).RuleCountsByTenant()["acme"])
}
