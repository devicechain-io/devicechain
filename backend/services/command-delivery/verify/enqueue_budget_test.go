// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
)

const (
	ebOperationBudget = 200 * time.Microsecond
	ebBudgetRounds    = 3
	ebBudgetSamples   = 1000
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
	q := ebBudgetQuantile(batch)
	budget = fmt.Sprintf("p%.0f +%s ms", 100*q, ebMs(ebOperationBudget))
	for _, arm := range []*ebStats{&c.offA, &c.on, &c.offB} {
		if len(arm.rounds) != ebBudgetRounds {
			return budget, "MISSED"
		}
		for _, round := range arm.rounds {
			if len(round) < ebBudgetSamples {
				return budget, "MISSED"
			}
		}
	}
	if by := c.addedByRound(q); by[ebBudgetRounds/2] <= ebOperationBudget {
		return budget, "MET"
	}
	return budget, "MISSED"
}

func ebBudgetQuantile(batch bool) float64 {
	if batch {
		return 0.5
	}
	return 0.99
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
		{name: "never-held single at +0.2 ms p99", neverHeld: true, p99Added: 200 * time.Microsecond, want: "MET"},
		{name: "never-held single at +0.5 ms p99", neverHeld: true, p99Added: 500 * time.Microsecond, want: "MISSED"},
		{name: "never-held batch at +0.2 ms p50", neverHeld: true, batch: true, p50Added: 200 * time.Microsecond, p99Added: 6 * time.Millisecond, want: "MET"},
		{name: "never-held batch at +0.5 ms p50", neverHeld: true, batch: true, p50Added: 500 * time.Microsecond, p99Added: 6 * time.Millisecond, want: "MISSED"},
		{name: "held single", p50Added: 4 * time.Millisecond, p99Added: 4 * time.Millisecond, want: "REPORT ONLY"},
		{name: "held batch", batch: true, p50Added: 5 * time.Millisecond, p99Added: 6 * time.Millisecond, want: "REPORT ONLY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const baseline = 10 * time.Millisecond
			off, on := make([]time.Duration, 1000), make([]time.Duration, 1000)
			for i := range off {
				off[i] = baseline
				on[i] = baseline + tc.p50Added
			}
			// The slowest 11 samples set p99 and leave p50 unchanged.
			for i := 989; i < len(on); i++ {
				on[i] = baseline + tc.p99Added
			}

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

func TestEvidenceBudgetUsesMedianOfThreeFullRounds(t *testing.T) {
	const baseline = 10 * time.Millisecond
	var c compared
	for _, delay := range []time.Duration{100 * time.Microsecond, 200 * time.Microsecond, 2 * time.Millisecond} {
		off, on := make([]time.Duration, 1000), make([]time.Duration, 1000)
		for i := range off {
			off[i], on[i] = baseline, baseline+delay
		}
		c.offA.add(off, 0)
		c.on.add(on, 0)
		c.offB.add(off, 0)
	}
	if _, got := c.budgetVerdict(true, false); got != "MET" {
		t.Fatalf("median round is within budget, got %s", got)
	}
	c.on.rounds[0] = c.on.rounds[0][:999]
	if _, got := c.budgetVerdict(true, false); got != "MISSED" {
		t.Fatalf("an undersampled round cannot meet the budget, got %s", got)
	}
}

func TestEvidenceBudgetDispatchOperations(t *testing.T) {
	db := putest.NewSQLiteDB(t, &model.CommandDispatchAttempt{}, &model.CommandGatewayDispatch{}, &model.Command{}, &model.CommandBatch{}, &model.DeviceGate{}, &model.DeviceGateSync{},
		&controljournal.Row{})
	h := &ebHarness{tb: t, api: model.NewApi(&rdb.RdbManager{Database: db})}
	ctx := h.caller("budget")
	h.api.ControlJournal = controljournal.New(nil, h.api.RDB, controljournal.StageCommandDispatch, nil)
	t.Cleanup(func() { _ = h.api.ControlJournal.Close(context.Background()) })
	want := map[string]bool{"MarkSent": false, "ConfirmDispatch (nonce rotation)": true}
	var effects []string
	for _, op := range ebDispatchOperations {
		t.Run(op.name, func(t *testing.T) {
			sent, expected := want[op.name]
			require.True(t, expected)
			delete(want, op.name)
			cmd := h.seedDispatchCommands(ctx, "reboot", op, 1)[0]
			require.Equal(t, sent, cmd.DispatchNonce.Valid)
			nonce, won, err := op.run(h.api, ctx, &cmd)
			require.NoError(t, err)
			require.True(t, won)
			require.NotEmpty(t, nonce)
			require.NotEqual(t, cmd.DispatchNonce.String, nonce)
			var stored model.Command
			require.NoError(t, h.api.RDB.DB(ctx).First(&stored, cmd.ID).Error)
			require.Equal(t, model.CommandSent.String(), stored.Status)
			require.Equal(t, nonce, stored.DispatchNonce.String)
			effects = append(effects, cmd.Token+"/"+nonce)
		})
	}
	require.Empty(t, want, "both dispatch writes must be benchmarked")
	require.NoError(t, h.api.ControlJournal.Close(ctx))
	var recorded []string
	require.NoError(t, h.api.RDB.DB(ctx).Model(&controljournal.Row{}).
		Where("stage = ?", controljournal.StageCommandDispatch).Pluck("effect_id", &recorded).Error)
	require.ElementsMatch(t, effects, recorded)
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
		offBlock, onBlock := make([]time.Duration, 1000), make([]time.Duration, 1000)
		for i := range offBlock {
			offBlock[i], onBlock[i] = baseline, on
		}
		for range 3 {
			c.offA.add(offBlock, baseline)
			c.on.add(onBlock, on)
			c.offB.add(offBlock, baseline)
		}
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
