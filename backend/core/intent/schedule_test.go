// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// The schedule of one intent's evaluations: when the next one is due after each outcome, and how
// many reconciles a drift would take to clear.

func TestNextDelayAfterAGoodEvaluationIsTheEffectiveInterval(t *testing.T) {
	for _, o := range []Outcome{OutcomeRecorded, OutcomeUnchanged, OutcomeDiscarded} {
		cases := []struct {
			interval int64
			wall     time.Duration
			step     int32
			want     int64
		}{
			{300, 0, 0, 300},
			{300, 2 * time.Second, 0, 300},
			// Ten times the wall time, rounded up, once it passes the interval.
			{60, 7 * time.Second, 0, 70},
			{60, 7*time.Second + time.Millisecond, 0, 71},
			// The backoff step plays no part after an evaluation the seam answered.
			{300, 0, 9, 300},
			{MaxIntervalSeconds, time.Hour, 0, MaxIntervalSeconds},
		}
		for _, c := range cases {
			got, err := NextDelaySeconds(o, c.interval, c.wall, c.step)
			if err != nil {
				t.Fatalf("%s(%d, %s, %d): %v", o, c.interval, c.wall, c.step, err)
			}
			if got != c.want {
				t.Errorf("%s(%d, %s, %d) = %d, want %d", o, c.interval, c.wall, c.step, got, c.want)
			}
		}
	}
}

func TestNextDelayAfterADependencyFailureBacksOff(t *testing.T) {
	// From stored steps, never by waiting: 30 s doubling to 600 s, whatever the spec's interval.
	want := []int64{30, 60, 120, 240, 480, 600, 600, 600}
	for step, w := range want {
		got, err := NextDelaySeconds(OutcomeDependencyFailure, 3_600, 0, int32(step))
		if err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("step %d: delay %d, want %d", step, got, w)
		}
	}
	// A large step from a long outage is held at the cap, not overflowed.
	if got, err := NextDelaySeconds(OutcomeDependencyFailure, 60, 0, 1<<30); err != nil || got != BackoffMaxSeconds {
		t.Errorf("step 2^30: %d, %v; want %d", got, err, BackoffMaxSeconds)
	}
}

func TestADependencyFailureIsBoundByTheDutyCycle(t *testing.T) {
	// A 20 s failing digest is next due no sooner than 200 s at every step, so a failing seam is
	// occupied at most a tenth of the time even while the backoff is short.
	for step := int32(0); step < 8; step++ {
		got, err := NextDelaySeconds(OutcomeDependencyFailure, 60, 20*time.Second, step)
		if err != nil {
			t.Fatal(err)
		}
		backoff, _ := BackoffSeconds(step)
		want := max(backoff, 200)
		if got != want {
			t.Errorf("step %d: delay %d, want %d", step, got, want)
		}
		if got < 200 {
			t.Errorf("step %d: a 20 s failure is next due after %d s, sooner than 200 s", step, got)
		}
	}
}

func TestNextDelayRefusesWhatNoCorrectCallerPasses(t *testing.T) {
	bad := []struct {
		name     string
		outcome  Outcome
		interval int64
		step     int32
	}{
		{"unknown outcome", "PARKED", 300, 0},
		{"empty outcome", "", 300, 0},
		{"lower-case outcome", "recorded", 300, 0},
		{"interval below the floor", OutcomeRecorded, MinIntervalSeconds - 1, 0},
		{"interval above a day", OutcomeRecorded, MaxIntervalSeconds + 1, 0},
		{"zero interval on a failure", OutcomeDependencyFailure, 0, 0},
		{"negative step", OutcomeDependencyFailure, 300, -1},
		{"negative step on a good evaluation", OutcomeRecorded, 300, -1},
	}
	for _, b := range bad {
		if got, err := NextDelaySeconds(b.outcome, b.interval, time.Second, b.step); err == nil {
			t.Errorf("%s: answered %d, want an error", b.name, got)
		}
	}
	// The bounds themselves are accepted.
	for _, interval := range []int64{MinIntervalSeconds, MaxIntervalSeconds} {
		if _, err := NextDelaySeconds(OutcomeRecorded, interval, 0, 0); err != nil {
			t.Errorf("interval %d: %v", interval, err)
		}
	}
}

// chunkOracle counts reconciles the slow way: Chunk the lines left, drop what it planned, repeat.
func chunkOracle(d Drift, maxLines, maxBytes int) (int64, error) {
	left := d
	n := int64(0)
	for len(left.Lines) > 0 {
		c, err := Chunk(left, maxLines, maxBytes)
		if err != nil {
			return 0, err
		}
		planned := map[int64]bool{}
		for _, l := range c {
			planned[l.DeviceID] = true
		}
		var rest []Line
		for _, l := range left.Lines {
			if !planned[l.DeviceID] {
				rest = append(rest, l)
			}
		}
		left = Drift{Lines: rest}
		n++
	}
	return n, nil
}

func TestBacklogOfTheLargestFleetIsTwoReconciles(t *testing.T) {
	tokens := make([]string, MaxLinesPerReconcile)
	for i := range tokens {
		tokens[i] = fmt.Sprintf("%0128d", i)
	}
	d := driftOf(tokens)
	got, err := BacklogReconciles(d, MaxLinesPerReconcile, MaxChunkBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Fatalf("10,000 x 128-byte lines: %d reconciles, want 2", got)
	}
	first, err := Chunk(d, MaxLinesPerReconcile, MaxChunkBytes)
	if err != nil || len(first) != 8_128 {
		t.Fatalf("first chunk: %d lines, %v; want 8128", len(first), err)
	}
}

func TestBacklogCounts(t *testing.T) {
	cases := []struct {
		name     string
		d        Drift
		maxLines int
		maxBytes int
		want     int64
	}{
		{"no drift", Drift{}, 10, MaxChunkBytes, 0},
		{"one line", driftOf([]string{"a"}), 1, MaxChunkBytes, 1},
		{"lines bound exactly", driftOf([]string{"a", "b", "c", "d"}), 2, MaxChunkBytes, 2},
		{"lines bound plus one", driftOf([]string{"a", "b", "c", "d", "e"}), 2, MaxChunkBytes, 3},
		// 129 bytes is one 128-byte token and its separator: one line per chunk.
		{"bytes bound one line each", driftOf([]string{strings.Repeat("x", 128), strings.Repeat("y", 128)}), 10, 129, 2},
		// 130 bytes holds "aa\n" and the next 127-byte token does not fit beside it.
		{"bytes bound mixed", driftOf([]string{"aa", strings.Repeat("y", 127), "b"}), 10, 130, 2},
	}
	for _, c := range cases {
		got, err := BacklogReconciles(c.d, c.maxLines, c.maxBytes)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
		oracle, err := chunkOracle(c.d, c.maxLines, c.maxBytes)
		if err != nil || oracle != got {
			t.Errorf("%s: Chunk loop says %d (%v), BacklogReconciles %d", c.name, oracle, err, got)
		}
	}
}

func TestBacklogAgreesWithRepeatedChunk(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 3))
	for trial := 0; trial < 300; trial++ {
		n := r.IntN(400)
		lines := make([]Line, n)
		ids := r.Perm(n * 3)
		for i := range lines {
			// Unsorted ids, so the count must follow Chunk's ascending order, not the input's.
			lines[i] = Line{DeviceID: int64(ids[i]) + 1, Token: strings.Repeat("t", 1+r.IntN(MaxTokenLen))}
		}
		d := Drift{Lines: lines}
		maxLines := 1 + r.IntN(50)
		maxBytes := MaxTokenLen + 1 + r.IntN(2_000)
		got, err := BacklogReconciles(d, maxLines, maxBytes)
		if err != nil {
			t.Fatalf("trial %d: %v", trial, err)
		}
		want, err := chunkOracle(d, maxLines, maxBytes)
		if err != nil {
			t.Fatalf("trial %d oracle: %v", trial, err)
		}
		if got != want {
			t.Fatalf("trial %d (%d lines, maxLines %d, maxBytes %d): %d reconciles, Chunk loop says %d",
				trial, n, maxLines, maxBytes, got, want)
		}
	}
}

// TestBacklogOracleCanDisagree is the negative control for the agreement test above: a counter
// that ignores the byte bound must be told apart from Chunk by the same oracle, or the agreement
// test proves nothing.
func TestBacklogOracleCanDisagree(t *testing.T) {
	linesOnly := func(d Drift, maxLines int) int64 { return int64((len(d.Lines) + maxLines - 1) / maxLines) }
	d := driftOf([]string{strings.Repeat("x", 128), strings.Repeat("y", 128)})
	want, err := chunkOracle(d, 10, 129)
	if err != nil {
		t.Fatal(err)
	}
	if linesOnly(d, 10) == want {
		t.Fatalf("a byte-blind counter agrees with the Chunk loop (%d); the oracle cannot see the byte bound", want)
	}
}

func TestBacklogRefusesWhatChunkRefuses(t *testing.T) {
	d := driftOf([]string{"a"})
	for _, b := range []struct {
		name               string
		maxLines, maxBytes int
	}{
		{"zero lines", 0, MaxChunkBytes},
		{"too many lines", MaxLinesPerReconcile + 1, MaxChunkBytes},
		{"too few bytes", 1, MaxTokenLen},
		{"too many bytes", 1, MaxChunkBytes + 1},
	} {
		if got, err := BacklogReconciles(d, b.maxLines, b.maxBytes); err == nil {
			t.Errorf("%s: answered %d, want an error", b.name, got)
		}
		// Bad bounds are refused even when there is nothing to count.
		if got, err := BacklogReconciles(Drift{}, b.maxLines, b.maxBytes); err == nil {
			t.Errorf("%s, empty drift: answered %d, want an error", b.name, got)
		}
	}
	// A line that fits no chunk anywhere in the drift is refused, not left out of the count.
	tooLong := driftOf([]string{"a", "b", strings.Repeat("z", MaxTokenLen+1)})
	if got, err := BacklogReconciles(tooLong, 10, MaxTokenLen+1); err == nil {
		t.Errorf("an unplannable third line: answered %d, want an error", got)
	}
}
