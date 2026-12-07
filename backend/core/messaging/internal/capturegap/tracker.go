// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import "time"

const (
	// Allow for disruption before the first transition evidence.
	guard       = 2 * time.Second
	maxWindow   = 20 * time.Second
	settleFor   = time.Second
	historySize = 16
)

// RefineWindow is how long a settled incident keeps narrowing before it is
// counted. A newly elected capture leader can apply with more messages in flight
// than the old one did and drain them over seconds; until they land, the deficit
// overstates the loss. Tests shorten it.
var RefineWindow = 30 * time.Second

const (
	NoCheckpoint        = "no_checkpoint"
	RecoveryTimeout     = "recovery_timeout"
	GenerationChanged   = "generation_changed"
	SequenceRegressed   = "sequence_regressed"
	ModeChanged         = "mode_changed"
	AdvisoryInterrupted = "advisory_interrupted"
	// DeficitGrew marks a settled incident whose deficit rose above its own
	// upper bound after it settled and stayed high across a trailing window.
	// Capture may have stopped storing after the reads that bracketed it, so
	// the loss may be far larger than the incident's estimate.
	DeficitGrew = "deficit_grew"
	// RecoveryUnusable marks an incident whose every recovery read put the
	// deficit below its checkpoint by more than the tolerance: capture appeared
	// to have stored more than the MQTT store accepted, which it cannot have. The
	// checkpoint was taken with capture far behind, so the reads bracket nothing,
	// and the loss is unknown rather than zero.
	RecoveryUnusable = "recovery_unusable"
)

// GrewFor is the minimum span of the trailing reads used to confirm a rise
// above a settled incident's recovery upper bound plus tolerance. A pending
// rise can extend refinement for one more observed window. Tests shorten it.
var GrewFor = 10 * time.Second

// Snapshot brackets a capture read with the account's MQTT sequence before and after.
type Snapshot struct {
	Started, At                       time.Time
	CaptureGeneration, MQTTGeneration time.Time
	CaptureLeader, MQTTLeader         string
	CaptureSeq, MQTTBefore, MQTTAfter uint64
	// MQTTLastAt is when the MQTT store last stored a message, by the broker's
	// clock, as of the closing read. Zero when unknown.
	MQTTLastAt time.Time `json:",omitzero"`
}

type Result struct {
	At                            time.Time
	Lower, Estimate, Upper, Width float64
	Reason                        string // a nonempty reason marks incomplete coverage
	// Observed is the deficit seen across an incident that ended without an
	// estimate. It is neither a lower nor an upper bound: the loss may have
	// continued past the last read, or capture may still have been catching up.
	Observed      float64 `json:",omitempty"`
	ObservedKnown bool    `json:",omitempty"`
}

func (r Result) LowPrecision() bool { return r.Width > 0.2*r.Estimate }

type Incident struct {
	At             time.Time
	Pre            Snapshot
	ExpectedLeader string
	RecoveryAfter  time.Time
	Recovery       []Snapshot
	LastEvidenceAt time.Time
	Resuming       bool
	Paused         time.Duration
	RecoveryPaused time.Duration
	// Tolerance is the largest movement of the capture deficit between two
	// healthy reads before the incident, beyond what their brackets allow. It is
	// how far the capture apply lag wandered on its own, in sequences.
	Tolerance float64 `json:",omitempty"`
	// Interrupted marks an incident opened because leader advisories may have
	// been missed, not because one arrived.
	Interrupted bool `json:",omitempty"`
	// Merged is how long a predecessor this incident absorbed spent settled and
	// narrowing. Its checkpoint is that predecessor's, and that healthy,
	// observed time does not count against the checkpoint's age. Time in which
	// leader advisories may have been missed is not observed, and is not merged.
	Merged time.Duration `json:",omitempty"`
	// Absorbed is the narrowing predecessor itself. It is counted with this
	// incident when this one settles; if this one ends without an estimate, it
	// was bracketed before this one began, and it resumes narrowing and is
	// counted on its own.
	Absorbed *Refinement `json:",omitempty"`
}

// Refinement is a settled incident whose estimate may still fall.
type Refinement struct {
	Pre       Snapshot
	Tolerance float64
	Leader    string
	Settled   time.Time `json:",omitzero"`
	Until     time.Time
	Result    Result
	MinLow    float64
	// MaxHigh is the largest deficit the recovery brackets allow.
	MaxHigh float64
	MinMid  float64
	// Seen is the largest deficit any read since the checkpoint allows. The
	// reported upper bound never falls below it.
	Seen float64 `json:",omitempty"`
	// Above tracks the first consecutive above-bound read for v1.13 samplers
	// that take over this record. Zero when the latest read is in bounds.
	Above time.Time `json:",omitzero"`
	// Grew marks a rise confirmed across GrewFor.
	Grew bool `json:",omitempty"`
	// RiseReads holds the trailing votes for the current recovery upper bound.
	RiseReads []riseRead `json:",omitempty"`
}

type riseRead struct {
	At    time.Time
	Above bool
}

// Tracker is stored with the sampler fence in one account-scoped record.
type Tracker struct {
	History                         []Snapshot
	LastRead                        Snapshot
	Incident                        *Incident
	Refining                        *Refinement `json:",omitempty"`
	RejectedAt                      time.Time
	AdvisoryGap                     bool
	AdvisoryIDs                     []string
	CoveredThrough                  time.Time
	Last, LastCovered, LastPositive Result
	// LastUnestimated is the latest incident that ended without an estimate. Its
	// loss is unknown and may be large, which must never read as no loss.
	LastUnestimated Result `json:",omitempty"`
	// UnestimatedCount counts every incident that ended without an estimate, so
	// each can be alerted on when it is recorded, however long ago it began.
	UnestimatedCount uint64 `json:",omitempty"`
	Total            float64
}

// Reject preserves healthy history across unreadable brackets. A rejection
// breaks a run of post-election samples used to establish recovery.
func (t *Tracker) Reject(at time.Time) {
	if t.RejectedAt.IsZero() {
		t.RejectedAt = at
	}
	if t.Incident != nil {
		t.Incident.Recovery = nil
		if t.Incident.advance(at) > maxWindow {
			t.Invalidate(at, RecoveryTimeout)
		}
	}
}

func (t *Tracker) Interrupted(at time.Time) {
	t.Reject(at)
	t.AdvisoryGap = true
}

// Handover preserves any open incident and its recovery evidence. The next
// observation resumes its timing window from the last checkpointed evidence.
func (t *Tracker) Handover() {
	t.AdvisoryGap = true
	if i := t.Incident; i != nil {
		for _, at := range [...]time.Time{i.At, i.RecoveryAfter, t.LastRead.At, t.RejectedAt} {
			if at.After(i.LastEvidenceAt) {
				i.LastEvidenceAt = at
			}
		}
		i.Resuming = true
	}
}

func (i *Incident) advance(at time.Time) time.Duration {
	if at.After(i.LastEvidenceAt) {
		if i.Resuming {
			i.Paused += at.Sub(i.LastEvidenceAt)
			i.Resuming = false
		}
		i.LastEvidenceAt = at
	}
	return at.Sub(i.At) - i.Paused
}

// Invalidate discards checkpoints whose stream identity or eligibility changed.
// An open incident ends unestimated, and is recorded as such.
func (t *Tracker) Invalidate(at time.Time, reason string) {
	if i := t.Incident; i != nil && i.Absorbed != nil {
		t.Refining = i.Absorbed
	}
	t.finishRefinement()
	if i := t.Incident; i != nil {
		at = i.At
		t.unestimated(at, reason)
		if reason == RecoveryTimeout {
			t.observe(i.Pre, t.LastRead)
		}
	}
	t.Last = Result{At: at, Reason: reason}
	t.History, t.Incident = nil, nil
	t.LastRead, t.RejectedAt = Snapshot{}, time.Time{}
	t.AdvisoryGap = false
}

// Election uses broker event time for deduplication and local receipt time for
// checkpoint selection. Stream state must still corroborate the advisory.
func (t *Tracker) Election(id, leader string, eventAt, receivedAt time.Time) bool {
	if !eventAt.After(t.CoveredThrough) {
		return false
	}
	for _, seen := range t.AdvisoryIDs {
		if seen == id {
			return false
		}
	}
	t.AdvisoryIDs = appendRecent(t.AdvisoryIDs, id)
	t.transition(receivedAt, leader)
	return true
}

func (t *Tracker) transition(at time.Time, leader string) {
	if t.Incident == nil {
		earliest := at
		if !t.RejectedAt.IsZero() && t.RejectedAt.Before(earliest) {
			earliest = t.RejectedAt
		}
		if r := t.Refining; r != nil {
			// The settled incident is still narrowing: its bound can hold writes the
			// new leader had in flight, so it is not final loss. The new incident is
			// measured from the same checkpoint and counts both.
			t.Refining = nil
			t.Incident = &Incident{At: earliest, Pre: r.Pre, Tolerance: r.Tolerance, Absorbed: r}
			observed := earliest
			if t.AdvisoryGap && t.LastRead.At.Before(observed) {
				observed = t.LastRead.At
			}
			if !r.Settled.IsZero() && observed.After(r.Settled) {
				t.Incident.Merged = observed.Sub(r.Settled)
			}
		} else {
			pre := t.preCheckpoint(earliest)
			t.Incident = &Incident{At: earliest, Pre: pre, Tolerance: t.tolerance(pre.At)}
		}
	}
	t.Incident.advance(at)
	t.Incident.ExpectedLeader = leader
	if at.After(t.Incident.RecoveryAfter) {
		t.Incident.RecoveryAfter = at
	}
	t.Incident.Recovery = nil
}

// tolerance measures how far the capture deficit moved between consecutive
// healthy reads of one leader, up to through, beyond what their brackets allow.
func (t *Tracker) tolerance(through time.Time) float64 {
	var tolerance float64
	for i := 1; i < len(t.History); i++ {
		prev, next := t.History[i-1], t.History[i]
		if through.IsZero() || prev.At.Before(t.CoveredThrough) || next.At.After(through) ||
			prev.CaptureLeader != next.CaptureLeader {
			continue
		}
		low, high := signedBounds(prev, next)
		tolerance = max(tolerance, low, -high)
	}
	return tolerance
}

// observe records the deficit from the last checkpoint before an incident to the
// latest read with a capture leader after it.
func (t *Tracker) observe(pre, post Snapshot) {
	if pre.At.IsZero() || post.CaptureLeader == "" || !post.At.After(t.LastUnestimated.At) {
		return
	}
	low, high := signedBounds(pre, post)
	t.LastUnestimated.Observed = max(0, (low+high)/2)
	t.LastUnestimated.ObservedKnown = true
}

func (t *Tracker) preCheckpoint(at time.Time) Snapshot {
	var best Snapshot
	eligible := 0
	for i := len(t.History) - 1; i >= 0 && eligible < 3; i-- {
		pre := t.History[i]
		if pre.At.After(at.Add(-guard)) || at.Sub(pre.At) > maxWindow || pre.At.Before(t.CoveredThrough) {
			continue
		}
		if best.At.IsZero() || width(pre) < width(best) {
			best = pre
		}
		eligible++
	}
	return best
}

// Observe returns whether the sampler has a comparable healthy interval now.
func (t *Tracker) Observe(next Snapshot) bool {
	last := t.LastRead
	switch {
	case !next.At.After(last.At):
		return false
	case !last.At.IsZero() && (!next.CaptureGeneration.Equal(last.CaptureGeneration) ||
		!next.MQTTGeneration.Equal(last.MQTTGeneration)):
		t.Invalidate(next.At, GenerationChanged)
	case !last.At.IsZero() && (next.MQTTBefore < last.MQTTAfter ||
		(next.CaptureLeader != "" && next.CaptureSeq < last.CaptureSeq)):
		t.Invalidate(next.At, SequenceRegressed)
	}

	var previous Snapshot
	if len(t.History) > 0 {
		previous = t.History[len(t.History)-1]
	}
	changed := !previous.At.IsZero() && previous.CaptureLeader != next.CaptureLeader
	if next.CaptureLeader == "" {
		if changed && (t.Incident == nil || len(t.Incident.Recovery) != 0) {
			t.transition(next.At, "")
		}
		// A leaderless reply may come from a follower with an older capture state.
		next.CaptureSeq = t.LastRead.CaptureSeq
		t.LastRead = next
		t.Reject(next.At)
		return false
	}
	if changed && (t.Incident == nil || t.Incident.ExpectedLeader != next.CaptureLeader) {
		t.transition(next.Started, next.CaptureLeader)
	}
	switch {
	case t.Incident == nil && t.AdvisoryGap:
		if t.interrupted(next) {
			t.LastRead = next
			t.History = appendRecent(t.History, next)
			return t.Last.Reason == ""
		}
	case t.Incident == nil && !previous.At.IsZero() && next.At.Sub(previous.At) > maxWindow:
		t.Invalidate(next.At, NoCheckpoint)
		previous = Snapshot{}
	}
	t.LastRead = next
	t.History = appendRecent(t.History, next)
	t.RejectedAt = time.Time{}
	if incident := t.Incident; incident != nil {
		switch {
		case incident.advance(next.At) > maxWindow:
			t.Invalidate(next.At, RecoveryTimeout)
		case !next.Started.Before(incident.RecoveryAfter) &&
			(incident.ExpectedLeader == "" || next.CaptureLeader == incident.ExpectedLeader):
			return t.settle(next)
		}
		return false
	}
	if t.Refining != nil {
		t.refine(next)
	}
	return !previous.At.IsZero()
}

// interrupted opens an incident over a window in which leader advisories may
// have been missed: from the last read, when they were known to arrive, to now.
// A same-server election in it is seen by no read and by no advisory. It reports
// whether the window was too long to estimate across and has already ended.
func (t *Tracker) interrupted(next Snapshot) bool {
	start := t.LastRead.At
	if start.IsZero() || next.Started.Before(start) {
		start = next.Started
	}
	t.transition(start, next.CaptureLeader)
	i := t.Incident
	i.Interrupted = true
	if next.At.Sub(i.At) <= maxWindow && (i.Pre.At.IsZero() || next.At.Sub(i.Pre.At)-i.Merged <= maxWindow) {
		return false
	}
	t.endUnestimated(next, AdvisoryInterrupted)
	t.History, t.Incident = nil, nil
	t.RejectedAt = time.Time{}
	t.CoveredThrough = next.At
	t.AdvisoryGap = false
	t.resume(i, next)
	return true
}

// endUnestimated ends the open incident without an estimate, and loudly, unless
// the MQTT store provably stored nothing capture could have missed.
func (t *Tracker) endUnestimated(post Snapshot, reason string) {
	i := t.Incident
	if t.idle(i, post) {
		t.Last = Result{At: i.At}
		t.LastCovered = t.Last
		return
	}
	t.unestimated(i.At, reason)
	if reason == RecoveryUnusable {
		// The reads after it are below the checkpoint: no deficit was observed.
		return
	}
	pre := i.Pre
	if i.Absorbed != nil {
		// The shared checkpoint's deficit holds the absorbed incident's loss,
		// which is counted on its own.
		if own := t.preCheckpoint(i.At); !own.At.IsZero() {
			pre = own
		}
	}
	t.observe(pre, post)
}

// resume restores the narrowing incident an incident absorbed, once that
// incident has ended without an estimate.
func (t *Tracker) resume(i *Incident, post Snapshot) {
	if r := i.Absorbed; r != nil {
		t.Refining = r
		// The deficit at the end of that incident already holds its loss,
		// reported loudly on its own: only a rise past it is new.
		if _, high := signedBounds(r.Pre, post); post.CaptureLeader == r.Leader && high > r.MaxHigh {
			r.MaxHigh = high
			r.RiseReads = nil
		}
		t.refine(post)
	}
}

func (t *Tracker) unestimated(at time.Time, reason string) {
	t.Last = Result{At: at, Reason: reason}
	t.LastUnestimated = t.Last
	t.UnestimatedCount++
}

// idle is the proof that nothing was lost without a checkpoint: the MQTT store
// last stored a message a whole window before the incident began (the margin
// also absorbs broker clock skew), and no read since has seen its sequence move.
func (t *Tracker) idle(i *Incident, post Snapshot) bool {
	if post.MQTTLastAt.IsZero() || !post.MQTTLastAt.Before(i.At.Add(-maxWindow)) {
		return false
	}
	moved := func(s Snapshot) bool { return s.MQTTBefore != post.MQTTAfter || s.MQTTAfter != post.MQTTAfter }
	for _, s := range t.History {
		if !s.At.Before(i.At.Add(-maxWindow)) && moved(s) {
			return false
		}
	}
	return !moved(post)
}

func (t *Tracker) settle(next Snapshot) bool {
	incident := t.Incident
	tolerance := incident.Tolerance
	if n := len(incident.Recovery); n > 0 {
		prev := incident.Recovery[n-1]
		low, high := signedBounds(prev, next)
		if next.CaptureLeader != prev.CaptureLeader || low > tolerance || high < -tolerance {
			incident.Recovery = nil
		}
	}
	if len(incident.Recovery) == 0 {
		incident.RecoveryPaused = incident.Paused
	}
	incident.Recovery = append(incident.Recovery, next)
	recoveryElapsed := next.At.Sub(incident.Recovery[0].At) - (incident.Paused - incident.RecoveryPaused)
	if len(incident.Recovery) < 3 || recoveryElapsed < settleFor {
		return false
	}
	if incident.Pre.At.IsZero() || next.At.Sub(incident.Pre.At)-incident.Paused-incident.Merged > maxWindow {
		reason := NoCheckpoint
		if incident.Interrupted {
			reason = AdvisoryInterrupted
		}
		t.endUnestimated(next, reason)
	} else {
		low, high := signedBounds(incident.Pre, incident.Recovery[0])
		r := &Refinement{
			Pre: incident.Pre, Tolerance: tolerance, Leader: next.CaptureLeader,
			Settled: next.At, Until: next.At.Add(RefineWindow), Result: Result{At: incident.At},
			MinLow: low, MaxHigh: high, MinMid: (low + high) / 2,
		}
		for _, post := range incident.Recovery {
			low, high := signedBounds(r.Pre, post)
			r.MaxHigh = max(r.MaxHigh, high)
			r.add(low, high)
		}
		if r.MaxHigh < -tolerance {
			// No recovery read allows a deficit within the tolerance of the
			// checkpoint, or above it: they bracket nothing, and settling on them
			// would read as no loss.
			t.endUnestimated(next, RecoveryUnusable)
		} else {
			t.Refining = r
			t.Last, t.LastCovered = r.Result, r.Result
		}
	}
	// The caller persists the result and covered-through checkpoint in one write.
	t.CoveredThrough = next.At
	t.Incident = nil
	t.AdvisoryGap = false
	if t.Refining == nil {
		t.resume(incident, next)
	}
	return t.Last.Reason == ""
}

// add narrows a settled incident with one more read after it. The lower bound
// is the smallest deficit seen less the tolerance: a rise in the deficit can be
// capture still in flight, so it never raises the estimate. The upper bound
// keeps every bracket, so it is never below a deficit a read has seen. A rise
// that does not drain is not in flight: refine ends that incident loudly.
func (r *Refinement) add(low, high float64) {
	r.MinLow = min(r.MinLow, low)
	r.MinMid = min(r.MinMid, (low+high)/2)
	lower := max(0, r.MinLow-r.Tolerance)
	upper := max(0, max(r.MaxHigh, r.Seen)+r.Tolerance, lower)
	r.Result.Lower, r.Result.Upper = lower, upper
	r.Result.Estimate = min(max(r.MinMid, lower), upper)
	r.Result.Width = upper - lower
}

func (t *Tracker) refine(next Snapshot) {
	r := t.Refining
	if next.CaptureLeader != r.Leader {
		t.finishRefinement()
		return
	}
	low, high := signedBounds(r.Pre, next)
	if high < -r.Tolerance {
		// The deficit is below the checkpoint by more than the tolerance: the
		// checkpoint was taken with capture far behind, so the bounds it gave
		// are not evidence of how much was lost.
		t.Refining = nil
		t.report(r.Result)
		t.ended(r, RecoveryUnusable)
		return
	}
	r.Seen = max(r.Seen, high)
	above := low-r.Tolerance > max(0, r.MaxHigh+r.Tolerance)
	pending := r.trackRise(next.At, above)
	r.add(low, high)
	t.report(r.Result)
	if r.Grew || (!next.At.Before(r.Until) && !pending) {
		t.finishRefinement()
	}
}

// trackRise reports whether the rise still needs observation at the refinement
// deadline. The window keeps the read nearest to the cutoff on its older side,
// so its endpoints span GrewFor even when the reads do not land on the cutoff.
func (r *Refinement) trackRise(at time.Time, above bool) bool {
	switch {
	case !above:
		r.Above = time.Time{}
	case r.Above.IsZero():
		r.Above = at
	}
	if !above && len(r.RiseReads) == 0 {
		return false
	}

	cutoff := at.Add(-GrewFor)
	first := 0
	for first+1 < len(r.RiseReads) && !r.RiseReads[first+1].At.After(cutoff) {
		first++
	}
	r.RiseReads = append(r.RiseReads[first:], riseRead{At: at, Above: above})
	var votes int
	for _, read := range r.RiseReads {
		if read.Above {
			votes++
		}
	}
	if votes == 0 {
		r.RiseReads = nil
		return false
	}

	start := r.RiseReads[0].At
	full := at.Sub(start) >= GrewFor
	// Two-thirds tolerates about one noisy read every three seconds at the
	// sampler's one-second cadence. The latest read must still be above the
	// threshold so earlier votes cannot confirm a rise after capture drains.
	if above && full && 3*votes >= 2*len(r.RiseReads) {
		r.Grew = true
	}
	return !full || start.Before(r.Until)
}

// finishRefinement counts a settled incident once its estimate stops being
// refined, or before anything that would make its checkpoint unusable.
func (t *Tracker) finishRefinement() {
	r := t.Refining
	if r == nil {
		return
	}
	t.Refining = nil
	t.report(r.Result)
	if r.Grew {
		t.ended(r, DeficitGrew)
		return
	}
	t.Total += r.Result.Lower
	if r.Result.Lower > 0 {
		t.LastPositive = r.Result
	}
}

// ended ends a settled incident without an estimate: its deficit rose above its
// bounds after it settled and stayed there (DeficitGrew), or fell below its
// checkpoint by more than the tolerance (RecoveryUnusable). Like any
// unestimated incident it is counted for the alert and not added to the
// estimated total.
func (t *Tracker) ended(r *Refinement, reason string) {
	t.LastUnestimated = Result{At: r.Result.At, Reason: reason}
	t.UnestimatedCount++
	if reason == DeficitGrew {
		t.observe(r.Pre, t.LastRead)
	}
	if t.Last.At.Equal(r.Result.At) && t.Last.Reason == "" {
		t.Last = Result{At: r.Result.At, Reason: reason}
	}
}

// report shows a narrowing incident's latest bounds, unless a later incident
// has already ended: the newest outcome is never replaced by an older one.
func (t *Tracker) report(r Result) {
	if !t.LastCovered.At.After(r.At) {
		t.LastCovered = r
	}
	if t.Last.At.Equal(r.At) && t.Last.Reason == "" {
		t.Last = r
	}
}

func signedBounds(pre, post Snapshot) (low, high float64) {
	capture := post.CaptureSeq - pre.CaptureSeq
	return difference(post.MQTTBefore-pre.MQTTAfter, capture),
		difference(post.MQTTAfter-pre.MQTTBefore, capture)
}

func difference(a, b uint64) float64 {
	if a < b {
		return -float64(b - a)
	}
	return float64(a - b)
}

func width(s Snapshot) uint64 { return s.MQTTAfter - s.MQTTBefore }

func appendRecent[T any](history []T, value T) []T {
	if len(history) == historySize {
		copy(history, history[1:])
		history = history[:historySize-1]
	}
	return append(history, value)
}
