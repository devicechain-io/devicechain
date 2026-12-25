// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"container/heap"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// Limits on what the Stage holds back, in metric values, so one bounds memory whatever the
// readings look like. A reading over either is given no windowed value (Taken.Dropped).
const (
	MaxHeldPerSeries = 10_000
	MaxHeldPerTenant = 250_000
)

// seriesIdle is how long after its last reading an idle device's windows are dropped. Nothing
// older than the longest window behind the frontier is accepted, so at twice that no accepted
// reading can see what is dropped, and when it is dropped changes no value.
const seriesIdle = 2 * calcfield.MaxWindow

// Stage computes calculated metrics with a time function, on the loop, ahead of the engine.
//
// It holds each reading of a device whose profile version has such metrics until the engine's
// frontier has passed it, so no earlier one can still arrive; then it adds the reading to the
// device's windows and evaluates the formulas. That is also the one moment the rules that read
// those metrics are evaluated for the reading: once, with all its values, at its own time, and
// before the engine's frontier moves past it.
//
// It is driven by the same messages in the same order as the engine, keeps the engine's frontier
// by the engine's own function, and is saved in the engine's snapshot, so a replay repeats it.
// A nil Stage holds nothing.
type Stage struct {
	reg      *RuleRegistry
	lateness time.Duration
	record   func(outcome string)

	frontier time.Time
	series   map[stageKey]*stageSeries
	due      stageHeap
	held     map[string]int // values held, by tenant
}

// stageKey names one device's windows. The incarnation keeps a device created again under a
// deleted one's token apart from it.
type stageKey struct {
	rule        string
	device      string
	incarnation uint64
}

func (k stageKey) compare(o stageKey) int {
	if c := strings.Compare(k.rule, o.rule); c != 0 {
		return c
	}
	if c := strings.Compare(k.device, o.device); c != 0 {
		return c
	}
	switch {
	case k.incarnation < o.incarnation:
		return -1
	case k.incarnation > o.incarnation:
		return 1
	}
	return 0
}

type stageSeries struct {
	key     stageKey
	tenant  string
	windows []calcfield.WindowState
	final   time.Time // the last reading added to the windows
	held    []heldReading
	values  int // of held
	index   int // in the heap, while held is not empty
}

type heldReading struct {
	at      time.Time
	receipt core.Receipt
	ev      *resolvedevent.ResolvedEvent // the event it came in, without its payload
	entries []resolvedevent.ResolvedMeasurementEntry
}

// NewStage builds an empty stage over the registry. record counts each formula's outcome.
func NewStage(reg *RuleRegistry, lateness time.Duration, record func(outcome string)) *Stage {
	return &Stage{reg: reg, lateness: lateness, record: record,
		series: map[stageKey]*stageSeries{}, held: map[string]int{}}
}

// Taken is what became of one event's samples.
type Taken struct {
	// Held marks the samples the stage keeps; nil when it keeps none.
	Held []bool
	// Late and Dropped count samples it should have kept: one at or before the device's last
	// final reading or too far behind the frontier, and one over a limit.
	Late, Dropped int
}

// Final is one reading whose windows are final.
type Final struct {
	Tenant string
	// Reading is the reading as an event of its own, with the values computed for it.
	Reading *resolvedevent.ResolvedEvent
	Receipt core.Receipt
	// Output is the values as they are stored, nil when no formula gave one.
	Output *WindowedOutput
	// RulesWait is whether the version has rules for PlanFinal.
	RulesWait bool
}

// WindowedOutput is one measurement event to write to resolved-events.
type WindowedOutput struct {
	Rule    string `json:"rule"`
	Tenant  string `json:"tenant"`
	Device  string `json:"device"`
	DedupID string `json:"id"`
	Payload []byte `json:"payload"`
}

// Take holds the samples of ev that need it. The caller then calls Advance with the event's time.
func (s *Stage) Take(tenant string, ev *resolvedevent.ResolvedEvent, r core.Receipt) (t Taken) {
	if s == nil {
		return t
	}
	sr := s.reg.windowedFor(tenant, ev.ProfileVersionToken)
	if sr == nil {
		return t
	}
	p, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok {
		return t
	}
	key := stageKey{rule: sr.Compiled.ID, device: ev.SourceDeviceToken, incarnation: ev.DeviceIncarnation}
	se := s.series[key]
	var env *resolvedevent.ResolvedEvent
	for i, sample := range p.Entries {
		entries := sr.Windowed.wanted(sample.Entries)
		if len(entries) == 0 {
			continue
		}
		at := sample.OccurredTime
		if at.Before(s.frontier.Add(-calcfield.MaxWindow)) || (se != nil && !se.final.IsZero() && !at.After(se.final)) {
			t.Late++
			continue
		}
		if s.held[tenant]+len(entries) > MaxHeldPerTenant || len(entries) > MaxHeldPerSeries ||
			(se != nil && se.values+len(entries) > MaxHeldPerSeries) {
			t.Dropped++
			continue
		}
		if env == nil {
			cp := *ev
			cp.Payload = nil
			env = &cp
			t.Held = make([]bool, len(p.Entries))
		}
		if se == nil {
			se = &stageSeries{key: key, tenant: tenant, windows: sr.Windowed.windows.New()}
			s.series[key] = se
		}
		t.Held[i] = true
		s.hold(se, heldReading{at: at, receipt: r, ev: env, entries: entries})
	}
	return t
}

// wanted is the values of a sample the stage needs: what the formulas read, and every number when
// a rule waits for the reading.
func (w *Windowed) wanted(sample []resolvedevent.ResolvedMeasurementEntry) []resolvedevent.ResolvedMeasurementEntry {
	var out []resolvedevent.ResolvedMeasurementEntry
	for _, m := range sample {
		if _, reads := w.inputs[m.Name]; reads || (w.rulesWait && (m.DataType == nil || *m.DataType != "STRING")) {
			out = append(out, m)
		}
	}
	return out
}

// hold files a reading after those of the same instant that came before it.
func (s *Stage) hold(se *stageSeries, h heldReading) {
	i := sort.Search(len(se.held), func(i int) bool { return h.at.Before(se.held[i].at) })
	se.held = slices.Insert(se.held, i, h)
	se.values += len(h.entries)
	s.held[se.tenant] += len(h.entries)
	switch {
	case len(se.held) == 1:
		heap.Push(&s.due, se)
	case i == 0:
		heap.Fix(&s.due, se.index)
	}
}

// Pending reports whether a reading is held.
func (s *Stage) Pending() bool { return s != nil && len(s.due) > 0 }

// Advance moves the frontier as the engine will for the same message (or, with a zero Receipt, for
// Engine.Advance) and returns the readings that become final, in time order.
func (s *Stage) Advance(t time.Time, r core.Receipt) []Final {
	if s == nil {
		return nil
	}
	s.frontier = core.NextFrontier(s.frontier, t, r, s.lateness)
	var out []Final
	for len(s.due) > 0 && s.due[0].held[0].at.Before(s.frontier) {
		se := s.due[0]
		n := 1
		for n < len(se.held) && se.held[n].at.Equal(se.held[0].at) {
			n++
		}
		same := se.held[:n]
		if f, ok := s.finalize(se, same); ok {
			out = append(out, f)
		}
		for _, h := range same {
			se.values -= len(h.entries)
			s.release(se.tenant, len(h.entries))
		}
		clear(same)
		if se.held = se.held[n:]; len(se.held) == 0 {
			se.held = nil
			heap.Pop(&s.due)
		} else {
			heap.Fix(&s.due, 0)
		}
	}
	return out
}

func (s *Stage) release(tenant string, n int) {
	if s.held[tenant] -= n; s.held[tenant] <= 0 {
		delete(s.held, tenant)
	}
}

// finalize computes one instant of one device. Samples of the same instant are one reading, in
// which the first value of a metric counts, as it does in the store.
func (s *Stage) finalize(se *stageSeries, same []heldReading) (Final, bool) {
	sr, ok := s.reg.Lookup(se.key.rule)
	if !ok || sr.Windowed == nil {
		return Final{}, false
	}
	w := sr.Windowed
	at := same[0].at
	entries := same[0].entries
	for _, h := range same[1:] {
		for _, m := range h.entries {
			if !slices.ContainsFunc(entries, func(e resolvedevent.ResolvedMeasurementEntry) bool { return e.Name == m.Name }) {
				entries = append(slices.Clip(entries), m)
			}
		}
	}
	w.windows.Add(se.windows, at, func(metric string) (string, bool) {
		for i := range entries {
			if entries[i].Name == metric {
				return entries[i].Value, true
			}
		}
		return "", false
	})
	se.final = at
	values := w.values(entries, w.windows.Values(se.windows, at), s.record)

	f := Final{Tenant: se.tenant, Receipt: same[0].receipt, RulesWait: w.rulesWait}
	if len(values) > 0 {
		if out, err := output(se, readingEvent(same[0].ev, at, values)); err == nil {
			f.Output = &out
		} else {
			s.record(outcomeUnwritable)
		}
	}
	if f.RulesWait {
		f.Reading = readingEvent(same[0].ev, at, append(slices.Clip(entries), values...))
	}
	return f, true
}

// outcomeUnwritable is a value whose event could not be serialized.
const outcomeUnwritable = "unwritable"

func readingEvent(ev *resolvedevent.ResolvedEvent, at time.Time, entries []resolvedevent.ResolvedMeasurementEntry) *resolvedevent.ResolvedEvent {
	cp := *ev
	cp.EventType, cp.OccurredTime = eventtype.Measurement, at
	cp.Payload = &resolvedevent.ResolvedMeasurementsPayload{
		Entries: []resolvedevent.ResolvedMeasurementsEntry{{Entries: entries, OccurredTime: at}}}
	return &cp
}

// output is the event a reading's values are stored as. It carries the reading's own times: a
// consumer that judges how fresh a value is by ProcessedTime must not take one computed late for
// new. The store's identity for it is the device and the instant, so a second copy is stored once.
func output(se *stageSeries, ev *resolvedevent.ResolvedEvent) (WindowedOutput, error) {
	ev.Computed = true
	ev.AltId = nil // the producer's duplicate key names the reading, not what was computed from it
	payload, err := resolvedevent.MarshalResolvedEvent(ev)
	return WindowedOutput{Rule: se.key.rule, Tenant: se.tenant, Device: se.key.device, Payload: payload,
		DedupID: DerivedEvent{RuleID: se.key.rule, Tenant: se.tenant, Kind: string(windowedType),
			Series: fmt.Sprintf("%d/%s", se.key.incarnation, se.key.device), OccurredTime: ev.OccurredTime}.DedupID()}, err
}

// RemoveMatching drops the windows and held readings of every matching entry id.
func (s *Stage) RemoveMatching(match func(rule string) bool) int {
	return s.remove(func(k stageKey) bool { return match(k.rule) })
}

// DropSeries is Engine.DropSeries for the stage. No alarm is raised here, so only a predicate that
// drops everything of a device drops anything.
func (s *Stage) DropSeries(device string, stale func(rule string, raisedAt time.Time, raised bool) bool) int {
	return s.remove(func(k stageKey) bool { return k.device == device && stale(k.rule, time.Time{}, false) })
}

func (s *Stage) remove(match func(stageKey) bool) int {
	if s == nil {
		return 0
	}
	n := 0
	for k, se := range s.series {
		if !match(k) {
			continue
		}
		if len(se.held) > 0 {
			heap.Remove(&s.due, se.index)
			s.release(se.tenant, se.values)
		}
		delete(s.series, k)
		n++
	}
	return n
}

// SeriesKeys is every device the stage holds anything for.
func (s *Stage) SeriesKeys() []core.SeriesKey {
	if s == nil {
		return nil
	}
	out := make([]core.SeriesKey, 0, len(s.series))
	for k := range s.series {
		out = append(out, core.SeriesKey{Rule: k.rule, Series: k.device})
	}
	return out
}

// AddCounts adds the stage's state to the engine's counts by rule id: a device is a live key, and
// a window step or a held value a retained sample.
func (s *Stage) AddCounts(keys, samples map[string]int) {
	if s == nil {
		return
	}
	for k, se := range s.series {
		keys[k.rule]++
		n := se.values
		for _, w := range se.windows {
			n += len(w)
		}
		samples[k.rule] += n
	}
}

type snapStage struct {
	Series []snapStageSeries `json:"series,omitempty"`
	Output []WindowedOutput  `json:"output,omitempty"`
}

type snapStageSeries struct {
	Rule        string                  `json:"rule"`
	Device      string                  `json:"series"`
	Incarnation uint64                  `json:"incarnation,omitempty"`
	Final       time.Time               `json:"final,omitzero"`
	Windows     []calcfield.WindowState `json:"windows"`
	Held        []snapHeld              `json:"held,omitempty"`
}

type snapHeld struct {
	Received time.Time `json:"received,omitzero"`
	Stored   time.Time `json:"stored,omitzero"`
	Event    []byte    `json:"event"`
}

// stageSection is the stage's key in the engine's snapshot. A snapshot of an instance with no
// windowed metrics does not have it, and an engine that does not know it ignores it.
const stageSection = "windowed"

// AppendSnapshot adds the stage, and the output not yet written, to the engine's snapshot.
func (s *Stage) AppendSnapshot(engine []byte, output []WindowedOutput) ([]byte, error) {
	if s == nil {
		return engine, nil
	}
	snap := snapStage{Output: output}
	for k, se := range s.series {
		if len(se.held) == 0 && se.final.Before(s.frontier.Add(-seriesIdle)) {
			delete(s.series, k)
			continue
		}
		x := snapStageSeries{Rule: k.rule, Device: k.device, Incarnation: k.incarnation, Final: se.final, Windows: se.windows}
		for _, h := range se.held {
			event, err := resolvedevent.MarshalResolvedEvent(readingEvent(h.ev, h.at, h.entries))
			if err != nil {
				return nil, fmt.Errorf("held reading of rule %q: %w", k.rule, err)
			}
			x.Held = append(x.Held, snapHeld{Received: h.receipt.Received, Stored: h.receipt.Stored, Event: event})
		}
		snap.Series = append(snap.Series, x)
	}
	if len(snap.Series) == 0 && len(snap.Output) == 0 {
		return engine, nil
	}
	slices.SortFunc(snap.Series, func(a, b snapStageSeries) int {
		return stageKey{a.Rule, a.Device, a.Incarnation}.compare(stageKey{b.Rule, b.Device, b.Incarnation})
	})
	section, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	if len(engine) < 2 || engine[0] != '{' || engine[len(engine)-1] != '}' {
		return nil, fmt.Errorf("the engine's snapshot is not a JSON object")
	}
	out := make([]byte, 0, len(engine)+len(section)+len(stageSection)+4)
	out = append(out, engine[:len(engine)-1]...)
	if len(engine) > 2 {
		out = append(out, ',')
	}
	out = append(out, `"`+stageSection+`":`...)
	out = append(out, section...)
	return append(out, '}'), nil
}

// Restore loads the stage from a snapshot AppendSnapshot wrote, standing at the restored engine's
// frontier, and returns the output that was not yet known to be written.
func (s *Stage) Restore(snapshot []byte, frontier time.Time) ([]WindowedOutput, error) {
	s.frontier = frontier
	var outer struct {
		Windowed snapStage `json:"windowed"`
	}
	if err := json.Unmarshal(snapshot, &outer); err != nil {
		return nil, err
	}
	for _, x := range outer.Windowed.Series {
		tenant, ok := RuleTenant(x.Rule)
		if !ok {
			return nil, fmt.Errorf("the windows of %q name no tenant", x.Rule)
		}
		if sr, known := s.reg.Lookup(x.Rule); known && (sr.Windowed == nil || len(sr.Windowed.windows.New()) != len(x.Windows)) {
			continue // the id now names something else, as RemoveRule would have found
		}
		se := &stageSeries{key: stageKey{x.Rule, x.Device, x.Incarnation}, tenant: tenant, windows: x.Windows, final: x.Final}
		s.series[se.key] = se
		for _, h := range x.Held {
			ev, err := resolvedevent.UnmarshalResolvedEvent(h.Event)
			if err != nil {
				return nil, fmt.Errorf("held reading of rule %q: %w", x.Rule, err)
			}
			p, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
			if !ok || len(p.Entries) != 1 {
				return nil, fmt.Errorf("held reading of rule %q is not one measurement sample", x.Rule)
			}
			ev.Payload = nil
			s.hold(se, heldReading{at: p.Entries[0].OccurredTime, ev: ev, entries: p.Entries[0].Entries,
				receipt: core.Receipt{Received: h.Received, Stored: h.Stored}})
		}
	}
	return outer.Windowed.Output, nil
}

// stageHeap orders the devices with held readings by their earliest, then by key, so two runs
// release the same readings in the same order.
type stageHeap []*stageSeries

func (h stageHeap) Len() int { return len(h) }
func (h stageHeap) Less(i, j int) bool {
	a, b := h[i], h[j]
	if !a.held[0].at.Equal(b.held[0].at) {
		return a.held[0].at.Before(b.held[0].at)
	}
	return a.key.compare(b.key) < 0
}
func (h stageHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *stageHeap) Push(x any) {
	se := x.(*stageSeries)
	se.index = len(*h)
	*h = append(*h, se)
}
func (h *stageHeap) Pop() any {
	old := *h
	se := old[len(old)-1]
	old[len(old)-1] = nil
	*h = old[:len(old)-1]
	return se
}
