// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/preview"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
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
			Shards: r.shards, ResolvedWriter: r.resolved},
		registry: reg, publisher: runtime.NewPublisher(r.derived, reg, (*DetectMetrics)(nil)),
		clock: r.clock, procCtx: context.Background(), backlogProbe: &fakeProber{}, Replay: &fakeReplayOpener{},
	}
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

// settle commits, and waits until the values committed have been written.
func (r *windowedRig) settle() {
	r.t.Helper()
	require.True(r.t, r.checkpoint())
	require.Eventually(r.t, func() bool {
		for _, it := range r.rp.output.items {
			if !it.stored.Load() {
				return false
			}
		}
		return true
	}, 5*time.Second, time.Millisecond)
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

// Finding 1. A reading that also carries a same-reading calculated metric lists it first when its
// name sorts first. It is a reading all the same, and an event written here is not one.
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
		require.Len(t, out, 1)
		require.True(t, out[0].Computed)
		before := r.rp.engine.LastSeq()
		r.feed(out[0])
		r.settle()
		assert.Equal(t, before+1, r.rp.engine.LastSeq())
		assert.Empty(t, r.fired("third"), "the values written back are no occurrence of their own")
	})
}

// Finding 2. A device created again under a deleted device's token starts with empty windows.
func TestARecreatedDeviceDoesNotInheritWindows(t *testing.T) {
	r := newWindowedRig(t, 1, nil)
	r.feed(windowedReading("d1", 0, "temp", "100"))
	next := windowedReading("d1", time.Minute, "temp", "10")
	next.DeviceIncarnation = 2
	r.feed(next)
	r.feed(windowedReading("d2", 2*time.Minute, "temp", "0"))
	r.settle()
	out := r.resolved.events(t)
	require.Len(t, out, 2)
	assert.Equal(t, uint64(2), out[1].DeviceIncarnation)
	assert.Equal(t, "0", riseOf(out[1]), "alone in its window, a reading is its own average")
}

func riseOf(ev *resolvedevent.ResolvedEvent) string {
	return ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value
}

// Finding 3. The idle advance decides a value from the wall clock, which a replay does not repeat.
// Nothing decided that way may be written before the checkpoint that holds it, and a crash writes
// the committed bytes.
func TestAValueIsWrittenOnlyAfterTheCheckpointThatHoldsIt(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, nil)
		r.feed(windowedReading("d1", 0, "temp", "10"))
		require.True(t, r.checkpoint())

		now := testBase.Add(time.Minute)
		r.clock.Set(now)
		openGates(r.rp, now)
		r.rp.snapshotFn = func() ([]byte, error) { return nil, errors.New("the database is away") }
		r.rp.idleAdvance(context.Background(), now)
		assert.True(t, r.rp.idleUncommitted)
		require.Len(t, r.rp.output.items, 1, "the value was computed")
		time.Sleep(20 * time.Millisecond)
		tries, _ := r.resolved.count()
		assert.Zero(t, tries, "and not written: a crash now replays without it")

		// The crash: an earlier reading arrives first this time, so the value is another one.
		r.restart()
		r.feed(windowedReading("d1", -time.Second, "temp", "30"))
		r.feed(windowedReading("d2", time.Minute, "temp", "0"))
		r.resolved.fail(errors.New("down"))
		require.True(t, r.checkpoint())
		r.restart()
		r.resolved.fail(nil)
		r.settle() // nothing new: the committed values are written by the next term
		out := r.resolved.events(t)
		require.Len(t, out, 2)
		assert.Equal(t, "-10", riseOf(out[1]))
		assert.Empty(t, r.resolved.twice)
	})
}

// Finding 4. A pane, a hold and a trend that read the metric get a value before the frontier that
// made it final closes them.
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

// Finding 5. What is held back is bounded per device and per tenant. A reading over the limit gets
// no value, is evaluated on arrival, and takes nothing from another tenant's room.
func TestHeldReadingsAreBounded(t *testing.T) {
	reg := windowedRegistry(t, map[string]string{"busy": busyRule})
	stage := runtime.NewStage(reg, 5*time.Second, func(string) {})
	held, dropped := 0, 0
	for i := range runtime.MaxHeldPerSeries + 10 {
		taken := stage.Take("acme", windowedReading("d1", time.Duration(i)*time.Microsecond, "temp", "1"), detectcore.Receipt{})
		dropped += taken.Dropped
		if taken.Held != nil {
			held++
		}
	}
	assert.Equal(t, runtime.MaxHeldPerSeries, held)
	assert.Equal(t, 10, dropped)
	for d := range runtime.MaxHeldPerTenant {
		if stage.Take("acme", windowedReading("e"+strconv.Itoa(d/runtime.MaxHeldPerSeries), time.Duration(d)*time.Microsecond, "temp", "1"),
			detectcore.Receipt{}).Held != nil {
			held++
		}
	}
	assert.Equal(t, runtime.MaxHeldPerTenant, held)
	assert.Len(t, stage.Advance(testBase.Add(time.Hour), detectcore.Receipt{}), runtime.MaxHeldPerTenant)
	assert.False(t, stage.Pending())
	assert.Zero(t, stage.Take("acme", windowedReading("d1", 2*time.Hour, "temp", "1"), detectcore.Receipt{}).Dropped, "the room comes back")
}

// A limit reached while the stream refuses writes drops the newest values and nothing else.
func TestWaitingOutputIsBounded(t *testing.T) {
	dropped := 0
	o := newWindowedOutput(&resolvedCapture{}, func(n int) { dropped += n })
	for i := range maxOutputPerTenant + 20 {
		o.add(runtime.WindowedOutput{Rule: "acme/p@1/w", Tenant: "acme", Device: strconv.Itoa(i % 20)})
	}
	o.add(runtime.WindowedOutput{Rule: "other/p@1/w", Tenant: "other", Device: "1"})
	assert.Equal(t, 20, dropped)
	assert.Equal(t, maxOutputPerTenant+1, o.len())
	for i := range maxOutputPerSeries + 1 {
		o.add(runtime.WindowedOutput{Rule: "third/p@1/w", Tenant: "third", Device: "1", DedupID: strconv.Itoa(i)})
	}
	assert.Equal(t, 21, dropped, "one device cannot take a tenant's room")
}

// Finding 6. A stream that takes no values holds back neither the checkpoint, nor live readings,
// nor another rule's alarms; and it gets every value once it recovers.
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
		assert.Len(t, r.rp.output.items, 4)
		require.Eventually(t, func() bool { n, _ := r.resolved.count(); return n > 0 }, 5*time.Second, time.Millisecond)

		r.resolved.fail(nil)
		r.settle()
		assert.Len(t, r.resolved.events(t), 4)
		require.True(t, r.checkpoint())
		r.feed(windowedReading("d1", 5*time.Minute, "temp", "1"))
		require.True(t, r.checkpoint())
		assert.Len(t, r.rp.output.items, 1, "what was stored has left the snapshot")
	})
}

// Finding 7. A rule in raw CEL that no metric gates gets the value, each reading once.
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
		r.feed(windowedReading("d2", time.Hour, "temp", "0"))
		r.settle()
		assert.Equal(t, []string{"2m0s"}, r.fired("named"))
		assert.Equal(t, []string{"2m0s"}, r.fired("opaque"), "three readings, each with its value beside it")
		assert.Equal(t, []string{"2m0s"}, r.fired("both"), "the reading and its value are one sample")
	})
}

// Finding 8. A value decided long after its reading still raises: the reading reached the
// platform promptly, and that is what a redelivery is judged by.
func TestAValueDecidedLateStillRaises(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, map[string]string{"hot": riseRule})
		r.feed(windowedReading("d1", 0, "temp", "10"))
		r.feed(windowedReading("d1", time.Minute, "temp", "20"))
		r.feed(windowedReading("d2", 3*time.Hour, "temp", "0"))
		r.settle()
		assert.Equal(t, []string{"1m0s"}, r.fired("hot"))
	})
}

// A device that uploads a backlog has its readings judged in its own order, however far the other
// devices have carried the frontier.
func TestABacklogBehindTheFrontierStillRaises(t *testing.T) {
	r := newWindowedRig(t, 1, map[string]string{"hot": riseRule})
	r.feed(windowedReading("d2", 3*time.Hour, "temp", "0"))
	for i, v := range []string{"10", "20"} {
		ev := windowedReading("d1", time.Duration(i)*time.Minute, "temp", v)
		ev.ProcessedTime = testBase.Add(3 * time.Hour)
		r.feed(ev)
	}
	late := windowedReading("d1", 30*time.Second, "temp", "500")
	late.ProcessedTime = testBase.Add(3 * time.Hour)
	r.feed(late) // older than the device's last: no value
	r.settle()
	assert.Equal(t, []string{"1m0s"}, r.fired("hot"))
	assert.Len(t, r.resolved.events(t), 2)
}

// The same stream gives the same alarms, values and snapshot from any checkpoint, on any engine.
func TestAReplayRepeatsWindowedValues(t *testing.T) {
	defs := map[string]string{"hot": riseRule, "busy": busyRule}
	var evs []*resolvedevent.ResolvedEvent
	for i := range 60 {
		at := time.Duration(i)*7*time.Second - time.Duration(i%3)*4*time.Second
		evs = append(evs, windowedReading("d"+strconv.Itoa(i%3), at, "temp", strconv.Itoa(i*i%37)))
	}
	runTo := func(shards, stopAt int) (string, map[string]string, []string) {
		r := newWindowedRig(t, shards, defs)
		for i, ev := range evs {
			r.feed(ev)
			if i == stopAt {
				require.True(t, r.checkpoint())
				r.feed(evs[i+1]) // applied, and lost with the crash
				r.restart()
			}
		}
		r.settle()
		require.True(t, r.checkpoint())
		require.Empty(t, r.resolved.twice)
		ids := slices.Clone(r.derived.ids)
		slices.Sort(ids)
		snap, err := r.rp.snapshotEngine()
		require.NoError(t, err)
		return string(snap), r.resolved.writes, slices.Compact(ids)
	}
	snap, writes, ids := runTo(1, -1)
	require.NotEmpty(t, ids)
	require.Greater(t, len(writes), 50)
	require.Contains(t, snap, `"held"`)
	for _, shards := range []int{1, 4} {
		for _, stopAt := range []int{3, 30, 58} {
			s, w, d := runTo(shards, stopAt)
			assert.Equal(t, snap, s, "shards %d, crash after %d", shards, stopAt)
			assert.Equal(t, writes, w)
			assert.Equal(t, ids, d)
		}
	}
}

// Purging a tenant takes its windows, held readings and unwritten values.
func TestATenantPurgeTakesItsWindows(t *testing.T) {
	r := newWindowedRig(t, 1, nil)
	r.resolved.fail(errors.New("down"))
	r.feed(windowedReading("d1", 0, "temp", "10"))
	r.feed(windowedReading("d1", time.Minute, "temp", "10"))
	require.True(t, r.checkpoint())
	res := r.rp.applyTenantPurge("acme")
	require.NoError(t, res.err)
	assert.Empty(t, r.rp.output.items)
	assert.False(t, r.rp.stage.Pending())
	r.resolved.fail(nil)
	r.restart()
	assert.Empty(t, r.rp.output.items)
	assert.Empty(t, r.rp.stage.SeriesKeys())
	_, writes := r.resolved.count()
	assert.Zero(t, writes)
}

// A version with no time function takes the path it took before: the same events for the engine,
// the same snapshot bytes, nothing held and nothing written.
func TestAVersionWithoutWindowsIsUntouched(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, shards int) {
		r := newWindowedRig(t, shards, map[string]string{"hot": riseRule, "busy": busyRule})
		reg := r.rp.registry
		require.True(t, reg.Remove(runtime.PublishedRuleID("acme", "p@1", dmcontract.WindowedMetricsToken)))
		for i := range 20 {
			// `rise` here is a calculated metric of the reading itself.
			ev := windowedReading("d1", time.Duration(i)*time.Minute, "rise", strconv.Itoa(i%7), "temp", "1")
			ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Derived = true
			taken := r.rp.stage.Take("acme", ev, detectcore.Receipt{})
			assert.Equal(t, runtime.Taken{}, taken)
			assert.Equal(t, reg.Plan(1, "acme", ev, ev.OccurredTime, nil, nil), reg.PlanArrival(1, "acme", ev, ev.OccurredTime, nil, nil, taken.Held))
			assert.Len(t, reg.Plan(1, "acme", ev, ev.OccurredTime, nil, nil).Events, 2, "both rules, on arrival")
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

// In a version that has windows, a rule that reads none of them still fires on arrival.
func TestAnOrdinaryRuleBesideAWindowedMetricFiresOnArrival(t *testing.T) {
	r := newWindowedRig(t, 1, map[string]string{"warm": `{"name":"warm","type":"threshold","when":{"metric":"temp","op":"gt","threshold":3}}`, "hot": riseRule})
	r.feed(windowedReading("d1", 0, "temp", "10"))
	r.settle()
	assert.Equal(t, []string{"0s"}, r.fired("warm"))
	assert.Empty(t, r.resolved.events(t), "its windows are not final yet")
}

// The replay preview of a rule over a windowed metric finds the alarms live detection raised.
func TestThePreviewOfAWindowedRuleAgreesWithLive(t *testing.T) {
	both := `{"name":"both","type":"threshold","when":{"cel":"'rise' in m && m['rise'] > 3.0 && m['temp'] > 25.0"}}`
	r := newWindowedRig(t, 1, map[string]string{"both": both})
	for i, v := range []string{"10", "20", "40", "5", "60", "0"} {
		r.feed(windowedReading("d1", time.Duration(i)*time.Minute, "temp", v))
		r.settle()
		for _, ev := range r.resolved.events(t) { // stored again each time: a copy joins once
			r.message(ev, ev.ProcessedTime.Add(time.Duration(i)*time.Second))
		}
	}
	require.Equal(t, []string{"2m0s", "4m0s"}, r.fired("both"))

	scoped, failed := runtime.CompilePublishedRules("acme", "p@1", []dmcontract.PublishedDetectionRule{{Token: "both", Definition: both}})
	require.Zero(t, failed)
	res, err := preview.Run(context.Background(), &previewOpener{msgs: r.sent}, "resolved-events", runtime.NewRuleRegistry(scoped),
		"acme", "p@1", preview.TimeRange{Start: testBase.Add(-time.Hour), End: testBase.Add(time.Hour)}, 0, 0, 0, nil, nil)
	require.NoError(t, err)
	var raised []string
	for _, f := range res.Firings {
		if f.Raise {
			raised = append(raised, f.OccurredAt.Sub(testBase).String())
		}
	}
	assert.Equal(t, r.fired("both"), raised)
	assert.Equal(t, 6, res.Stats.EventsScanned)
}
