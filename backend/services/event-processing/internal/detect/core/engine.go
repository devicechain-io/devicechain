// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"math"
	"sort"
	"time"

	"github.com/devicechain-io/dc-microservice/presence"
)

// RuleKind is the temporal shape of a rule. Slice 0 proved the timer-driven shapes
// (Absence, Duration), the trivial one (Threshold), and the first windowed shapes
// (Repeating, Aggregate). Slice 2b completes the set — the keyed-running-state shapes
// (DeltaRate, SlidingAgg), the count/session windows, and distinct-count Correlation —
// all on the same watermark + snapshot spine so replay stays correct for every one.
type RuleKind int

const (
	// Threshold fires immediately on any event whose predicate matched. Level-triggered.
	Threshold RuleKind = iota
	// Absence fires when no event arrives for a series within Timeout of the last one.
	Absence
	// Duration fires when the predicate stays matched continuously for Hold.
	Duration
	// Repeating fires when >= Count matching events fall inside a sliding Window
	// (edge-triggered: once per crossing, re-armed after the count drops below Count).
	Repeating
	// Aggregate fires when an aggregate (Agg) of matching values over a tumbling Window
	// satisfies Op vs Threshold, evaluated when the window closes on the watermark.
	Aggregate
	// DeltaRate fires when the change between a series' consecutive matching samples
	// (Rate ⇒ divided by the elapsed seconds) satisfies Op vs Thresh. Level-triggered;
	// the first sample for a series only primes the state.
	DeltaRate
	// CountWindow fires when an aggregate (Agg) over every Count matching events satisfies
	// Op vs Thresh, then resets — a tumbling window measured in events, not time.
	CountWindow
	// Session fires when an aggregate over a session — a run of matching events whose
	// successive gaps stay under Gap — satisfies Op vs Thresh, evaluated when the session
	// closes on the watermark (an event exactly Gap after the last closes it and opens a new one).
	Session
	// SlidingAgg fires when an aggregate over the trailing sliding Window satisfies Op vs
	// Thresh, re-evaluated on each event (edge-triggered: once per crossing, re-armed on
	// falling back). Running min/max are O(1)-amortized via a monotonic deque.
	SlidingAgg
	// Correlation fires when the number of DISTINCT members (Event.Member) seen for an
	// anchor (the series key) within a sliding Window reaches Count — area/fleet correlation.
	Correlation
	// Connectivity raises a "device offline" alarm on an authoritative DISCONNECT and resolves
	// it on the next CONNECT (ADR-067 S3b). It is EDGE-driven, not value- or timer-driven: it
	// carries no metric and no timeout, and complements Absence (DEATH=instant/authoritative vs
	// Absence=data-silence timeout). Ordering is by the presence session epoch (Event.Presence),
	// via the SAME presence.Decide the device-state projection uses, so a same-state higher-session
	// echo advances the cursor but fires nothing, and a stale lower-session edge is dropped.
	Connectivity
	// Derive keeps the windows of calculated metrics with a time function and emits every reading
	// with their values (derive.go). It is not a detection: it has no level and no latch.
	Derive
)

// Rule is a compiled detection rule keyed by ID (tenant-token prefixed in the real
// service). Only the fields relevant to a kind are used.
type Rule struct {
	ID        string
	Kind      RuleKind
	Timeout   time.Duration // Absence
	Hold      time.Duration // Duration
	Gap       time.Duration // Session (max inter-event silence within a session)
	Window    time.Duration // Repeating + SlidingAgg (sliding) · Aggregate (tumbling) · Correlation
	Count     int           // Repeating / CountWindow: N · Correlation: distinct-member threshold
	Rate      bool          // DeltaRate: compare per-second rate instead of raw change
	MemberCap int           // Correlation: hard cap on distinct members retained per anchor (memory backstop)
	Agg       AggOp         // Aggregate / CountWindow / Session / SlidingAgg
	Op        CmpOp         // Aggregate / CountWindow / Session / SlidingAgg / DeltaRate
	Thresh    float64       // Aggregate / CountWindow / Session / SlidingAgg / DeltaRate
	Reads     string        // Derive: the time functions to answer (EncodeReads)
}

// Receipt is when the platform took delivery of a resolved message: Received is when the platform
// received the reading (the event's ProcessedTime, stamped once at ingest and carried unchanged
// through every redelivery), and Stored is when the message was stored on the resolved stream (its
// broker append time, which a redelivery stores afresh). Both are fixed properties of the stored
// message, so a replay, a restore and a preview read the same values the live run read. A zero
// field means the time is unknown. See Receipt.redelivered and applyThreshold.
type Receipt struct {
	Received time.Time
	Stored   time.Time
}

// received is the earlier known time of the Receipt, zero when neither is known.
func (r Receipt) received() time.Time {
	if r.Received.IsZero() || (!r.Stored.IsZero() && r.Stored.Before(r.Received)) {
		return r.Stored
	}
	return r.Received
}

// Event is one resolved measurement fed to the core. Match is the result of the rule's
// CEL predicate (set by the predicate layer in the real service; set directly in tests).
// For Absence, any event is a heartbeat and Match is ignored.
type Event struct {
	Unit  *SourceUnit `json:",omitempty"`
	Seq   uint64
	Key   SeriesKey
	Time  time.Time
	Value float64
	// HasValue reports whether Value is a real reading rather than a zero default: true when the
	// event was built from a designated value/gate metric, false for a metric-less shape (a raw-CEL
	// leaf with no single metric). It is what a gate-kind fire (Threshold/Repeating) propagates to
	// its detection so a metric-less rule carries no value instead of a fabricated 0. Value-consuming
	// kinds (DeltaRate, aggregates) fold Value regardless and stamp their own computed value.
	HasValue bool
	Match    bool
	// idx is the event's position in its message, set by the sharded engine so a detection can be
	// ordered among the message's others (ord.go). Unset, and unused, for the single engine. It
	// sits beside the booleans to share their word: a message makes one Event per rule.
	idx    int32
	Member string // Correlation: the distinct contributor (device token) under the anchor key; ignored otherwise
	// Presence is the authoritative connect/disconnect edge for a Connectivity rule (ADR-067
	// S3b), nil for every other kind. It is a TYPED carrier — SessionId is a UnixNano-scale
	// epoch that would lose precision through Event.Value (a float64), and the codebase already
	// sends presence session ids as strings over JSON for exactly this reason — so the engine
	// never routes it through Value/Match.
	Presence *PresenceEdge
	Derive   *DeriveSample `json:",omitempty"` // Derive: the readings of this instant; nil for every other kind
}

// SourceUnit is the physical source, with zero generation naming the original hardware.
type SourceUnit struct {
	DeviceID   uint64 `json:"deviceId"`
	Generation uint64 `json:"generation"`
}

func sharedUnit(a, b *SourceUnit) *SourceUnit {
	if a != nil && b != nil && *a == *b {
		return a
	}
	return nil
}

// PresenceEdge is the payload of a Connectivity Event: the transition's session epoch (the
// producer's monotone connect id, a host-observed epoch, not a raw bdSeq) and what it claims.
//
// Claim is an enum rather than the bool it replaced because a presence transition is no
// longer necessarily about connectivity: a DEMOTED claim releases the asserting source's
// custody of the device. Its zero value is invalid, so an edge built without setting it is
// refused by presence.Decide rather than folding as a death.
type PresenceEdge struct {
	Claim     presence.Claim
	SessionId uint64
	// ExpectedSessionId is the compare-and-set precondition carried by the resolved
	// event, zero for every ordinary transport advisory. DETECT must honour it for the
	// same reason it shares presence.Decide at all: if the projection re-files a device
	// onto a lower session and the engine does not, the two disagree about whether the
	// device is online, and a raised offline alarm sticks while the device publishes.
	//
	// 🔑 It is event INPUT, not cursor state, so it is deliberately absent from the
	// per-series presence.Prior the engine snapshots — the snapshot round-trip
	// (loadPresenceState/snapshotPresenceState) is unchanged by this field existing.
	ExpectedSessionId uint64
}

// EdgeKind discriminates the two edges of an alarm-bearing detection (ADR-057). A rule is
// LEVEL over time — a series is either in its satisfied (alarming) state or not — and the
// engine emits a signal only on the TRANSITIONS: a Raised on the rising edge (a series
// entering the satisfied state) and a Resolved on the falling edge (leaving it). The raise/
// resolve pair is what lets the alarm object downstream integrate per-rule edges into a
// cleared-when-the-condition-ceases lifecycle, replacing the retired level-triggered
// measurement evaluator's clear-on-unsatisfied semantics (ADR-041 → ADR-057).
//
// The zero value is EdgeRaised, so every legacy fire site is a raise by default and only the
// explicit resolve path stamps EdgeResolved. Edge is part of the detection's dedup identity (it is
// not zeroed by the identity projection), so a Raised and a Resolved that happen to share an At — a
// single kind never emits both for one event, but a gap-driven falling edge can coincide with a
// fresh rising edge at the same timestamp on ADJACENT events — never collapse into one another
// under a downstream at-least-once dedup. Note that (rule, series, kind, At, edge) still cannot
// distinguish two SEPARATE raise episodes at the identical timestamp (match/non-match/match all at
// one At); that residual same-At-same-edge collapse is a documented 6d-pre-2 concern — the alarm
// object's monotonic decision-time guard resolves it, and it requires multiple events at a byte-
// identical event time, which real per-device telemetry does not produce.
//
// The edges of one series are also NOT globally time-ordered: with the D2/D5 falling edge (6d-pre-2a),
// a bounded-late matching event can open a fresh window and stamp a Raised at an event time EARLIER
// than an already-emitted Resolved for the same key (resolve@12 then a late match@9 → raise@9). Both
// survive dedup (distinct At), but they reach the alarm object out of At order — so the 6d-pre-2 alarm
// integrator's per-contributor monotonic decision-time guard (not arrival order) is what must decide
// the final raised/cleared state; this is explicitly on the hook, not just the same-At case above.
type EdgeKind uint8

const (
	EdgeRaised   EdgeKind = iota // the series entered its satisfied (alarming) state
	EdgeResolved                 // the series left it (the condition ceased)
)

// Silence and the falling edge (ADR-057). A falling edge is observed differently per kind: the
// timer-driven kinds resolve off the watermark even with no further events — Absence resolves on
// the recovering heartbeat, Duration/Session on their run/gap breaking — but the EVENT-driven
// window kinds (Threshold non-match, DeltaRate, Repeating, SlidingAgg, Aggregate, CountWindow,
// Correlation) only re-evaluate when an event arrives, so a series that goes FULLY silent while
// raised stays raised until it reports again. This is intentional for v1: an idle watermark
// advance carries no reading to re-evaluate a level against, and a device that simply stops is the
// Absence rule's job to catch, not a threshold's. Operators pair a level rule with an Absence rule
// when "stopped reporting" must also clear (or escalate) the alarm.
//
// Non-matching gate-metric events and the falling edge (ADR-057 reviews D2/D5, 6d-pre-2a). A rule with
// a filtering `when` leaf (e.g. count of readings where mode==heating) receives NON-matching samples
// that carry its metric, and must resolve a raised alarm as the condition ceases rather than staying
// raised while the device actively reports non-matching values. Coverage per kind:
//   - Threshold / DeltaRate: resolve directly on a non-matching sample (apply / applyDeltaRate).
//   - Repeating / SlidingAgg / Correlation (sliding, time-eviction): advance eviction on EVERY delivered
//     event and record only the matching sample, so the falling edge is observed as qualifying samples
//     age out of the trailing window. Their RISING edge is match-only (a non-match never grows the
//     window), so a non-match can only age toward the falling edge.
//   - Aggregate (tumbling TIME window): a raised series opens an empty pane on a non-matching event so
//     an all-non-matching window still closes on the watermark and resolves (an empty pane never
//     satisfies, closePanes).
//   - CountWindow / Session: INHERENT residual — a window counted in matching events (no time axis) and
//     a session opened only by a matching event cannot observe a falling edge from pure non-matching
//     traffic. A raised alarm persists until the next completed window/session; operators pair with an
//     Absence rule (see each function's KNOWN RESIDUAL note).
// A match-every-leaf rule (the common case) is byte-identical to the pre-D2/D5 behavior — every event
// matches, so nothing is ever skipped and no falling edge is reachable from non-matching traffic. This
// is the NON-matching-traffic falling edge; the FULLY-silent case is the note directly above.

// Detection is an emitted signal. Its identity (RuleID, Series, Kind, At, Edge) is stable and
// deterministic, so at-least-once re-emission across a restart is dedup-collapsible
// downstream via an idempotency key (ADR-051 §8) — the property the replay test asserts.
type Detection struct {
	RuleID string
	Series string
	Kind   RuleKind
	// Edge is the transition this detection reports (ADR-057): Raised on the rising edge,
	// Resolved on the falling edge. Part of the dedup identity.
	Edge EdgeKind
	// At is the logical (event) time the detection is stamped at, and is part of its dedup
	// identity: the triggering event time for Threshold, DeltaRate, CountWindow, SlidingAgg,
	// and Correlation; the elapsed deadline for Absence, Duration, and Session; the window end
	// for Aggregate. A Resolved is stamped at the event/deadline time the falling edge was
	// observed.
	At time.Time
	// Value is the scalar the detection is ABOUT, when one is meaningful: the crossing sample for
	// Threshold/Repeating (the event's own gate-metric reading, via emitSample), the computed
	// delta/rate for DeltaRate, and the window/session aggregate for CountWindow/SlidingAgg/Aggregate/
	// Session. It is an informational payload the raise-alarm REACT action stamps on the alarm (so a
	// re-raise carries the real triggering value, not a zero), NOT part of the dedup identity above —
	// a downstream at-least-once collapse keys only on (RuleID, Series, Kind, At, Edge). HasValue
	// distinguishes "value is 0.0" from "no value": timer-driven silence fires (Absence, Duration),
	// Correlation, and a metric-less Threshold/Repeating leaf (a raw-CEL gate that reads no single
	// sample) all carry none (HasValue=false).
	// ord is set only while a sharded engine's shard holds the detection (ord.go).
	ord      emitOrd
	Value    float64
	HasValue bool
	Unit     *SourceUnit `json:",omitempty"`
	// Armed marks an absence with no known unit whose timer a reading armed (or may have), and
	// ArmedAt is when the platform received that reading, zero when that is not held. It dates the
	// absence for a command, in place of the firing time. NOT part of the dedup identity.
	Armed   bool      `json:",omitempty"`
	ArmedAt time.Time `json:",omitzero"`
	// Derive is what a Derive rule emits, nil for every other kind.
	Derive *DeriveResult `json:",omitempty"`
}

// Engine is the single-writer detection core for one partition. It is fed Events (and
// idle Advances) in order; the watermark (logical time) only moves forward, driven by
// event timestamps and idle wall-clock advance. All firing decisions are a function of
// the watermark and the snapshotted state — never wall-clock in the replay path.
type Engine struct {
	rules    map[string]Rule
	wheel    *timerWheel
	frontier int                            // FrontierVersion this engine's frontier is derived under (0: restored from a pre-clamp snapshot)
	wm       watermark                      // logical clock: bounded-out-of-order event-time frontier
	lastSeq  uint64                         // seq of the last event whose effect is in the state
	runs     map[SeriesKey]durState         // Duration: the open run or the kept break (duration.go)
	sliding  map[SeriesKey][]time.Time      // Repeating: trailing matching-event times
	panes    map[paneKey]*paneAgg           // Aggregate: open tumbling window panes
	closes   closeHeap                      // Aggregate: pending pane closes, ordered by end
	lastVal  map[SeriesKey]deltaState       // DeltaRate: last sample per series
	counts   map[SeriesKey]*countState      // CountWindow: event-count accumulator + decided frontier per series
	session  map[SeriesKey]*paneAgg         // Session: open session accumulator per series
	slides   map[SeriesKey]*slidingState    // SlidingAgg: trailing sliding-window state per series
	corr     map[SeriesKey]map[string]int64 // Correlation: anchor → member → last unix-nanos seen
	expected map[SeriesKey]expectedState    // Absence: dead-man arming for never-seen devices (ADR-051 slice 4c-2b)
	// absUnits is what the heartbeat holding each armed absence deadline left behind (heldBeat). A
	// series with no entry has no reading behind its timer (UndateAbsences covers older snapshots).
	absUnits map[SeriesKey]heldBeat
	// newest is the per-series newest event time, matching or not, for the kinds that read a
	// series as of its newest reading. For the trailing-window kinds (Repeating, SlidingAgg,
	// Correlation) it is the evaluation instant: a sample older than it is folded into the window
	// open AT it and any edge it causes is stamped there (window.go, trailingWindow). For a RAISED
	// Threshold series it is the cursor: a reading older than it is stale and changes nothing
	// (threshold.go); an unraised Threshold series holds none. It outlives any window — a
	// non-matching reading opens none yet still moves the instant — so it is kept while it can
	// still change an outcome: the series is raised, or (sliding kinds) its instant is inside its
	// window of the frontier. pruneNewest drops the
	// rest, and a snapshot omits any instant the restore re-derives (snapshotNewest).
	newest map[SeriesKey]time.Time
	// msgFloor is the frontier as it stood BEFORE the message being applied advanced it. An unraised
	// Threshold series refuses a match behind it (applyThreshold): measured against the frontier
	// after the advance, a batch's own envelope would make its older samples late, and a device that
	// sends ten one-second readings per message could not raise from the first five. Transient: set
	// at the top of every ProcessResolved/ProcessEvent and read only inside it, so it is not
	// snapshotted.
	msgFloor time.Time
	// msgRedelivered reports whether the message being applied may be a platform redelivery
	// (Receipt.redelivered): an unraised Threshold series refuses a match behind msgFloor only
	// then. Transient and per message, exactly like msgFloor, so it is not snapshotted either.
	msgRedelivered bool
	// msgReceived is when the platform received the message being applied: the earlier known time
	// of its Receipt, zero when there is none. Transient and per message, like msgFloor.
	msgReceived time.Time
	// pending holds the samples of the sample-pairing kinds (DeltaRate, CountWindow) the frontier
	// is not yet past, per series, in event-time order; pendHeap orders those runs by their
	// earliest sample so advance flushes them deterministically (reorder.go).
	pending  map[SeriesKey]*pendingRun
	pendHeap pendHeap
	// raised is the ADR-057 two-edge latch: a series currently in its satisfied (alarming) state,
	// mapped to the EVENT TIME of its rising edge. The time is what makes a falling edge reject a
	// STALE out-of-order event: a non-matching/dipping reading older than the raise cannot resolve
	// an alarm the latest reading still supports (review D3/F2). It is snapshotted, so the level and
	// its origin survive a restart.
	raised map[SeriesKey]time.Time
	// raiseInputs holds the decision instant of a raise that latch stamped past a same-instant
	// fall; the stale guards read it (raiseInput), never the bumped stamp. An unbumped raise has
	// no entry.
	raiseInputs map[SeriesKey]time.Time
	// fell is each series' last falling edge (emitted and decision instants), kept for a bounded
	// horizon so latch can stamp a same-instant fresh raise strictly after it.
	fell map[SeriesKey]fallMemo
	// lastFall is each series' last EMITTED falling-edge instant, kept with no horizon for as long
	// as the series has state at all: it is swept with the series (RemoveRule, RemoveMatching,
	// DropSeries, RemoveExpected) and nowhere else. It is the floor the alarm fold holds: the fold
	// ignores an edge strictly older than the resolve it stored and lets that resolve win an
	// equal-time raise, so a raise not strictly after lastFall can never make the alarm active.
	// latch refuses a raise strictly older than it and stamps one at its instant past it, so the
	// rule's latch and the alarm fold cannot disagree however long ago the fall was (fell expires;
	// this does not). Restore also reads it to find a released engine's latch that the fold never
	// applied (recoverLatches). It is deliberately not counted in LiveKeyCounts: it is one instant
	// per series that has ever cleared, and counting it would move every tenant's live-key budget.
	// FallFloorCounts reports it per rule beside that count instead.
	lastFall map[SeriesKey]time.Time
	// noSameInstantBump turns off latch's same-instant stamp, restoring the engine as it stood
	// before that fix. Production never sets it: it exists so the golden audit
	// (same_instant_golden_audit_test.go) can run the pre-fix engine beside the current one over
	// the same streams and classify every difference. It is not snapshotted.
	noSameInstantBump bool
	// noFallFloor turns off the lastFall floor in latch, restoring the engine as
	// it stood before it, for the fold-agreement audit (fold_floor_audit_test.go) exactly as
	// noSameInstantBump serves the same-instant audit. Production never sets it; not snapshotted.
	noFallFloor bool
	// presenceState is the Connectivity kind's per-series ordering cursor (ADR-067 S3b): the
	// last-applied presence transition (session epoch, time, connected). It is the engine-side
	// twin of the device-state projection's stored (SessionId, PresenceTime, Active), consulted
	// through the SAME presence.Decide so both order a StateChange identically. Snapshotted, so
	// a restart resumes the cursor; an absent entry (fresh series or an old snapshot) is treated
	// as the first transition — the fail-safe (never re-raise a stale offline alarm).
	presenceState map[SeriesKey]presence.Prior
	derive        map[SeriesKey]*deriveState // Derive: the windows of each series (derive.go)
	deriveSpecs   map[string]*deriveSpec     // Derive: Rule.Reads decoded, by rule id; a cache, not state
	out           []Detection
	trackOrd      bool    // record each detection's place in its operation (ord.go); on only for a shard
	cur           emitOrd // the step in progress
	// lateSamples counts samples the sliding kinds declined to fold in because they arrived
	// after their own trailing window had passed the frontier (foldsIn), and samples a Duration
	// rule refused as more than its hold behind the frontier or as a break older than a raise
	// already decided (applyDuration), and matching samples a sample-pairing kind refused as
	// behind the frontier (hold, reorder.go), and Threshold readings refused as older than a raised
	// series' newest or, on an unraised series, as a redelivered match behind the frontier (applyThreshold). It
	// is TELEMETRY, not
	// state: nothing reads it to decide anything, it is deliberately absent from the snapshot,
	// and a replay legitimately re-counts the samples it re-processes. It exists so a
	// store-and-forward fleet whose windowed rules quietly stop firing has something to look at.
	lateSamples uint64
}

// expectedState is the dead-man arming record for one rostered device under one Absence rule
// (ADR-051 slice 4c-2b): the resolved grace base the dead-man timer was armed from, plus a
// once-fired latch. It exists so a device that has NEVER reported still gets an absence timer
// — a heartbeat-armed timer (apply, Absence) only ever covers a device that reported at least
// once and then went silent, so a device that never reports at all would otherwise never fire
// absence, the exact case absence detection exists for.
//
// since doubles as the epoch marker, and it is FORWARD-ONLY — which is the WHOLE mechanism for
// firing a dead-man AT MOST ONCE PER EPOCH. Restart reconciliation (slice 4c-2b-2b) re-arms every
// still-expected series with its recomputed base, so a series whose dead-man already fired — its
// wheel timer consumed, its live deadline gone — is re-armed at the SAME base and would fire a
// second time. SetExpected refuses that: it returns early unless the incoming base STRICTLY
// advances. A strictly-later base is a different epoch (a re-publish or rollback, which
// device-management stamps with a fresh publishedAt precisely to grant a fresh grace window), and
// re-arms. So the same comparison delivers both properties — the once-across-restart guarantee at
// the same-or-earlier base, and an honest re-arm at a genuinely advanced one.
//
// 🔴 DO NOT READ THAT AS "the only thing standing between us and a duplicate fire". It is the only
// thing at the level of ENGINE STATE, and it is the one to preserve — but a duplicate fire would
// also be swallowed downstream by the raised latch in emit(), which returns early while the series
// is already raised. That redundancy is why this guard is currently UNTESTABLE: mutating the
// comparison to allow a same-base re-arm passes the whole module's suite, because the second fire
// produces no second detection. A test that means to pin THIS guard has to observe engine state
// (the wheel's live deadline, or the expected entry's base), not the emitted detections.
//
// This state carried a separate `done` latch for a while, describing the same guarantee. It was
// removed because no conditional ever read it: it was set at fire time, snapshotted and restored,
// and the forward-only comparison did all the work regardless. Do not reintroduce a second marker
// for this — the epoch IS the base.
type expectedState struct {
	since time.Time // grace base = max(device.expectedSince, rule.publishedAt); also the forward-only epoch marker
}

// NewEngine builds an empty engine. allowedLateness bounds how far event time is held
// back before it advances the watermark (0 for the deterministic timer tests).
func NewEngine(rules []Rule, allowedLateness time.Duration) *Engine {
	m := make(map[string]Rule, len(rules))
	for _, r := range rules {
		m[r.ID] = r
	}
	return &Engine{
		rules:         m,
		wheel:         newTimerWheel(),
		wm:            watermark{lateness: allowedLateness},
		frontier:      FrontierVersion,
		runs:          map[SeriesKey]durState{},
		sliding:       map[SeriesKey][]time.Time{},
		panes:         map[paneKey]*paneAgg{},
		lastVal:       map[SeriesKey]deltaState{},
		counts:        map[SeriesKey]*countState{},
		session:       map[SeriesKey]*paneAgg{},
		slides:        map[SeriesKey]*slidingState{},
		corr:          map[SeriesKey]map[string]int64{},
		expected:      map[SeriesKey]expectedState{},
		absUnits:      map[SeriesKey]heldBeat{},
		newest:        map[SeriesKey]time.Time{},
		pending:       map[SeriesKey]*pendingRun{},
		raised:        map[SeriesKey]time.Time{},
		raiseInputs:   map[SeriesKey]time.Time{},
		fell:          map[SeriesKey]fallMemo{},
		lastFall:      map[SeriesKey]time.Time{},
		presenceState: map[SeriesKey]presence.Prior{},
		derive:        map[SeriesKey]*deriveState{},
		deriveSpecs:   map[string]*deriveSpec{},
	}
}

// UpsertRule adds or replaces a rule in the engine's live rule set — the mutable
// counterpart to NewEngine's construction-time set (ADR-051 slice 4b-3), applied on the
// single-writer loop so it never races the fan-out. A rule id embeds its profile-version
// token ("{tenant}/{profileToken}@{version}/{ruleKey}"), so an upsert of an existing id
// normally installs an IDENTICAL rule: its live window/timer state is deliberately PRESERVED
// — a redelivered published-rule fact must not reset a running rule. A brand-new id starts
// with empty state, which is correct: the engine detects forward from activation.
//
// If, however, an existing id arrives with a DIFFERENT body — reachable when a profile token
// is deleted and reused so a new profile re-mints an old rule id with different semantics —
// preserving the old rule's keyed state would graft a Duration hold or a window accumulator
// onto a rule that means something else (false or missed detections). So a changed body first
// GCs the old rule's state (RemoveRule); the replacement then starts clean. Rule is all
// comparable fields, so struct inequality is the exact "did the semantics change" test.
//
// A rule the engine did not hold may still have restored state: restore keeps state by rule id
// whatever the rule set, and the processor binds the term's rules after it restores. Its inherited
// latches are recovered here, as restore recovers the latches of the rules it was given.
func (e *Engine) UpsertRule(r Rule) {
	existing, known := e.rules[r.ID]
	if known && existing != r {
		e.RemoveRule(r.ID) // reused id, different rule: drop the stale rule's keyed state
	}
	e.rules[r.ID] = r
	if !known {
		e.recoverLatches(func(id string) bool { return id == r.ID })
	}
}

// RemoveRule evicts a rule and garbage-collects ALL of its keyed state in place, so the
// engine keeps running every OTHER rule's live windows and timers untouched. A full
// NewEngine rebuild would be far simpler but would discard every rule's state — the
// exact corruption this exists to avoid. A rule's state is scattered across EVERY per-key
// structure swept in RemoveMatching below, plus the timer wheel, the pane close-heap, and
// the pending-detection buffer; each is swept for entries whose rule component equals id.
// Read the sweep for the set rather than a number written here — a count in prose is a
// hand-count that drifts the moment a structure is added, which is exactly what happened
// when the presence cursor landed. Removal is rare (a governance/teardown path,
// ADR-023/052 — the publish path only ever upserts, since versions are immutable and
// retained), so an O(live-state) linear sweep, with no reverse index to maintain on the
// hot path, is the right trade.
func (e *Engine) RemoveRule(id string) {
	e.RemoveMatching(func(rule string) bool { return rule == id })
}

// RemoveMatching is the general form of RemoveRule: it evicts every rule the predicate
// selects, along with all of that rule's keyed state, and reports how many entries it
// removed.
//
// It exists because a tenant erasure (ADR-077 slice 2c) has to remove state by a
// PREFIX of the rule id rather than by an exact id, and expressing that as "look up the
// tenant's rules, then call RemoveRule on each" would have been wrong in a way that is
// invisible from the outside: state can outlive the rule that created it. Restore
// reloads dead-man armings for rules the restored rule set no longer contains (see
// SetExpected), and a rule removed while its pane close was still pending leaves the
// close item behind by design. Sweeping the state structures directly is what reaches
// those; sweeping the rule map first would report a clean eviction over them.
//
// The predicate is given the RULE ID, not a parsed tenant, so this package needs no
// opinion about how tenancy is encoded in an id — that belongs to the runtime, which is
// where the id is minted. Every structure below is keyed (directly or through paneKey)
// on that same id, so one predicate covers all of them.
//
// The count is of ENTRIES removed, not of distinct series or rules: a key holding both a
// window and a timer contributes to both sweeps. It is used as evidence that this call
// found something — a purge pass that removes anything restarts the coordinator's settle
// window — so it is deliberately generous rather than deduplicated. Under-counting is the
// dangerous direction: it would let a purge that still had work to do look quiescent.
func (e *Engine) RemoveMatching(match func(ruleID string) bool) int {
	n := 0
	for id := range e.rules {
		if match(id) {
			delete(e.rules, id)
			delete(e.deriveSpecs, id)
			n++
		}
	}
	n += deleteSeriesKeysMatching(e.runs, match)
	n += deleteSeriesKeysMatching(e.sliding, match)
	n += deleteSeriesKeysMatching(e.lastVal, match)
	n += deleteSeriesKeysMatching(e.counts, match)
	n += deleteSeriesKeysMatching(e.session, match)
	n += deleteSeriesKeysMatching(e.slides, match)
	n += deleteSeriesKeysMatching(e.corr, match)
	n += deleteSeriesKeysMatching(e.expected, match)
	n += deleteSeriesKeysMatching(e.absUnits, match)
	n += deleteSeriesKeysMatching(e.newest, match)
	n += deleteSeriesKeysMatching(e.raised, match)
	n += deleteSeriesKeysMatching(e.raiseInputs, match)
	n += deleteSeriesKeysMatching(e.fell, match)
	n += deleteSeriesKeysMatching(e.lastFall, match)
	n += deleteSeriesKeysMatching(e.presenceState, match)
	n += deleteSeriesKeysMatching(e.pending, match)
	n += deleteSeriesKeysMatching(e.derive, match)
	e.pendHeap.purgeMatching(match) // the heap entry and the map entry are one run; counted once
	for pk := range e.panes {
		if match(pk.Rule) {
			delete(e.panes, pk)
			n++
		}
	}
	n += e.closes.purgeMatching(match)
	n += e.wheel.purgeMatching(match)
	// Drop any buffered detections for the removed rules: deliver-before-checkpoint drains
	// e.out each message, so these have not been handed off yet, and once the rule is gone
	// the publisher's registry Lookup would treat them as orphans. Dropping keeps removal
	// atomic with respect to what the next checkpoint delivers. In-place filter: writes
	// never outrun reads.
	if len(e.out) > 0 {
		kept := e.out[:0]
		for _, d := range e.out {
			if match(d.RuleID) {
				n++
				continue
			}
			kept = append(kept, d)
		}
		e.out = kept
	}
	return n
}

// deleteSeriesKeysMatching removes every entry of a SeriesKey-keyed state map whose rule
// component the predicate selects, returning how many it removed — the per-map primitive
// RemoveMatching's GC sweep is built from.
func deleteSeriesKeysMatching[V any](m map[SeriesKey]V, match func(string) bool) int {
	n := 0
	for k := range m {
		if match(k.Rule) {
			delete(m, k)
			n++
		}
	}
	return n
}

// Descope retains the bounded falling-edge memo but drops other keyed state for one exact (rule, series) and resolves a raised alarm — the
// ADR-062 S4 membership-flip. When a group-scoped rule's series (device) leaves the scoped
// group, the resolved event stops carrying the rule's group@v (ScopeMemberships), so the
// runtime feeds a descope here instead of a normal sample: any raised alarm resolves and every
// window/timer state for the series is torn down, so nothing fires spuriously for a series the
// rule no longer covers (a mid-hold Duration timer or an open Aggregate pane would otherwise
// fire off the watermark with no event to re-check scope). It is the per-exact-SeriesKey
// analogue of RemoveRule (which is per-rule, too coarse — other series of the rule keep running).
//
// Idempotent and cheap in the common case: most events are out of scope for any given scoped
// rule, and a series with no state and no latch is a no-op. Replay-safe and deterministic: the
// only input is the immutable event's ScopeMemberships plus snapshotted state.
//
// 🔴 Its falling edge is NOT stale-guarded the way resolve() is, and the difference is
// deliberate — see the argument at the resolve below. A descope always emits, clamped to the
// rising edge. Do not "restore" the guard here to match the value kinds: membership is
// monotone with stream sequence, so a bounded-late out-of-scope event is still the current
// word, and suppressing its resolve strands the alarm forever if the device never reports
// again.
//
// Runs on the single-writer loop. Returns whether it changed any state (so the caller can
// mark the checkpoint dirty).
func (e *Engine) Descope(ruleID, series string, at time.Time) bool {
	r, ok := e.rules[ruleID]
	if !ok {
		// The rule is gone (removed between fan-out and here): its state, if any, was GC'd by
		// RemoveRule. Nothing to resolve or drop.
		return false
	}
	key := SeriesKey{Rule: ruleID, Series: series}
	before := len(e.out)
	// Resolve a raised alarm. Unlike a value falling edge, a descope is NOT subject to the D3/F2
	// event-time stale guard: membership is stamped at RESOLUTION and is monotone with stream
	// sequence, so a bounded-late out-of-scope event is still the current word on membership (in
	// seq order) — suppressing its resolve would strand the alarm raised forever if the device
	// never reports again. So resolve at max(at, rising-edge): never before the raise (which
	// would be a nonsensical negative-duration alarm) but always emitted.
	e.resolveLatched(r, key, at)
	memo, keep := e.fell[key]
	floor, keepFloor := e.lastFall[key]
	dropped := e.dropSeriesKey(key, r.Kind)
	if keep {
		e.fell[key] = memo
	}
	if keepFloor {
		e.lastFall[key] = floor // the fold still holds the resolve: a re-scoped series must pass it
	}
	return dropped || len(e.out) > before
}

// DropSeries forgets one series' keyed state for every rule whose stale predicate selects it,
// WITHOUT emitting a Resolved: the raised latch, open runs, windows, cursors and timers all go. It
// is the teardown for a series whose device identity ended (the device was deleted, or deleted and
// recreated). The series name is the device token and tokens are reusable, so a recreated device is
// a NEW entity arriving under the old key; left in place, the old device's "already raised" latch
// makes the new one's first matching reading a non-edge and the alarm is never raised. No Resolved is
// owed: deleting the device already cascaded its alarm objects, so downstream holds nothing to
// resolve.
//
// stale is asked once per rule with that rule's id and the raise's input decision time (raised=false
// when it holds none), so the caller can tell state that PREDATES the device's current incarnation
// from state the current one wrote. Returns the number of entries dropped. Runs on the single-writer
// loop; the caller marks the checkpoint dirty when > 0.
func (e *Engine) DropSeries(series string, stale func(ruleID string, raisedAt time.Time, raised bool) bool) int {
	n := 0
	for id := range e.rules {
		n += e.dropSeriesOfRule(id, series, stale)
	}
	return n
}

// dropSeriesOfRule is DropSeries for one rule, so the sharded detector can reach a key's owner
// without walking every rule in every shard.
func (e *Engine) dropSeriesOfRule(id, series string, stale func(string, time.Time, bool) bool) int {
	r, ok := e.rules[id]
	if !ok {
		return 0
	}
	key := SeriesKey{Rule: id, Series: series}
	_, raised := e.raised[key]
	if !stale(id, e.raiseInput(key), raised) {
		return 0
	}
	n := dropOneKey(e.raised, key)
	if e.dropSeriesKey(key, r.Kind) {
		n++
	}
	return n
}

// SeriesKeys returns every distinct (rule, series) the engine holds keyed state for, across all of
// its state maps and the timer wheel. It is the enumeration the restore-time reconcile walks to find
// state belonging to a device that has since been deleted or recreated. Order is unspecified.
func (e *Engine) SeriesKeys() []SeriesKey {
	e.pruneFell()
	seen := make(map[SeriesKey]struct{})
	add := func(k SeriesKey) { seen[k] = struct{}{} }
	for k := range e.runs {
		add(k)
	}
	for k := range e.sliding {
		add(k)
	}
	for k := range e.lastVal {
		add(k)
	}
	for k := range e.counts {
		add(k)
	}
	for k := range e.session {
		add(k)
	}
	for k := range e.slides {
		add(k)
	}
	for k := range e.corr {
		add(k)
	}
	for k := range e.expected {
		add(k)
	}
	for k := range e.absUnits {
		add(k)
	}
	for k := range e.newest {
		add(k)
	}
	for k := range e.raised {
		add(k)
	}
	for k := range e.fell {
		add(k)
	}
	for k := range e.lastFall {
		add(k)
	}
	for k := range e.presenceState {
		add(k)
	}
	for k := range e.pending {
		add(k)
	}
	for k := range e.derive {
		add(k)
	}
	for k := range e.wheel.live {
		add(k)
	}
	for pk := range e.panes {
		add(SeriesKey{Rule: pk.Rule, Series: pk.Series})
	}
	out := make([]SeriesKey, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

// dropSeriesKey garbage-collects one exact SeriesKey across the per-series structures, reporting
// whether anything was removed. It deliberately does NOT touch the raised latch (Descope's
// resolve owns it) and does NOT drop buffered out-detections: a resolved event is wholly in- or
// out-of-scope for a given rule (memberships are per-event, not per-sample), so a descope never
// coincides with that same rule's freshly-buffered raise.
//
// It stays O(1) for the overwhelmingly common no-state descope (most events are out of scope for
// any given scoped rule): every SeriesKey map swept below is a direct-key delete (read the body
// for the set rather than trusting a count in prose — one written here went stale the moment the
// presence cursor was added); the pane map + close heap are swept ONLY for Aggregate (the sole
// kind that opens them), so every other kind skips the O(all-panes)/O(heap) walk; and the timer
// is cancelled (an O(log n) heap.Remove, plus a generation bump that keeps the snapshot's
// generation table what it always was) only when the key actually has a live timer.
func (e *Engine) dropSeriesKey(key SeriesKey, kind RuleKind) bool {
	n := 0
	n += dropOneKey(e.runs, key)
	n += dropOneKey(e.sliding, key)
	n += dropOneKey(e.lastVal, key)
	n += dropOneKey(e.counts, key)
	n += dropOneKey(e.session, key)
	n += dropOneKey(e.slides, key)
	n += dropOneKey(e.corr, key)
	n += dropOneKey(e.expected, key)
	n += dropOneKey(e.absUnits, key)
	n += dropOneKey(e.newest, key)
	n += dropOneKey(e.fell, key)
	n += dropOneKey(e.lastFall, key)
	n += dropOneKey(e.raiseInputs, key)
	n += dropOneKey(e.presenceState, key)
	n += dropOneKey(e.derive, key)
	if e.dropPendingRun(key) {
		n++
	}
	if kind == Aggregate {
		for pk := range e.panes {
			if pk.Rule == key.Rule && pk.Series == key.Series {
				n++
				delete(e.panes, pk)
			}
		}
		e.closes.purgeSeriesKey(key)
	}
	if _, hasTimer := e.wheel.live[key]; hasTimer {
		e.wheel.cancel(key)
		n++
	}
	return n > 0
}

// dropOneKey deletes one exact SeriesKey from a state map, returning 1 if it was present
// (else 0) — the per-key counterpart to deleteSeriesKeys, used by dropSeriesKey to report
// whether a descope actually removed state.
func dropOneKey[V any](m map[SeriesKey]V, key SeriesKey) int {
	if _, ok := m[key]; ok {
		delete(m, key)
		return 1
	}
	return 0
}

func countSeriesKeys[V any](counts map[string]int, m map[SeriesKey]V) {
	for k := range m {
		counts[k.Rule]++
	}
}

// LiveKeyCounts returns, per rule id, the number of live keyed-state ENTRIES the rule holds — its
// open windows, running timers, and accumulators. This is the rule's KEY CARDINALITY, which the
// per-tenant runtime state budget (ADR-023 amendment, ADR-051 slice 6c) is measured against; the
// caller rolls rule ids up to tenants via the id's tenant prefix.
//
// 🔴 It is NOT a measure of the rule's memory footprint, and must not be described as one. Most
// entries are O(1) — a timestamp, an accumulator, a latch — so for those kinds the two track each
// other. But three maps hold ONE RECORD PER RETAINED SAMPLE, and their entry count is flat in the
// data they hold: a Repeating or SlidingAgg rule with a 30-day window on one chatty series is a
// single entry here no matter how many samples that window retains, and correlation's members hang
// off one anchor entry. A budget watching only this number cannot see the long-window overrun that
// actually exhausts the heap. RetainedSampleCounts is the companion that measures that axis; the
// state budget consults BOTH, because they fail in different directions — many cheap keys, or few
// enormous ones.
//
// It counts ENTRIES (a memory proxy), NOT distinct series: a timer-bearing key is counted BOTH in
// its state map AND in the timer wheel's LIVE set, because each is a real, separately-allocated entry
// — a Duration key holds its run or kept break plus a wheel timer, and a Session key its accumulator
// plus a timer (two entries, ~two units of memory). A Duration kept break exists for every device
// that sent the rule's metric without meeting its condition within the last hold, so a fleet reporting
// normal values holds two entries per (device, duration rule) while it keeps reporting.
// Crucially, counting the wheel is what captures an ABSENCE rule armed by a device REPORTING: that heartbeat timer lives ONLY in the wheel (no state-map entry — see apply's
// Absence case), so a state-maps-only count would report 0 live keys for the common absence case and
// blind the budget to the flagship feature's memory. A Correlation series is counted as its anchor
// key PLUS its live distinct-member set (each member is a retained entry), so a correlation rule is
// not under-measured by up to MemberCap the way an anchor-only count would be.
//
// It counts the wheel's LIVE deadlines (wheel.live), not its gens ledger: gens retains one generation
// counter per (rule, series) that ever held a timer and is swept only on rule removal (the anti-gen-
// recycle invariant), so it is a separate, slowly-accumulating overhead under device churn — real but
// distinct from current live load, which is what a suppression budget should target; it is bounded
// per rule by distinct-series-ever-timed and reclaimed on RemoveRule. Computed on demand on the
// single-writer loop (no lock, no hot-path cost).
func (e *Engine) LiveKeyCounts() map[string]int {
	e.pruneFell()
	e.pruneNewest() // count the evaluation instants that still bear on an outcome, not every series ever seen
	counts := make(map[string]int)
	countSeriesKeys(counts, e.runs)
	countSeriesKeys(counts, e.sliding)
	countSeriesKeys(counts, e.lastVal)
	countSeriesKeys(counts, e.counts)
	countSeriesKeys(counts, e.session)
	countSeriesKeys(counts, e.slides)
	countSeriesKeys(counts, e.expected)
	countSeriesKeys(counts, e.absUnits)
	countSeriesKeys(counts, e.newest) // newest-reading instant: one per sliding-kind series active within its window of the frontier, or raised
	e.pruneDerive()
	countSeriesKeys(counts, e.derive)
	countSeriesKeys(counts, e.pending) // a sample-pairing kind's open reorder run (reorder.go)
	countSeriesKeys(counts, e.raiseInputs)
	countSeriesKeys(counts, e.fell)          // bounded falling-edge memo: one live entry per retained fall
	countSeriesKeys(counts, e.raised)        // ADR-057 two-edge latch: a raised series is a live entry
	countSeriesKeys(counts, e.presenceState) // Connectivity cursor: one permanent entry per (rule, device-ever-seen)
	countSeriesKeys(counts, e.wheel.live)    // heartbeat-armed absence timers live ONLY here
	// Correlation: the anchor key plus each retained distinct member (the real memory).
	for k, members := range e.corr {
		counts[k.Rule] += 1 + len(members)
	}
	for pk := range e.panes {
		counts[pk.Rule]++
	}
	return counts
}

// RetainedSampleCounts returns, per rule id, the number of PER-SAMPLE RECORDS the rule currently
// retains — the axis LiveKeyCounts is structurally blind to. Only these maps grow with the data
// rather than with the key set:
//
//   - sliding  (Repeating)   — one time.Time per matching event still inside the window
//   - slides   (SlidingAgg)  — slidingState.count(), one sample (time + value) per event in
//     the window. NOT len(buf): the window is buf AND the late overlay, and a store-and-forward
//     burst is precisely when the overlay is open and the number is being watched.
//   - corr     (Correlation) — one entry per retained distinct member under an anchor
//   - derive   (Derive) — one bucket per non-empty step of each window, a fixed most per series
//   - pending  (DeltaRate, CountWindow, Derive) — one sample per event the frontier is not yet past
//     (reorder.go). Bounded by the lateness budget rather than by a rule's window, so it is
//     small in steady state — and a batched upload is exactly when it is not.
//
// Every other MAP folds its events into a fixed-size accumulator or latch, so its retention is
// already fully described by its key count and adding it here would double-count the same memory
// under a second name.
//
// The timer wheel's pending-deadline heap holds one entry per armed key (a reset moves the entry),
// so it needs no gauge of its own for retention; PendingTimerCount reads it directly.
//
// One known under-count within what it does cover: a min/max sliding window keeps minDq/maxDq
// alongside buf (sum/avg/count windows build none), so over monotone data it holds up to ~3x the
// counted records. Those grow in the same class as buf, so the gauge still MOVES on the overrun —
// it is a constant factor, not a blind spot, and buf is the honest unit to count.
//
// This is what makes a long-window overrun visible: a 30-day window on one busy series is a single
// live key but hundreds of thousands of retained samples, so the number that should alarm is this
// one. It is the measurement counterpart to the publish-time rules.MaxRuleDuration ceiling —
// the ceiling bounds what a tenant can newly commit to, this reports what is committed now
// (including by rules published before a ceiling was lowered).
//
// Correlation is counted in BOTH maps deliberately, and it is not a bug: LiveKeyCounts counts a
// member as a live key because it is a separately-allocated entry, and this counts it as a retained
// record because it is per-datum. The two gauges answer different questions about the same bytes.
//
// Computed on demand on the single-writer loop (no lock, no hot-path cost), the same as
// LiveKeyCounts. Cost is O(number of series), not O(number of samples) — len() is O(1).
func (e *Engine) RetainedSampleCounts() map[string]int {
	counts := make(map[string]int)
	for k, times := range e.sliding {
		counts[k.Rule] += len(times)
	}
	for k, st := range e.slides {
		counts[k.Rule] += st.count()
	}
	for k, members := range e.corr {
		counts[k.Rule] += len(members)
	}
	for k, run := range e.pending {
		counts[k.Rule] += len(run.samples)
	}
	for k, st := range e.derive {
		for _, w := range st.windows {
			counts[k.Rule] += len(w)
		}
	}
	return counts
}

// PendingTimerCount returns the number of entries in the timer wheel's pending-deadline heap: one
// per key with an armed Absence, Session, Duration or held-resolve timer. It tracks armed keys, not
// events, because a deadline reset moves the key's entry instead of pushing another; before that
// change superseded entries lingered until their deadline and the heap grew with timeout x rate
// (an Absence rule at a 24h timeout on a device reporting every 10s carried ~8,640 per series).
// The number is still worth its own gauge: Absence arms a wheel entry per reporting device with no
// state-map entry beside it, and the rules.MaxRuleDuration ceiling bounds how long each stays.
//
// It is an AGGREGATE only — no per-rule or per-tenant breakdown; Len() is O(1).
func (e *Engine) PendingTimerCount() int { return e.wheel.pq.Len() }

// FallFloorCounts returns, per rule id, the number of retained last-fall instants
// (Engine.lastFall): one per series that has cleared and has not been swept since. They are kept
// with no horizon, and a descope keeps them, so a rule's count grows with the series it has ever
// cleared and falls only when the series or the rule is removed.
//
// It is a separate map from LiveKeyCounts on purpose. A floor is retained keyed state the tenant
// is holding, so the state-budget report attributes it to the tenant; but it is not SHEDDABLE
// state: the alarm fold still holds the resolve it mirrors, and a floor dropped to fit a budget
// would let a raise the fold ignores latch the rule over a cleared alarm. Keeping the two counts
// apart lets the report say how much of a tenant's keyed state is floors, and keeps anything that
// later acts on the live-key count from ever reaching one. This method only reads.
func (e *Engine) FallFloorCounts() map[string]int {
	counts := make(map[string]int)
	countSeriesKeys(counts, e.lastFall)
	return counts
}

// SetExpected arms (or refreshes) the dead-man absence timer for a series the runtime resolved
// from the roster + active-version read-models — the (Absence rule, device) pair a rostered
// device that has never reported should still be watched on (ADR-051 slice 4c-2b). It is driven
// off device/rule facts and restart reconciliation on the single-writer loop, NOT the resolved-
// event stream, so it is made durable through the snapshot rather than replayed. since is the
// already-resolved grace base (max(device.expectedSince, rule.publishedAt), F1-clamped by the
// caller in slice 4c-2b-2b); the deadline is since+Timeout, exactly symmetric with a heartbeat's
// ev.Time+Timeout in apply.
//
// It is a no-op unless key.Rule is a KNOWN Absence rule — only absence has a dead-man, and
// guarding on the live rule keeps a stale/misrouted key from fabricating an entry with no timeout
// to arm against.
//
// It is FORWARD-ONLY on the grace base, which is both the armed deadline's origin and the epoch
// marker. A base that does not STRICTLY advance is either a restart-reconciliation duplicate of
// the current epoch or a stale/earlier arming: the recorded base and the forward-only wheel
// deadline are left untouched. When the current epoch already fired, that same guard IS the
// once-semantics — a reconcile must not re-arm and re-fire a dead-man at the elapsed base, and the
// base is what tells it so (the fire consumed the wheel timer but left `since` where it was). A
// STRICTLY-later base is a NEW epoch (a re-publish/rollback fresh grace window): it re-arms
// forward (scheduleForward, so a device that later reports still supersedes it with a
// heartbeat's later deadline and neither ever shrinks a live deadline).
func (e *Engine) SetExpected(key SeriesKey, since time.Time) {
	r, ok := e.rules[key.Rule]
	if !ok || r.Kind != Absence {
		return
	}
	if st, armed := e.expected[key]; armed && !since.After(st.since) {
		return // same-or-earlier base: reconcile duplicate / stale arming — and the once-per-epoch guard
	}
	e.expected[key] = expectedState{since: since}
	e.wheel.scheduleForward(key, since.Add(r.Timeout))
}

// RemoveExpected disarms a series' dead-man entirely — dropping its expected entry AND cancelling
// its absence timer in the wheel — when the device leaves the rule's scope (deleted, or re-typed
// off the profile; ADR-051 slice 4c-2b). Cancelling the wheel timer (not merely the entry) also
// silences a heartbeat-armed absence timer for a now-departed device, so a deleted device cannot
// fire one last false absence. A key with neither an entry nor a live timer is a clean no-op.
func (e *Engine) RemoveExpected(key SeriesKey) {
	delete(e.expected, key)
	delete(e.absUnits, key)
	e.wheel.cancel(key)
	// A device leaving an absence rule's scope ends any absence currently raised for it: resolve so
	// the latch clears (review H1/D6). Clearing is what matters for correctness — otherwise a reused/
	// re-created token under the same rule id inherits the dead incarnation's latch and its dead-man
	// raise is suppressed forever. A resolve (rather than a bare delete) also hands 6d-pre-2's alarm
	// object the clear; it is stamped at the watermark, since a control-plane departure has no event
	// time. If the rule is gone (a stale expected entry restored for a removed rule), clear directly.
	if r, ok := e.rules[key.Rule]; ok {
		e.resolve(r, key, e.wm.now)
	} else {
		delete(e.raised, key)
		delete(e.raiseInputs, key)
	}
	delete(e.fell, key)
	delete(e.lastFall, key)
}

// ExpectedKeys returns every series currently dead-man-armed (fired or not), so the runtime's
// restart reconciliation (slice 4c-2b-2b) can diff the engine's armed set against the roster +
// active-version read-models and RemoveExpected the entries whose membership is gone (a device
// deleted, or a profile version superseded, while the process was down) — INCLUDING an entry for
// a rule the restored rule set no longer holds (Restore reloads expected unconditionally), which
// the reconciliation must treat as membership-gone or it persists in every future snapshot. It
// returns a point-in-time copy of the keys, so mutating the engine while iterating it is safe.
// The armed set is bounded by (absence rules × rostered devices) — a key-cardinality class (not event
// volume) that LiveKeyCounts measures against the ADR-023 state budget (the expected map is counted).
// The wheel's gens ledger is a related but separate per-ever-timed-series overhead that LiveKeyCounts
// does NOT count (see its note). Order is unspecified.
func (e *Engine) ExpectedKeys() []SeriesKey {
	keys := make([]SeriesKey, 0, len(e.expected))
	for k := range e.expected {
		keys = append(keys, k)
	}
	return keys
}

// HeartbeatAbsenceKeys returns every series that holds a LIVE absence timer armed by its own
// heartbeat (apply, Absence) but has NO dead-man expected entry — precisely the timers the dead-man
// reconcile's ExpectedKeys sweep is blind to (ExpectedKeys enumerates only SetExpected entries, not
// the wheel). The restart reconcile uses it to cancel a departed/superseded device's lingering
// heartbeat absence timer, which would otherwise fire one false absence off the watermark. A key
// present in BOTH the wheel and e.expected is already covered by the dead-man sweep, so it is
// excluded here. The wheel's live map holds one deadline per key, so this reads current arming
// directly. Bounded by (absence rules × reporting devices) — the same state-budget class as the
// wheel; order unspecified; returns a point-in-time copy safe to mutate the engine while iterating.
func (e *Engine) HeartbeatAbsenceKeys() []SeriesKey {
	var keys []SeriesKey
	for k := range e.wheel.live {
		if _, dead := e.expected[k]; dead {
			continue // a dead-man entry: the ExpectedKeys sweep owns it
		}
		if r, ok := e.rules[k.Rule]; ok && r.Kind == Absence {
			keys = append(keys, k)
		}
	}
	return keys
}

// HasPendingWork reports whether any timer, pane close or held sample is waiting on the frontier
// — i.e. whether a wall-clock advance could fire ANYTHING. A Duration kept break holds an expiry
// timer, so an instance with a duration rule and any device reporting its metric has pending work
// while that device keeps reporting, and idle advances then move (and checkpoint) the frontier.
// Every frontier-triggered firing goes through the timer wheel (Absence/Duration/Session), the
// pane close-heap (Aggregate) or the reorder heap (DeltaRate/CountWindow, whose samples are
// applied only once the frontier is past them — reorder.go); the other kinds are event-triggered
// and never fire on a bare advance. So when this is false, an idle advance would only move the
// watermark with nothing to fire — and with no timer/window state, a later event re-derives the
// frontier itself, so leaving it at rest is replay-safe. Idle-advance consults this to stay quiet
// on an engine with no pending work instead of checkpointing a bare watermark move every interval
// forever (ADR-051 slice 4c). A held sample drains within one lateness budget of idle advance,
// after which the engine is quiet again.
func (e *Engine) HasPendingWork() bool {
	return e.wheel.hasTimers() || e.closes.Len() > 0 || e.pendHeap.Len() > 0
}

// Drain returns and clears the detections emitted since the last Drain.
func (e *Engine) Drain() []Detection {
	out := e.out
	e.out = nil
	for i := range out {
		out[i].ord = emitOrd{} // the place is the sharded engine's business, not the caller's
	}
	return out
}

// DrainLateSamples returns and clears the count of samples the sliding kinds (foldsIn) and
// Duration (applyDuration) declined as late. Drain-and-reset like Drain, so the caller adds
// whatever it gets to a counter without tracking a delta. It is off the correctness path
// entirely: no decision reads it and it is not snapshotted, so calling it, or never calling it, changes nothing the engine does.
func (e *Engine) DrainLateSamples() uint64 {
	n := e.lateSamples
	e.lateSamples = 0
	return n
}

// LastSeq is the highest event sequence whose effect is captured in the state. The
// runtime acks JetStream up to LastSeq only AFTER a snapshot commits — so a restart
// replays from LastSeq+1 and re-derives identical firings.
func (e *Engine) LastSeq() uint64 { return e.lastSeq }

// Watermark is the engine's current logical time. The runtime denormalizes it onto
// the checkpoint row so the operations surface can measure watermark lag (event
// time vs wall clock) without deserializing the snapshot payload.
func (e *Engine) Watermark() time.Time { return e.wm.now }

// RestoredFrontier is the FrontierVersion the engine's frontier is currently derived under: the
// current version for an engine built fresh, 0 for one restored from a snapshot written before the
// clamp existed. Below FrontierVersion the watermark may be ahead of the append-time bound; the
// engine moves to FrontierVersion by itself the first time a clamped message carries the frontier
// past the restored value, after which every instant in it is bounded by a broker append time.
func (e *Engine) RestoredFrontier() int { return e.frontier }

// ProcessEvent applies one event: advance the watermark, fire any timers the advance
// made due (as of the pre-event state), then apply the event's effect.
func (e *Engine) ProcessEvent(ev Event) {
	if ev.Seq <= e.lastSeq {
		return // already applied (idempotent re-feed guard)
	}
	e.msgFloor = e.wm.now
	e.msgRedelivered = Receipt{}.redelivered() // a bare event carries no receipt
	e.msgReceived = time.Time{}
	e.advance(ev.Time)
	e.apply(ev)
	e.lastSeq = ev.Seq
}

// Skip records seq as handled for a message that carries no state: a poison message the
// runtime cannot decode or attribute, which no redelivery or replay can make processable.
// It advances LastSeq to seq — and nothing else: no watermark move, no timer, no pane — so
// LastSeq stays the single definition of "done" (every sequence at or below it is either
// applied or was unprocessable) and a snapshot taken afterwards records it. Replay sees the
// same poison at the same sequence and calls Skip again, so the snapshot is deterministic.
//
// It is monotonic like ProcessResolved: seq at or below LastSeq is a no-op, and a message
// with a LOWER sequence that arrives afterwards (a redelivery) is dropped by the same guard.
// It reports whether LastSeq moved. A zero seq is refused (false): it is the
// "unreadable metadata" sentinel, never a position.
func (e *Engine) Skip(seq uint64) bool {
	if seq == 0 || seq <= e.lastSeq {
		return false
	}
	e.lastSeq = seq
	return true
}

// ProcessResolved applies one resolved MESSAGE that fans out to zero or more per-rule
// events. The runtime evaluates each applicable rule's leaf predicate for every SAMPLE the
// message carries and builds one core Event per (sample, rule) — all sharing the message's
// stream sequence, each stamped at its own sample's instant; it hands the batch here. The
// engine advances the watermark exactly ONCE, using the MESSAGE's time (t), because the
// timers and pane-closes an advance fires must be evaluated against the pre-message
// frontier a single time rather than once per rule or per sample — then applies each event,
// then records the message sequence.
//
// 🔴 A BATCH'S OLDER SAMPLES CAN BE DROPPED AS LATE, AND THAT IS THE BOUNDED-LATENESS
// CONTRACT RATHER THAN AN OVERSIGHT. Since samples carry their own instants, a
// store-and-forward device uploading half an hour of buffered readings presents events well
// behind the frontier, and a window whose pane has already closed refuses them
// (applyAggregate), and a duration rule refuses a matching sample more than its hold behind
// the frontier (applyDuration). Reordering this to apply-before-advance would not change that:
// the watermark is engine-wide, so any live device has already carried it past a quiet device's
// buffered samples. The honest statement is that windowed rules see what arrived inside
// their lateness budget; the stored history keeps everything either way.
//
// The single per-MESSAGE sequence, not the per-rule event, is the idempotency and
// checkpoint unit: a redelivered or replayed message at or below the recorded sequence is
// dropped whole (so N same-seq rule events cannot each trip — or worse, partially trip —
// the guard), and replay from lastSeq+1 re-derives the identical fan-out. evs may be empty
// (a message that matches no rule, or carries no metric any rule gates on): the watermark
// and sequence still advance so the checkpoint position tracks the live stream.
//
// ProcessResolved is ProcessReceived with an unknown Receipt, which an unraised Threshold series
// treats as a possible redelivery. The live loop and the replay preview call ProcessReceived.
func (e *Engine) ProcessResolved(seq uint64, t time.Time, evs []Event) {
	e.ProcessReceived(seq, t, Receipt{}, evs)
}

// ProcessReceived is ProcessResolved for a message whose Receipt is known. The receipt is read
// only by an unraised Threshold series (applyThreshold), to tell a reading that reached the stream
// promptly from a possible redelivery.
func (e *Engine) ProcessReceived(seq uint64, t time.Time, r Receipt, evs []Event) {
	if seq <= e.lastSeq {
		return // already applied (idempotent re-feed guard, at the message level)
	}
	e.msgFloor = e.wm.now
	e.msgRedelivered = r.redelivered()
	e.msgReceived = r.received()
	e.advanceClamped(t, r)
	for i := range evs {
		e.apply(evs[i])
	}
	e.lastSeq = seq
}

// ProcessReceivedMember applies ONE MEMBER of an event-envelope message: a message that
// carries k events under a single stream sequence. It is ProcessReceived for the second and
// later events of one sequence: the member advances the watermark to its own time, fires what
// that makes due, applies its events and records the sequence, exactly the step a message of
// its own would be, so k members applied in order are, to the engine, the same input as k
// legacy messages in that order (only the recorded sequence differs, and it is the
// envelope's for all of them).
//
// 🔴 THE ENVELOPE'S IDEMPOTENCY GUARD IS THE CALLER'S, AND IT RUNS BEFORE THE FIRST MEMBER.
// The guard here is strict (seq < LastSeq): the first member of an envelope records seq, and
// the members after it must still pass. A caller therefore checks `seq <= LastSeq()` ONCE,
// before applying any member, and drops the whole envelope when it holds (a redelivery or
// a replay of an envelope already applied); only a caller that has done so may call this.
// Nothing checkpoints between two members (the loop is synchronous), so a snapshot never
// records a half-applied envelope.
func (e *Engine) ProcessReceivedMember(seq uint64, t time.Time, r Receipt, evs []Event) {
	if seq < e.lastSeq {
		return
	}
	e.msgFloor = e.wm.now
	e.msgRedelivered = r.redelivered()
	e.msgReceived = r.received()
	e.advanceClamped(t, r)
	for i := range evs {
		e.apply(evs[i])
	}
	e.lastSeq = seq
}

// Advance moves logical time forward to wall time w without an event — the live
// idle-advance path that lets absence/duration fire when the stream is quiet. It carries
// no sequence (it is derived from the clock, not the log), so it is re-generated
// post-restart rather than replayed. It reports whether it changed any serializable state
// (the watermark moved, a timer fired, or a pane closed — INCLUDING a timer/pane that
// consumed state without emitting), so the caller can persist a wall-clock advance whose
// effect must survive a restart to keep replay identical (ADR-051 slice 4c).
func (e *Engine) Advance(w time.Time) bool { return e.advance(w) }

// FrontierVersion identifies how the watermark in a snapshot was derived. Version 1 clamps each
// message's contribution to the frontier to its broker append time (frontierInstant); a snapshot
// without the field (version 0) was written by an engine that did not, so its frontier may sit up
// to the resolver's future-skew bound ahead of where a clamped engine would have put it. The
// engine restores either, and the frontier only ever moves forward, so a version 0 frontier
// corrects itself once real time catches up; the version is carried so the runtime can say so.
const FrontierVersion = 1

// frontierInstant is the instant a message contributes to the shared frontier: its event time,
// but never more than lateness past the moment the broker stored it. The frontier is shared by
// every tenant and only moves forward, so a single device whose clock runs ahead (the resolver
// admits up to minutes of skew) would otherwise carry it past every other tenant's deadlines,
// firing their absence timers early and refusing their windowed samples as late. With the clamp
// the frontier is at most the broker append time (t - lateness <= stored), which a device cannot
// choose.
//
// The clamp bounds only the frontier's contribution. The event keeps its own time, so a fast
// device's samples are still windowed and ordered at the instants it reported.
//
// A zero Stored (an unknown receipt: the bare ProcessResolved/ProcessEvent entry points) is not
// clamped; the live loop and the replay preview always carry the append time. The append time is
// part of the log, so replay derives the same frontier sequence as the live run.
func (e *Engine) frontierInstant(t time.Time, r Receipt) time.Time {
	if r.Stored.IsZero() {
		return t
	}
	if limit := r.Stored.Add(e.wm.lateness); t.After(limit) {
		return limit
	}
	return t
}

// advanceClamped folds a message's clamped instant into the frontier. A frontier restored from a
// pre-clamp snapshot (frontier 0) may sit ahead of real time; the first time a clamped message
// moves it forward, the new value is bounded by an append time, so it is derived under the
// current version and the snapshot says so.
func (e *Engine) advanceClamped(t time.Time, r Receipt) {
	before := e.wm.now
	e.advance(e.frontierInstant(t, r))
	if e.frontier < FrontierVersion && !r.Stored.IsZero() && e.wm.now.After(before) {
		e.frontier = FrontierVersion
	}
}

// advance folds a timestamp into the watermark, fires every timer the new frontier made
// due, closes every pane it made due, and applies every held sample it is now past,
// reporting whether any of those mutated state. The flush runs only when the frontier moved —
// finality is a function of the frontier alone, so an unmoved frontier can have made nothing
// final — which is also what lets `moved` stand for it in the return value.
func (e *Engine) advance(t time.Time) bool {
	moved := e.wm.observe(t)
	due := e.wheel.popDue(e.wm.now)
	for _, ft := range due {
		e.step(ordTimer, ft.deadline, ft.key.Rule, ft.key.Series, 0)
		e.fire(ft.key, ft.deadline)
	}
	closed := e.closePanes(e.wm.now)
	if moved {
		e.flushPending()
	}
	return moved || len(due) > 0 || closed
}

func (e *Engine) apply(ev Event) {
	e.pruneFellKey(ev.Key)
	e.step(ordEvent, time.Time{}, "", "", ev.idx)
	r, ok := e.rules[ev.Key.Rule]
	if !ok {
		return
	}
	// A non-finite measurement must never reach serializable aggregate state: a single NaN in
	// a running sum makes every subsequent Snapshot() fail (encoding/json rejects NaN/±Inf),
	// which silently halts checkpointing while the engine keeps running — the replay span then
	// grows without bound. Value-blind kinds (Threshold/Absence) still process the heartbeat.
	switch r.Kind {
	case Aggregate, DeltaRate, CountWindow, Session, SlidingAgg:
		if math.IsNaN(ev.Value) || math.IsInf(ev.Value, 0) {
			return
		}
	}
	switch r.Kind {
	case Threshold:
		e.applyThreshold(ev, r) // the level of the series' newest reading (threshold.go)
	case Absence:
		// Any event is a heartbeat: it both (re)arms the dead-man timer — only ever FORWARD, so a
		// late out-of-order heartbeat cannot shrink a deadline a newer one already set — AND, if an
		// absence for this series is currently raised, IS the recovery that resolves it. The
		// heartbeat is the natural falling edge for absence (ADR-057): the device reporting again is
		// precisely the condition ceasing.
		e.resolve(r, ev.Key, ev.Time)
		e.armAbsence(ev, ev.Time.Add(r.Timeout))
	case Duration:
		e.applyDuration(ev, r)
	case Repeating:
		e.applyRepeating(ev, r)
	case Aggregate:
		e.applyAggregate(ev, r)
	case DeltaRate:
		e.applyDeltaRate(ev, r)
	case CountWindow:
		e.applyCountWindow(ev, r)
	case Session:
		e.applySession(ev, r)
	case SlidingAgg:
		e.applySlidingAgg(ev, r)
	case Correlation:
		e.applyCorrelation(ev, r)
	case Connectivity:
		e.applyConnectivity(ev, r)
	case Derive:
		e.applyDerive(ev)
	}
}

// applyConnectivity folds an authoritative presence edge into a "device offline" alarm
// (ADR-067 S3b). It advances the per-series ordering cursor on any in-order edge but only
// raises/resolves on a true state FLIP — so a same-state higher-session echo (the L3b
// shadow-expiry DISCONNECT over an already-offline device) advances the cursor and fires
// nothing, and a stale lower-session edge is dropped. A DISCONNECT flip raises (offline); a
// CONNECT flip resolves. It uses the SAME presence.Decide the projection uses, so the two
// consumers never disagree on ordering.
func (e *Engine) applyConnectivity(ev Event, r Rule) {
	if ev.Presence == nil {
		return // not a presence edge (defensive: only the fan-out builds these for Connectivity)
	}
	prior := e.presenceState[ev.Key]
	if !prior.HasTime {
		// No authoritative edge seen yet for this series: assume the device is ONLINE, so a first
		// DISCONNECT raises (a device online at rule activation that then dies must alarm) while a
		// first CONNECT is a no-op. This matches the projection, whose data-inferred rows are
		// Active=true. EXCEPT when an offline alarm is already latched for this series but the cursor
		// is gone (a snapshot version-skew: rolled back to a pre-S3b binary that dropped the presence
		// field, then forward — the latch round-trips, the cursor does not): assume OFFLINE so the
		// next CONNECT is a flip that resolves the stranded alarm, not a non-flip that leaves it raised.
		_, raised := e.raised[ev.Key]
		prior.Connected = !raised
	}
	if !prior.HasTime && ev.Presence.Claim == presence.ClaimDemoted {
		// A custody release for a series with NO ordering cursor. presence.Decide refuses
		// it, and rightly so for the PROJECTION, where the absence of a stamp means the row
		// was never asserted and a demotion is a no-op. It is not right HERE, because
		// DETECT's cursor and its alarm latch are carried by different mechanisms and can
		// come apart — which is the exact skew the fallback directly above exists for, and
		// which that fallback repairs for a CONNECT while leaving a demotion refused.
		//
		// In that state the alarm is IMMORTAL: it is resolved by a CONNECT, and the source
		// that would send one has just released custody. So resolve it on the release's own
		// terms and leave the cursor unset — the release says nothing about connectivity, so
		// inventing a cursor from it would be worse than having none, and assume-online is
		// the right footing for whatever speaks for the device next.
		//
		// With nothing latched this is a no-op, which is the ordinary case it also covers: a
		// demotion for a series DETECT has simply never seen.
		e.resolveLatched(r, ev.Key, ev.Time)
		return
	}
	d := presence.Decide(prior, presence.Incoming{
		SessionId:         ev.Presence.SessionId,
		ExpectedSessionId: ev.Presence.ExpectedSessionId,
		OccurredAt:        ev.Time,
		Claim:             ev.Presence.Claim,
	})
	if !d.Ordered {
		return // stale / out-of-order edge: neither the cursor nor the alarm moves
	}
	if d.Demoted {
		// The source is releasing custody: it is not saying the device died, it is saying it
		// will no longer say anything. Any offline alarm latched for this series was raised on
		// an assertion nobody is making any more, and NOTHING will ever resolve it — the
		// resolve comes from a CONNECT, and a released source sends none. So resolve it here,
		// stamped at resolution like a descope, which is the edge a demotion actually is.
		//
		// The cursor ADVANCES while Connected is carried forward unchanged, mirroring the
		// projection exactly: the released session stays named so a late echo from it is still
		// refused, and no connectivity edge is invented from an administrative one. Deriving
		// Connected from the claim here — as the line below does for a real edge — would record
		// the device as DOWN and hand the next CONNECT a spurious flip.
		e.resolveLatched(r, ev.Key, ev.Time)
		e.presenceState[ev.Key] = presence.Prior{
			SessionId: prior.SessionId,
			Time:      ev.Time,
			HasTime:   true,
			Connected: prior.Connected,
		}
		return
	}
	e.presenceState[ev.Key] = presence.Prior{
		SessionId: ev.Presence.SessionId,
		Time:      ev.Time,
		HasTime:   true,
		Connected: ev.Presence.Claim == presence.ClaimConnected,
	}
	if !d.Flipped {
		return // same-state higher-session non-event: cursor advanced, no edge
	}
	if ev.Presence.Claim == presence.ClaimConnected {
		// Back online → resolve the offline alarm, stamped at resolution (see resolveLatched).
		e.resolveLatched(r, ev.Key, ev.Time)
	} else {
		// Went offline → raise the offline alarm (idempotent via the latch: a re-raise is a no-op).
		e.emitDetection(r, ev.Key, ev.Time, 0, false, ev.Unit)
	}
}

// heldBeat is the heartbeat holding one series' absence deadline: its unit, or, when it carried
// none, when the platform received it. Neither means a reading armed it at an unknown time.
type heldBeat struct {
	Unit     *SourceUnit
	Received time.Time
}

// armAbsence moves a series' absence timer forward and keeps the holder with the deadline: the
// heartbeat that holds the latest deadline names the unit, and one with no unit clears it, so a
// unit cannot outlive the reading that carried it. A late heartbeat changes neither.
func (e *Engine) armAbsence(ev Event, deadline time.Time) {
	if held, armed := e.wheel.live[ev.Key]; !armed || !deadline.Before(held.deadline) {
		if ev.Unit != nil {
			unit := *ev.Unit
			e.absUnits[ev.Key] = heldBeat{Unit: &unit}
		} else if !e.msgReceived.IsZero() {
			e.absUnits[ev.Key] = heldBeat{Received: e.msgReceived}
		} else {
			delete(e.absUnits, ev.Key) // only a bare event has no receipt; no service applies one
		}
	}
	e.wheel.scheduleForward(ev.Key, deadline)
}

func (e *Engine) fire(key SeriesKey, deadline time.Time) {
	r, ok := e.rules[key.Rule]
	if !ok {
		return
	}
	switch r.Kind {
	case SlidingAgg:
		// A falling edge a late sample found, held until the frontier was one lateness budget past it
		// (holdLateResolve) and not settled by any later evaluation: emit it now, stamped at the series' newest instant —
		// where the window was read when it stopped breaching. resolveLatched clamps to the raise
		// and is a no-op when the latch was cleared meanwhile (ClearRaised).
		e.resolveLatched(r, key, e.newest[key])
	case Absence:
		held, beaten := e.absUnits[key]
		before := len(e.out)
		e.emitDetection(r, key, deadline, 0, false, held.Unit) // stamped at the deadline the silence elapsed
		if beaten && held.Unit == nil && len(e.out) > before {
			d := &e.out[len(e.out)-1]
			d.Armed, d.ArmedAt = true, held.Received
		}
		// NOTHING is latched here, deliberately. Restart reconciliation (slice 4c-2b-2b) must not
		// re-arm and re-fire this epoch — the wheel already consumed the timer, so a reconcile-driven
		// SetExpected at the same, now-elapsed grace base would schedule a fresh timer that fires
		// immediately on the next advance. What prevents that is the untouched `since`: the entry
		// keeps its grace base, and SetExpected refuses any base that does not STRICTLY advance. A
		// later re-publish base is a new epoch and re-arms. Heartbeat re-arming (apply) is a separate
		// path that sets a deadline directly and never consults the expected entry at all.
		// one-shot: the wheel already consumed the timer; next heartbeat re-arms.
	case Duration:
		e.fireDuration(r, key, deadline)
	case Session:
		// The gap elapsed: the session is closed. Evaluate its aggregate — a satisfied close raises
		// (latched across sessions), an unsatisfied close resolves a prior raise (ADR-057 falling
		// edge: this series' latest session no longer breaches). Either way clear it; the next event
		// opens a fresh session (re-arms the wheel).
		if pa, ok := e.session[key]; ok {
			if cmp(r.Op, pa.value(r.Agg), r.Thresh) {
				e.emitValue(r, key, deadline, pa.value(r.Agg), pa.unit)
			} else {
				e.resolve(r, key, deadline)
			}
			delete(e.session, key)
		}
	}
}

func (e *Engine) pruneFell() {
	for key := range e.fell {
		e.pruneFellKey(key)
	}
}

// fallMemo ages from the frontier at recording, even for promptly delivered lagging devices.
type fallMemo struct {
	at       time.Time
	input    time.Time
	frontier time.Time
}

// pruneFellKey expires a memo only once the watermark is strictly past its recording horizon.
func (e *Engine) pruneFellKey(key SeriesKey) {
	if memo, ok := e.fell[key]; ok && e.wm.now.After(memo.frontier.Add(thresholdCursorHorizon)) {
		delete(e.fell, key)
	}
}

// latch stamps a fresh raise and latches the series, reporting false when it is already raised.
//
// A raise decided no earlier than the series' last fall, and stamped no later than that fall
// was emitted, is a new episode the alarm fold could not order: the fold lets a resolve win an
// equal-time raise, so Resolved@T then Raised@T would leave the alarm cleared while this latch
// says raised, suppressing every later breach. Such a raise is stamped one microsecond past the
// emitted fall, and its own decision instant is kept in raiseInputs for the stale guards. The
// lower bound is the fall's DECISION time, not its emitted one: a fall clamped up to a bumped
// raise is emitted later than it was decided, and a further same-instant raise must still pass
// it. A raise strictly older than the fall's decision keeps its own time, as before.
func (e *Engine) latch(key SeriesKey, at time.Time) (time.Time, bool) {
	e.pruneFellKey(key)
	if _, ok := e.raised[key]; ok {
		return at, false
	}
	delete(e.raiseInputs, key)
	if memo, ok := e.fell[key]; ok && !e.noSameInstantBump {
		decided := memo.at
		if !memo.input.IsZero() {
			decided = memo.input
		}
		if !at.Before(decided) && !at.After(memo.at) {
			e.raiseInputs[key] = at
			at = memo.at.Add(time.Microsecond)
		}
	}
	// The floor the fold holds, whatever the memo's age (Engine.lastFall): a raise not strictly
	// after the last emitted fall would be ignored by the fold, leaving this latch raised over a
	// cleared alarm and absorbing every later breach. What reaches here at or before it is a raise
	// OLDER than the fall's decision (one inside [decision, emitted] was stamped past it above), or,
	// once the memo has expired and the decision is no longer known, one at or before the emitted
	// instant. An older one is stale — the fall was decided on newer input — so it is refused and
	// counted late, as olderThanFall refuses a Threshold match while the memo is held; one AT the
	// emitted instant is a same-instant raise and is stamped past it.
	//
	// Except where the kind's own order, not event time, decides what is newer (orderedBySession):
	// a Connectivity disconnect of a newer session is authoritative at any wall clock (a failover
	// reconnect mints its epoch on another host's clock), so an older stamp is not stale. Its raise
	// is stamped past the floor too, and keeps its own time as its input.
	if floor, ok := e.lastFall[key]; ok && !e.noSameInstantBump && !e.noFallFloor && !at.After(floor) {
		if at.Before(floor) && !e.orderedBySession(key) {
			e.lateSamples++
			e.dropSpentRun(key) // a Duration hold that fired into the refusal re-arms on its next match
			return at, false
		}
		if _, bumped := e.raiseInputs[key]; !bumped {
			e.raiseInputs[key] = at
		}
		at = floor.Add(time.Microsecond)
	}
	e.raised[key] = at
	return at, true
}

// raiseInput is the input decision time used by stale guards. The emitted stamp
// can be later solely to distinguish episodes; it is not evidence of a newer sample.
func (e *Engine) raiseInput(key SeriesKey) time.Time {
	if input, ok := e.raiseInputs[key]; ok {
		return input
	}
	return e.raised[key]
}

// emit raises a value-less detection (Absence, Duration, Correlation) on the RISING edge, and
// latches the series as raised (ADR-057). It is idempotent while raised: a rule whose condition
// stays satisfied — a duration held past a second hold, a still-absent device, a cohort that
// stays over the correlation line — emits exactly one Raised until a resolve clears the latch, so
// a sustained breach is one alarm, not a flood. The falling edge (resolve) emits the matching
// Resolved.
func (e *Engine) emit(r Rule, key SeriesKey, at time.Time) {
	e.emitDetection(r, key, at, 0, false, nil)
}

// emitValue raises a detection carrying a COMPUTED scalar the fire is about (the delta/rate, or a
// window/session aggregate) — always present, so HasValue is true. Latched exactly like emit.
func (e *Engine) emitValue(r Rule, key SeriesKey, at time.Time, value float64, unit *SourceUnit) {
	e.emitDetection(r, key, at, value, true, unit)
}

func (e *Engine) emitDetection(r Rule, key SeriesKey, at time.Time, value float64, hasValue bool, unit *SourceUnit) {
	if at, ok := e.latch(key, at); ok {
		e.out = append(e.out, e.stamp(Detection{RuleID: r.ID, Series: key.Series, Kind: r.Kind, At: at, Value: value, HasValue: hasValue, Unit: unit}))
	}
}

// emitSample raises a detection carrying the triggering EVENT's own sample value (Threshold,
// Repeating). It propagates the event's HasValue, so a metric-less raw-CEL leaf (which reads no
// sample) carries no value rather than a fabricated 0 — the distinction a raiseAlarm action needs
// to avoid stamping a fake last value. Latched exactly like emit.
//
// A non-finite sample value is neutralized to no-value (HasValue=false): a NaN/±Inf reading that
// somehow matched the gate must never reach the detection, because the runtime publisher marshals
// Value to JSON and a non-finite float fails to marshal — a TERMINAL publish drop that, with the
// latch already set, would suppress every later raise for this series (review F5/H2). CEL numeric
// comparisons are false for NaN so a structured threshold cannot match one; this guards the raw-CEL
// gate that could match on another field while the value metric is non-finite.
func (e *Engine) emitSample(r Rule, ev Event) { e.emitSampleAt(r, ev, ev.Time) }

// emitSampleAt is emitSample stamped at a given instant rather than the event's own time: a
// Repeating run completed by a late sample raises at the series' newest instant (trailingWindow),
// still carrying the sample that completed it.
func (e *Engine) emitSampleAt(r Rule, ev Event, at time.Time) {
	value, hasValue := ev.Value, ev.HasValue
	if hasValue && (math.IsNaN(value) || math.IsInf(value, 0)) {
		value, hasValue = 0, false
	}
	e.emitDetection(r, ev.Key, at, value, hasValue, ev.Unit)
}

// resolve emits a Resolved detection (ADR-057 falling edge) for a series that is currently raised,
// and clears the latch. It is a no-op for a series with no live alarm, so every falling-edge site
// can call it unconditionally — the latch guarantees at most one Resolved per Raised, keeping the
// two edges balanced (never a resolve without a preceding raise, never two in a row). A Resolved
// carries no value: it reports that the condition ceased, not a reading. It is stamped at the
// event time (or elapsed deadline) the falling edge was observed.
//
// It IGNORES a STALE falling edge — one whose event time precedes the rising edge it would clear
// (review D3/F2). Under bounded lateness an out-of-order older reading can arrive after a newer one
// raised the alarm; that older reading is not evidence the condition ended (the latest reading
// still supports it), so resolving on it would spuriously clear-then-re-raise. Every value-folding
// kind already rejects stale samples (DeltaRate, Correlation) or schedules forward-only (Absence,
// Session); this extends the same discipline to the level kinds' falling edges.
// resolveLatched resolves a latched alarm for key at max(at, rising-edge), and is a no-op
// when nothing is latched. It is the disposition for every RESOLUTION-STAMPED edge — a
// reconnect, a descope, a custody release — as opposed to the value kinds' falling edge,
// which IS subject to the event-time stale guard.
//
// The clamp is what distinguishes them, and it must not be mistaken for belt-and-braces.
// Connectivity ordering is session-DOMINANT: a newer session applies even at an EARLIER
// wall clock, because a failover reconnect mints its epoch on another host's clock. So a
// resolve can legitimately carry a stamp before the raise. Passed to resolve() unclamped
// it would be silently discarded by that function's own `at.Before(raisedAt)` guard and
// the alarm would stay raised forever — for a device that has, by then, already come
// back. Clamping to the raise emits a zero-length alarm rather than an immortal one.
func (e *Engine) resolveLatched(r Rule, key SeriesKey, at time.Time) {
	e.resolveAt(r, key, at, true)
}

func (e *Engine) resolve(r Rule, key SeriesKey, at time.Time) {
	e.resolveAt(r, key, at, false)
}

// resolveAt preserves the decision time when the emitted resolve is clamped to its raise.
func (e *Engine) resolveAt(r Rule, key SeriesKey, at time.Time, latched bool) {
	e.pruneFellKey(key)
	raisedAt, ok := e.raised[key]
	if !ok || (!latched && at.Before(e.raiseInput(key))) {
		return
	}
	memo := fallMemo{at: at, frontier: e.wm.now}
	if at.Before(raisedAt) {
		memo.input = at
		at = raisedAt
		memo.at = at
	}
	delete(e.raised, key)
	delete(e.raiseInputs, key)
	e.fell[key] = memo
	e.lastFall[key] = at
	e.out = append(e.out, e.stamp(Detection{RuleID: r.ID, Series: key.Series, Kind: r.Kind, At: at, Edge: EdgeResolved}))
}

// ClearRaised drops the two-edge latch for a series WITHOUT emitting a Resolved — the escape hatch
// for the runtime when it TERMINALLY drops a Raised detection (a stale-roster absence, an orphan/
// backstop reject, a marshal failure) after emit already latched it. Without it the latch would
// suppress every later raise for the series even though downstream never saw the first (review
// H2/F5). Emitting no Resolved is correct: downstream never observed a Raise, so it is owed no
// Resolve. Called on the single-writer loop.
//
// It also drops a Duration series' open run once its hold timer is spent. The run is kept after its
// raise (fireDuration), so without this a series whose raise was dropped would sit in an open run
// with no timer and never raise again; dropped, the next match opens a fresh run. Nothing else is
// dropped: the raise and the break that ended or restarted its run can land in the same drain, and
// by the time the raise is cleared the series already holds that break's state. A kept break must
// survive, or a late match older than it would open a run across it and raise falsely; a restarted
// run's hold timer is still live and will raise on its own.
func (e *Engine) ClearRaised(key SeriesKey) {
	e.pruneFellKey(key) // keep an unexpired prior fall: only the dropped raise was unseen
	delete(e.raised, key)
	delete(e.raiseInputs, key)
	e.dropSpentRun(key)
}

// dropSpentRun drops a Duration series' open run once its hold has elapsed, so a raise that was
// not latched (dropped by the runtime, or refused by latch) does not leave a run with no timer
// that never raises again; dropped, the next match opens a fresh run.
func (e *Engine) dropSpentRun(key SeriesKey) {
	st, ok := e.runs[key]
	if !ok || !st.running {
		return
	}
	if r, known := e.rules[key.Rule]; !known || !st.since.Add(r.Hold).After(e.wm.now) {
		e.dropRun(key)
	}
}

// --- snapshot / restore (atomic-with-sequence in the real store; bytes here) ---

// snapExpected persists one dead-man arming: the (rule, series) and its grace base. The base is
// the entire state — it is both the armed deadline's origin and the forward-only epoch marker that
// makes a fire happen at most once per epoch (see expectedState). An older snapshot may still
// carry a "done" key from the retired latch; json.Unmarshal ignores it, which is correct, since
// nothing read it even when it was written.
type snapExpected struct {
	Rule   string    `json:"rule"`
	Series string    `json:"series"`
	Since  time.Time `json:"since"`
}

// snapAbsUnit persists the heartbeat holding one series' absence deadline (heldBeat).
type snapAbsUnit struct {
	Rule     string      `json:"rule"`
	Series   string      `json:"series"`
	Unit     *SourceUnit `json:"unit,omitempty"`
	Received time.Time   `json:"received,omitzero"`
}

// snapRaised persists one entry of the ADR-057 two-edge latch: a (rule, series) currently in its
// raised (alarming) state, with the event time of its rising edge. Without it a restart would lose
// the level and re-raise an already-active alarm (a duplicate Raised, never balanced by the Resolved
// the original raise still owes); losing the At would also disarm the stale-falling-edge guard.
type snapRaised struct {
	Rule   string    `json:"rule"`
	Series string    `json:"series"`
	At     time.Time `json:"at"`
	// Input is present only when At was bumped beyond its input decision time.
	Input *time.Time `json:"input,omitempty"`
}

// snapFell persists one falling-edge memo: its emitted and decision instants and the frontier
// at which it was recorded, so a restart still stamps a same-instant raise past the fall.
type snapFell struct {
	Rule             string     `json:"rule"`
	Series           string     `json:"series"`
	At               time.Time  `json:"at"`
	Input            *time.Time `json:"input,omitempty"`
	RecordedFrontier *time.Time `json:"recordedFrontier,omitempty"`
}

// snapLastFall persists one series' last emitted falling-edge instant (Engine.lastFall).
type snapLastFall struct {
	Rule   string    `json:"rule"`
	Series string    `json:"series"`
	At     time.Time `json:"at"`
}

// snapPresence persists one Connectivity ordering cursor (ADR-067 S3b): the last-applied
// (session, time, connected) for a series. Without it a restart would lose the epoch cursor
// and treat the next edge as the first transition — the raised latch (snapRaised) still
// prevents a duplicate offline Raised, but the cursor keeps a stale lower-session edge from
// spuriously flipping the alarm. SessionId is a uint64 (JSON-exact; never a float64 hop).
type snapPresence struct {
	Rule      string    `json:"rule"`
	Series    string    `json:"series"`
	Session   uint64    `json:"session"`
	At        time.Time `json:"at"`
	HasTime   bool      `json:"hasTime"`
	Connected bool      `json:"connected"`
}

type snapshot struct {
	// Frontier is the FrontierVersion of the engine that wrote the snapshot; absent (0) in one
	// written before the frontier was clamped to append time.
	Frontier  int            `json:"frontier,omitempty"`
	Watermark time.Time      `json:"watermark"`
	LastSeq   uint64         `json:"lastSeq"`
	Active    []snapRun      `json:"active"`
	Breaks    []snapBreak    `json:"durationBreaks"`
	Timers    []snapTimer    `json:"timers"`
	Gens      []snapGen      `json:"gens"`
	Sliding   []snapSliding  `json:"sliding"`
	Panes     []snapPane     `json:"panes"`
	Deltas    []snapDelta    `json:"deltas"`
	Counts    []snapCount    `json:"counts"`
	Sessions  []snapSession  `json:"sessions"`
	Slides    []snapSlide    `json:"slides"`
	Corr      []snapCorr     `json:"corr"`
	Expected  []snapExpected `json:"expected"`
	// AbsUnits is additive: an older binary ignores it, and a checkpoint without it restores
	// absence timers with no known unit.
	AbsUnits []snapAbsUnit `json:"absUnits,omitempty"`
	Raised   []snapRaised  `json:"raised"`
	Fell     []snapFell    `json:"fell,omitempty"`
	// LastFall is each series' last emitted falling edge (Engine.lastFall), written only where the
	// fall memo no longer carries it: a series whose memo is held restores its floor from the memo.
	// Additive: a binary that predates it ignores the section and loses only the floor.
	LastFall []snapLastFall `json:"lastFall,omitempty"`
	Presence []snapPresence `json:"presence"`
	// Pending is the sample-pairing kinds' held samples (reorder.go). A checkpoint written
	// before it existed restores with none, which is exact: that model held nothing back.
	Pending []snapPending `json:"pending"`
	// Newest is the per-series newest-reading instant: the trailing-window kinds' evaluation
	// instant (window.go) and a raised Threshold series' cursor when it is past the raise
	// (threshold.go). A checkpoint written before it existed restores a lower bound from the
	// retained window and the rising edge instead (restoreNewest); a Threshold series with no
	// entry reads its raise as the cursor. A binary that predates the Threshold cursor loads those
	// entries and never reads them.
	Newest []snapNewest `json:"newest"`
	// Derive is additive: a binary that predates it ignores the section, and does not run the rule.
	Derive []snapDerive `json:"derive,omitempty"`
}

// Snapshot serializes the full engine state. In the service this is committed to Postgres
// in the SAME transaction as LastSeq (ack-on-checkpoint); here it round-trips through
// bytes to prove the state is fully serializable.
//
// Pending detections (e.out) are deliberately NOT serialized: the runtime contract is
// deliver-before-checkpoint — Drain() and durably hand off every detection BEFORE snapshotting
// and acking the sequence that produced them. A snapshot taken with e.out non-empty would drop
// those detections on a crash (replay from LastSeq+1 re-derives state, not the already-emitted
// signals). The checkpoint loop (ADR-051 slice 2a) upholds this by draining on every event.
func (e *Engine) Snapshot() ([]byte, error) {
	return json.Marshal(e.snapshotState())
}

// snapshotState is Snapshot before it is serialized: the canonical, sorted sections. The sharded
// engine merges K of these rather than round-tripping each shard through bytes.
func (e *Engine) snapshotState() snapshot {
	e.pruneFell()
	timers, gens := e.wheel.snapshot()
	active, breaks := e.snapshotRuns()
	sliding, panes := e.snapshotWindows()
	expected := make([]snapExpected, 0, len(e.expected))
	for k, st := range e.expected {
		expected = append(expected, snapExpected{Rule: k.Rule, Series: k.Series, Since: st.since})
	}
	sort.Slice(expected, func(i, j int) bool {
		if expected[i].Rule != expected[j].Rule {
			return expected[i].Rule < expected[j].Rule
		}
		return expected[i].Series < expected[j].Series
	})
	var absUnits []snapAbsUnit
	for k, u := range e.absUnits {
		absUnits = append(absUnits, snapAbsUnit{Rule: k.Rule, Series: k.Series, Unit: u.Unit, Received: u.Received})
	}
	sort.Slice(absUnits, func(i, j int) bool {
		return ruleSeriesLess(absUnits[i].Rule, absUnits[i].Series, absUnits[j].Rule, absUnits[j].Series)
	})
	raised := make([]snapRaised, 0, len(e.raised))
	for k, at := range e.raised {
		x := snapRaised{Rule: k.Rule, Series: k.Series, At: at}
		if input, ok := e.raiseInputs[k]; ok {
			x.Input = &input
		}
		raised = append(raised, x)
	}
	sort.Slice(raised, func(i, j int) bool {
		if raised[i].Rule != raised[j].Rule {
			return raised[i].Rule < raised[j].Rule
		}
		return raised[i].Series < raised[j].Series
	})
	fell := make([]snapFell, 0, len(e.fell))
	for k, memo := range e.fell {
		frontier := memo.frontier
		x := snapFell{Rule: k.Rule, Series: k.Series, At: memo.at, RecordedFrontier: &frontier}
		if !memo.input.IsZero() {
			input := memo.input
			x.Input = &input
		}
		fell = append(fell, x)
	}
	sort.Slice(fell, func(i, j int) bool { return ruleSeriesLess(fell[i].Rule, fell[i].Series, fell[j].Rule, fell[j].Series) })
	var lastFall []snapLastFall
	for k, at := range e.lastFall {
		if memo, ok := e.fell[k]; ok && memo.at.Equal(at) {
			continue // restored from the memo
		}
		lastFall = append(lastFall, snapLastFall{Rule: k.Rule, Series: k.Series, At: at})
	}
	sort.Slice(lastFall, func(i, j int) bool {
		return ruleSeriesLess(lastFall[i].Rule, lastFall[i].Series, lastFall[j].Rule, lastFall[j].Series)
	})
	presenceCursors := make([]snapPresence, 0, len(e.presenceState))
	for k, p := range e.presenceState {
		presenceCursors = append(presenceCursors, snapPresence{
			Rule: k.Rule, Series: k.Series, Session: p.SessionId, At: p.Time, HasTime: p.HasTime, Connected: p.Connected,
		})
	}
	sort.Slice(presenceCursors, func(i, j int) bool {
		if presenceCursors[i].Rule != presenceCursors[j].Rule {
			return presenceCursors[i].Rule < presenceCursors[j].Rule
		}
		return presenceCursors[i].Series < presenceCursors[j].Series
	})
	return snapshot{
		Frontier:  e.frontier,
		Watermark: e.wm.now,
		LastSeq:   e.lastSeq,
		Active:    active,
		Breaks:    breaks,
		Timers:    timers,
		Gens:      gens,
		Sliding:   sliding,
		Panes:     panes,
		Deltas:    e.snapshotDeltas(),
		Counts:    e.snapshotCounts(),
		Sessions:  e.snapshotSessions(),
		Slides:    e.snapshotSlides(),
		Corr:      e.snapshotCorr(),
		Expected:  expected,
		AbsUnits:  absUnits,
		Raised:    raised,
		Fell:      fell,
		LastFall:  lastFall,
		Presence:  presenceCursors,
		Pending:   e.snapshotPending(),
		Newest:    e.snapshotNewest(),
		Derive:    e.snapshotDerive(),
	}
}

// Restore rebuilds an engine from a snapshot and its rule set. The restored engine
// resumes as if it had processed every event up to LastSeq — the caller replays the log
// from LastSeq+1.
func Restore(rules []Rule, allowedLateness time.Duration, data []byte) (*Engine, error) {
	var s snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return restoreState(rules, allowedLateness, s), nil
}

// restoreState is Restore after the bytes are decoded, shared with the sharded engine's restore.
func restoreState(rules []Rule, allowedLateness time.Duration, s snapshot) *Engine {
	e := NewEngine(rules, allowedLateness)
	e.wm.now = s.Watermark
	e.frontier = s.Frontier
	e.lastSeq = s.LastSeq
	e.wheel = restoreTimerWheel(s.Timers, s.Gens)
	e.restoreWindows(s.Sliding, s.Panes)
	e.restoreDeltas(s.Deltas)
	e.restoreCounts(s.Counts)
	e.restoreSessions(s.Sessions)
	e.restoreSlides(s.Slides)
	e.restoreCorr(s.Corr)
	e.restorePending(s.Pending)
	e.restoreDerive(s.Derive)
	for _, x := range s.Expected {
		e.expected[SeriesKey{Rule: x.Rule, Series: x.Series}] = expectedState{since: x.Since}
	}
	for _, x := range s.Raised {
		key := SeriesKey{Rule: x.Rule, Series: x.Series}
		e.raised[key] = x.At
		if x.Input != nil {
			e.raiseInputs[key] = *x.Input
		}
	}
	for _, x := range s.Fell {
		frontier := x.At
		if x.RecordedFrontier != nil {
			frontier = *x.RecordedFrontier
		}
		memo := fallMemo{at: x.At, frontier: frontier}
		if x.Input != nil {
			memo.input = *x.Input
		}
		e.fell[SeriesKey{Rule: x.Rule, Series: x.Series}] = memo
	}
	for _, x := range s.AbsUnits {
		e.absUnits[SeriesKey{Rule: x.Rule, Series: x.Series}] = heldBeat{Unit: x.Unit, Received: x.Received}
	}
	for _, x := range s.LastFall {
		e.lastFall[SeriesKey{Rule: x.Rule, Series: x.Series}] = x.At
	}
	// A memo carries its series' floor; a released checkpoint has no other record of it. Read it
	// before anything prunes the memo, however old the fall.
	for key, memo := range e.fell {
		if floor, ok := e.lastFall[key]; !ok || memo.at.After(floor) {
			e.lastFall[key] = memo.at
		}
	}
	e.restoreRuns(s.Active, s.Breaks) // after the latch: a raise written without its run gets one
	e.restoreNewest(s.Newest)         // after the windows and the latch: a missing instant is seeded from them
	for _, x := range s.Presence {
		e.presenceState[SeriesKey{Rule: x.Rule, Series: x.Series}] = presence.Prior{
			SessionId: x.Session, Time: x.At, HasTime: x.HasTime, Connected: x.Connected,
		}
	}
	// Last, after the presence cursors it reads: a released engine's latch that the alarm fold
	// never applied (latch_recovery.go). A latch of a rule not in this set waits for UpsertRule,
	// with its floor.
	e.recoverLatches(func(id string) bool { _, ok := e.rules[id]; return ok })
	return e
}
