// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package outcome parses and replays a single-device fixed-step rule.
//
// Pattern-exempt: the outcome intent schema and evaluator, specific to automation.
package outcome

import (
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
)

// Reading values are exact multiples of 1/scale in the declared unit.
// ID identifies the scoped event, entry and measurement across redelivery.
type Reading struct {
	ID       string
	At       time.Time
	Received time.Time
	Unit     string
	Value    int64
}

// FeedbackValue scales a bounded decimal exactly. A nil result breaks the streak.
func FeedbackValue(raw string, scale int64) *int64 {
	if raw == "" || scale <= 0 {
		return nil
	}
	decimal, err := ledger.Canonical(json.Number(raw))
	if err != nil {
		return nil
	}
	r, ok := new(big.Rat).SetString(string(decimal))
	if !ok {
		return nil
	}
	r.Mul(r, big.NewRat(scale, 1))
	if !r.IsInt() || !r.Num().IsInt64() {
		return nil
	}
	return new(r.Num().Int64())
}

// Evidence carries the baseline acknowledgement before the first post, the
// latest two outcome observations (oldest first, fewer if unavailable) and the
// latest setting observation. A zero Actual means missing unless InexactSetting
// is set. Every supplied observation must have a nonempty ID.
type Evidence struct {
	BaselineAppliedAt time.Time
	Readings          []Reading
	Actual            Reading
	InexactSetting    bool
}

func (r Reading) timing(now time.Time, maxAge time.Duration) string {
	switch {
	case r.At.IsZero() || r.Received.Before(r.At) || r.Received.After(now):
		return "TIME"
	case now.Sub(r.At) > maxAge:
		return "STALE"
	}
	return ""
}

// Post records actual movement, including posts under earlier rules on this key.
// A zero AppliedAt means there is no matching acknowledgement yet.
type Post struct {
	At, AppliedAt time.Time
	From, To      int64
}

type Action string

const (
	Hold   Action = "HOLD"
	Wait   Action = "WAIT"
	Step   Action = "STEP"
	Refuse Action = "REFUSE"
)

// Decision.Next is meaningful only for STEP.
type Decision struct {
	Action Action
	Next   int64
	Reason string
}

// Intended binds the proposed LONG to the same typed digest as fixed intents.
func (d Decision) Intended() (intent.Intended, error) {
	if d.Action != Step {
		return intent.Intended{}, errors.New("no step proposed")
	}
	digest, err := intent.ValueDigest(intent.ValueTypeLong, strconv.FormatInt(d.Next, 10))
	return intent.Intended{ValueType: intent.ValueTypeLong, ValueDigest: digest}, err
}

// Evaluate requires observations scoped to the reviewed measurements, source
// and incarnation. Supply every post for this device/key in
// (now-24h, now] across replacements, plus the last post even if older, in order.
// All times are recorded wall times. Missing, late, stale or unsettled evidence
// waits. Contradictions take precedence and require intervention. A step needs
// two distinct outcomes strictly increasing in both times, and a matching
// setting at least as recent as the second outcome in both times.
func Evaluate(spec Spec, current int64, e Evidence, posts []Post, now time.Time) Decision {
	d := spec.doc
	if spec.digest == "" || now.IsZero() || current < d.MinSetting || current > d.MaxSetting {
		return Decision{Refuse, 0, "BASELINE"}
	}
	now = now.UTC()
	readings := e.Readings
	if len(readings) > 2 {
		return Decision{Refuse, 0, "EVIDENCE"}
	}
	// Inspect both outcomes for contradictions before waiting on either one.
	for _, r := range readings {
		switch {
		case r.ID == "":
			return Decision{Refuse, 0, "EVIDENCE"}
		case r.Unit != d.Unit:
			return Decision{Refuse, 0, "UNIT"}
		case r.Value < d.PlausibleMin || r.Value > d.PlausibleMax:
			return Decision{Refuse, 0, "IMPLAUSIBLE"}
		}
	}
	applied, alternative := e.BaselineAppliedAt, current
	if len(posts) > 0 {
		p := posts[len(posts)-1]
		applied = p.AppliedAt
		switch {
		case p.At.IsZero() || p.At.After(now) || p.To != current || p.From == p.To:
			return Decision{Refuse, 0, "HISTORY"}
		case p.AppliedAt.IsZero() && now.Sub(p.At) >= time.Hour:
			return Decision{Refuse, 0, "UNANSWERED"}
		case p.AppliedAt.IsZero():
			// The setting may change before the acknowledgement arrives.
			alternative = p.From
		case p.AppliedAt.After(now):
			return Decision{Wait, 0, "TIME"}
		case p.AppliedAt.Before(p.At) || p.AppliedAt.Sub(p.At) >= time.Hour:
			return Decision{Refuse, 0, "ACK"}
		}
	} else if applied.IsZero() || applied.After(now) {
		return Decision{Refuse, 0, "BASELINE"}
	}
	maxAge := seconds(d.MaxAgeSeconds)
	settled := applied.Add(seconds(d.SettleSeconds))
	// A single settled crossing contradicts our movement even without setting
	// feedback or a second reading. Response remembers it across later holds.
	if len(posts) > 0 && !applied.IsZero() {
		rising := (current > posts[len(posts)-1].From) == (d.Direction == "DIRECT")
		for _, r := range readings {
			if r.At.After(settled) && r.timing(now, maxAge) == "" &&
				(rising && r.Value > d.High || !rising && r.Value < d.Low) {
				return Decision{Refuse, 0, "REVERSAL"}
			}
		}
	}
	actual, m := e.Actual, d.SettingMeasurement
	if e.InexactSetting {
		return Decision{Refuse, 0, "SETTING"}
	}
	if actual == (Reading{}) {
		return Decision{Wait, 0, "SETTING"}
	}
	if actual.ID == "" || actual.Unit != m.Unit {
		return Decision{Refuse, 0, "SETTING"}
	}
	if reason := actual.timing(now, maxAge); reason != "" {
		if reason == "STALE" {
			reason = "SETTING"
		}
		return Decision{Wait, 0, reason}
	}
	if !applied.IsZero() && (!now.After(settled) || !actual.At.After(settled)) {
		return Decision{Wait, 0, "SETTLE"}
	}
	setting := actual.Value / m.Scale
	if actual.Value%m.Scale != 0 || setting != current && setting != alternative {
		return Decision{Refuse, 0, "SETTING"}
	}
	if applied.IsZero() {
		return Decision{Wait, 0, "APPLIED"}
	}
	if len(readings) == 0 {
		return Decision{Wait, 0, "EVIDENCE"}
	}
	for _, r := range readings {
		if reason := r.timing(now, maxAge); reason != "" {
			return Decision{Wait, 0, reason}
		}
	}
	first, last := readings[0], readings[len(readings)-1]
	if len(readings) == 2 && (last.ID == first.ID ||
		!last.At.After(first.At) || !last.Received.After(first.Received)) {
		return Decision{Wait, 0, "ORDER"}
	}
	if actual.At.Before(last.At) || actual.Received.Before(last.Received) {
		return Decision{Wait, 0, "SETTING"}
	}
	// Receipt cannot precede the sample, so both times must be past settling.
	if !first.At.After(settled) {
		return Decision{Wait, 0, "SETTLE"}
	}
	if d.Low <= last.Value && last.Value <= d.High {
		return Decision{Hold, 0, ""}
	}
	if len(readings) < 2 || d.Low <= first.Value && first.Value <= d.High {
		return Decision{Wait, 0, "STREAK"}
	}
	below := last.Value < d.Low
	if below != (first.Value < d.Low) {
		return Decision{Refuse, 0, "OVERSHOOT"}
	}
	up := below == (d.Direction == "DIRECT")
	delta := d.Step
	if !up {
		delta = -delta
	}
	next := current + delta
	if up && next <= current || !up && next >= current || next < d.MinSetting || next > d.MaxSetting {
		return Decision{Refuse, 0, "BOUND"}
	}
	return d.charge(posts, now, next)
}

// FirstStep uses the newly reviewed APPLIED baseline. Earlier permits still
// consume the rolling budget, but their responses belong to those permits.
func FirstStep(s Spec, current int64, e Evidence, history []Post, now time.Time) Decision {
	d := Evaluate(s, current, e, nil, now)
	if d.Action == Step {
		return s.doc.charge(history, now, d.Next)
	}
	return d
}

// seconds cannot overflow: Parse bounds all three limits to what a Duration holds.
func seconds(n int64) time.Duration { return time.Duration(n) * time.Second }

// Reserve the proposed step first. Unsigned subtraction of ordered endpoints
// gives the exact distance even from MinInt64 to MaxInt64.
func (d document) charge(posts []Post, now time.Time, next int64) Decision {
	remaining := uint64(d.MaxMovement - d.Step)
	count := int64(0)
	for i, p := range posts {
		if p.At.IsZero() || p.At.After(now) || i > 0 && !p.At.After(posts[i-1].At) {
			return Decision{Refuse, 0, "HISTORY"}
		}
		age := now.Sub(p.At)
		if age < seconds(d.MinIntervalSeconds) {
			return Decision{Wait, 0, "INTERVAL"}
		}
		if age >= 24*time.Hour {
			continue
		}
		count++
		if count >= d.MaxPosts {
			return Decision{Refuse, 0, "POSTS"}
		}
		movement := uint64(max(p.From, p.To)) - uint64(min(p.From, p.To))
		if movement > remaining {
			return Decision{Refuse, 0, "MOVEMENT"}
		}
		remaining -= movement
	}
	return Decision{Step, next, ""}
}

// Response accompanies the latest own post through the bounded read.
// Keep proof even when later samples displace it from the two-reading window.
type Response struct {
	Post
	BeforeReading    int64
	Rising, Progress bool
	Conflict         string
}

func (r *Response) Deadline(s Spec) time.Time {
	return r.AppliedAt.Add(seconds(s.doc.ResponseDeadlineSeconds))
}

func (r *Response) Observe(s Spec, e Evidence, now time.Time) Decision {
	p, d := r.Post, s.doc
	// Replay intervening settings against what had been acknowledged then.
	if now.Before(p.AppliedAt) {
		p.AppliedAt = time.Time{}
	}
	if now.Before(p.At) {
		now = p.At
	}
	decision := Evaluate(s, p.To, e, []Post{p}, now)
	if decision.Action == Refuse && r.Conflict == "" {
		r.Conflict = decision.Reason
	}
	if !p.AppliedAt.IsZero() && decision.Action != Refuse {
		for _, m := range e.Readings {
			if m.At.After(p.AppliedAt.Add(seconds(d.SettleSeconds))) && !m.Received.After(r.Deadline(s)) &&
				m.timing(now, seconds(d.MaxAgeSeconds)) == "" {
				from, to := r.BeforeReading, m.Value
				if !r.Rising {
					from, to = to, from
				}
				inBand := m.Value >= d.Low && m.Value <= d.High
				if inBand || (m.Value < d.Low) == r.Rising && to > from && uint64(to)-uint64(from) >= uint64(d.MinProgress) {
					r.Progress = true
				}
			}
		}
	}
	return decision
}
