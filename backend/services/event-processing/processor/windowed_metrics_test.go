// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dmmodel "github.com/devicechain-io/dc-device-management/model"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/preview"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resolvedCapture is resolved-events as the values are written to it, by goroutines.
type resolvedCapture struct {
	mu     sync.Mutex
	err    error
	tries  int
	writes map[string]string // dedup id to payload
	twice  []string          // ids written again with other bytes
}

func (w *resolvedCapture) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tries++
	if w.err != nil {
		return w.err
	}
	for _, m := range msgs {
		if old, ok := w.writes[m.DedupID]; ok && old != string(m.Value) {
			w.twice = append(w.twice, m.DedupID)
		}
		if w.writes == nil {
			w.writes = map[string]string{}
		}
		w.writes[m.DedupID] = string(m.Value)
	}
	return nil
}
func (w *resolvedCapture) WriteToDevice(context.Context, string, ...messaging.Message) error {
	return errors.New("not used")
}
func (w *resolvedCapture) HandleResponse(error) {}

func (w *resolvedCapture) fail(err error) { w.mu.Lock(); w.err = err; w.mu.Unlock() }
func (w *resolvedCapture) count() (tries, writes int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tries, len(w.writes)
}

// events is what was written, by device time.
func (w *resolvedCapture) events(t *testing.T) []*resolvedevent.ResolvedEvent {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []*resolvedevent.ResolvedEvent
	for _, b := range w.writes {
		ev, err := resolvedevent.UnmarshalResolvedEvent([]byte(b))
		require.NoError(t, err)
		out = append(out, ev)
	}
	slices.SortFunc(out, func(a, b *resolvedevent.ResolvedEvent) int { return a.OccurredTime.Compare(b.OccurredTime) })
	return out
}

// windowedRig is a loop over a version whose metric `rise` is the temperature less its ten-minute
// average, and the given rules.
type windowedRig struct {
	t        *testing.T
	rp       *ResolvedEventsProcessor
	store    *model.SnapshotStore
	defs     map[string]string
	shards   int
	clock    *detectcore.ManualClock
	derived  *derivedCapture
	resolved *resolvedCapture
	seq      uint64
	sent     []messaging.Message
	limit    int // MaxWindowBytesPerTenant

	denied    bool // what the broker answers about the right to publish, and how often it was asked
	deniedErr error
	asked     int
}

func windowedRegistry(t *testing.T, defs map[string]string) *runtime.RuleRegistry {
	t.Helper()
	entry, err := dmcontract.WindowedMetrics{
		Inputs:  []dmcontract.WindowedMetricInput{{Key: "temp", DataType: "DOUBLE"}},
		Metrics: []dmcontract.WindowedMetric{{Key: "rise", Expression: `temp - window.avg(temp, "10m")`, DataType: "DOUBLE"}},
	}.PublishedRule()
	require.NoError(t, err)
	published := []dmcontract.PublishedDetectionRule{entry}
	for token, def := range defs {
		published = append(published, dmcontract.PublishedDetectionRule{Token: token, Definition: def})
	}
	scoped, failed := runtime.CompilePublishedRules("acme", "p@1", published)
	require.Zero(t, failed)
	return runtime.NewRuleRegistry(scoped)
}

func newWindowedRig(t *testing.T, shards int, defs map[string]string) *windowedRig {
	r := &windowedRig{t: t, store: newTestStore(t), defs: defs, shards: shards,
		clock: detectcore.NewManualClock(testBase), derived: &derivedCapture{}, resolved: &resolvedCapture{}}
	r.restart()
	t.Cleanup(func() { r.rp.closeDetector() })
	return r
}

// restart replaces the loop with one restored from the last committed snapshot.
func (r *windowedRig) restart() {
	r.t.Helper()
	if r.rp != nil {
		r.rp.closeDetector()
	}
	reg := windowedRegistry(r.t, r.defs)
	r.rp = &ResolvedEventsProcessor{
		Store: r.store,
		cfg: Config{PartitionId: "singleton", CheckpointEvents: 100000, CheckpointInterval: time.Hour, TickInterval: time.Hour,
			Lateness: 5 * time.Second, IdleAdvanceGuard: time.Second, Clock: r.clock, Output: serialOutput,
			Shards: r.shards, MaxWindowBytesPerTenant: r.limit, ResolvedWriter: r.resolved,
			ResolvedDenied: func(context.Context) (bool, error) { r.asked++; return r.denied, r.deniedErr }},
		registry: reg, publisher: runtime.NewPublisher(r.derived, reg, (*DetectMetrics)(nil)),
		clock: r.clock, procCtx: context.Background(), backlogProbe: &fakeProber{}, Replay: &fakeReplayOpener{},
	}
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-processing"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	r.rp.metrics = NewDetectMetrics(ms)
	require.NoError(r.t, r.rp.restore(context.Background()))
	r.seq = r.rp.engine.LastSeq()
}

func windowedReading(device string, at time.Duration, kv ...string) *resolvedevent.ResolvedEvent {
	s := resolvedevent.ResolvedMeasurementsEntry{OccurredTime: testBase.Add(at)}
	for i := 0; i < len(kv); i += 2 {
		s.Entries = append(s.Entries, resolvedevent.ResolvedMeasurementEntry{Name: kv[i], Value: kv[i+1]})
	}
	return &resolvedevent.ResolvedEvent{Source: "mqtt", DeviceIncarnation: 1, SourceDeviceToken: device,
		ProfileVersionToken: "p@1", OccurredTime: s.OccurredTime, ProcessedTime: s.OccurredTime.Add(time.Second),
		EventType: eventtype.Measurement,
		Payload:   &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{s}}}
}

func (r *windowedRig) message(ev *resolvedevent.ResolvedEvent, stored time.Time) {
	r.t.Helper()
	b, err := resolvedevent.MarshalResolvedEvent(ev)
	require.NoError(r.t, err)
	r.seq++
	m := messaging.NewConsumedMessage("dc.acme.resolved-events", b, 0, nil, &fakeAck{})
	m.StreamSeq, m.AppendTime = r.seq, stored
	r.sent = append(r.sent, m)
	r.rp.handle(m)
}

func (r *windowedRig) feed(ev *resolvedevent.ResolvedEvent) {
	r.t.Helper()
	r.message(ev, ev.ProcessedTime)
}

func (r *windowedRig) checkpoint() bool { return r.rp.checkpoint(context.Background()) }

// settle commits, which writes what was computed.
func (r *windowedRig) settle() {
	r.t.Helper()
	require.True(r.t, r.checkpoint())
}

// fired is when a rule raised.
func (r *windowedRig) fired(token string) []string {
	var out []string
	for _, e := range r.derived.events {
		if strings.HasSuffix(e.RuleID, "/"+token) && e.Edge != "resolved" {
			out = append(out, e.OccurredTime.Sub(testBase).String())
		}
	}
	return out
}

func onEveryEngine(t *testing.T, f func(t *testing.T, shards int)) {
	for _, k := range []int{1, 4} {
		t.Run(fmt.Sprintf("shards=%d", k), func(t *testing.T) { f(t, k) })
	}
}

const (
	riseRule = `{"name":"hot","type":"threshold","when":{"metric":"rise","op":"gt","threshold":3}}`
	busyRule = `{"name":"busy","type":"repeating","count":2,"window":"1h","when":{"cel":"true"}}`
)

// A reading that also carries a same-reading calculated metric lists it first when its name sorts
// first. It is a reading all the same, and an event written here is not one.
func TestAReadingWhoseFirstEntryIsCalculatedReachesEveryRule(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, map[string]string{"busy": busyRule, "third": strings.Replace(busyRule, `"count":2`, `"count":3`, 1)})
		for i := range 2 {
			ev := windowedReading("d1", time.Duration(i)*time.Minute, "a", "1", "temp", "20")
			ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Derived = true
			r.feed(ev)
		}
		r.settle()
		assert.Equal(t, []string{"1m0s"}, r.fired("busy"), "two readings make the count of two")

		out := r.resolved.events(t)
		require.Len(t, out, 2)
		require.True(t, out[0].Computed)
		before := r.rp.engine.LastSeq()
		r.feed(out[0])
		r.settle()
		assert.Equal(t, before+1, r.rp.engine.LastSeq())
		assert.Empty(t, r.fired("third"), "the values written back are no occurrence of their own")
		assert.Len(t, r.resolved.events(t), 2, "nor computed from")
	})
}

// A device created again under a deleted device's token starts with empty windows.
func TestARecreatedDeviceDoesNotInheritWindows(t *testing.T) {
	r := newWindowedRig(t, 1, nil)
	r.feed(windowedReading("d1", 0, "temp", "100"))
	next := windowedReading("d1", time.Minute, "temp", "10")
	next.DeviceIncarnation = 2
	r.feed(next)
	r.settle()
	out := r.resolved.events(t)
	require.Len(t, out, 2)
	assert.Equal(t, uint64(2), out[1].DeviceIncarnation)
	assert.Equal(t, "0", riseOf(out[1]), "alone in its window, a reading is its own average")
}

func riseOf(ev *resolvedevent.ResolvedEvent) string {
	return ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value
}

// A pane, a hold and a trend that read the metric are given its value with the reading, so before
// the clock that closes them moves.
func TestATimedRuleGetsAWindowedValueBeforeItCloses(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, map[string]string{
			"pane": `{"name":"pane","type":"aggregate","metric":"rise","agg":"max","windowMode":"tumbling","window":"1m","op":"gt","threshold":3}`,
			"hold": `{"name":"hold","type":"duration","hold":"30s","when":{"metric":"rise","op":"gt","threshold":3}}`,
		})
		r.feed(windowedReading("d1", 0, "temp", "10"))
		r.feed(windowedReading("d1", 10*time.Second, "temp", "20")) // rise 5
		r.feed(windowedReading("d1", 30*time.Second, "temp", "10")) // rise below 0: the hold ends at 20 s
		r.feed(windowedReading("d2", 10*time.Minute, "temp", "10")) // one step past all of it
		r.settle()
		assert.Len(t, r.fired("pane"), 1, "the pane holds the reading at 10s")
		assert.Empty(t, r.fired("hold"), "the reading at 30s ends the hold before its timer is due")
	})
}

// A stream that refuses a value holds back neither the checkpoint nor an alarm: the value is
// dropped and counted.
func TestARefusedValueHoldsNothingBack(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, map[string]string{"hot": riseRule})
		r.resolved.fail(messaging.ErrStreamBackpressure)
		for i := range 5 {
			r.feed(windowedReading("d1", time.Duration(i)*time.Minute, "temp", strconv.Itoa(10*i)))
			require.True(t, r.checkpoint(), "checkpoint %d", i)
			assert.Equal(t, r.seq, r.rp.committedSeq)
			assert.Empty(t, r.rp.pendingAcks)
		}
		assert.NotEmpty(t, r.fired("hot"))
		assert.Empty(t, r.rp.computed)
		assert.Equal(t, 5.0, testutil.ToFloat64(r.rp.metrics.computedDropped.WithLabelValues(computedRefused)))
		assert.False(t, r.rp.computedOff)

		r.resolved.fail(nil)
		r.feed(windowedReading("d1", 5*time.Minute, "temp", "1"))
		r.settle()
		assert.Len(t, r.resolved.events(t), 1, "the next value is stored")
	})
}

// A broker that is away holds the checkpoint, as it does for an alarm, and the same values are
// written when it is back, by this process or the next.
func TestAnOutageHoldsTheCheckpointAndLosesNoValue(t *testing.T) {
	for _, crash := range []bool{false, true} {
		r := newWindowedRig(t, 1, nil)
		r.feed(windowedReading("d1", 0, "temp", "10"))
		r.settle()
		r.resolved.fail(nats.ErrTimeout)
		r.deniedErr = nats.ErrConnectionClosed // away for the question too
		second := windowedReading("d1", time.Minute, "temp", "20")
		r.feed(second)
		assert.False(t, r.checkpoint())
		assert.Len(t, r.rp.computed, 1)
		assert.Equal(t, r.seq-1, r.rp.committedSeq)
		if crash {
			r.restart()
			r.feed(second)
		}
		r.resolved.fail(nil)
		r.settle()
		out := r.resolved.events(t)
		require.Len(t, out, 2)
		assert.Equal(t, "5", riseOf(out[1]))
	}
}

// Without the right to publish, a write looks like an outage. The values are then switched off,
// and alarms and checkpoints go on.
func TestAMissingRightStopsTheValuesAndNothingElse(t *testing.T) {
	r := newWindowedRig(t, 1, map[string]string{"hot": riseRule})
	r.resolved.fail(nats.ErrTimeout)
	r.denied = true
	for i := range 3 {
		r.feed(windowedReading("d1", time.Duration(i)*time.Minute, "temp", strconv.Itoa(10*i)))
		require.True(t, r.checkpoint(), "checkpoint %d", i)
		assert.Equal(t, r.seq, r.rp.committedSeq)
	}
	assert.Equal(t, []string{"1m0s"}, r.fired("hot"), "raised after the values were switched off")
	tries, _ := r.resolved.count()
	assert.Equal(t, 1, tries, "it is not tried again")
	assert.Equal(t, 1, r.asked)
	assert.Equal(t, 3.0, testutil.ToFloat64(r.rp.metrics.computedDropped.WithLabelValues(computedNoRights)))
}

// A rule in raw CEL that no metric gates gets the value, each reading once.
func TestARawExpressionReadsAWindowedMetric(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, map[string]string{
			"named":  `{"name":"named","type":"repeating","count":2,"window":"1h","when":{"cel":"'rise' in m && m['rise'] > 3.0"}}`,
			"opaque": `{"name":"opaque","type":"repeating","count":3,"window":"1h","when":{"cel":"size(m) > 1"}}`,
			"both":   `{"name":"both","type":"threshold","when":{"cel":"'rise' in m && m['rise'] > 3.0 && m['temp'] > 25.0"}}`,
		})
		for i, v := range []string{"10", "20", "40"} { // rise 0, 5, 16.7
			r.feed(windowedReading("d1", time.Duration(i)*time.Minute, "temp", v))
		}
		r.settle()
		assert.Equal(t, []string{"2m0s"}, r.fired("named"))
		assert.Equal(t, []string{"2m0s"}, r.fired("opaque"), "three readings, each with its value beside it")
		assert.Equal(t, []string{"2m0s"}, r.fired("both"), "the reading and its value are one sample")
	})
}

// A device that uploads a backlog has its readings judged in its own order, however far the other
// devices have carried the clock.
func TestABacklogBehindTheClockStillRaises(t *testing.T) {
	r := newWindowedRig(t, 1, map[string]string{"hot": riseRule})
	r.feed(windowedReading("d2", 3*time.Hour, "temp", "0"))
	for i, v := range []string{"10", "20"} {
		ev := windowedReading("d1", time.Duration(i)*time.Minute, "temp", v)
		ev.ProcessedTime = testBase.Add(3 * time.Hour)
		r.feed(ev)
	}
	r.settle()
	assert.Equal(t, []string{"1m0s"}, r.fired("hot"))
	assert.Len(t, r.resolved.events(t), 3)
}

// The same stream gives the same alarms, values and snapshot from any checkpoint, on any engine,
// also when the values were written before the crash. The limit has room for two of the three
// devices, so who is refused repeats too.
func TestAReplayRepeatsWindowedValues(t *testing.T) {
	defs := map[string]string{"hot": riseRule, "busy": busyRule}
	var evs []*resolvedevent.ResolvedEvent
	for i := range 60 {
		at := time.Duration(i)*7*time.Second - time.Duration(i%3)*4*time.Second
		evs = append(evs, windowedReading("d"+strconv.Itoa(i%3), at, "temp", strconv.Itoa(i*i%37)))
	}
	runTo := func(shards, stopAt int) (string, map[string]string, []string) {
		r := newWindowedRig(t, shards, defs)
		r.limit = 1300
		r.restart()
		for i, ev := range evs {
			r.feed(ev)
			if i == stopAt {
				require.True(t, r.checkpoint())
				r.feed(evs[i+1]) // applied and written, and the checkpoint is lost with the crash
				r.rp.flushDetections(context.Background())
				r.restart()
			}
		}
		r.settle()
		require.Empty(t, r.resolved.twice)
		ids := slices.Clone(r.derived.ids)
		slices.Sort(ids)
		snap, err := r.rp.snapshotEngine()
		require.NoError(t, err)
		return string(snap), r.resolved.writes, slices.Compact(ids)
	}
	snap, writes, ids := runTo(1, -1)
	require.NotEmpty(t, ids)
	require.Len(t, writes, 40)
	require.Contains(t, snap, `"windows"`)
	for _, shards := range []int{1, 4} {
		for _, stopAt := range []int{3, 30, 58} {
			s, w, d := runTo(shards, stopAt)
			assert.Equal(t, snap, s, "shards %d, crash after %d", shards, stopAt)
			assert.Equal(t, writes, w)
			assert.Equal(t, ids, d)
		}
	}
}

// Windows that cannot be read start again empty, and the engine's own state is kept.
func TestDamagedWindowsDoNotStopDetection(t *testing.T) {
	r := newWindowedRig(t, 1, map[string]string{"busy": busyRule})
	r.feed(windowedReading("d1", 0, "temp", "10"))
	r.rp.snapshotFn = func() ([]byte, error) {
		b, err := r.rp.engine.Snapshot()
		return append(b[:len(b)-1], `,"windows":{"v":1,"devices":"AA"}}`...), err
	}
	r.settle()
	r.restart()
	r.feed(windowedReading("d1", time.Minute, "temp", "30"))
	r.settle()
	assert.Equal(t, []string{"1m0s"}, r.fired("busy"))
	assert.Equal(t, "0", riseOf(r.resolved.events(t)[1]))
}

// Purging a tenant takes its windows and unwritten values.
func TestATenantPurgeTakesItsWindows(t *testing.T) {
	r := newWindowedRig(t, 1, nil)
	r.feed(windowedReading("d1", 0, "temp", "10"))
	r.settle()
	r.feed(windowedReading("d1", time.Minute, "temp", "10"))
	require.Len(t, r.rp.computed, 1)
	res := r.rp.applyTenantPurge("acme")
	require.NoError(t, res.err)
	assert.Empty(t, r.rp.computed)
	r.restart()
	r.rp.windows.Devices(func(tenant, device string) { t.Errorf("%s/%s is still held", tenant, device) })
	assert.Len(t, r.resolved.events(t), 1)
}

// Deleting a device takes its windows, as the engine's state of it.
func TestADeletedDeviceLosesItsWindows(t *testing.T) {
	r := newWindowedRig(t, 1, nil)
	r.feed(windowedReading("d1", 0, "temp", "10"))
	r.feed(windowedReading("d2", 0, "temp", "10"))
	require.Equal(t, 1, r.rp.windows.DropSeries("d1", staleForRow("acme", model.DeviceRoster{Deleted: true}, true)))
	assert.Zero(t, r.rp.windows.DropSeries("d2", staleForRow("acme", model.DeviceRoster{LastEventAt: testBase.Add(time.Hour)}, true)))
}

// A version with no time function takes the path it took before: the same events for the engine,
// the same snapshot bytes, and nothing written.
func TestAVersionWithoutWindowsIsUntouched(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, map[string]string{"hot": riseRule, "busy": busyRule})
		require.True(t, r.rp.registry.Remove(runtime.PublishedRuleID("acme", "p@1", dmcontract.WindowedMetricsToken)))
		for i := range 20 {
			// `rise` here is a calculated metric of the reading itself.
			ev := windowedReading("d1", time.Duration(i)*time.Minute, "rise", strconv.Itoa(i%7), "temp", "1")
			ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Derived = true
			payload := ev.Payload
			assert.Nil(t, r.rp.windows.Apply("acme", ev, ev.ProcessedTime))
			assert.Same(t, payload, ev.Payload)
			r.feed(ev)
		}
		r.settle()
		engine, err := r.rp.engine.Snapshot()
		require.NoError(t, err)
		saved, err := r.rp.snapshotEngine()
		require.NoError(t, err)
		assert.Equal(t, string(engine), string(saved))
		tries, _ := r.resolved.count()
		assert.Zero(t, tries)
		assert.NotEmpty(t, r.fired("hot"))
	})
}

// A version that is republished without its time functions, or with others, drops what it kept.
func TestAChangedEntryDropsItsWindows(t *testing.T) {
	r := newWindowedRig(t, 1, nil)
	r.feed(windowedReading("d1", 0, "temp", "10"))
	id := runtime.PublishedRuleID("acme", "p@1", dmcontract.WindowedMetricsToken)
	r.rp.applyRuleUpdate(ruleUpdate{removals: []string{id}})
	r.rp.windows.Devices(func(_, device string) { t.Errorf("%s is still held", device) })
	r.feed(windowedReading("d1", time.Minute, "temp", "10"))
	assert.Len(t, r.rp.computed, 1, "only the first reading had a formula")
}

// The replay preview computes the values again from the readings, those before its start included,
// and finds the alarms live detection raised. The values stored for them count as nothing.
func TestThePreviewOfAWindowedRuleAgreesWithLive(t *testing.T) {
	both := `{"name":"both","type":"threshold","when":{"cel":"'rise' in m && m['rise'] > 3.0 && m['temp'] > 25.0"}}`
	r := newWindowedRig(t, 1, map[string]string{"both": both})
	for i, v := range []string{"10", "20", "40", "5", "60", "0"} {
		r.feed(windowedReading("d1", time.Duration(i)*time.Minute, "temp", v))
		r.settle()
		stored := r.resolved.events(t)
		r.feed(stored[len(stored)-1])
	}
	require.Equal(t, []string{"2m0s", "4m0s"}, r.fired("both"))

	run := func(from time.Duration) preview.Result {
		res, err := preview.Run(context.Background(), &previewOpener{msgs: r.sent}, "resolved-events", windowedRegistry(t, map[string]string{"both": both}),
			"acme", "p@1", preview.TimeRange{Start: testBase.Add(from), End: testBase.Add(time.Hour)}, 0, 0, 0, nil, nil)
		require.NoError(t, err)
		return res
	}
	raised := func(res preview.Result) (out []string) {
		for _, f := range res.Firings {
			if f.Raise {
				out = append(out, f.OccurredAt.Sub(testBase).String()+" "+strconv.FormatFloat(f.Value, 'g', 4, 64))
			}
		}
		return out
	}
	all := run(-time.Hour)
	assert.Len(t, raised(all), 2)
	assert.Equal(t, 6, all.Stats.EventsScanned)
	assert.Empty(t, all.Degraded)
	late := run(3 * time.Minute)
	assert.Equal(t, raised(all)[1:], raised(late))
	assert.Equal(t, 3, late.Stats.EventsScanned, "what only filled the windows is not counted")

	// A draft whose window reads another of its formulas: the readings that only fill it are
	// computed under the draft too.
	formula := func(id uint, key, expr string) *dmmodel.MetricDefinition {
		d := &dmmodel.MetricDefinition{MetricKey: key, DataType: "DOUBLE", Expression: sql.NullString{String: expr, Valid: expr != ""}}
		d.ID = id
		return d
	}
	draft := dmmodel.NewProfileResolution(dmmodel.ProfileScope{}, []*dmmodel.MetricDefinition{
		formula(1, "temp", ""), formula(2, "twice", "temp * 2.0"), formula(3, "peak", `window.max(twice, "10m")`)})
	entry, err := draft.WindowedRule()
	require.NoError(t, err)
	scoped, failed := runtime.CompilePublishedRules("acme", "p@1", []dmcontract.PublishedDetectionRule{*entry,
		{Token: "high", Definition: `{"name":"high","type":"threshold","when":{"metric":"peak","op":"gt","threshold":50}}`}})
	require.Zero(t, failed)
	res, err := preview.Run(context.Background(), &previewOpener{msgs: r.sent}, "resolved-events", runtime.NewRuleRegistry(scoped),
		"acme", "p@1", preview.TimeRange{Start: testBase.Add(3 * time.Minute), End: testBase.Add(time.Hour)}, 0, 0, 0, nil, &draft)
	require.NoError(t, err)
	require.NotEmpty(t, res.Firings)
	assert.Equal(t, testBase.Add(3*time.Minute), res.Firings[0].OccurredAt)
	assert.Equal(t, 3, res.Stats.RecalculatedSamples)
}
