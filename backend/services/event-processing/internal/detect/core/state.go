// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"sort"
	"time"
)

// deltaState is the minimal running state a DeltaRate rule needs: the previous matching
// sample for a series. Two consecutive samples give a change and an elapsed time.
type deltaState struct {
	value float64
	time  time.Time
	gate  *GatePoint // Crossing: the last position, in place of value
}

// applyDeltaRate admits one sample of a DeltaRate rule into its series' pending run (reorder.go):
// the delta is a pair of CONSECUTIVE samples in event time, so a sample is evaluated only once
// the frontier is past it and no earlier sample can still arrive. A sample older than the series'
// base is refused there, or, as a non-match, handed to resolve as a late falling edge.
func (e *Engine) applyDeltaRate(ev Event, r Rule) {
	e.hold(ev, r)
}

// finalizeDeltaRate evaluates one now-final sample: the change since the previous MATCHING sample
// (Rate ⇒ divided by the elapsed seconds) compared to the threshold. Edge-triggered (ADR-057): a
// qualifying delta/rate raises (latched), a subsequent qualifying sample back within threshold
// resolves, and a NON-matching sample (a filtering `when` leaf gone false) also resolves a raised
// alarm — so a filtering rule doesn't stay raised under active non-matching traffic. The first
// matching sample for a series only primes the state; a non-advancing time gap suppresses a rate
// (division by ≤0) but still updates the last-sample so the series recovers on the next sample.
//
// Samples reach here in (time, match, value) order, so the only way s can fail to be after the
// base is an EQUAL timestamp. Rate mode skips it (dt=0 has no defined rate) without moving the
// base; raw-delta mode accepts same-time readings.
func (e *Engine) finalizeDeltaRate(key SeriesKey, r Rule, s pendingSample) {
	if !s.match {
		// Falling edge (ADR-057 review D2/D5): a rule with a filtering `when` leaf that stops matching
		// resolves a raised alarm, instead of staying raised while the device actively reports
		// non-qualifying samples. Do NOT touch lastVal — the delta chain pairs consecutive MATCHING
		// samples, so a non-matching reading is not a base for the next delta. A no-op when never raised.
		e.resolve(r, key, s.t)
		return
	}
	prev, ok := e.lastVal[key]
	if ok && r.Rate && !s.t.After(prev.time) {
		return
	}
	e.lastVal[key] = deltaState{value: s.v, time: s.t}
	if !ok {
		return // need two samples for a delta
	}
	q := s.v - prev.value
	if r.Rate {
		q /= s.t.Sub(prev.time).Seconds() // dt > 0, guaranteed by the equal-time guard above
	}
	// Level over time (ADR-057): the rising edge (a qualifying delta/rate) raises, a subsequent
	// qualifying sample whose delta/rate is back within threshold resolves. Observed per sample —
	// a series that stops reporting stays raised (Absence covers the went-dark case).
	if cmp(r.Op, q, r.Thresh) {
		e.emitValue(r, key, s.t, q, s.unit) // q = the delta (raw) or rate the detection is about
	} else {
		e.resolve(r, key, s.t)
	}
}

// sample is one (event-time, value) point retained inside a sliding window.
type sample struct {
	t time.Time
	v float64
}

// slidingState is a time-bounded sliding window of samples supporting O(1)-amortized
// running min/max via monotonic deques. buf is the AUTHORITATIVE window — kept sorted by
// event time and used for eviction, sum/avg/count, and the snapshot. minDq/maxDq are derived
// acceleration (front = window min/max) and hold nothing buf does not. The edge-trigger latch
// is NOT held here: SlidingAgg raises and resolves through the engine's shared raised latch
// (ADR-057), the same one every alarm-bearing kind uses, so its rising edge is one detection
// and its falling edge emits a balancing Resolved.
//
// 🔴 `dirty` says the deques do not describe buf. The invariant that makes it safe is narrow
// and worth stating exactly: exactly ONE function TRUSTS a deque — value, for AggMin/AggMax —
// and it calls ensureDeques first. Everything else (evict, pushDeques, spliceDeque) only
// MAINTAINS them, and maintenance of a dirty deque is thrown away wholesale by the rebuild
// that ensureDeques owes. Anything added here that reads a deque to ANSWER something, rather
// than to update it, must go through ensureDeques.
type slidingState struct {
	// 🔴 buf IS NOT THE WINDOW. The window is buf AND late — TWO independently time-sorted
	// runs — and where they overlap in time, buf comes first. Anything that needs the window
	// as one ordered run calls mergeLate; there are exactly two such places and both are
	// stated at mergeLate. Everything else on the per-event path (eviction, the count, the
	// sum, both deque updates) works on the two runs as they stand, which is the whole
	// reason the overlay exists.
	buf  []sample
	late []sample
	sum  float64

	minDq []sample
	maxDq []sample
	// dirty says the deques do not describe buf. It is set by restoreSlides (a restore hands over
	// a whole buffer at once, so there is no incremental splice to make, and rebuilding every
	// restored series up front is work a sum/avg/count rule never reads) and held by a lean window
	// for as long as it stays lean.
	dirty bool
	// lean says no rule reading THIS series asks for min or max, so the deques are not built
	// at all: the window is buf and nothing else. A sum, avg or count rule never reads a deque,
	// and carrying one costs ~32 B per surviving sample per deque on top of the 32 B sample —
	// roughly a third of the window's memory. A lean window stays dirty (its deques describe
	// nothing) which is exactly the state restoreSlides already hands over, so the one function
	// that trusts a deque, value(AggMin/AggMax) via ensureDeques, repairs it on first read and
	// clears lean. A live rule change cannot reach this (UpsertRule drops the rule's state), so
	// the case it covers is a restore under a changed rule: the snapshot says nothing of the rule
	// it was taken under, and the window is answered correctly and then maintained incrementally
	// like any other.
	lean bool
}

// count is the window's size — the thing len(buf) used to be, and the reason every
// len(s.buf) in this file became a call. A reader that asks buf alone silently answers
// for part of the window.
func (s *slidingState) count() int { return len(s.buf) + len(s.late) }

// minOverlayMerge floors the overlay so a tiny window is not merged every other sample.
// Below it the merge is cheaper than the bookkeeping to avoid it.
const minOverlayMerge = 32

// insert adds a sample. Out-of-order is ORDINARY, not rare, and the comment here used to say
// the opposite: per-sample timestamps are legal on the JSON transports, so a store-and-forward
// upload presents a batch in whatever order the device buffered it. This runs on the single
// DETECT goroutine every tenant shares, so anything O(window) per sample is quadratic over one
// message and parks the loop for every tenant on the instance.
//
// 🔴 THE TWO SIZES ARE INDEPENDENT AND ONLY ONE OF THEM IS BOUNDED. The entries in a message
// are capped at ingest; the window DEPTH is not — a 24h rule on a 1 Hz series holds ~86 400
// samples. So "cheap per batch" is not the property to aim for; "independent of window depth"
// is. Two things here were O(depth) per sample and each needed its own answer:
//
//   - the monotonic deques, which were REBUILT from the whole window. They are now SPLICED —
//     same deque, O(log n) plus one memmove (spliceDeque).
//   - keeping one sorted slice, which costs a memmove of the whole tail. That one cannot be
//     fixed per-insert, because a sorted slice IS a memmove per insert. It is fixed per BATCH
//     instead: an out-of-order sample lands in the small `late` overlay and the runs are
//     folded together once, later (mergeLate). The same "owe the work" shape as dirty.
//
// 🔑 THE OVERLAY INVARIANT, which this function both relies on and maintains: every sample in
// `late` is strictly OLDER than buf's last, and buf is empty only when late is too. It holds
// because insertLate is reached only for a sample behind buf's last; because buf's last only
// moves forward; and because eviction cannot empty buf while sparing late — a cutoff that
// clears buf's last clears everything older, which is all of late. TestOverlayInvariant pins
// it. The consequence used here: a sample that may be APPENDED to buf is thereby at or after
// EVERYTHING held, so the deques can simply be extended. Nothing else needs checking.
func (s *slidingState) insert(x sample) {
	s.sum += x.v
	if s.lean {
		s.dirty = true // nothing maintains the deques; a min/max read rebuilds them (ensureDeques)
	}
	if n := len(s.buf); n == 0 || !x.t.Before(s.buf[n-1].t) {
		s.buf = append(s.buf, x)
		if !s.lean {
			s.pushDeques(x)
		}
		return
	}
	s.insertLate(x)
	if s.lean {
		return
	}
	s.minDq = spliceDeque(s.minDq, x, func(a, b float64) bool { return a <= b })
	s.maxDq = spliceDeque(s.maxDq, x, func(a, b float64) bool { return a >= b })
}

// insertLate puts an out-of-order sample into the overlay at its sorted position, then folds
// the overlay in once it has grown enough to be worth folding.
//
// The threshold is the break-even between the two costs it trades. Carrying an overlay of L
// costs a memmove of ~L per late sample; folding it in costs a pass of len(buf). Those are
// equal around L = sqrt(len(buf)), which is what the multiply says without a sqrt — so k late
// samples into a window of W cost O(k·sqrt(W)) rather than O(k·W). For a 1000-entry message
// into an 86 400-sample window that is the difference between ~0.4M and ~43M sample moves.
func (s *slidingState) insertLate(x sample) {
	j := sort.Search(len(s.late), func(i int) bool { return s.late[i].t.After(x.t) })
	s.late = append(s.late, sample{})
	copy(s.late[j+1:], s.late[j:])
	s.late[j] = x
	if len(s.late) >= minOverlayMerge && len(s.late)*len(s.late) >= len(s.buf) {
		s.mergeLate()
	}
}

// mergeLate folds the overlay into buf, leaving one sorted run.
//
// 🔴 ONLY TWO CALLERS NEED IT, and naming them is the whole invariant: rebuildDeques and
// snapshotSlides, the only two places that consume the window AS ONE ORDERED SEQUENCE. Both
// are off the per-event path (a restore, a checkpoint). Eviction, the count, the sum and both
// deque updates deliberately do NOT merge — making eviction merge would put the O(depth) step
// back on every single event, which is exactly the cost the overlay removes.
//
// 🔴 buf WINS A TIE, and that is not arbitrary. It is the order every incremental deque update
// already assumed: spliceDeque places a sample after every entry at or before its own time, so
// a late sample sharing an instant with one already held sorts AFTER it. Reverse this and the
// deques stop matching a rebuild — silently, and only for equal timestamps.
//
// It merges backwards in place rather than into a fresh slice: a fresh one would allocate the
// whole window on every merge, which on a deep window is the GC pressure this was meant to avoid.
func (s *slidingState) mergeLate() {
	m := len(s.late)
	if m == 0 {
		return
	}
	n := len(s.buf)
	s.buf = append(s.buf, s.late...) // grow first; the tail is overwritten below
	i, j, w := n-1, m-1, n+m-1
	for j >= 0 {
		// Scanning backwards, the tie goes to LATE — which is buf-first read forwards.
		if i >= 0 && s.late[j].t.Before(s.buf[i].t) {
			s.buf[w] = s.buf[i]
			i--
		} else {
			s.buf[w] = s.late[j]
			j--
		}
		w--
	}
	s.late = s.late[:0]
}

// pushDeques extends the monotonic deques with x (already the latest by time).
func (s *slidingState) pushDeques(x sample) {
	for len(s.minDq) > 0 && s.minDq[len(s.minDq)-1].v >= x.v {
		s.minDq = s.minDq[:len(s.minDq)-1]
	}
	s.minDq = append(s.minDq, x)
	for len(s.maxDq) > 0 && s.maxDq[len(s.maxDq)-1].v <= x.v {
		s.maxDq = s.maxDq[:len(s.maxDq)-1]
	}
	s.maxDq = append(s.maxDq, x)
}

// spliceDeque folds a sample that landed MID-BUFFER into one monotonic deque, producing exactly
// the deque a full rebuild from buf would have produced.
//
// `dominates(a, b)` reports whether a later entry valued a makes an earlier entry valued b
// redundant: a <= b for the min deque, a >= b for the max deque. An entry is in the deque iff no
// later entry dominates it, which is why the min deque's values strictly INCREASE with index and
// the max deque's strictly DECREASE — and that monotonicity is what makes both searches binary.
//
// Inserting x splits the deque at p, its own position in time, into three regions:
//
//   - after p — their suffix in buf is unchanged, so their membership is unchanged. Untouched.
//   - x itself — in iff nothing after it dominates it. d[p] is the front-most survivor of that
//     suffix and therefore its extreme, so testing d[p] alone tests the whole suffix.
//   - before p — out iff x dominates them. Values are monotone in index, so those form one
//     contiguous run [q, p) that x replaces.
//
// If x does not survive, [q, p) is necessarily empty: an earlier entry x dominated would be
// dominated by d[p] as well and could not have been in the deque to begin with. Returning
// early is that fact, not a shortcut.
func spliceDeque(d []sample, x sample, dominates func(a, b float64) bool) []sample {
	p := sort.Search(len(d), func(i int) bool { return d[i].t.After(x.t) })
	if p < len(d) && dominates(d[p].v, x.v) {
		return d
	}
	q := sort.Search(p, func(i int) bool { return dominates(x.v, d[i].v) })
	if q == p { // x displaces nothing — open a slot for it
		d = append(d, sample{})
		copy(d[q+1:], d[q:])
	} else { // x replaces the run [q, p) — one entry in place, more than one closes a gap
		copy(d[q+1:], d[p:])
		d = d[:len(d)-(p-q-1)]
	}
	d[q] = x
	return d
}

// rebuildDeques recomputes the monotonic deques from the window, clearing dirty. It consumes
// the window as one ordered sequence, so it folds the overlay in first — one of the only two
// places that has to.
func (s *slidingState) rebuildDeques() {
	s.mergeLate()
	s.minDq = s.minDq[:0]
	s.maxDq = s.maxDq[:0]
	for _, x := range s.buf {
		s.pushDeques(x)
	}
	s.dirty = false
	s.lean = false // the deques exist now, so they are maintained from here on
}

// ensureDeques makes minDq/maxDq describe buf. Every read of a deque goes through it.
func (s *slidingState) ensureDeques() {
	if s.dirty {
		s.rebuildDeques()
	}
}

// evict drops every sample at or before cutoff. Because buf is time-sorted the deque fronts
// are the oldest by time too, so they evict by the same cutoff. Reslicing the front (rather
// than copying) is memory-bounded: every evict is paired with an insert, so append reclaims
// the dead prefix by reallocating once the backing array's tail is exhausted — peak memory
// stays ~2× the live window instead of leaking the whole history.
//
// It does NOT call ensureDeques: it only maintains the deques, it never answers from them, and
// a dirty deque's trimming is discarded by the rebuild it already owes. Nor does it merge the
// overlay — the two runs are each time-sorted, so each has its own evictable PREFIX and both
// are trimmed independently. That is what keeps eviction O(dropped) instead of O(depth), and
// it is the reason the overlay can exist at all: eviction runs on every single event, so a
// merge here would have put the whole cost straight back.
func (s *slidingState) evict(cutoff time.Time) {
	s.buf = s.evictRun(s.buf, cutoff)
	s.late = s.evictRun(s.late, cutoff)
	if s.lean {
		return // no deques to trim
	}
	for len(s.minDq) > 0 && !s.minDq[0].t.After(cutoff) {
		s.minDq = s.minDq[1:]
	}
	for len(s.maxDq) > 0 && !s.maxDq[0].t.After(cutoff) {
		s.maxDq = s.maxDq[1:]
	}
}

// evictRun drops the expired prefix of one time-sorted run, subtracting what it drops from
// the running sum. Reslicing rather than copying is what the memory note above describes.
func (s *slidingState) evictRun(run []sample, cutoff time.Time) []sample {
	i := 0
	for i < len(run) && !run[i].t.After(cutoff) {
		s.sum -= run[i].v
		i++
	}
	return run[i:]
}

// satisfies reports whether the current (possibly empty) window meets the rule's Op vs
// Thresh. An empty window never satisfies — its min/max/sum are vacuously 0, which must not
// be read as a real breach (or, for LT rules, a spurious one).
func (s *slidingState) satisfies(r Rule) bool {
	return s.count() > 0 && cmp(r.Op, s.value(r.Agg), r.Thresh)
}

// value returns the running aggregate over the current window.
func (s *slidingState) value(op AggOp) float64 {
	switch op {
	case AggCount:
		return float64(s.count())
	case AggSum:
		return s.sum
	case AggAvg:
		if s.count() == 0 {
			return 0
		}
		return s.sum / float64(s.count())
	case AggMin:
		s.ensureDeques()
		if len(s.minDq) == 0 {
			return 0
		}
		return s.minDq[0].v
	case AggMax:
		s.ensureDeques()
		if len(s.maxDq) == 0 {
			return 0
		}
		return s.maxDq[0].v
	}
	return 0
}

// applySlidingAgg evaluates a SlidingAgg rule: fold the sample into the trailing window,
// then edge-trigger on the running aggregate crossing Op vs Thresh.
//
// Eviction advances on EVERY delivered event (ADR-057 review D2/D5); only a matching sample is
// folded in. A rule with a filtering `when` leaf therefore observes its falling edge while the
// device keeps reporting NON-matching samples — the qualifying samples age out and the aggregate
// stops satisfying — rather than staying raised until the next match. For a match-every rule (the
// common case) every sample folds in, so this is byte-identical to always-insert.
//
// The window is read at the series' newest instant (trailingWindow), and every edge is stamped
// there. That is what lets a late sample that pulls the aggregate back under the line RESOLVE: at
// its own time the falling edge would precede the raise a newer sample made, and resolve refuses
// a falling edge older than its raise — the alarm then stayed raised over a window that did not
// breach. A sample may RAISE only if it folded into that window: one older than the window open
// now no longer bears on the level, so it is gated like a non-match. For an in-order sample that is
// the match gate it always was: the only in-order match that does not fold is one already behind
// the frontier's window, and that sample finds its window empty, which never satisfies.
func (e *Engine) applySlidingAgg(ev Event, r Rule) {
	now, cutoff, folds := e.trailingWindow(ev, r.Window)
	st := e.slides[ev.Key]
	if st == nil {
		if !folds {
			// No window yet, and nothing this sample may open one with: a non-matching sample opens
			// none (nothing to evict or resolve), and neither does a late one — its own window has
			// already passed the frontier, so an entry made from it would be evicted unread.
			return
		}
		st = &slidingState{lean: r.Agg != AggMin && r.Agg != AggMax}
		e.slides[ev.Key] = st
	}
	st.evict(cutoff)
	if folds {
		st.insert(sample{t: ev.Time, v: ev.Value})
	}
	// Evaluate the level ONCE, on the fully-updated trailing window (evicted + this sample folded
	// in when matching). The RISING edge is gated on ev.Match — symmetric with Repeating/Correlation,
	// whose rising edge is structurally match-only: eviction can push a SlidingAgg aggregate EITHER
	// direction (e.g. an AggMax/GT or AggAvg/LT window can cross INTO satisfaction as an old sample
	// expires), so without this gate a non-matching sample could RAISE purely by aging the window —
	// which is both surprising and ragged (unreachable once the window empties and the entry is
	// deleted, review by both 6d-pre-2a lenses). A non-match therefore only ever ages the window
	// toward its FALLING edge; a rise that eviction alone would produce is deferred to the next
	// matching sample. Evaluating only the post-insert window (not a pre-insert check) is the review-D1
	// fix: a pre-insert dip at the instant the left-edge sample expires as the new one arrives exists
	// at no real instant and would flap the alarm on every regular-cadence sample. A breach that ends
	// purely because the window emptied during a silent GAP is not observed until the next event, like
	// every other event-driven kind (see the package silence note) — raised across the gap, not flapping.
	//
	// A falling edge found by a sample OLDER than the raise it would clear is held rather than
	// emitted (holdLateResolve): resolved at once it is a zero-length pair that the next reading
	// usually re-raises.
	switch {
	case st.satisfies(r):
		e.cancelLateResolve(ev.Key)
		if folds {
			e.emitValue(r, ev.Key, now, st.value(r.Agg), ev.Unit)
		}
	default:
		if !e.holdLateResolve(ev, now) {
			e.cancelLateResolve(ev.Key)
			e.resolve(r, ev.Key, now)
		}
	}
	if st.count() == 0 {
		delete(e.slides, ev.Key) // a fully-aged-out window leaks no state entry against the budget
	}
}

// --- snapshot / restore ---

type snapDelta struct {
	Rule   string    `json:"rule"`
	Series string    `json:"series"`
	Value  float64   `json:"value"`
	Time   time.Time `json:"time"`
	// Gate is additive and set for a Crossing series only.
	Gate *GatePoint `json:"gate,omitempty"`
}

type snapSlide struct {
	Rule   string      `json:"rule"`
	Series string      `json:"series"`
	Times  []time.Time `json:"times"`
	Values []float64   `json:"values"`
	Sum    float64     `json:"sum"`
}

// sortByRuleSeries orders a snapshot slice by (rule, series) so the serialized bytes are
// deterministic — every keyed-state snapshot in this package iterates a Go map, whose order
// is randomized, so a stable sort is what makes the round-trip reproducible across replays.
func sortByRuleSeries[T any](s []T, key func(i int) (string, string)) {
	sort.Slice(s, func(i, j int) bool {
		ri, si := key(i)
		rj, sj := key(j)
		if ri != rj {
			return ri < rj
		}
		return si < sj
	})
}

func (e *Engine) snapshotDeltas() []snapDelta {
	out := make([]snapDelta, 0, len(e.lastVal))
	for k, d := range e.lastVal {
		out = append(out, snapDelta{Rule: k.Rule, Series: k.Series, Value: d.value, Time: d.time, Gate: d.gate})
	}
	sortByRuleSeries(out, func(i int) (string, string) { return out[i].Rule, out[i].Series })
	return out
}

func (e *Engine) restoreDeltas(in []snapDelta) {
	for _, d := range in {
		e.lastVal[SeriesKey{Rule: d.Rule, Series: d.Series}] = deltaState{value: d.Value, time: d.Time, gate: d.Gate}
	}
}

func (e *Engine) snapshotSlides() []snapSlide {
	out := make([]snapSlide, 0, len(e.slides))
	for k, st := range e.slides {
		// The snapshot is the window as one ordered sequence — the second and last place
		// that needs the overlay folded in (see mergeLate). Restoring an unmerged pair as
		// one array would silently reorder the window.
		//
		// 🔴 IT MERGES THE LIVE STATE, AND THAT WRITE IS LOAD-BEARING. Folding into a copy
		// instead looks like the tidier thing — a snapshot has no business mutating what it
		// reads — and it would leave the live engine holding TWO runs where the restored one
		// holds ONE. evictRun subtracts per run, so the two would then evict in different
		// ORDERS, and float subtraction is not associative: the same window answers a sum
		// differing in the last ulp, which is enough to flip a threshold sitting exactly on
		// an AggSum or AggAvg. That is the divergence restoreSlides' own comment below
		// exists to prevent; it is prevented here, by snapshot == live.
		st.mergeLate()
		times := make([]time.Time, len(st.buf))
		values := make([]float64, len(st.buf))
		for i, s := range st.buf {
			times[i], values[i] = s.t, s.v
		}
		out = append(out, snapSlide{Rule: k.Rule, Series: k.Series, Times: times, Values: values, Sum: st.sum})
	}
	sortByRuleSeries(out, func(i int) (string, string) { return out[i].Rule, out[i].Series })
	return out
}

func (e *Engine) restoreSlides(in []snapSlide) {
	for _, s := range in {
		// Restore sum VERBATIM, not by re-summing the buffer: the live sum is an incremental
		// accumulation in arrival order (with subtract-on-evict residue), and float addition is
		// non-associative — re-deriving it in time order could differ in the last ulp and flip a
		// threshold sitting exactly on the aggregate, diverging the restored run from the clean one.
		// Deques deferred, not skipped. A restore hands over a whole buffer at once, so there is
		// no incremental splice to make and rebuilding is the only option — but it is O(len(buf))
		// per series across every restored series, and a sum/avg/count rule never reads a deque,
		// so the answer is to owe the work rather than to do it. dirty is the same flag insert
		// honours, and ensureDeques pays the debt on the first min/max read.
		st := &slidingState{sum: s.Sum, dirty: true, lean: true}
		for i := range s.Times {
			st.buf = append(st.buf, sample{t: s.Times[i], v: s.Values[i]})
		}
		e.slides[SeriesKey{Rule: s.Rule, Series: s.Series}] = st
	}
}

// holdLateResolve keeps the falling edge a LATE sample found from being emitted at once, and
// reports whether it did. Inside the lateness budget it is held; beyond it, refused.
//
// 🔑 A SAMPLE OLDER THAN THE RAISE IT WOULD CLEAR IS THE ONE CASE WHERE RESOLVING AT ONCE FLAPS. The
// raise came from a newer sample that arrived first; it has already left for REACT and the
// notifier, and nothing can recall it. Resolving now emits a zero-length Raised+Resolved pair at
// the newest instant, and on a device reporting faster than the lateness budget the very next
// reading usually breaches again — a second raise, a second page, a second command, for what an
// event-time walk reports as at most one episode. Measured on a 1 Hz device in reordered bursts, a
// quarter of series emitted such a pair; before the window was read at the newest instant none
// did, because this same resolve was refused as stale and the alarm stayed raised until the next
// reading.
//
// So the edge waits until every in-budget reading up to one lateness budget NEWER than the instant
// it was found at has arrived: until the frontier reaches that instant plus the budget. A device
// reporting at least that often is settled by its own next reading. Any
// evaluation of the series in that time settles it — one that satisfies keeps the alarm raised and
// cancels the wait (cancelLateResolve), one that does not resolves through the ordinary path — and
// a series that goes quiet is resolved when the frontier reaches it (fire), stamped at its
// newest instant. The level after a reordered burst is therefore still the event-time level, at
// most two lateness budgets of event time later (the frontier itself trails the newest time seen by
// one), and only a resolve the stale guard used to refuse is delayed.
//
// Refused, as the stale guard always did: a sample whose deadline the frontier has already reached,
// which is a sample beyond the budget (staleFallingEdge) — typically a redelivery of an old reading.
// It may well find the window empty, because the frontier's window has moved past everything the
// series holds, but that is the frontier's age, not news about the device: the device's own
// newest reading still supports the alarm, and a silent series stays raised until it reports again
// (the package silence note). Clearing it on the strength of a redelivered reading would be a
// false clear. An existing wait is never pushed back either: a burst of late samples is bounded by
// the first one's deadline.
//
// The wait is a timer in the wheel, so it is snapshotted, replayed and swept with every other timer.
// A binary that predates it fires the timer into no case at all, which is that binary's own
// behaviour: the alarm stays raised until the next reading.
func (e *Engine) holdLateResolve(ev Event, now time.Time) bool {
	if !e.staleFallingEdge(ev) {
		return false
	}
	if _, armed := e.wheel.live[ev.Key]; armed {
		return true
	}
	if deadline := now.Add(e.wm.lateness); deadline.After(e.wm.now) {
		e.wheel.schedule(ev.Key, deadline)
	}
	return true
}

// staleFallingEdge reports whether a falling edge this sample found would clear a raise made by a
// NEWER sample — the edge resolve's stale guard refused while edges were stamped at the sample's
// own time. The sliding kinds now stamp at the series' newest instant, which is never before the
// raise, so the guard no longer sees these; this is where they are told apart.
//
// For Repeating and Correlation it can only happen beyond the lateness budget: a sample inside it
// is newer than the frontier, so its window is cut at the newest instant exactly as the newest
// sample's own evaluation was, and with nothing newly evicted a late sample can only add to the
// count. A sliding aggregate is the kind where an in-budget late sample changes the value itself;
// it holds that edge (holdLateResolve).
func (e *Engine) staleFallingEdge(ev Event) bool {
	_, raised := e.raised[ev.Key]
	return raised && ev.Time.Before(e.raiseInput(ev.Key))
}

// cancelLateResolve drops a held falling edge (holdLateResolve) once an evaluation has settled
// it. SlidingAgg arms no other timer, so a live timer on its key is always this one; the lookup
// keeps the common path — no wait held — free of a generation bump.
func (e *Engine) cancelLateResolve(key SeriesKey) {
	if _, armed := e.wheel.live[key]; armed {
		e.wheel.cancel(key)
	}
}
