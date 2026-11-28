// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"fmt"
	"slices"
	"time"
)

// Outcome is how one evaluation completed, as far as its schedule is concerned. A parked
// evaluation (the intent's lifecycle is no longer reconciled) and one whose epoch moved under it
// are not outcomes here: the first clears next_due_at and the second rolls back, so neither has a
// next delay to compute.
type Outcome string

const (
	// OutcomeRecorded is an evaluation that recorded a plan: drift, zero drift, an empty target,
	// a target over its ceiling, or a rejected target.
	OutcomeRecorded Outcome = "RECORDED"
	// OutcomeUnchanged is an evaluation whose inputs digest equals the last plan's.
	OutcomeUnchanged Outcome = "UNCHANGED"
	// OutcomeDiscarded is an evaluation whose observation did not hold still (a re-hash, count or
	// mid-walk rejection mismatch). It is retried at the evaluation interval, never "next tick".
	OutcomeDiscarded Outcome = "DISCARDED"
	// OutcomeDependencyFailure is an evaluation a dependency did not answer: transport, timeout,
	// SEAM_BUSY, SEAM_TIMEOUT, an unknown field or no token. It backs off.
	OutcomeDependencyFailure Outcome = "DEPENDENCY_FAILURE"
)

// NextDelaySeconds is the delay, in whole seconds, before an intent's next evaluation, given how
// this one completed, the interval the spec asks for, this evaluation's wall time and the stored
// backoff step (the number of dependency failures in a row before this one).
//
// A recorded, unchanged or discarded evaluation is next due after EffectiveIntervalSeconds of the
// spec's interval and the wall time. A dependency failure is next due after
// EffectiveIntervalSeconds of BackoffSeconds(step) and the wall time, so the duty cycle covers a
// failing evaluation too: a 20 s failing digest is next due no sooner than 200 s, whatever the
// step. The caller advances the step after a dependency failure and resets it after a recorded or
// unchanged evaluation; this function does neither.
//
// An interval outside [MinIntervalSeconds, MaxIntervalSeconds], a negative step and an outcome
// outside the vocabulary are errors, never a delay.
func NextDelaySeconds(outcome Outcome, minIntervalSeconds int64, wall time.Duration, step int32) (int64, error) {
	if minIntervalSeconds < MinIntervalSeconds || minIntervalSeconds > MaxIntervalSeconds {
		return 0, fmt.Errorf("next delay: interval %d s is outside [%d, %d]", minIntervalSeconds, MinIntervalSeconds, MaxIntervalSeconds)
	}
	if step < 0 {
		return 0, fmt.Errorf("next delay: backoff step %d is negative", step)
	}
	switch outcome {
	case OutcomeRecorded, OutcomeUnchanged, OutcomeDiscarded:
		return EffectiveIntervalSeconds(minIntervalSeconds, wall), nil
	case OutcomeDependencyFailure:
		backoff, err := BackoffSeconds(step)
		if err != nil {
			return 0, err
		}
		return EffectiveIntervalSeconds(backoff, wall), nil
	}
	return 0, fmt.Errorf("next delay: unknown outcome %q", outcome)
}

// BacklogReconciles is the number of reconciles it would take to plan every drifted line of d,
// each one planning what Chunk(d, maxLines, maxBytes) would plan of the lines still left. A drift
// with no lines needs 0. 10,000 lines of 128-byte tokens at MaxLinesPerReconcile and
// MaxChunkBytes need 2: a chunk of 8,128 lines, then one of 1,872.
//
// The bounds are Chunk's, and so are its refusals: maxLines outside [1, MaxLinesPerReconcile] or
// maxBytes outside [MaxTokenLen+1, MaxChunkBytes] is an error, and so is any line that would not
// fit a chunk on its own, since that line could never be planned and a count that leaves it out
// would read as a backlog that clears.
func BacklogReconciles(d Drift, maxLines, maxBytes int) (int64, error) {
	// Chunk of an empty drift checks the bounds and nothing else.
	if _, err := Chunk(Drift{}, maxLines, maxBytes); err != nil {
		return 0, fmt.Errorf("backlog: %w", err)
	}
	if len(d.Lines) == 0 {
		return 0, nil
	}
	lines := slices.Clone(d.Lines)
	slices.SortFunc(lines, func(a, b Line) int {
		switch {
		case a.DeviceID < b.DeviceID:
			return -1
		case a.DeviceID > b.DeviceID:
			return 1
		}
		return 0
	})
	reconciles := int64(1)
	inChunk, bytes := 0, 0
	for _, l := range lines {
		size := len(l.Token) + 1
		if size > maxBytes {
			return 0, fmt.Errorf("backlog: drifted line of device %d (%d bytes) does not fit maxBytes %d", l.DeviceID, size, maxBytes)
		}
		if inChunk == maxLines || bytes+size > maxBytes {
			reconciles++
			inChunk, bytes = 0, 0
		}
		inChunk++
		bytes += size
	}
	return reconciles, nil
}
