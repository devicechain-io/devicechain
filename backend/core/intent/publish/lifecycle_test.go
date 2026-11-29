// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package publish

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
)

var allOps = []Op{OpCreate, OpUpdateDraft, OpPublish, OpRollback, OpSuspend, OpResume, OpRetire}

// TestEveryCellOfTheLifecycleTable writes the table out independently of the implementation, one
// row per lifecycle and one column per op, and checks every cell: the lifecycle reached, the
// epoch bump and the event, or a NOT_IN_STATE refusal ("-"). Rows include ACTIVE (in the
// vocabulary, unreachable) and a lifecycle no build knows, both refused everything.
func TestEveryCellOfTheLifecycleTable(t *testing.T) {
	// Cell syntax: "-" refused; otherwise "<to>" or "<to>+" (epoch bumps), then "/<event>".
	table := map[intent.Lifecycle][7]string{
		//                  create           updateDraft  publish               rollback                suspend                 resume               retire
		NoLifecycle:               {"DRAFT/CREATED", "-", "-", "-", "-", "-", "-"},
		intent.LifecycleDraft:     {"-", "DRAFT", "SHADOW+/PUBLISHED", "-", "-", "-", "RETIRED+/RETIRED"},
		intent.LifecycleShadow:    {"-", "SHADOW", "SHADOW+/PUBLISHED", "SHADOW+/ROLLED_BACK", "SUSPENDED+/SUSPENDED", "-", "RETIRED+/RETIRED"},
		intent.LifecycleSuspended: {"-", "SUSPENDED", "-", "-", "-", "SHADOW+/RESUMED", "RETIRED+/RETIRED"},
		intent.LifecycleRetired:   {"-", "-", "-", "-", "-", "-", "-"},
		intent.LifecycleActive:    {"-", "-", "-", "-", "-", "-", "-"},
		"BOGUS":                   {"-", "-", "-", "-", "-", "-", "-"},
	}
	allowed := 0
	for from, row := range table {
		for i, op := range allOps {
			want := row[i]
			out, err := Transition(from, op)
			if want == "-" {
				if err == nil {
					t.Errorf("%q %s: allowed (%+v), want NOT_IN_STATE", from, op, out)
					continue
				}
				wantCode(t, err, CodeNotInState)
				continue
			}
			if err != nil {
				t.Errorf("%q %s: %v, want %s", from, op, err, want)
				continue
			}
			allowed++
			got := string(out.To)
			if out.BumpEpoch {
				got += "+"
			}
			if out.Event != "" {
				got += "/" + out.Event
			}
			if got != want {
				t.Errorf("%q %s: got %s, want %s", from, op, got, want)
			}
		}
	}
	if allowed != len(transitions) {
		t.Errorf("the table allows %d cells, the implementation %d", allowed, len(transitions))
	}
}

// TestTransitionInvariants states "nothing reaches ACTIVE" and the epoch rules over the implementation's table, so a
// cell added later is held to them too.
func TestTransitionInvariants(t *testing.T) {
	events := map[string]bool{}
	for c, out := range transitions {
		if out.To == intent.LifecycleActive {
			t.Errorf("%q %s reaches ACTIVE", c.from, c.op)
		}
		if c.op == OpUpdateDraft && (out.BumpEpoch || out.Event != "") {
			t.Errorf("updateDraft from %q bumps the epoch or records an event", c.from)
		}
		if c.op != OpUpdateDraft && c.op != OpCreate && !out.BumpEpoch {
			t.Errorf("%s from %q does not bump the epoch", c.op, c.from)
		}
		if c.op != OpUpdateDraft && out.Event == "" {
			t.Errorf("%s from %q records no event", c.op, c.from)
		}
		events[out.Event] = true
	}
	for _, e := range []string{EventCreated, EventPublished, EventRolledBack, EventSuspended, EventResumed, EventRetired} {
		if !events[e] {
			t.Errorf("no transition records %s", e)
		}
	}
}
