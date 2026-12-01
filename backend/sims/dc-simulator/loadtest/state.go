// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package loadtest

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// InvStateCaughtUp: every device the drive accepted an event for has a live-state projection
// whose lastActivityTime has reached that device's last accepted event (within stateSkewPad),
// within Profile.StateTimeout of the drive ending.
//
// It is the only invariant here that reads device-state, which consumes the resolved stream
// independently of event-management: a run can store every event within seconds and still
// leave the live state an hour behind, and ingest-completeness cannot see that.
//
// 🔴 IT IS A LAG GUARD, NOT A THROUGHPUT MEASUREMENT. At the CI tier's load the projection
// catches up within seconds on any build, so a pass there says the live state is not
// broken, not that it is fast. The time it took is reported (stateLagSeconds) so a heavier
// run can be compared across builds.
const InvStateCaughtUp = "state-caught-up"

// stateSkewPad absorbs clock skew between the driver host and the platform — the same
// allowance deriveWindow makes. A device clock that leads the server past its future-skew
// bound has its event time bounded down at resolution, and the projection then holds a
// little less than was sent.
const stateSkewPad = 5 * time.Second

// stateReadChunk bounds how many devices one read asks for.
const stateReadChunk = 200

// stateReader reads device-state for a set of tokens. presenceOracle is the one production
// reader — the presence harness's own query, which carries lastActivityTime — so the two
// harnesses read the projection one way. Abstracted so the wait is unit-testable against a
// scripted reader.
type stateReader interface {
	states(ctx context.Context, tokens []string) (map[string]deviceStateObs, error)
}

// StateResult is what AwaitState observed.
type StateResult struct {
	CaughtUp bool
	Devices  int // devices the drive accepted an event for
	Behind   int // devices not caught up at the last read
	// Example is one device still behind, with what was wanted and what was read.
	Example string
	Elapsed time.Duration // from the start of the wait
	Polls   int
	// Late is a deadline-bound wait (awaitStateBy) whose every device was caught up only
	// by a read that completed after the deadline: a fail, named as lateness.
	Late bool
}

// AwaitState polls until every device in want has a lastActivityTime at or after
// want[device]-stateSkewPad, or timeout passes. A device with no row is behind. A read error
// is a run error (fail closed), never "caught up". An EMPTY want is refused as an error:
// asserting nothing is not a pass. A poll of 0 tight-loops, for tests.
func AwaitState(ctx context.Context, r stateReader, want map[string]time.Time, poll, timeout time.Duration) (StateResult, error) {
	if len(want) == 0 {
		return StateResult{}, fmt.Errorf("no accepted events were recorded, so there is nothing to check the live state against")
	}
	tokens := make([]string, 0, len(want))
	for tok := range want {
		tokens = append(tokens, tok)
	}
	sort.Strings(tokens)

	start := time.Now()
	deadline := start.Add(timeout)
	res := StateResult{Devices: len(tokens)}
	for {
		res.Polls++
		behind, example, err := readBehind(ctx, r, tokens, want)
		if err != nil {
			res.Elapsed = time.Since(start)
			return res, err
		}
		res.Behind, res.Example, res.Elapsed = behind, example, time.Since(start)
		if behind == 0 {
			res.CaughtUp = true
			return res, nil
		}
		if time.Now().After(deadline) {
			return res, nil
		}
		if poll > 0 {
			select {
			case <-ctx.Done():
				return res, ctx.Err()
			case <-time.After(poll):
			}
		} else if ctx.Err() != nil {
			return res, ctx.Err()
		}
	}
}

// readBehind reads every token's live state once and counts the devices not yet at their
// last accepted event, naming the first one. A read error is returned, never "caught up".
func readBehind(ctx context.Context, r stateReader, tokens []string, want map[string]time.Time) (int, string, error) {
	behind, example := 0, ""
	for i := 0; i < len(tokens); i += stateReadChunk {
		chunk := tokens[i:min(i+stateReadChunk, len(tokens))]
		obs, err := r.states(ctx, chunk)
		if err != nil {
			return 0, "", fmt.Errorf("read the live state: %w", err)
		}
		for _, tok := range chunk {
			o := obs[tok]
			floor := want[tok].Add(-stateSkewPad)
			if o.Present && !o.LastActivity.IsZero() && !o.LastActivity.Before(floor) {
				continue
			}
			behind++
			if example == "" {
				got := "no device-state row"
				if o.Present {
					got = "lastActivityTime " + o.LastActivity.UTC().Format(time.RFC3339Nano)
					if o.LastActivity.IsZero() {
						got = "no lastActivityTime"
					}
				}
				example = fmt.Sprintf("%s: last accepted %s, %s", tok, want[tok].UTC().Format(time.RFC3339Nano), got)
			}
		}
	}
	return behind, example, nil
}

// awaitStateBy is the live-state wait against an ABSOLUTE deadline on clock: every device
// must be seen at its last accepted event by a read that COMPLETED at or before deadline.
// A read that finishes after the deadline cannot pass the check, however caught up it
// reads, and the wait ends after the first such read — so the time the caller took to
// start waiting (a long identity reconciliation, say) is charged against the deadline,
// never granted afresh. Lag is the completing read's time measured from end.
//
// A soak runs it CONCURRENTLY with its storage reconciliation, from the moment the drive
// ends, so a healthy run whose identity reads outlast the deadline is still observed in
// time rather than failed for having been looked at late.
func awaitStateBy(ctx context.Context, r stateReader, want map[string]time.Time, poll time.Duration,
	end, deadline time.Time, clock soakClock) (StateResult, time.Duration, error) {
	if len(want) == 0 {
		return StateResult{}, 0, fmt.Errorf("no accepted events were recorded, so there is nothing to check the live state against")
	}
	tokens := make([]string, 0, len(want))
	for tok := range want {
		tokens = append(tokens, tok)
	}
	sort.Strings(tokens)

	start := clock.Now()
	res := StateResult{Devices: len(tokens)}
	for {
		res.Polls++
		behind, example, err := readBehind(ctx, r, tokens, want)
		at := clock.Now()
		res.Elapsed = at.Sub(start)
		if err != nil {
			return res, at.Sub(end), err
		}
		res.Behind, res.Example = behind, example
		if behind == 0 && !at.After(deadline) {
			res.CaughtUp = true
			return res, at.Sub(end), nil
		}
		if !at.Before(deadline) {
			// Out of time: a read completing past the deadline is too late to count.
			res.Late = behind == 0
			return res, at.Sub(end), nil
		}
		next := at.Add(poll)
		if next.After(deadline) {
			next = deadline
		}
		if err := clock.SleepUntil(ctx, next); err != nil {
			return res, at.Sub(end), err
		}
	}
}

// StateInvariant turns the observation into the verdict. lag is how long after the drive
// ended the check finished.
func StateInvariant(res StateResult, lag time.Duration) Invariant {
	if res.CaughtUp {
		return Invariant{Name: InvStateCaughtUp, Passed: true,
			Detail: fmt.Sprintf("the live state of all %d devices reached their last accepted event %.0fs after the drive ended",
				res.Devices, lag.Seconds())}
	}
	if res.Late {
		return Invariant{Name: InvStateCaughtUp, Passed: false,
			Detail: fmt.Sprintf("LATE: the live state of all %d devices was seen at their last accepted event only %.0fs after the drive ended, past the deadline",
				res.Devices, lag.Seconds())}
	}
	return Invariant{Name: InvStateCaughtUp, Passed: false,
		Detail: fmt.Sprintf("BEHIND: %d of %d devices had not reached their last accepted event %.0fs after the drive ended (e.g. %s)",
			res.Behind, res.Devices, lag.Seconds(), res.Example)}
}
