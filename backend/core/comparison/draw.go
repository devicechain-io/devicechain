// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package comparison plans and evaluates a single fixed paired device trial.
//
// Pattern-exempt: domain rules specific to paired device trials.
package comparison

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"
	"time"
)

// Metric fixes the endpoint before allocation. All values and tolerance use
// the same fixed-point scale, and loads have their own fixed-point scale.
type Metric struct {
	Name, Unit, LoadMetric, LoadUnit string
	HigherIsWorse                    bool
	Tolerance                        int64
}

// Reading summarizes one sealed window. Verified includes coverage, operating
// regime, metric provenance and exposure checks by the owner.
type Reading struct {
	Pin                            Pin
	Window                         Window
	SealedAt                       time.Time
	Product, Shift, Unit, LoadUnit string
	Value, Load                    int64
	Verified                       bool
}

type Device struct {
	Token, Site, Model, Profile, ConfirmedStart string
	SharedLoad, Interacting, ConcurrentChange   bool
	Before                                      Reading
}

type Pair struct{ Treated, Control Device }

type Exclusion struct{ Token, Reason string }

type Plan struct {
	metric Metric
	pairs  []Pair
	seed   uint64
}

func (p Plan) Pairs() []Pair { return slices.Clone(p.pairs) }

// Within 10% of the smaller magnitude, including equality at zero.
// Use wide arithmetic even for opposite ends of the signed range.
func closeEnough(a, b int64) bool {
	x, y := big.NewInt(a), big.NewInt(b)
	diff := new(big.Int).Sub(x, y)
	diff.Mul(diff.Abs(diff), big.NewInt(10))
	return diff.Cmp(x.Abs(x)) <= 0 && diff.Cmp(y.Abs(y)) <= 0
}

func (d Device) matches(other Device) bool {
	a, b := d.Before, other.Before
	return d.Site == other.Site && d.Model == other.Model && d.Profile == other.Profile &&
		d.ConfirmedStart == other.ConfirmedStart && a.Product == b.Product && a.Shift == b.Shift &&
		closeEnough(a.Load, b.Load) && closeEnough(a.Value, b.Value)
}

func (m Metric) exclusion(d Device) string {
	b := d.Before
	switch {
	case d.SharedLoad || d.Interacting:
		return "shared load or interacting device"
	case d.ConcurrentChange:
		return "concurrent change"
	case d.Site == "" || d.Model == "" || d.Profile == "" || d.ConfirmedStart == "":
		return "unverified starting conditions"
	case b.Unit != m.Unit || b.LoadUnit != m.LoadUnit:
		return "mixed units"
	case !b.sealed() || !b.Verified || b.Product == "" || b.Shift == "" || b.Load < 0:
		return "unverified baseline"
	}
	return ""
}

// ValidMeasurements requires a name and unit for each endpoint.
func (m Metric) ValidMeasurements() bool {
	return m.Name != "" && m.LoadMetric != "" && m.Unit != "" && m.LoadUnit != ""
}

// Draw uses first-fit in token order, before any allocation. The owner supplies
// one uniformly random seed after freezing the roster and persists the result
// for retries. Consume bits least significant first, one per completed pair.
// A 1 treats the earlier (waiting) token, a 0 treats the later token.
func Draw(devices []Device, size int, metric Metric, seed uint64) (Plan, []Exclusion, error) {
	if !slices.ContainsFunc(Table(), func(r Rule) bool { return r.Pairs == size }) {
		return Plan{}, nil, fmt.Errorf("choose 20, 40 or 60 pairs")
	}
	if !metric.ValidMeasurements() || metric.Tolerance < 0 {
		return Plan{}, nil, fmt.Errorf("invalid comparison metric or tolerance")
	}
	ordered := slices.SortedFunc(slices.Values(devices), func(a, b Device) int {
		return cmp.Compare(a.Token, b.Token)
	})
	var waiting []Device
	var excluded []Exclusion
	seen := make(map[uint64]bool)
	plan := Plan{metric: metric, seed: seed}
	for i, d := range ordered {
		id := d.Before.Pin
		if !id.Valid() || d.Token != id.Token || id.Tenant != ordered[0].Before.Pin.Tenant ||
			seen[id.DeviceID] || (i > 0 && d.Token == ordered[i-1].Token) {
			return Plan{}, nil, fmt.Errorf("missing or duplicate device identity or token")
		}
		seen[id.DeviceID] = true
		if !d.Before.Window.Valid() || d.Before.Window != ordered[0].Before.Window {
			return Plan{}, nil, fmt.Errorf("expected one common baseline window")
		}
		if reason := metric.exclusion(d); reason != "" {
			excluded = append(excluded, Exclusion{d.Token, reason})
			continue
		}
		if len(plan.pairs) == size {
			excluded = append(excluded, Exclusion{d.Token, "sample full"})
			continue
		}
		j := slices.IndexFunc(waiting, d.matches)
		if j < 0 {
			waiting = append(waiting, d)
			continue
		}
		partner := waiting[j]
		waiting = slices.Delete(waiting, j, j+1)
		if seed&1 == 1 {
			d, partner = partner, d
		}
		seed >>= 1
		plan.pairs = append(plan.pairs, Pair{d, partner})
	}
	for _, d := range waiting {
		excluded = append(excluded, Exclusion{d.Token, "unmatched"})
	}
	if len(plan.pairs) < size {
		return Plan{}, excluded, fmt.Errorf("found %d comparable pairs, need %d (minimum 20)", len(plan.pairs), size)
	}
	return plan, excluded, nil
}
