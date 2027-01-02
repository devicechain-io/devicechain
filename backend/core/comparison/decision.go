// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import "math/big"

type Verdict string

const (
	CannotTell    Verdict = "cannot tell"
	Stop          Verdict = "stop"
	MayBeReviewed Verdict = "may be reviewed"
)

type Observation struct {
	Reading
	Silent     bool // confirmed absence throughout the window, distinct from missing evidence
	Incomplete bool // reports present, insufficient interval coverage
}

type Result struct {
	Verdict
	Rule
	Worse                          int
	WorseTokens                    []string // treated devices in draw order, including silence
	MissingTreated, MissingControl int
	Reasons                        []Exclusion
	Interval95                     *Interval // only for a complete, comparable sample
}

func (r *Result) hold(token, reason string) {
	r.Reasons = append(r.Reasons, Exclusion{token, reason})
}

func (r *Result) worse(token string) {
	r.Worse++
	r.WorseTokens = append(r.WorseTokens, token)
}

func (r *Result) check(d Device, after map[string]Observation, treated bool, window Window) (Observation, bool) {
	a, found := after[d.Token]
	b := d.Before
	switch {
	case !found:
		r.hold(d.Token, "missing evidence")
	case a.Identity != b.Identity:
		r.hold(d.Token, "changed device")
	case a.Window != window || !a.sealed():
		r.hold(d.Token, "wrong observation window")
	case a.Silent:
		r.hold(d.Token, "silent device")
		if treated {
			r.worse(d.Token)
		}
	case a.Incomplete:
		r.hold(d.Token, "incomplete interval coverage")
	case a.Unit != b.Unit || a.LoadUnit != b.LoadUnit:
		r.hold(d.Token, "mixed units")
	case a.Product != b.Product || a.Shift != b.Shift:
		r.hold(d.Token, "changed product or shift")
	case !a.Verified || a.Load < 0:
		r.hold(d.Token, "unverified regime or incomplete evidence")
	default:
		return a, true
	}
	if !found || a.Silent || a.Incomplete {
		if treated {
			r.MissingTreated++
		} else {
			r.MissingControl++
		}
	}
	return a, false
}

// Decide evaluates every assigned pair once against the frozen baseline.
// after is keyed by token. Each reading must also prove its frozen identity.
func (p Plan) Decide(exposure Exposure, after map[string]Observation) Result {
	r := Result{Verdict: CannotTell}
	for _, rule := range Table() {
		if rule.Pairs == len(p.pairs) {
			r.Rule = rule
		}
	}
	window, err := p.AfterWindow(exposure)
	if err != nil {
		r.hold("", err.Error())
		return r
	}
	for _, pair := range p.pairs {
		t, okT := r.check(pair.Treated, after, true, window)
		c, okC := r.check(pair.Control, after, false, window)
		if !okT || !okC {
			continue
		}
		if !closeEnough(t.Load, c.Load) {
			r.hold(pair.Treated.Token, "throughput diverged")
			continue
		}
		dt := new(big.Int).Sub(big.NewInt(t.Value), big.NewInt(pair.Treated.Before.Value))
		dc := new(big.Int).Sub(big.NewInt(c.Value), big.NewInt(pair.Control.Before.Value))
		harm := dt.Sub(dt, dc)
		if !p.metric.HigherIsWorse {
			harm.Neg(harm)
		}
		if harm.Cmp(big.NewInt(p.metric.Tolerance)) > 0 {
			r.worse(pair.Treated.Token)
		}
	}
	if len(r.Reasons) != 0 {
		return r
	}
	r.Interval95 = &Interval{1 - upper(r.Pairs, r.Pairs-r.Worse), upper(r.Pairs, r.Worse)}
	r.Verdict = Stop
	if r.Worse <= r.MaxWorse {
		r.Verdict = MayBeReviewed
	}
	return r
}
