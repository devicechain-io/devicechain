// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package settings is the fleet manager's tunable timers: a compiled default, floor and ceiling
// for every safety-relevant key, the stored system values that may move a key inside its bounds,
// and per-project values that may only tighten it.
//
// A stored value is never obeyed outside its bounds. It is clamped, and the clamp is returned so
// the caller counts it (settings_clamped_total) and can say what happened; a value that cannot be
// read falls back to the compiled default and is counted the same way. There is no write API:
// system values are seeds, and a change is an appended seed migration.
//
// The values a decision used are recorded beside it (Effective.Record), in each manifest and each
// proof, so a later change of a setting cannot rewrite what an earlier approval or proof meant.
//
// Unserved, and not part of any covered interface.
package settings

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Key names one setting. The spellings are durable: they are stored and recorded.
type Key string

const (
	// ApprovalExpiry is how long one approval of an executor step stands after it is given.
	ApprovalExpiry Key = "approvalExpiry"
	// StepUpMaxAge is the oldest second factor an approval may rest on.
	StepUpMaxAge Key = "stepUpMaxAge"
	// ApprovalWaitMax is how long a request may wait for approval before it expires.
	ApprovalWaitMax Key = "approvalWaitMax"
)

// Spec is one key's compiled bounds. For every fleet key a lower value is the stricter one, so a
// project may lower a value and never raise it.
type Spec struct {
	Key     Key
	Default time.Duration
	Floor   time.Duration
	Ceiling time.Duration
	// ProjectMayTighten says whether a provider project may set a stricter value of its own.
	ProjectMayTighten bool
}

// specs is every key this build knows, with its bounds.
var specs = []Spec{
	{Key: ApprovalExpiry, Default: 30 * time.Minute, Floor: time.Minute, Ceiling: 30 * time.Minute, ProjectMayTighten: true},
	{Key: StepUpMaxAge, Default: 5 * time.Minute, Floor: 30 * time.Second, Ceiling: 5 * time.Minute, ProjectMayTighten: true},
	{Key: ApprovalWaitMax, Default: 24 * time.Hour, Floor: time.Hour, Ceiling: 24 * time.Hour},
}

func init() {
	if err := checkSpecs(specs); err != nil {
		panic(err)
	}
}

func checkSpecs(ss []Spec) error {
	seen := map[Key]bool{}
	for _, s := range ss {
		if s.Key == "" || seen[s.Key] {
			return fmt.Errorf("settings: key %q is empty or repeated", s.Key)
		}
		seen[s.Key] = true
		if s.Floor <= 0 || s.Floor > s.Default || s.Default > s.Ceiling {
			return fmt.Errorf("settings: %s needs 0 < floor <= default <= ceiling", s.Key)
		}
	}
	return nil
}

// Specs returns every key's bounds, in key order.
func Specs() []Spec {
	out := append([]Spec(nil), specs...)
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Source says where a clamped value came from.
type Source string

const (
	SourceSystem  Source = "system"
	SourceProject Source = "project"
)

// Reason says why a stored value was not obeyed as written.
type Reason string

const (
	// ReasonUnreadable: the value is not in the stored form (see parseStored); the compiled default
	// (system) or the system value (project) is used.
	ReasonUnreadable Reason = "UNREADABLE"
	// ReasonBelowFloor and ReasonAboveCeiling: the value is clamped to the bound.
	ReasonBelowFloor   Reason = "BELOW_FLOOR"
	ReasonAboveCeiling Reason = "ABOVE_CEILING"
	// ReasonLooser: a project value looser than the system value; the system value is used.
	ReasonLooser Reason = "LOOSER_THAN_SYSTEM"
	// ReasonNotProjectSettable: a project value for a key projects may not set; it is ignored.
	ReasonNotProjectSettable Reason = "NOT_PROJECT_SETTABLE"
)

// Clamp records one stored value that was not obeyed as written.
type Clamp struct {
	Key    Key
	Source Source
	Stored string
	Used   time.Duration
	Reason Reason
}

// Effective is the resolved value of every key, with what was clamped or ignored on the way.
type Effective struct {
	values map[Key]time.Duration
	// Clamped lists each stored value not obeyed as written. The caller counts each one.
	Clamped []Clamp
	// Ignored lists stored keys this build does not know. An older build reading a newer seed
	// ignores the keys it does not know, so a seed can be appended ahead of its reader.
	Ignored []string
}

// Resolve computes the effective settings from the stored system values and one project's values,
// both as stored strings keyed by setting name (nil maps are allowed).
func Resolve(system, project map[string]string) Effective {
	e := Effective{values: map[Key]time.Duration{}}
	known := map[Key]Spec{}
	for _, s := range specs {
		known[s.Key] = s
	}
	for _, s := range specs {
		v := s.Default
		if raw, ok := system[string(s.Key)]; ok {
			v = e.bound(s, SourceSystem, raw, s.Default, s.Ceiling)
		}
		if raw, ok := project[string(s.Key)]; ok {
			if !s.ProjectMayTighten {
				e.Clamped = append(e.Clamped, Clamp{s.Key, SourceProject, raw, v, ReasonNotProjectSettable})
			} else {
				v = e.bound(s, SourceProject, raw, v, v)
			}
		}
		e.values[s.Key] = v
	}
	for _, m := range []map[string]string{system, project} {
		for k := range m {
			if _, ok := known[Key(k)]; !ok {
				e.Ignored = append(e.Ignored, k)
			}
		}
	}
	sort.Strings(e.Ignored)
	sort.Slice(e.Clamped, func(i, j int) bool {
		if e.Clamped[i].Key != e.Clamped[j].Key {
			return e.Clamped[i].Key < e.Clamped[j].Key
		}
		return e.Clamped[i].Source < e.Clamped[j].Source
	})
	return e
}

// bound reads raw for spec s. An unreadable value gives fallback; a value below the floor gives
// the floor; a value above limit gives limit (the ceiling for a system value, the system value for
// a project value). Each such case is recorded.
func (e *Effective) bound(s Spec, src Source, raw string, fallback, limit time.Duration) time.Duration {
	d, ok := parseStored(raw)
	switch {
	case !ok:
		e.Clamped = append(e.Clamped, Clamp{s.Key, src, raw, fallback, ReasonUnreadable})
		return fallback
	case d < s.Floor:
		e.Clamped = append(e.Clamped, Clamp{s.Key, src, raw, s.Floor, ReasonBelowFloor})
		return s.Floor
	case d > limit:
		reason := ReasonAboveCeiling
		if src == SourceProject {
			reason = ReasonLooser
		}
		e.Clamped = append(e.Clamped, Clamp{s.Key, src, raw, limit, reason})
		return limit
	}
	return d
}

// storedPattern is the one stored form: a whole number of at most nine digits and one unit, s, m
// or h ("90s", "30m", "24h"). It is deliberately narrower than time.ParseDuration, which accepts
// fractions it then rounds away and sums that can wrap past its range, either of which would let a
// stored value be read as something other than what was written.
var storedPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(s|m|h)$`)

func parseStored(raw string) (time.Duration, bool) {
	m := storedPattern.FindStringSubmatch(raw)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	unit := map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour}[m[2]]
	return time.Duration(n) * unit, true
}

// Get returns key's effective value. A key this build does not know is a programming error, and
// panics rather than answering zero, which would read as "no time at all" or "no limit" depending
// on the caller.
func (e Effective) Get(k Key) time.Duration {
	v, ok := e.values[k]
	if !ok {
		panic(fmt.Sprintf("settings: unknown key %q", k))
	}
	return v
}

// Record is the effective values as whole seconds keyed by name, for recording beside a decision.
func (e Effective) Record() map[string]int64 {
	out := make(map[string]int64, len(e.values))
	for k, v := range e.values {
		out[string(k)] = int64(v / time.Second)
	}
	return out
}
