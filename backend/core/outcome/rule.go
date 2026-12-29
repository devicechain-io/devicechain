// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package outcome parses and replays a single-device fixed-step rule.
//
// Pattern-exempt: the outcome intent schema and evaluator, specific to automation.
package outcome

import (
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
)

// Reading values are exact multiples of 1/scale in the declared unit.
type Reading struct {
	Sequence uint64
	At       time.Time
	Received time.Time
	Unit     string
	Value    int64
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

// Evaluate uses the latest consecutive samples, oldest first, already scoped to
// the reviewed source and incarnation. Supply every post for this device/key in
// (now-24h, now] across replacements, plus the last post even if older, in order.
// All times are recorded wall times. A refusal requires intervention.
func Evaluate(spec Spec, current int64, readings []Reading, posts []Post, now time.Time) Decision {
	d := spec.doc
	if spec.digest == "" || now.IsZero() || current < d.MinSetting || current > d.MaxSetting {
		return Decision{Refuse, 0, "BASELINE"}
	}
	now = now.UTC()
	if len(readings) == 0 || len(readings) > 2 {
		return Decision{Refuse, 0, "EVIDENCE"}
	}
	for _, r := range readings {
		switch {
		case r.At.IsZero() || r.Received.Before(r.At) || r.Received.After(now):
			return Decision{Refuse, 0, "TIME"}
		case now.Sub(r.At) > seconds(d.MaxAgeSeconds):
			return Decision{Refuse, 0, "STALE"}
		case r.Unit != d.Unit:
			return Decision{Refuse, 0, "UNIT"}
		case r.Value < d.PlausibleMin || r.Value > d.PlausibleMax:
			return Decision{Refuse, 0, "IMPLAUSIBLE"}
		}
	}
	first, last := readings[0], readings[len(readings)-1]
	if len(readings) == 2 && (last.Sequence <= first.Sequence || last.Sequence-first.Sequence != 1 ||
		!last.At.After(first.At) || last.Received.Before(first.Received)) {
		return Decision{Refuse, 0, "ORDER"}
	}
	if len(posts) > 0 {
		p := posts[len(posts)-1]
		switch {
		case p.At.IsZero() || p.At.After(now) || p.To != current:
			return Decision{Refuse, 0, "HISTORY"}
		case p.AppliedAt.IsZero() && now.Sub(p.At) >= time.Hour:
			return Decision{Refuse, 0, "UNANSWERED"}
		case p.AppliedAt.IsZero():
			return Decision{Wait, 0, "APPLIED"}
		case p.AppliedAt.Before(p.At) || p.AppliedAt.After(now) || p.AppliedAt.Sub(p.At) >= time.Hour:
			return Decision{Refuse, 0, "ACK"}
		case first.At.Sub(p.AppliedAt) < seconds(d.SettleSeconds):
			return Decision{Wait, 0, "SETTLE"}
		}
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
