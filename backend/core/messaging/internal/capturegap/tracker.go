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

const (
	NoCheckpoint        = "no_checkpoint"
	RecoveryTimeout     = "recovery_timeout"
	GenerationChanged   = "generation_changed"
	SequenceRegressed   = "sequence_regressed"
	ModeChanged         = "mode_changed"
	AdvisoryInterrupted = "advisory_interrupted"
)

// Snapshot brackets a capture read with the account's MQTT sequence before and after.
type Snapshot struct {
	Started, At                       time.Time
	CaptureGeneration, MQTTGeneration time.Time
	CaptureLeader, MQTTLeader         string
	CaptureSeq, MQTTBefore, MQTTAfter uint64
}

type Result struct {
	At                            time.Time
	Lower, Estimate, Upper, Width float64
	Reason                        string // a nonempty reason marks incomplete coverage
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
}

// Tracker is stored with the sampler fence in one account-scoped record.
type Tracker struct {
	History                         []Snapshot
	LastRead                        Snapshot
	Incident                        *Incident
	RejectedAt                      time.Time
	AdvisoryGap                     bool
	AdvisoryIDs                     []string
	CoveredThrough                  time.Time
	Last, LastCovered, LastPositive Result
	Total                           float64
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
func (t *Tracker) Invalidate(at time.Time, reason string) {
	if t.Incident != nil {
		at = t.Incident.At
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
		t.Incident = &Incident{At: earliest, Pre: t.preCheckpoint(earliest)}
	}
	t.Incident.advance(at)
	t.Incident.ExpectedLeader = leader
	if at.After(t.Incident.RecoveryAfter) {
		t.Incident.RecoveryAfter = at
	}
	t.Incident.Recovery = nil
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
	case t.Incident == nil && !previous.At.IsZero() && next.At.Sub(previous.At) > maxWindow:
		t.Invalidate(next.At, NoCheckpoint)
		previous = Snapshot{}
	case t.Incident == nil && t.AdvisoryGap:
		t.Last = Result{At: next.At, Reason: AdvisoryInterrupted}
		t.AdvisoryGap = false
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
	return !previous.At.IsZero()
}

func (t *Tracker) settle(next Snapshot) bool {
	incident := t.Incident
	if n := len(incident.Recovery); n > 0 {
		prev := incident.Recovery[n-1]
		low, high := signedBounds(prev, next)
		if next.CaptureLeader != prev.CaptureLeader || low > 0 || high < 0 {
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
	if incident.Pre.At.IsZero() || next.At.Sub(incident.Pre.At)-incident.Paused > maxWindow {
		t.Last = Result{At: incident.At, Reason: NoCheckpoint}
	} else {
		low, high := signedBounds(incident.Pre, incident.Recovery[0])
		for _, candidate := range incident.Recovery[1:] {
			candidateLow, candidateHigh := signedBounds(incident.Pre, candidate)
			low, high = min(low, candidateLow), max(high, candidateHigh)
		}
		t.Last = Result{
			At: incident.At, Lower: max(0, low), Upper: max(0, high),
			Estimate: max(0, (low+high)/2), Width: high - low,
		}
		t.LastCovered = t.Last
		t.Total += t.Last.Lower
		if t.Last.Lower > 0 {
			t.LastPositive = t.Last
		}
	}
	// The caller persists the result and covered-through checkpoint in one write.
	t.CoveredThrough = next.At
	t.Incident = nil
	t.AdvisoryGap = false
	return t.Last.Reason == ""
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
