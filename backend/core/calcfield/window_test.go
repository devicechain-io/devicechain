// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"math/rand"
	"reflect"
	"strconv"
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
// readings received so far, some of them late, and a state kept and read back at every step with
// one that ran straight through.
func TestWindowStateMatchesTheValuesInTheWindow(t *testing.T) {
	type reading struct {
		at time.Time
		v  float64
	}
	rng := rand.New(rand.NewSource(7))
	const length = 10 * time.Minute
	stepOf := func(at time.Time) int64 { n, _ := windowStep(length, at); return n }
	newest := time.Date(1969, 12, 31, 23, 50, 0, 0, time.UTC) // across the epoch: steps must round down
	windows := NewWindows([]WindowRead{{WindowAvg, Window{"m", length}}, {WindowMin, Window{"m", length}},
		{WindowMax, Window{"m", length}}, {WindowLast, Window{"m", length}}, {WindowChange, Window{"m", length}}})
	state, kept := windows.New(), windows.New()
	var all []reading
	late, refused := 0, 0
	var end time.Time // the newest reading the windows were given
	for i := range 5000 {
		newest = newest.Add(time.Duration(rng.Intn(20000)) * time.Millisecond)
		if rng.Intn(200) == 0 {
			newest = newest.Add(2 * length)
		}
		at := newest
		if i > 0 && rng.Intn(5) == 0 {
			at = at.Add(-time.Duration(rng.Intn(12*60)) * time.Second)
			late++
		}
		v := float64(rng.Intn(1000))
		get := func(string) (string, bool) { return strconv.FormatFloat(v, 'g', -1, 64), true }
		if at.After(end) || i == 0 {
			end = at
		}
		tooLate := windows.Add(state, at, get)
		if again := windows.Add(kept, at, get); again != tooLate {
			t.Fatal("a state that was kept and read back takes other readings")
		}
		if held := stepOf(at) > stepOf(end)-WindowSteps; held == tooLate {
			t.Fatalf("reading %d, %s behind the newest: late=%v", i, end.Sub(at), tooLate)
		} else if held {
			all = append(all, reading{at, v})
		} else {
			refused++
		}
		data := windows.Append(nil, kept)
		if len(data) > windows.MaxSize() {
			t.Fatalf("%d bytes, above MaxSize %d", len(data), windows.MaxSize())
		}
		if err := windows.Decode(data, kept); err != nil {
			t.Fatal(err)
		}
		var in []reading
		for _, r := range all {
			if n := stepOf(r.at); n > stepOf(at)-WindowSteps && n <= stepOf(at) && n > stepOf(end)-WindowSteps {
				in = append(in, r)
			}
		}
		want := make([]*float64, len(windows.Reads))
		if len(in) > 0 {
			sum, lo, hi := 0.0, in[0].v, in[0].v
			first, last := in[0], in[0]
			for i, r := range in {
				sum, lo, hi = sum+r.v, min(lo, r.v), max(hi, r.v)
				if r.at.Before(first.at) {
					first = r
				}
				if i > 0 && !r.at.Before(last.at) {
					last = r
				}
			}
			avg, change := sum/float64(len(in)), last.v-first.v
			want = []*float64{&avg, &lo, &hi, &last.v, &change}
			if len(in) == 1 {
				want[4] = nil
			}
		}
		if got := windows.Values(state, at); !reflect.DeepEqual(got, want) {
			t.Fatalf("reading %d: got %v want %v", i, shown(got), shown(want))
		}
		if got := windows.Values(kept, at); !reflect.DeepEqual(got, want) {
			t.Fatalf("reading %d, kept and read back: got %v want %v", i, shown(got), shown(want))
		}
	}
	if late < 500 || refused < 20 {
		t.Fatalf("%d late, %d refused: the test covers too little", late, refused)
	}
}

func shown(v []*float64) []any {
	out := make([]any, len(v))
	for i, p := range v {
		if p != nil {
			out[i] = *p
		}
	}
	return out
}

func TestWindowRefusesWhatTheStoreCannotHold(t *testing.T) {
	var w WindowState
	if w.Add(time.Minute, time.Unix(0, 0), StoredMagnitude) || len(w) != 0 {
		t.Error("a value the store cannot hold must be refused")
	}
}

// What one device's windows can take up is what a limit is reckoned with, so a change here changes
// how many devices fit.
func TestWindowMaxSize(t *testing.T) {
	for want, fns := range map[int][]WindowFunc{291: {WindowAvg}, 1171: windowFuncs} {
		var reads []WindowRead
		for _, fn := range fns {
			reads = append(reads, WindowRead{fn, Window{"m", MaxWindow}})
		}
		if got := NewWindows(reads).MaxSize(); got != want {
			t.Errorf("%v: %d bytes, want %d", fns, got, want)
		}
	}
}

func TestKeptWindowsThatAreDamagedAreRefused(t *testing.T) {
	w := NewWindows([]WindowRead{{WindowAvg, Window{"m", time.Minute}}, {WindowLast, Window{"n", time.Minute}}})
	state := w.New()
	w.Add(state, time.Unix(1e9, 5), func(string) (string, bool) { return "3", true })
	data := w.Append(nil, state)
	for n := range data {
		if err := w.Decode(data[:n], w.New()); err == nil {
			t.Errorf("%d of %d bytes were accepted", n, len(data))
		}
	}
	if err := w.Decode(append(data, 0), w.New()); err == nil {
		t.Error("a byte too many was accepted")
	}
	if err := w.Decode([]byte{WindowSteps + 1}, w.New()); err == nil {
		t.Error("more steps than a window has were accepted")
	}
}
