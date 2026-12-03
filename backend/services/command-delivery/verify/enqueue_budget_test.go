// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// Added latency limits for tenants that have never held a claim: single p99 and batch p50.
const (
	ebSingleBudget = time.Millisecond
	ebBatchBudget  = 0.05
)

type ebStats struct {
	samples []time.Duration
	elapsed time.Duration
	workers int
	rounds  [][]time.Duration
	// asked is how many questions device-management answered during the arm's blocks.
	asked int64
}

func (s *ebStats) add(block []time.Duration, elapsed time.Duration) {
	s.samples = append(s.samples, block...)
	s.rounds = append(s.rounds, block)
	s.elapsed += elapsed
}

func ebQuantile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	i := int(float64(len(sorted))*q+0.999999) - 1
	return sorted[min(max(i, 0), len(sorted)-1)]
}

func ebSorted(samples []time.Duration) []time.Duration {
	out := append([]time.Duration(nil), samples...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s *ebStats) q(q float64) time.Duration { return ebQuantile(ebSorted(s.samples), q) }

func (s *ebStats) mean() time.Duration {
	if len(s.samples) == 0 {
		return 0
	}
	var sum time.Duration
	for _, d := range s.samples {
		sum += d
	}
	return sum / time.Duration(len(s.samples))
}

func (s *ebStats) rate() float64 {
	if s.elapsed <= 0 {
		return 0
	}
	return float64(len(s.samples)) / s.elapsed.Seconds()
}

func ebMs(d time.Duration) string { return fmt.Sprintf("%.3f", float64(d)/float64(time.Millisecond)) }

// compared is one interleaved off/on/off comparison.
type compared struct {
	offA, on, offB ebStats
}

// added is what evidence added at quantile q: the on arm against the mean of the two off arms.
func (c *compared) added(q float64) time.Duration {
	return c.on.q(q) - (c.offA.q(q)+c.offB.q(q))/2
}

// noise is how far the two off arms are from each other at quantile q.
func (c *compared) noise(q float64) time.Duration {
	d := c.offA.q(q) - c.offB.q(q)
	if d < 0 {
		d = -d
	}
	return d
}

// addedByRound is the per-round added latency at quantile q, sorted: its spread says how far
// the pooled figure can be trusted.
func (c *compared) addedByRound(q float64) []time.Duration {
	out := make([]time.Duration, 0, len(c.on.rounds))
	for r := range c.on.rounds {
		a, on, b := ebSorted(c.offA.rounds[r]), ebSorted(c.on.rounds[r]), ebSorted(c.offB.rounds[r])
		out = append(out, ebQuantile(on, q)-(ebQuantile(a, q)+ebQuantile(b, q))/2)
	}
	return ebSorted(out)
}

func (c *compared) addedPercent(q float64) float64 {
	baseline := (c.offA.q(q) + c.offB.q(q)) / 2
	return 100 * float64(c.added(q)) / float64(baseline)
}

func (c *compared) budgetVerdict(neverHeld, batch bool) (budget, verdict string) {
	if !neverHeld {
		return "n/a", "REPORT ONLY"
	}
	var ok bool
	if batch {
		budget = fmt.Sprintf("p50 +%.0f%%", 100*ebBatchBudget)
		ok = c.addedPercent(0.5) <= 100*ebBatchBudget
	} else {
		budget = "p99 +" + ebMs(ebSingleBudget) + " ms"
		// Both the pooled figure and the middle round must be inside the budget: one bad
		// evidence-off round can pull the pooled subtraction either way.
		by := c.addedByRound(0.99)
		ok = c.added(0.99) <= ebSingleBudget && by[len(by)/2] <= ebSingleBudget
	}
	if ok {
		return budget, "MET"
	}
	return budget, "MISSED"
}

func enforceEnqueueBudget(tb testing.TB, met bool) {
	tb.Helper()
	if !met {
		tb.Error("the evidence read costs more than its budget in at least one never-held scenario")
	}
}

func judgeEnqueueBudget(tb testing.TB, printf func(string, ...any), verdicts []string, failures int) {
	tb.Helper()
	printf("\n## Result\n\n")
	switch {
	case failures > 0:
		printf("NOT JUDGED: %d control or harness checks failed.\n", failures)
	case slices.Contains(verdicts, "MISSED"):
		printf("BUDGET MISSED in at least one never-held scenario (see the verdict column).\n")
		enforceEnqueueBudget(tb, false)
	default:
		printf("BUDGET MET in every never-held scenario.\n")
	}
}

func TestEnqueueBudgetControls(t *testing.T) {
	for _, tc := range []struct {
		name      string
		neverHeld bool
		batch     bool
		p50Added  time.Duration
		p99Added  time.Duration
		want      string
	}{
		{name: "never-held single at +1 ms p99", neverHeld: true, p99Added: time.Millisecond, want: "MET"},
		{name: "never-held single with +2 ms p99", neverHeld: true, p99Added: 2 * time.Millisecond, want: "MISSED"},
		{name: "never-held batch at +5% p50 with +60% p99", neverHeld: true, batch: true, p50Added: 500 * time.Microsecond, p99Added: 6 * time.Millisecond, want: "MET"},
		{name: "never-held batch with +10% p50", neverHeld: true, batch: true, p50Added: time.Millisecond, p99Added: time.Millisecond, want: "MISSED"},
		{name: "held single", p50Added: 4 * time.Millisecond, p99Added: 4 * time.Millisecond, want: "REPORT ONLY"},
		{name: "held batch", batch: true, p50Added: 5 * time.Millisecond, p99Added: 6 * time.Millisecond, want: "REPORT ONLY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const baseline = 10 * time.Millisecond
			off, on := make([]time.Duration, 100), make([]time.Duration, 100)
			for i := range off {
				off[i] = baseline
				on[i] = baseline + tc.p50Added
			}
			// With 100 samples, the two slowest samples set p99 and leave p50 unchanged.
			on[98], on[99] = baseline+tc.p99Added, baseline+tc.p99Added

			var c compared
			for range 3 {
				c.offA.add(off, 0)
				c.on.add(on, 0)
				c.offB.add(off, 0)
			}
			_, got := c.budgetVerdict(tc.neverHeld, tc.batch)
			if got != tc.want {
				t.Errorf("budget verdict = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestEnqueueBudgetProcessExit(t *testing.T) {
	const child = "DC_EB_TEST_PROCESS"
	if arm := os.Getenv(child); arm != "" {
		const baseline = 10 * time.Millisecond
		on := baseline
		if arm == "planted" {
			on += 5 * time.Millisecond
		}
		var c compared
		c.offA.add([]time.Duration{baseline}, baseline)
		c.on.add([]time.Duration{on}, on)
		c.offB.add([]time.Duration{baseline}, baseline)
		_, verdict := c.budgetVerdict(true, false)
		judgeEnqueueBudget(t, func(format string, args ...any) { fmt.Printf(format, args...) }, []string{"REPORT ONLY", verdict}, 0)
		return
	}
	for _, arm := range []string{"clean", "planted"} {
		t.Run(arm, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestEnqueueBudgetProcessExit$")
			cmd.Env = append(os.Environ(), child+"="+arm)
			out, err := cmd.CombinedOutput()
			if arm == "clean" {
				if err != nil || !strings.Contains(string(out), "BUDGET MET") {
					t.Fatalf("clean budget process failed: %v\n%s", err, out)
				}
				return
			}
			if _, failed := err.(*exec.ExitError); !failed || !strings.Contains(string(out), "BUDGET MISSED") ||
				!strings.Contains(string(out), "evidence read costs more than its budget") {
				t.Fatalf("planted enqueue latency must make the budget process exit non-zero: %v\n%s", err, out)
			}
		})
	}
}
