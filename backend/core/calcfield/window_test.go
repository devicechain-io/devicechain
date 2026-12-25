// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"time"
)

var windowInputs = []Input{{"temp", Double}, {"n", Integer}, {"door", Boolean}, {"a-b", Double}, {"window", Double}}

func TestWindowReadsCompile(t *testing.T) {
	env, err := NewEnv(windowInputs)
	if err != nil {
		t.Fatal(err)
	}
	for expr, want := range map[string]string{
		`window.avg(temp, "10m")`:                                      `window.avg(temp, "10m")`,
		`temp - window.min(m.temp, "60m")`:                             `window.min(temp, "1h")`,
		`window.max(m["a-b"], "24h")`:                                  `window.max(m["a-b"], "24h")`,
		`window.change(n, "2h")`:                                       `window.change(n, "2h")`,
		`has(window.last(temp, "1m")) ? window.last(temp, "1m") : 0.0`: `window.last(temp, "1m")`,
		`window.last(window, "1m") + window`:                           `window.last(window, "1m")`,
	} {
		f, err := env.Compile(Definition{Key: "x", Expression: expr, Type: Double})
		if err != nil {
			t.Errorf("%s: %v", expr, err)
			continue
		}
		if w := f.Windows(); len(w) != 1 || w[0].String() != want {
			t.Errorf("%s: windows %v, want %s", expr, w, want)
		}
	}
	for expr, want := range map[string]string{
		`window.avg(temp, "10s")`:                "minutes or hours",
		`window.avg(temp, "0m")`:                 "minutes or hours",
		`window.avg(temp, "25h")`:                "maximum of 24h",
		`window.avg(temp + 1.0, "1h")`:           "reads one metric",
		`window.avg(temp, 10)`:                   "written out",
		`window.avg(door, "1h")`:                 "BOOLEAN",
		`window.avg(nope, "1h")`:                 "not a declared metric",
		`window.avg(temp, "1h") * device.scale`:  "cannot read device constants",
		`temp.avg(temp, "1h")`:                   "avg",
		`window.avg(window.avg(temp,"1h"),"1h")`: "reads one metric",
		`window.avg(temp,"1m")+window.avg(temp,"2m")+window.avg(temp,"3m")+window.avg(temp,"4m")+window.avg(temp,"5m")`: "maximum of 4",
	} {
		if _, err := env.Compile(Definition{Key: "x", Expression: expr, Type: Double}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error with %q", expr, err, want)
		}
	}
	noWindowKey, _ := NewEnv([]Input{{"temp", Double}})
	if _, err := noWindowKey.Compile(Definition{Key: "x", Expression: `window.sum(temp, "1h")`, Type: Double}); err == nil || !strings.Contains(err.Error(), "the time functions are") {
		t.Errorf("an unknown time function must name the ones there are, got %v", err)
	}
}

func TestWindowEval(t *testing.T) {
	env, _ := NewEnv(windowInputs)
	eval := func(expr string, vals ...Constant) Result {
		f, err := env.Compile(Definition{Key: "x", Expression: expr, Type: Double})
		if err != nil {
			t.Fatal(err)
		}
		s := env.Sample()
		defer s.Release()
		_, _ = s.Set("temp", "30")
		s.UseWindows(vals)
		return f.Eval(s)
	}
	avg := WindowRead{Func: WindowAvg, Window: Window{Metric: "temp", Length: 10 * time.Minute}}
	if r := eval(`temp - window.avg(temp, "10m")`, avg.Value(20)); r.Value != "10" {
		t.Errorf("got %+v", r)
	}
	if r := eval(`temp > 1.0 ? temp : window.avg(temp, "10m")`); r.Skip != SkipMissingInput {
		t.Errorf("an unguarded window with no value must be a missing input, got %+v", r)
	}
	if r := eval(`has(window.avg(temp, "10m")) ? window.avg(temp, "10m") : temp`); r.Value != "30" {
		t.Errorf("a guarded window with no value must take the default, got %+v", r)
	}
}

func TestPlanRefusesChainsThroughAWindow(t *testing.T) {
	p, err := NewPlan([]Input{{"temp", Double}, {"volt", Double}}, []Definition{
		{Key: "avg", Expression: `window.avg(temp, "10m")`, Type: Double},
		{Key: "over_calc", Expression: `window.max(twice, "10m")`, Type: Double},
		{Key: "reads_avg", Expression: `avg + 1.0`, Type: Double},
		{Key: "twice", Expression: `temp * 2.0`, Type: Double},
		{Key: "window_avg", Expression: `window.max(avg, "10m")`, Type: Double},
	})
	if err != nil {
		t.Fatal(err)
	}
	for key, runs := range map[string]bool{"avg": true, "over_calc": true, "twice": true, "reads_avg": false, "window_avg": false} {
		i, _ := p.StepIndex(key)
		if st := p.Step(i); (st.Formula != nil) != runs {
			t.Errorf("%s: runs=%v err=%v", key, st.Formula != nil, st.Err)
		}
	}
	// A reading of the windowed metric is the formula's; one of an unrelated metric is not.
	s := p.Env().Sample()
	i, _ := p.StepIndex("over_calc")
	_, _ = s.Set("volt", "1")
	if p.Applicable(s, i) {
		t.Error("a reading without the windowed metric is not the formula's")
	}
	_, _ = s.Set("temp", "1")
	if !p.Applicable(s, i) {
		t.Error("a reading of what the windowed metric is computed from is the formula's")
	}
}

// TestWindowStateMatchesTheValuesInTheWindow compares every function with a plain walk over the
// readings of the steps the window covers, and a state restored from JSON halfway with one that
// ran straight through.
func TestWindowStateMatchesTheValuesInTheWindow(t *testing.T) {
	type reading struct {
		at time.Time
		v  float64
	}
	rng := rand.New(rand.NewSource(7))
	const length = 10 * time.Minute
	at := time.Date(1969, 12, 31, 23, 50, 0, 0, time.UTC) // across the epoch: steps must round down
	var w WindowState
	var all []reading
	for i := range 3000 {
		at = at.Add(time.Duration(rng.Intn(20000)) * time.Millisecond)
		if rng.Intn(200) == 0 {
			at = at.Add(2 * length)
		}
		v := float64(rng.Intn(1000))
		all = append(all, reading{at, v})
		w.Add(length, at, v)
		if i == 1500 {
			data, _ := json.Marshal(w)
			w = nil
			if err := json.Unmarshal(data, &w); err != nil {
				t.Fatal(err)
			}
		}
		if len(w) > WindowSteps {
			t.Fatalf("%d buckets, above %d", len(w), WindowSteps)
		}
		var in []reading
		for _, r := range all {
			if windowStep(length, r.at) > windowStep(length, at)-WindowSteps {
				in = append(in, r)
			}
		}
		if oldest := at.Sub(in[0].at); oldest > length {
			t.Fatalf("a value %s old is in a window of %s", oldest, length)
		}
		sum, lo, hi := 0.0, in[0].v, in[0].v
		for _, r := range in {
			sum, lo, hi = sum+r.v, min(lo, r.v), max(hi, r.v)
		}
		for fn, want := range map[WindowFunc]float64{WindowAvg: sum / float64(len(in)), WindowMin: lo, WindowMax: hi,
			WindowLast: v, WindowChange: v - in[0].v} {
			got, ok := w.Value(fn, length, at)
			if ok != (fn != WindowChange || len(in) > 1) {
				t.Fatalf("%s: ok=%v over %d values", fn, ok, len(in))
			}
			if ok && got != want {
				t.Fatalf("reading %d %s: got %v want %v", i, fn, got, want)
			}
		}
	}
	if w.Empty(length, at) || !w.Empty(length, at.Add(length)) {
		t.Error("Empty must turn true once every step has left the window")
	}
	if w.Add(length, at, StoredMagnitude) {
		t.Error("a value the store cannot hold must be refused")
	}
}
