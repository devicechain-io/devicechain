// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import "time"

// Released engines checkpointed latches the alarm fold never applied. The fold (device-management
// alarm contributor) ignores an edge strictly older than the resolve it holds and lets that resolve
// win an equal-time raise, so a raise at or before the series' last emitted fall left the alarm
// CLEARED while the latch said raised, and the latch absorbed every later breach until the
// condition cleared and returned. Two shapes were written:
//
//   - EQUAL: v1.9.0 stamped a raise decided at the instant of the fall before it at that same
//     instant (every latching kind: Threshold, DeltaRate, CountWindow, Repeating, SlidingAgg,
//     Correlation, Connectivity). The raise was decided AFTER the fall, on the newest input, so the
//     latch is right and only its stamp is not: it is re-stamped one microsecond past the fall,
//     exactly as this engine stamps it (latch), and the raise is emitted again at that stamp so the
//     fold applies it. The kind's own state is untouched, so nothing needs re-arming.
//   - OLDER: v1.9.0 and v1.10.0 latched a bounded-late Threshold match strictly older than the
//     fall. The newest reading is the non-match that cleared it, so the series is unraised: the
//     latch goes as a dropped raise does (ClearRaised, which also ends a spent Duration run so the
//     next match re-arms its hold), and the next breach raises.
//
// The evidence is the series' last emitted fall: the lastFall section, or for a checkpoint that
// predates it the fall memo, read before anything prunes it. A released checkpoint whose memo had
// already expired when it was written carries neither, and its latch cannot be told from a healthy
// one here; it is left as it is (the release notes say what clears it).
//
// Recovery runs where a latch first meets its rule: at restore for the rules the engine is given,
// and at UpsertRule for a rule bound after it. A latch whose rule is unknown waits, with its
// evidence, which does not expire.

// latchOverFall reports whether key is latched by a raise the fold cannot apply: one at or before
// the series' last emitted fall (stale), whether it is strictly before it (older, else EQUAL),
// and that fall. A latch stamped strictly after its fall, or with no known fall, is not stale.
func (e *Engine) latchOverFall(key SeriesKey) (stale bool, older bool, floor time.Time) {
	raisedAt, ok := e.raised[key]
	if !ok {
		return false, false, time.Time{}
	}
	floor, ok = e.lastFall[key]
	if !ok || raisedAt.After(floor) {
		return false, false, time.Time{}
	}
	return true, raisedAt.Before(floor), floor
}

// recoverLatches recovers every latch whose rule the predicate selects (see the file note).
func (e *Engine) recoverLatches(rule func(id string) bool) {
	for key := range e.raised {
		r, known := e.rules[key.Rule]
		if !known || !rule(key.Rule) {
			continue
		}
		stale, older, floor := e.latchOverFall(key)
		switch {
		case !stale:
		case older:
			e.ClearRaised(key)
		default:
			input := e.raiseInput(key)
			at := floor.Add(time.Microsecond)
			e.raised[key] = at
			e.raiseInputs[key] = input
			e.out = append(e.out, e.stamp(Detection{RuleID: r.ID, Series: key.Series, Kind: r.Kind, At: at}))
		}
	}
}
