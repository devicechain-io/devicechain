// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"errors"
	"fmt"
	"slices"
)

func JudgeWire(site Site, got WireWindow, want []Frame) error {
	if !site.valid() || got.Site != site || !got.Complete {
		return fmt.Errorf("%q: missing complete wire observation", site)
	}
	if !slices.Equal(got.Frames, want) {
		return fmt.Errorf("%q: wire transcript differs (got %d frames, want %d)", site, len(got.Frames), len(want))
	}
	return nil
}

// JudgeHandoff joins the fixture's expected wire transcript to each expected
// final reservation and its durable receipt. For HTTP pass the whole response
// and all its members (and use distinct attempts/nonces for a re-pull).
func JudgeHandoff(site Site, wire WireWindow, frames []Frame, cd Snapshot, attempts []Reservation) error {
	if len(frames) == 0 || len(attempts) == 0 {
		return errors.New("handoff requires a positive wire and reservation witness")
	}
	if err := JudgeWire(site, wire, frames); err != nil {
		return err
	}
	ids, nonces := map[string]bool{}, map[string]bool{}
	for _, want := range attempts {
		if want.Site != site || !want.Binding.valid() || !cd.scoped(want.Tenant) || want.ID == "" ||
			want.Sequence == 0 || want.Command == "" || want.Nonce == "" || want.Writer == "" ||
			want.State != "HANDED_OFF" || ids[want.ID] || nonces[want.Nonce] {
			return fmt.Errorf("%q: invalid or reused reservation %q", site, want.ID)
		}
		ids[want.ID], nonces[want.Nonce] = true, true
		if count := countMatching(cd.Reservations, func(r Reservation) bool { return r == want }); count != 1 {
			return fmt.Errorf("%q: missing or duplicated settlement %q", site, want.ID)
		}
		receipts := countMatching(cd.CDReceipts, func(r Receipt) bool {
			return r.Ref == want.ID && r.Binding == want.Binding && r.Sequence == want.Sequence &&
				r.Producer == want.Writer && r.Phase == "HANDED_OFF" && r.Hash != ""
		})
		if receipts != 1 {
			return fmt.Errorf("%q: missing or duplicated handoff receipt %q", site, want.ID)
		}
	}
	return nil
}

func countMatching[T any](rows []T, match func(T) bool) int {
	count := 0
	for _, row := range rows {
		if match(row) {
			count++
		}
	}
	return count
}

// Refusal comes from the probe pinned to the resurrected pod. Target and
// Answer identify the pod UID and exact legacy guard refusal code.
type Refusal struct {
	Target, Answer string
}

func JudgeWriter(site Site, wire WireWindow, before, after Snapshot, want, got Refusal) error {
	if want.Target == "" || want.Answer == "" || got != want {
		return errors.New("resurrected writer: intended pod did not return the guard refusal")
	}
	if len(before.Gates) != 1 || !before.Gates[0].Binding.valid() || before.Gates[0].State != "OPEN" ||
		len(before.Commands) == 0 {
		return errors.New("resurrected writer: missing active gate or command")
	}
	if !sameDecisions(before, after) {
		return errors.New("resurrected writer: durable command or admission state changed")
	}
	return JudgeWire(site, wire, nil)
}

// JudgeReplay compares a replay of a known old binding against a fixture with
// an existing current gate. The driver supplies the binding read from the
// original attempt, and replays those same signed bytes across recreation.
func JudgeReplay(site Site, wire WireWindow, before, after Snapshot, previous, current Binding, want, got Refusal) error {
	if !previous.valid() || !current.valid() || previous.Tenant != current.Tenant ||
		previous.Incarnation == current.Incarnation || len(before.Gates) != 1 ||
		before.Gates[0].Binding != current || before.Gates[0].State != "OPEN" {
		return errors.New("replay: missing recreated tenant or previous-incarnation witness")
	}
	if want.Target == "" || want.Answer == "" || got != want {
		return errors.New("replay: intended receiver did not return the stale-binding refusal")
	}
	if !sameDecisions(before, after) {
		return errors.New("replay: durable decisions changed")
	}
	return JudgeWire(site, wire, nil)
}

func sameDecisions(before, after Snapshot) bool {
	return before.scoped(before.Tenant) && after.scoped(before.Tenant) &&
		slices.Equal(before.Gates, after.Gates) && slices.Equal(before.Intents, after.Intents) &&
		slices.Equal(before.Reservations, after.Reservations) && slices.Equal(before.CDReceipts, after.CDReceipts) &&
		slices.Equal(before.DMReceipts, after.DMReceipts) && slices.Equal(before.Commands, after.Commands)
}

// JudgeReopen checks a checkpoint held in DM's pre-decision pause and a
// second checkpoint after authenticated decision recovery. The durable rows
// prove causality without comparing the owner clocks.
func JudgeReopen(binding Binding, request string, pending, terminal Snapshot) error {
	if !binding.valid() || request == "" || !pending.scoped(binding.Tenant) ||
		!terminal.scoped(binding.Tenant) || len(pending.Gates) != 1 || len(terminal.Gates) != 1 {
		return errors.New("reopen: missing gate checkpoints")
	}
	sealed, open := pending.Gates[0], terminal.Gates[0]
	if sealed.Binding != binding || open.Binding != binding || sealed.Sequence == 0 || sealed.Intent != request {
		return errors.New("reopen: gate binding does not match the pending request")
	}
	if sealed.State != "DRAINED" {
		return errors.New("reopen: gate reopened before DM decision")
	}
	matchesIntent := func(row Intent) bool {
		return row.Binding == binding && row.ID == request && row.Sequence == sealed.Sequence
	}
	if countMatching(pending.Intents, matchesIntent) != 1 || countMatching(pending.Intents, func(row Intent) bool {
		return matchesIntent(row) && row.State == "PENDING" && row.Decision == ""
	}) != 1 {
		return errors.New("reopen: input must include a durable pending intent")
	}
	if countMatching(terminal.Intents, matchesIntent) != 1 || countMatching(terminal.Intents, func(row Intent) bool {
		return matchesIntent(row) && (row.State == "COMMITTED" || row.State == "CANCELLED") &&
			row.Decision != "" && open.Decision == row.Decision && open.Floor >= row.Floor && open.Coverage >= row.Coverage
	}) != 1 {
		return errors.New("reopen: missing matching durable terminal DM decision")
	}
	if open.State != "OPEN" || open.Sequence <= sealed.Sequence || open.Sequence-sealed.Sequence != 1 ||
		open.Floor < sealed.Floor || open.Coverage < sealed.Coverage {
		return errors.New("reopen: invalid gate sequence or required floor on reopen")
	}
	return nil
}
