// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"container/heap"
	"sort"
	"time"
)

// AggOp is a windowed aggregate function.
type AggOp int

const (
	AggCount AggOp = iota // number of matching events in the window
	AggSum
	AggAvg
	AggMin
	AggMax
)

// CmpOp compares an aggregate value against a rule threshold.
type CmpOp int

const (
	GT CmpOp = iota
	GE
	LT
	LE
)

func cmp(op CmpOp, a, b float64) bool {
	switch op {
	case GT:
		return a > b
	case GE:
		return a >= b
	case LT:
		return a < b
	case LE:
		return a <= b
	}
	return false
}

// paneAgg is the partial aggregate accumulated for one tumbling window pane.
type paneAgg struct {
	count    int
	sum      float64
	min, max float64

	unit *SourceUnit
}

func (p *paneAgg) addEvent(ev Event) {
	if p.count == 0 {
		p.unit = ev.Unit
	} else {
		p.unit = sharedUnit(p.unit, ev.Unit)
	}
	p.add(ev.Value)
}

func (p *paneAgg) add(v float64) {
	if p.count == 0 {
		p.min, p.max = v, v
	} else {
		if v < p.min {
			p.min = v
		}
		if v > p.max {
			p.max = v
		}
	}
	p.count++
	p.sum += v
}

func (p *paneAgg) value(op AggOp) float64 {
	switch op {
	case AggCount:
		return float64(p.count)
	case AggSum:
		return p.sum
	case AggAvg:
		if p.count == 0 {
			return 0
		}
		return p.sum / float64(p.count)
	case AggMin:
		return p.min
	case AggMax:
		return p.max
	}
	return 0
}

// paneKey identifies one tumbling window pane: a (rule, series) plus the window start
// (unix-nanos, so it is a comparable map key and survives serialization exactly).
type paneKey struct {
	Rule   string
	Series string
	Start  int64
}

// closeItem is a pending window close, min-heap-ordered by end then key so that panes
// closing at the same watermark fire in a deterministic order across replays.
type closeItem struct {
	end   time.Time
	pk    paneKey
	index int
}

type closeHeap []*closeItem

func (h closeHeap) Len() int { return len(h) }
func (h closeHeap) Less(i, j int) bool {
	if !h[i].end.Equal(h[j].end) {
		return h[i].end.Before(h[j].end)
	}
	if h[i].pk.Rule != h[j].pk.Rule {
		return h[i].pk.Rule < h[j].pk.Rule
	}
	if h[i].pk.Series != h[j].pk.Series {
		return h[i].pk.Series < h[j].pk.Series
	}
	return h[i].pk.Start < h[j].pk.Start
}
func (h closeHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}
func (h *closeHeap) Push(x any) {
	c := x.(*closeItem)
	c.index = len(*h)
	*h = append(*h, c)
}
func (h *closeHeap) Pop() any {
	old := *h
	n := len(old)
	c := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return c
}

// purgeMatching drops every pending pane close whose rule the predicate selects, and
// reports how many it dropped. closePanes already tolerates a missing pane, so a leaked
// close item is only wasted memory rather than a wrong firing — but a removed rule must
// leave nothing behind. Indices are reset before heap.Init so the heap bookkeeping stays
// consistent.
//
// A close item is one of the things that can outlive its own rule, which is why the
// ADR-077 tenant eviction sweeps by predicate rather than looking the tenant's rules up
// first: it reaches state a rule-driven sweep would miss.
func (h *closeHeap) purgeMatching(match func(ruleID string) bool) int {
	old := *h
	kept := old[:0]
	for _, c := range old {
		if !match(c.pk.Rule) {
			c.index = len(kept)
			kept = append(kept, c)
		}
	}
	dropped := len(old) - len(kept)
	if dropped == 0 {
		// 🔑 heap.Init is O(n) over EVERY tenant's pending closes, and the steady state of a
		// tenant purge is a pass that matches nothing: the coordinator asks once a minute for
		// as long as the deletion takes, and only the first pass removes anything. The index
		// writes above are already identity when nothing was dropped, so there is nothing to
		// re-establish.
		return 0
	}
	for i := len(kept); i < len(old); i++ {
		old[i] = nil // release the dropped *closeItem for GC
	}
	*h = kept
	heap.Init(h)
	return dropped
}

// purgeSeriesKey drops every pending pane close for ONE exact (rule, series) — the per-key
// analogue of purgeMatching, backing the ADR-062 membership-flip so an Aggregate rule's armed
// pane-close cannot fire for a series that has left the rule's scoped group.
func (h *closeHeap) purgeSeriesKey(key SeriesKey) {
	old := *h
	kept := old[:0]
	for _, c := range old {
		if c.pk.Rule != key.Rule || c.pk.Series != key.Series {
			c.index = len(kept)
			kept = append(kept, c)
		}
	}
	for i := len(kept); i < len(old); i++ {
		old[i] = nil // release the dropped *closeItem for GC
	}
	*h = kept
	heap.Init(h)
}

// windowCutoff is the trailing-window boundary the three SLIDING kinds (Repeating, SlidingAgg,
// Correlation) evict by: one window behind the LATER of the given instant and the engine's
// frontier. trailingWindow passes the series' newest instant; foldsIn's lateness test passes the
// sample's own time.
//
// 🔴 Taking it from the arriving event ALONE is what a store-and-forward upload breaks. Samples
// carry their own instants, so a device that buffered an hour of readings presents events well
// behind the frontier; a cutoff derived from one of those rewinds by however far behind it is, so
// NOTHING ages out and the window keeps every live entry alongside the buffered one. A "3 matches
// in 10 seconds" rule then fires on events spanning an hour. Clamping to the frontier is what
// makes eviction measure the window that is actually open rather than one the sample re-opened.
//
// It is replay-safe for the same reason applyAggregate's pane-close test is: the frontier only
// moves forward (watermark.observe) and it is snapshotted and restored with the rest of the
// engine, so every replay re-derives the identical cutoff.
//
// For an in-order event ev.Time is at or ahead of the frontier, so this is exactly
// ev.Time-window and the common path is byte-identical to deriving it from the event alone.
func (e *Engine) windowCutoff(t time.Time, window time.Duration) time.Time {
	if e.wm.now.After(t) {
		t = e.wm.now
	}
	return t.Add(-window)
}

// foldsIn reports whether this sample may be folded into the window that cutoff opens, and
// counts it as late when it may not.
//
// Two ways to fold nothing, and they are different events. A NON-MATCHING sample folds nothing by
// design — it still ages the window, which is how a filtering rule observes its falling edge
// (ADR-057 review D2/D5) — and is not late. A sample at or before the cutoff arrived after its own
// trailing window had already passed the frontier; folding it in would count evidence the open
// window does not cover, which is the false rising edge the clamp exists to stop. Only the second
// is counted, because only the second is a sample the engine received and did not use.
//
// This is the sliding kinds' form of the drop applyAggregate and applySession already make (a pane
// or session whose close is behind the frontier refuses the event), and of the stale falling edge
// resolve already refuses. Bounded out-of-orderness is still honoured in full: a sample inside the
// lateness budget is inside the frontier's window and folds in normally.
func (e *Engine) foldsIn(ev Event, cutoff time.Time) bool {
	if !ev.Match {
		return false
	}
	if !ev.Time.After(cutoff) {
		e.lateSamples++
		return false
	}
	return true
}

// trailingWindow is where a sliding-kind sample is evaluated: the instant `now` the window is
// read at, the window's cutoff, and whether this sample folds into it.
//
// 🔑 `now` IS THE SERIES' NEWEST EVENT TIME, NOT THE SAMPLE'S OWN. Under bounded reordering a
// sample can arrive after newer ones of its series. Evaluated at its own time it was counted with
// every sample still held, newer ones included — a window up to W + lateness wide — so a pair
// further apart than the window raised an alarm that was never true at any instant (stamped in
// the past, too); and an edge it caused was stamped before the edge the newer sample had already
// made, so a falling edge was refused as stale (resolve) and an alarm stayed raised over a window
// that no longer breached. Read at the newest instant instead, the window is the one actually open
// now, the level is the one the series' samples imply there, and every edge for the series is
// stamped at a monotone instant. What it gives up is WHEN, inside a reorder burst, an edge
// happened: the history inside the burst is approximate, the level after it is not.
//
// It is the same instant for a matching and a non-matching sample, which is why it is tracked
// apart from the window (Engine.newest): a non-match folds nothing, yet a newer non-match still
// moves the window that a later-arriving older match is read against.
//
// Two different reasons not to fold, kept apart because only one is counted. foldsIn's test is
// unchanged — a sample behind ITS OWN trailing window at the frontier is late, and counted. A
// sample inside the lateness budget but older than the window open at `now` is not late: it simply
// no longer bears on the level. For an in-order sample `now` is its own time, both cutoffs are the
// same, and this is exactly the arrival-time evaluation it replaces.
func (e *Engine) trailingWindow(ev Event, window time.Duration) (now, cutoff time.Time, folds bool) {
	now = ev.Time
	if n, ok := e.newest[ev.Key]; ok && n.After(now) {
		now = n
	} else {
		e.newest[ev.Key] = now
	}
	cutoff = e.windowCutoff(now, window)
	folds = e.foldsIn(ev, e.windowCutoff(ev.Time, window)) && ev.Time.After(cutoff)
	return now, cutoff, folds
}

// applyRepeating handles a Repeating rule: keep a sliding buffer of matching-event times
// within Window, and fire on the rising edge where the trailing count reaches Count.
//
// Eviction advances on EVERY delivered event (matching or not, ADR-057 review D2/D5); only a
// matching event is appended to the buffer. A rule with a filtering `when` leaf therefore
// observes its falling edge while the device keeps reporting NON-matching gate-metric values —
// the burst ages out of the window and the count drops below N — rather than staying raised until
// some future matching event. For a match-every rule (the common case) every event matches, so
// this is byte-identical to always-append. A fully silent series still stays raised until it
// reports again (the window kinds are event-driven; see the package silence note).
//
// The count is read at the series' newest instant (trailingWindow), so the level after every
// event is exactly "at least Count matches in the window open at the newest instant" — whatever
// order the samples arrived in.
func (e *Engine) applyRepeating(ev Event, r Rule) {
	now, cutoff, folds := e.trailingWindow(ev, r.Window)
	buf := e.sliding[ev.Key]
	kept := make([]time.Time, 0, len(buf)+1)
	for _, ts := range buf {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	prev := len(kept)
	if folds {
		kept = append(kept, ev.Time)
	}
	if len(kept) == 0 {
		delete(e.sliding, ev.Key) // an emptied window leaks no state entry against the budget
	} else {
		e.sliding[ev.Key] = kept
	}
	switch {
	case prev < r.Count && len(kept) >= r.Count:
		e.emitSampleAt(r, ev, now) // rising edge: the sample that completed the N-in-window run (none for a metric-less leaf)
	case len(kept) < r.Count:
		// Falling edge (ADR-057): enough prior matches aged out of the window that the count is back
		// below N — the burst has passed, so resolve a raised alarm. A no-op when never raised. The
		// rising case can only fire on a matching event (a non-match never grows kept), so a
		// non-matching event only ever ages the window down toward this falling edge. A sample older
		// than the raise does not clear it (staleFallingEdge): only one beyond the lateness budget can
		// find it, and an old reading is not evidence the burst has passed.
		if !e.staleFallingEdge(ev) {
			e.resolve(r, ev.Key, now)
		}
	}
}

// applyAggregate handles an Aggregate rule: fold each matching value into its tumbling
// window pane; the pane fires (or not) when it closes on the watermark (closePanes).
//
// A matching event always opens (or finds) its window's pane and folds its value. A NON-matching
// event opens the pane too — but ONLY while an alarm is currently raised for this series, and folds
// no value (ADR-057 review D2/D5). Without this, an all-non-matching window never opens a pane, so it
// never closes, so a raised alarm stays raised forever under active non-matching traffic — the exact
// stuck-raise the sliding kinds close. Gating the empty-pane open on `raised` bounds the extra state
// to series that actually need the falling edge (a raise implies a prior match); an empty pane
// never satisfies (closePanes), so it resolves. A non-matching event for a NON-raised series opens
// nothing (no alarm to resolve, no value to fold).
func (e *Engine) applyAggregate(ev Event, r Rule) {
	_, raised := e.raised[ev.Key]
	if !ev.Match && !raised {
		return
	}
	start := ev.Time.Truncate(r.Window)
	end := start.Add(r.Window)
	if !end.After(e.wm.now) {
		// The window already closed past the lateness bound: drop the late event. A MATCHING one is
		// a sample the engine received and did not use, so it is counted like the sliding kinds'
		// late samples (foldsIn); a non-matching one only ages a pane and is not.
		if ev.Match {
			e.lateSamples++
		}
		return
	}
	pk := paneKey{Rule: r.ID, Series: ev.Key.Series, Start: start.UnixNano()}
	pa, ok := e.panes[pk]
	if !ok {
		pa = &paneAgg{}
		e.panes[pk] = pa
		heap.Push(&e.closes, &closeItem{end: end, pk: pk})
	}
	if ev.Match {
		pa.addEvent(ev)
	}
}

// applyCountWindow admits one matching sample of a CountWindow rule into its series' pending run
// (reorder.go): the window is every Count CONSECUTIVE matching samples in event time, so which
// window a sample falls in is known only once the frontier is past it. A sample older than the
// series' last folded sample is refused there as late. A non-match is not held: the kind ignores it.
func (e *Engine) applyCountWindow(ev Event, r Rule) {
	if r.Count <= 0 {
		return
	}
	e.hold(ev, r)
}

// finalizeCountWindow folds one now-final matching value into the series' event-count
// accumulator; when the Count-th sample lands, evaluate Agg vs Thresh, emit on satisfaction, and
// reset. It is a tumbling window measured in events rather than time — the watermark decides
// only WHEN a sample is final, never where a window closes — so replay just re-counts from the
// snapshotted partial accumulator.
//
// KNOWN RESIDUAL (ADR-057 review D2/D5, inherent — not the sliding-kind gap): the window is counted
// in MATCHING events, and there is no time axis, so a filtering rule that stops matching never
// completes another window — a raised alarm then stays raised until Count more matching events arrive
// (which may be never). Unlike the sliding/tumbling-TIME kinds, there is no eviction or watermark that
// could observe the falling edge from non-matching traffic: "closed" is definitionally Count matches.
// Operators pair such a rule with an Absence rule when "stopped producing matches" must also clear the
// alarm — the same mitigation the package silence note gives for a fully-silent series.
func (e *Engine) finalizeCountWindow(key SeriesKey, r Rule, s pendingSample) {
	if !s.match || r.Count <= 0 {
		return
	}
	st := e.counts[key]
	if st == nil {
		st = &countState{}
		e.counts[key] = st
	}
	st.add(s.v)
	st.last = s.t
	if st.count >= r.Count {
		// The count-window closed: a satisfied close raises (latched across successive windows), an
		// unsatisfied close resolves a prior raise (ADR-057 — the latest N-event window no longer
		// breaches). Reset the accumulator either way; the entry stays, because `last` is what tells
		// hold that a sample older than this window is late.
		if cmp(r.Op, st.value(r.Agg), r.Thresh) {
			e.emitValue(r, key, s.t, st.value(r.Agg), s.unit)
		} else {
			e.resolve(r, key, s.t)
		}
		st.paneAgg = paneAgg{}
	}
}

// countState is one CountWindow series: the open accumulator and the time of the newest sample
// folded into it or into a window already closed. The entry is permanent per series (like a
// DeltaRate base), because `last` is the series' decided frontier (reorder.go, hold).
type countState struct {
	paneAgg
	last time.Time
}

// closePanes fires every tumbling window whose end has been crossed by the watermark.
// closePanes closes every tumbling pane whose end is at or before the watermark, emitting a
// detection for each that satisfies its comparison. It reports whether it consumed any pane —
// including a pane that closed WITHOUT emitting (its aggregate failed the comparison): that is
// still a serializable-state change the caller must persist, so a wall-clock idle advance that
// silently closes a pane is checkpointed and cannot diverge on replay (ADR-051 slice 4c).
func (e *Engine) closePanes(wm time.Time) bool {
	consumed := false
	for e.closes.Len() > 0 {
		top := e.closes[0]
		if top.end.After(wm) {
			break
		}
		heap.Pop(&e.closes)
		consumed = true
		e.step(ordPane, top.end, top.pk.Rule, top.pk.Series, 0)
		pa, ok := e.panes[top.pk]
		if !ok {
			continue
		}
		// A satisfied close raises (latched across successive tumbling windows for this series), an
		// unsatisfied close resolves a prior raise (ADR-057 falling edge). An EMPTY pane (count 0) never
		// satisfies — mirroring slidingState.satisfies, so an all-non-matching window opened only to
		// carry the falling edge (applyAggregate, while raised) resolves rather than reading the zero-
		// value aggregate as a real breach (e.g. an LT rule would otherwise fire on 0 < thresh).
		if r, ok := e.rules[top.pk.Rule]; ok {
			key := SeriesKey{Rule: r.ID, Series: top.pk.Series}
			if pa.count > 0 && cmp(r.Op, pa.value(r.Agg), r.Thresh) {
				e.emitValue(r, key, top.end, pa.value(r.Agg), pa.unit)
			} else {
				e.resolve(r, key, top.end)
			}
		}
		delete(e.panes, top.pk)
	}
	return consumed
}

// --- snapshot / restore for the window state ---

type snapSliding struct {
	Rule   string      `json:"rule"`
	Series string      `json:"series"`
	Times  []time.Time `json:"times"`
}

type snapPane struct {
	Rule   string  `json:"rule"`
	Series string  `json:"series"`
	Start  int64   `json:"start"`
	Count  int     `json:"count"`
	Sum    float64 `json:"sum"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`

	Unit *SourceUnit `json:"unit,omitempty"`
}

func (e *Engine) snapshotWindows() ([]snapSliding, []snapPane) {
	sliding := make([]snapSliding, 0, len(e.sliding))
	for k, times := range e.sliding {
		sliding = append(sliding, snapSliding{Rule: k.Rule, Series: k.Series, Times: times})
	}
	sort.Slice(sliding, func(i, j int) bool {
		if sliding[i].Rule != sliding[j].Rule {
			return sliding[i].Rule < sliding[j].Rule
		}
		return sliding[i].Series < sliding[j].Series
	})
	panes := make([]snapPane, 0, len(e.panes))
	for k, pa := range e.panes {
		panes = append(panes, snapPane{Rule: k.Rule, Series: k.Series, Start: k.Start, Count: pa.count, Sum: pa.sum, Min: pa.min, Max: pa.max, Unit: pa.unit})
	}
	sort.Slice(panes, func(i, j int) bool {
		if panes[i].Rule != panes[j].Rule {
			return panes[i].Rule < panes[j].Rule
		}
		if panes[i].Series != panes[j].Series {
			return panes[i].Series < panes[j].Series
		}
		return panes[i].Start < panes[j].Start
	})
	return sliding, panes
}

// snapCount persists one CountWindow series. Last is the series' decided frontier; a checkpoint
// written before it existed restores it as the zero time, which admits everything — exact, since
// that model refused nothing.
type snapCount struct {
	Rule   string    `json:"rule"`
	Series string    `json:"series"`
	Count  int       `json:"count"`
	Sum    float64   `json:"sum"`
	Min    float64   `json:"min"`
	Max    float64   `json:"max"`
	Last   time.Time `json:"last"`
}

func (e *Engine) snapshotCounts() []snapCount {
	out := make([]snapCount, 0, len(e.counts))
	for k, st := range e.counts {
		out = append(out, snapCount{Rule: k.Rule, Series: k.Series, Count: st.count, Sum: st.sum, Min: st.min, Max: st.max, Last: st.last})
	}
	sortByRuleSeries(out, func(i int) (string, string) { return out[i].Rule, out[i].Series })
	return out
}

func (e *Engine) restoreCounts(in []snapCount) {
	for _, c := range in {
		e.counts[SeriesKey{Rule: c.Rule, Series: c.Series}] = &countState{paneAgg: paneAgg{count: c.Count, sum: c.Sum, min: c.Min, max: c.Max}, last: c.Last}
	}
}

// snapNewest persists one trailing-window evaluation instant (trailingWindow).
type snapNewest struct {
	Rule   string    `json:"rule"`
	Series string    `json:"series"`
	At     time.Time `json:"at"`
}

// snapshotNewest persists only the instants a restore could not rebuild. It first drops every
// instant that no longer bears on anything (pruneNewest), then omits one equal to what
// restoreNewest seeds from the rest of the snapshot (newestFloor) — for a match-every rule, whose
// newest sample is always retained, that is nearly every series. A restore of the result therefore
// holds exactly the instants this engine holds, and snapshotting it again gives the same bytes.
func (e *Engine) snapshotNewest() []snapNewest {
	e.pruneNewest()
	out := make([]snapNewest, 0, len(e.newest))
	for k, t := range e.newest {
		if floor, ok := e.newestFloor(k); ok && t.Equal(floor) {
			continue
		}
		out = append(out, snapNewest{Rule: k.Rule, Series: k.Series, At: t})
	}
	sortByRuleSeries(out, func(i int) (string, string) { return out[i].Rule, out[i].Series })
	return out
}

// pruneNewest drops every evaluation instant that can no longer change an outcome, so the map holds
// one entry per series active within its window of the frontier (or raised), not one per series
// ever seen. It runs where the engine is already walking its state — a snapshot, a live-key count —
// rather than on the hot path.
//
// 🔑 AN INSTANT AT OR BEHIND THE FRONTIER'S WINDOW IS INERT FOR A SERIES THAT IS NOT RAISED. Every
// cutoff is max(instant, frontier) − window, and with the instant at or before the frontier that is
// the frontier's cutoff with or without it. A sample older than the instant is then at or behind
// that cutoff, so it folds nothing; with nothing folded and no latch, no edge can be emitted (a
// raise needs a fold, a resolve needs the latch). A sample newer than the instant is evaluated at
// its own time either way. So dropping the instant changes no cutoff, no fold and no edge — only the
// stored instant itself, which stays inert on both sides until a newer sample replaces it. A raised
// series keeps its instant: its resolve, and a held one (holdLateResolve), are stamped there.
//
// A Threshold cursor exists only while its series is raised (threshold.go: applyThreshold drops it
// on the clear and never reads one on an unraised series), so one on an unraised series — left by
// ClearRaised — is dropped outright. Threshold is deliberately not a sliding kind here: its cursor
// at the raise is never stored (the raise is its floor), so nothing needs seeding on restore.
func (e *Engine) pruneNewest() {
	for k, t := range e.newest {
		if _, raised := e.raised[k]; raised {
			continue
		}
		r, ok := e.rules[k.Rule]
		if !ok || r.Kind == Threshold || !t.After(e.wm.now.Add(-r.Window)) {
			delete(e.newest, k)
		}
	}
}

// newestFloor is the instant restoreNewest seeds for key from the rest of the state: its newest
// retained sample (each kind's own window) and, for a sliding kind, its raise's input decision. ok is false
// when the state holds nothing to seed from. It must agree with restoreNewest exactly, because
// snapshotNewest omits an instant on the strength of it.
func (e *Engine) newestFloor(k SeriesKey) (floor time.Time, ok bool) {
	take := func(t time.Time) {
		if !ok || t.After(floor) {
			floor, ok = t, true
		}
	}
	for _, t := range e.sliding[k] {
		take(t)
	}
	if st := e.slides[k]; st != nil {
		for _, x := range st.buf {
			take(x.t)
		}
		for _, x := range st.late {
			take(x.t)
		}
	}
	for _, ns := range e.corr[k] {
		take(time.Unix(0, ns).UTC())
	}
	if _, raised := e.raised[k]; raised {
		if r, known := e.rules[k.Rule]; known && slidingKind(r.Kind) {
			take(e.raiseInput(k))
		}
	}
	return floor, ok
}

// slidingKind reports whether a kind reads its window at the series' newest instant (trailingWindow).
func slidingKind(k RuleKind) bool { return k == Repeating || k == SlidingAgg || k == Correlation }

// restoreNewest seeds the evaluation instants for every series the snapshot
// holds trailing-window state or a raise for but no instant — a checkpoint written before the
// instant existed. The seed is the newest time that state proves the series reached: its newest
// retained sample, and its raise's input decision (before any dedup bump). It is a
// lower bound, which is the safe direction: a late sample is read at it or later than it would
// have been, never before an edge already emitted, so a falling edge is never refused as stale.
// A series that held no state carries no instant either way, and its next sample starts one.
func (e *Engine) restoreNewest(in []snapNewest) {
	// First derive the default for snapshots that carry no explicit instant.
	seed := func(k SeriesKey, t time.Time) {
		if cur, ok := e.newest[k]; ok && !cur.Before(t) {
			return
		}
		e.newest[k] = t
	}
	for k, times := range e.sliding {
		for _, t := range times {
			seed(k, t)
		}
	}
	for k, st := range e.slides {
		if n := len(st.buf); n > 0 {
			seed(k, st.buf[n-1].t) // restoreSlides hands over one sorted run
		}
	}
	for k, members := range e.corr {
		for _, ns := range members {
			seed(k, time.Unix(0, ns).UTC())
		}
	}
	for k := range e.raised {
		if r, ok := e.rules[k.Rule]; ok && slidingKind(r.Kind) {
			seed(k, e.raiseInput(k))
		}
	}
	// An explicit evaluation instant is authoritative. A bumped raise can be
	// later than the newest input; using it as the instant shifts window cutoffs
	// and changes whether a falling edge is held.
	for _, x := range in {
		e.newest[SeriesKey{Rule: x.Rule, Series: x.Series}] = x.At
	}
}

// restoreWindows rebuilds the sliding buffers and tumbling panes (plus the close heap,
// recomputing each pane end from its rule's Window) into the engine.
func (e *Engine) restoreWindows(sliding []snapSliding, panes []snapPane) {
	for _, s := range sliding {
		e.sliding[SeriesKey{Rule: s.Rule, Series: s.Series}] = s.Times
	}
	for _, p := range panes {
		pk := paneKey{Rule: p.Rule, Series: p.Series, Start: p.Start}
		e.panes[pk] = &paneAgg{count: p.Count, sum: p.Sum, min: p.Min, max: p.Max, unit: p.Unit}
		if r, ok := e.rules[p.Rule]; ok {
			end := time.Unix(0, p.Start).UTC().Add(r.Window)
			heap.Push(&e.closes, &closeItem{end: end, pk: pk})
		}
	}
}
