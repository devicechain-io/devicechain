// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import (
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"testing"
	"time"
)

var metric = Metric{"energy", "Wh", "output", "items", true, 5}

func roster(n int) []Device {
	devices := make([]Device, n)
	for i := range devices {
		id := fmt.Sprintf("fixture-%03d", i)
		pin := Identity{
			Tenant: Tenant{"fixture", time.Unix(123, 0).UTC(), true}, Token: id,
			DeviceID: uint64(i + 1), Incarnation: uint64(i + 1), GenerationKnown: true,
		}
		window := Window{time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
		before := Reading{pin, window, window.SealAfter(), "juice", "day", "Wh", "items", 100, 100, true}
		devices[i] = Device{Token: id, Site: "mill", Model: "fan", Profile: "small", ConfirmedStart: "old", Before: before}
	}
	return devices
}

func trial(t *testing.T, n int, m Metric) (Plan, Exposure, map[string]Observation) {
	t.Helper()
	devices := roster(2 * n)
	plan, _, err := Draw(devices, n, m, 7)
	if err != nil {
		t.Fatal(err)
	}
	e := Exposure{devices[0].Before.SealedAt, make(map[Identity]time.Time)}
	for _, pair := range plan.Pairs() {
		e.Confirmed[pair.Treated.Before.Identity] = e.Dispatch.Add(time.Hour)
	}
	window, err := plan.AfterWindow(e)
	if err != nil {
		t.Fatal(err)
	}
	after := make(map[string]Observation)
	for _, d := range devices {
		d.Before.Window, d.Before.SealedAt = window, window.SealAfter()
		after[d.Token] = Observation{Reading: d.Before}
	}
	return plan, e, after
}

func TestGoldenRisks(t *testing.T) {
	want := []struct {
		n, k       int
		stop, pass string
	}{
		{20, 2, "0.32307319481053396429", "0.03548313229846868371"},
		{40, 6, "0.0995164239655510953957503002544012017777", "0.0237609464125402047972177952635248022223"},
		{60, 10, "0.034209123078733038723169185502628904794756353258871111396695", "0.013877850182322554226846563945933080195443740777844161351305"},
	}
	got := Table()
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i, w := range want {
		r := got[i]
		if r.Pairs != w.n || r.MaxWorse != w.k || r.FalseStop.FloatString(w.n) != w.stop ||
			r.FalsePass.FloatString(w.n) != w.pass || r.FalsePass.Cmp(big.NewRat(1, 20)) > 0 {
			t.Errorf("wrong calibration %+v", r)
		}
	}
}

func TestPassingBoundary(t *testing.T) {
	// Independent binomial tail inversions rounded to twelve decimal places.
	for _, tc := range []struct {
		n, limit int
		bounds   [3]Interval
	}{
		{20, 2, [3]Interval{{0.001265089498, 0.248732762772}, {0.012348527170, 0.316982714019}, {0.032070937185, 0.378926826545}}},
		{40, 6, [3]Interval{{0.041859626139, 0.268032917362}, {0.057102258155, 0.298352666840}, {0.073382729352, 0.327790133362}}},
		{60, 10, [3]Interval{{0.070956195257, 0.265740447757}, {0.082928810159, 0.285219254829}, {0.095235822917, 0.304396054741}}},
	} {
		plan, e, after := trial(t, tc.n, metric)
		for i, bounds := range tc.bounds {
			k := tc.limit - 1 + i
			var tokens []string
			for _, pair := range plan.Pairs()[:k] {
				token := pair.Treated.Token
				a := after[token]
				a.Value = pair.Treated.Before.Value + metric.Tolerance + 1
				after[token] = a
				tokens = append(tokens, token)
			}
			want := MayBeReviewed
			if k > tc.limit {
				want = Stop
			}
			r := plan.Decide(e, after)
			if r.Verdict != want || r.Worse != k || r.Pairs != tc.n || r.MaxWorse != tc.limit ||
				!slices.Equal(r.WorseTokens, tokens) || len(r.Reasons) != 0 || r.Interval95 == nil ||
				math.Abs(r.Interval95.Low-bounds.Low) > 1e-12 || math.Abs(r.Interval95.High-bounds.High) > 1e-12 {
				t.Errorf("%d worse of %d: want %s, got %+v", k, tc.n, want, r)
			}
		}
	}
}

func TestDrawReplay(t *testing.T) {
	devices := roster(44)
	devices[0].SharedLoad = true
	devices[1].Interacting = true
	devices[2].Site = "elsewhere"
	plan, excluded, err := Draw(devices, 20, metric, 1)
	if err != nil || len(excluded) != 4 || excluded[3] != (Exclusion{"fixture-002", "unmatched"}) {
		t.Fatal(excluded, err)
	}
	slices.Reverse(devices)
	retry, skipped, err := Draw(devices, 20, metric, 1)
	if err != nil || !reflect.DeepEqual(plan, retry) || !slices.Equal(excluded, skipped) {
		t.Fatal("reordered retry changed draw", err)
	}
	other, _, err := Draw(devices, 20, metric, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, pair := range plan.pairs {
		flipped := other.pairs[i]
		if (i < 2 && pair.Treated != flipped.Control) || (i >= 2 && pair != flipped) {
			t.Fatal("seed bit must only swap its own pair", i)
		}
	}
}

func TestAdmission(t *testing.T) {
	for _, change := range []func(*Device){
		func(d *Device) { d.Profile = "large" },
		func(d *Device) { d.Model = "motor" },
		func(d *Device) { d.ConfirmedStart = "" },
		func(d *Device) { d.Before.Product = "tea" },
		func(d *Device) { d.Before.Shift = "night" },
		func(d *Device) { d.Before.Load = 111 },
		func(d *Device) { d.Before.Value = 111 },
		func(d *Device) { d.Before.Unit = "kWh" },
		func(d *Device) { d.Token = "fixture-001" },
		func(d *Device) { d.Before.Identity.Token = "fixture-001" },
	} {
		devices := roster(40)
		change(&devices[0])
		if _, _, err := Draw(devices, 20, metric, 0); err == nil {
			t.Fatal("accepted", devices[0])
		}
	}
	if _, _, err := Draw(roster(38), 19, metric, 0); err == nil {
		t.Fatal("allowed fewer than 20 pairs")
	}
}

func TestSilentTreated(t *testing.T) {
	p, e, after := trial(t, 20, metric)
	id := p.Pairs()[0].Treated.Token
	a := after[id]
	a.Silent = true
	after[id] = a
	r := p.Decide(e, after)
	if r.Verdict != CannotTell || r.Worse != 1 || r.Pairs != 20 || r.MissingTreated != 1 || r.Interval95 != nil {
		t.Fatalf("silence must count and hold: %+v", r)
	}
}

func TestCannotTell(t *testing.T) {
	p, e, after := trial(t, 20, metric)
	id := p.Pairs()[0].Control.Token
	b := after[id]
	for _, edit := range []func(*Observation){
		func(a *Observation) { a.Identity.Token = "replacement" },
		func(a *Observation) { a.Window.Start = a.Window.Start.Add(-time.Hour) },
		func(a *Observation) { a.SealedAt = a.Window.End() },
		func(a *Observation) { a.Unit = "kWh" },
		func(a *Observation) { a.LoadUnit = "boxes" },
		func(a *Observation) { a.Product = "water" },
		func(a *Observation) { a.Shift = "night" },
		func(a *Observation) { a.Load = 111 },
		func(a *Observation) { a.Verified = false },
		func(a *Observation) { a.Silent = true },
	} {
		a := b
		edit(&a)
		after[id] = a
		r := p.Decide(e, after)
		if r.Verdict != CannotTell || len(r.Reasons) != 1 || r.Reasons[0].Reason == "" || r.Worse != 0 || r.Interval95 != nil {
			t.Fatalf("expected hold for %+v, got %+v", a, r)
		}
	}
	delete(after, id)
	if r := p.Decide(e, after); r.Verdict != CannotTell || r.MissingControl != 1 || r.Pairs != 20 {
		t.Fatalf("missing control: %+v", r)
	}
	if (Plan{}).Decide(Exposure{}, nil).Verdict != CannotTell {
		t.Fatal("accepted missing plan")
	}
}

func TestPairedChangeAndInterval(t *testing.T) {
	m := metric
	m.HigherIsWorse = false
	p, e, after := trial(t, 60, m)
	for i, pair := range p.Pairs() {
		a, b := after[pair.Treated.Token], after[pair.Control.Token]
		a.Value, b.Value = 105, 110
		if i < 15 {
			a.Value--
		}
		after[pair.Treated.Token], after[pair.Control.Token] = a, b
	}
	r := p.Decide(e, after)
	if r.Worse != 15 || r.Verdict != Stop || math.Abs(r.Interval95.Low-0.147186) > 0.00001 || math.Abs(r.Interval95.High-0.378596) > 0.00001 {
		t.Fatalf("15/60: %+v, interval %+v", r, r.Interval95)
	}
}
