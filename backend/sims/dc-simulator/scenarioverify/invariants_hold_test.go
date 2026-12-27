// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-simulator/sim"
)

const holdCampaignBatch = "night-dim-batch"

func cleanHarborpulseHold(o Observations) *shadowNight {
	lamp, pull, pump := sim.HarborpulseIntentLamp, sim.HarborpulseHoldPullLamp, sim.HarborpulseAirLockPump
	s := cleanHarborpulseShadow(o)
	s.RequireHold = true
	for _, cycle := range o.S4.Cycles[testNightDim] {
		elements := o.S4.Elements[elementsKey(testNightDim, cycle.Key)]
		for i := range elements {
			elements[i].BatchToken = holdCampaignBatch
		}
	}
	s.Ledger.Hold = &sim.ScenarioHoldRun{Claims: map[string]string{lamp: "lamp-hold", pull: "pull-hold", pump: "pump-hold"}}
	row := func(stage, device, point, effect, related, baseline, route string) holdJournalRow {
		return holdJournalRow{Stage: stage, Device: device, Point: point, EffectID: effect, RelatedEffect: related,
			Mode: "SHADOW", Action: "CONTINUE", Baseline: baseline, Route: route,
			Result: "WOULD_REFUSE", Reason: "CONTROL_HOLD", ClaimToken: s.Ledger.Hold.Claims[device]}
	}
	preHold := row("command_enqueue", pull, sim.HarborpulseSetDimKey, "queued", "", "COMMITTED", "")
	preHold.Result, preHold.Reason, preHold.ClaimToken = "ADMITTED", "", ""
	s.Storage.Hold = &holdStorage{
		Commands: []heldEffectCommand{
			{"dim", holdCampaignBatch, lamp, sim.HarborpulseSetDimKey, "SUCCESSFUL", "SCHEDULE", ""},
			{"pump", "", pump, sim.HarborpulseStartPumpKey, "SUCCESSFUL", "SCHEDULE", "ALARM"},
			{"queued", sim.HarborpulseHoldBatch, pull, sim.HarborpulseSetDimKey, "SUCCESSFUL", "MANUAL", ""},
		},
		Lines: []heldEffectLine{{"fleet/1", lamp, "POSTED", sim.HarborpulseHoldBulkDim, 2}},
		Rows: []holdJournalRow{
			row("campaign_firing", lamp, sim.HarborpulseSetDimKey, "123", "dim", "DISPATCHED", ""),
			row("command_enqueue", lamp, sim.HarborpulseSetDimKey, "dim", "", "COMMITTED", ""),
			row("command_dispatch", lamp, sim.HarborpulseSetDimKey, "dim/nonce", "dim", "COMMITTED", ""),
			row("command_enqueue", pump, sim.HarborpulseStartPumpKey, "pump", "", "COMMITTED", ""),
			row("command_dispatch", pump, sim.HarborpulseStartPumpKey, "pump/nonce", "pump", "COMMITTED", ""),
			preHold,
			row("command_dispatch", pull, sim.HarborpulseSetDimKey, "queued/nonce", "queued", "COMMITTED", "PULL_CLAIM"),
			row("attribute_observation", lamp, sim.HarborpulseIntentDim, "fleet/1", "", "COMMITTED", ""),
		},
	}
	return s
}

func TestHarborpulseHoldMatchesEffectsAndStages(t *testing.T) {
	o := cleanDay().observe()
	s := cleanHarborpulseHold(o)
	if err := matchHoldEvidence(s, holdCampaignBatch); err != nil {
		t.Fatal(err)
	}
	for i, r := range s.Storage.Hold.Rows {
		t.Run("missing "+r.Stage+"/"+r.EffectID, func(t *testing.T) {
			rows := s.Storage.Hold.Rows
			s.Storage.Hold.Rows = slices.Delete(slices.Clone(rows), i, i+1)
			t.Cleanup(func() { s.Storage.Hold.Rows = rows })
			if err := matchHoldEvidence(s, holdCampaignBatch); err == nil {
				t.Fatal("the same effects passed with a missing stage decision")
			}
		})
	}
	t.Run("push wins before its verdict is ready", func(t *testing.T) {
		rows := slices.Clone(s.Storage.Hold.Rows)
		t.Cleanup(func() { s.Storage.Hold.Rows = rows })
		for i := range s.Storage.Hold.Rows {
			r := &s.Storage.Hold.Rows[i]
			if r.Stage == "command_dispatch" && r.RelatedEffect == "dim" {
				r.Result, r.Reason, r.ClaimToken = "WOULD_DEFER", "VERDICT_EXPIRED", ""
			}
		}
		if err := matchHoldEvidence(s, holdCampaignBatch); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("wrong claim", func(t *testing.T) {
		r := &s.Storage.Hold.Rows[0]
		r.ClaimToken = "some-other-hold"
		t.Cleanup(func() { r.ClaimToken = "lamp-hold" })
		if err := matchHoldEvidence(s, holdCampaignBatch); err == nil {
			t.Fatal("stage decision matched a different hold")
		}
	})
	t.Run("bulk did not post", func(t *testing.T) {
		s.Storage.Hold.Lines[0].Posting = "REFUSED"
		if err := matchHoldEvidence(s, holdCampaignBatch); err == nil || !strings.Contains(err.Error(), "did not post") {
			t.Fatalf("expected the bulk effect check to fail, got %v", err)
		}
	})
}

// gapRows turns the decisions of one effect's stages into UNKNOWN rows with the given reason.
func gapRows(s *shadowNight, effect, reason string, stages ...string) {
	for i := range s.Storage.Hold.Rows {
		r := &s.Storage.Hold.Rows[i]
		if r.EffectID == effect && slices.Contains(stages, r.Stage) || r.RelatedEffect == effect && slices.Contains(stages, r.Stage) {
			r.Result, r.Reason, r.ClaimToken = "UNKNOWN", reason, ""
		}
	}
}

func requireGap(t *testing.T, s *shadowNight, want ...string) {
	t.Helper()
	err := matchHoldEvidence(s, holdCampaignBatch)
	var gap *evidenceGapError
	if !errors.As(err, &gap) {
		t.Fatalf("an unread decision on a successful effect was %v, want an evidence gap", err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("the gap does not name %q: %v", w, err)
		}
	}
}

func requirePlain(t *testing.T, s *shadowNight, want string) {
	t.Helper()
	err := matchHoldEvidence(s, holdCampaignBatch)
	var gap *evidenceGapError
	if err == nil || errors.As(err, &gap) {
		t.Fatalf("expected a plain failure, got %v", err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("the failure does not name %q: %v", want, err)
	}
}

func TestHarborpulseHoldEvidenceGap(t *testing.T) {
	fresh := func() *shadowNight { return cleanHarborpulseHold(cleanDay().observe()) }
	t.Run("enqueue and firing unread, the rc.1 shape", func(t *testing.T) {
		s := fresh()
		gapRows(s, "dim", "CLAIM_STORE_UNAVAILABLE", "command_enqueue", "campaign_firing")
		requireGap(t, s, "night dim", "command_enqueue UNKNOWN/CLAIM_STORE_UNAVAILABLE", "campaign_firing UNKNOWN/CLAIM_STORE_UNAVAILABLE")
	})
	for _, reason := range []string{"CLAIM_STORE_UNAVAILABLE", "TIMEOUT", "BUDGET_EXHAUSTED", "WRITE_BOUNDARY_UNVERIFIED"} {
		t.Run("documented reason "+reason, func(t *testing.T) {
			s := fresh()
			gapRows(s, "pump", reason, "command_enqueue")
			requireGap(t, s, "start pump", reason)
		})
	}
	for _, reason := range []string{"CLAIM_STORE_UNAVAILABLE", "TIMEOUT"} {
		t.Run("the held bulk line unread: "+reason, func(t *testing.T) {
			s := fresh()
			gapRows(s, "fleet/1", reason, "attribute_observation")
			requireGap(t, s, "held bulk line", "attribute_observation UNKNOWN/"+reason)
		})
	}
	for _, reason := range []string{"GENERATION_RACED", "VERDICT_EXPIRED", "UNRESOLVED_SCOPE"} {
		t.Run("the held bulk line with another UNKNOWN reason is a failure: "+reason, func(t *testing.T) {
			s := fresh()
			gapRows(s, "fleet/1", reason, "attribute_observation")
			requirePlain(t, s, "attribute_observation UNKNOWN/"+reason)
		})
	}
	t.Run("the held bulk line without a decision is a failure", func(t *testing.T) {
		s := fresh()
		s.Storage.Hold.Rows = slices.DeleteFunc(slices.Clone(s.Storage.Hold.Rows), func(r holdJournalRow) bool { return r.Stage == "attribute_observation" })
		requirePlain(t, s, "attribute_observation has no row")
	})
	for _, status := range []string{"SENT", "FAILED", "EXPIRED"} {
		t.Run("the pre-queued command ending "+status+" is a failure, beside a gap too", func(t *testing.T) {
			s := fresh()
			s.Storage.Hold.Commands[2].Status = status
			gapRows(s, "dim", "TIMEOUT", "command_enqueue")
			requirePlain(t, s, "pre-hold batch has no successful effect")
		})
	}
	t.Run("a pull that deferred under the hold is a failure", func(t *testing.T) {
		s := fresh()
		for i := range s.Storage.Hold.Rows {
			if r := &s.Storage.Hold.Rows[i]; r.Stage == "command_dispatch" && r.RelatedEffect == "queued" {
				r.Result, r.Reason, r.ClaimToken = "WOULD_DEFER", "VERDICT_EXPIRED", ""
			}
		}
		requirePlain(t, s, "command_dispatch WOULD_DEFER/VERDICT_EXPIRED")
	})
	t.Run("a gap never passes", func(t *testing.T) {
		s := fresh()
		gapRows(s, "dim", "TIMEOUT", "command_enqueue")
		if matchHoldEvidence(s, holdCampaignBatch) == nil {
			t.Fatal("an unread decision passed")
		}
	})
	for _, reason := range []string{"READER_PANIC", "INVALID_EVIDENCE", "GENERATION_RACED", "UNRESOLVED_SCOPE", ""} {
		t.Run("another UNKNOWN reason is a failure: "+reason, func(t *testing.T) {
			s := fresh()
			gapRows(s, "dim", reason, "command_enqueue")
			requirePlain(t, s, "command_enqueue UNKNOWN/"+reason)
		})
	}
	t.Run("a gap beside a missing row is a failure", func(t *testing.T) {
		s := fresh()
		gapRows(s, "dim", "CLAIM_STORE_UNAVAILABLE", "command_enqueue")
		rows := s.Storage.Hold.Rows
		s.Storage.Hold.Rows = slices.DeleteFunc(slices.Clone(rows), func(r holdJournalRow) bool { return r.Stage == "campaign_firing" })
		requirePlain(t, s, "campaign_firing has no row")
	})
	t.Run("a gap on one effect beside a failure on another is a failure", func(t *testing.T) {
		s := fresh()
		gapRows(s, "dim", "CLAIM_STORE_UNAVAILABLE", "command_enqueue")
		s.Storage.Hold.Rows = slices.DeleteFunc(slices.Clone(s.Storage.Hold.Rows), func(r holdJournalRow) bool {
			return r.Stage == "command_dispatch" && r.RelatedEffect == "pump"
		})
		requirePlain(t, s, "start pump")
	})
	t.Run("a gap beside a bulk failure is a failure", func(t *testing.T) {
		s := fresh()
		gapRows(s, "dim", "CLAIM_STORE_UNAVAILABLE", "command_enqueue")
		s.Storage.Hold.Lines[0].Posting = "REFUSED"
		requirePlain(t, s, "did not post")
	})
	t.Run("ADMITTED under a hold is a failure", func(t *testing.T) {
		s := fresh()
		for i := range s.Storage.Hold.Rows {
			r := &s.Storage.Hold.Rows[i]
			if r.Stage == "command_enqueue" && r.EffectID == "dim" {
				r.Result, r.Reason, r.ClaimToken = "ADMITTED", "", ""
			}
		}
		requirePlain(t, s, "command_enqueue ADMITTED/")
	})
	t.Run("an unread decision that did not continue in SHADOW is a failure", func(t *testing.T) {
		for _, edit := range []func(*holdJournalRow){func(r *holdJournalRow) { r.Action = "STOP" }, func(r *holdJournalRow) { r.Mode = "ENFORCE" }} {
			s := fresh()
			gapRows(s, "dim", "CLAIM_STORE_UNAVAILABLE", "command_enqueue")
			for i := range s.Storage.Hold.Rows {
				if r := &s.Storage.Hold.Rows[i]; r.Stage == "command_enqueue" && r.EffectID == "dim" {
					edit(r)
				}
			}
			requirePlain(t, s, "command_enqueue UNKNOWN/")
		}
	})
	t.Run("a missing row names its stage", func(t *testing.T) {
		s := fresh()
		s.Storage.Hold.Rows = slices.DeleteFunc(slices.Clone(s.Storage.Hold.Rows), func(r holdJournalRow) bool { return r.Stage == "command_enqueue" && r.EffectID == "pump" })
		requirePlain(t, s, "command_enqueue has no row")
	})
}

func TestHarborpulseHoldFailureNamesTheRawEvidence(t *testing.T) {
	o := cleanDay().observe()
	s := cleanHarborpulseHold(o)
	o.Shadow = s
	if err := eastQuayHold(o); err != nil {
		t.Fatal(err)
	}
	s.Storage.Hold.Commands[2].Status = "FAILED"
	s.Storage.Hold.Lines[0].Revision = 3
	gapRows(s, "fleet/1", "TIMEOUT", "attribute_observation")
	err := eastQuayHold(o)
	if err == nil {
		t.Fatal("a failed pre-queued command passed")
	}
	for _, want := range []string{"pre-queued command FAILED", "1 bulk lines [fleet/1 " + sim.HarborpulseIntentLamp + " posting=POSTED revision=3 value=55]",
		"status=FAILED class=MANUAL", "effect=fleet/1 for= UNKNOWN/TIMEOUT claim=none", "effect=queued for=queued WOULD_REFUSE/CONTROL_HOLD claim=own", "route=PULL_CLAIM"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "queued/nonce") || strings.Contains(err.Error(), "pull-hold") {
		t.Errorf("the failure prints a dispatch nonce or a claim token: %v", err)
	}
	o.Shadow.Storage = nil
	if err := eastQuayHold(o); err == nil || !strings.Contains(err.Error(), "no hold evidence") {
		t.Fatalf("missing storage evidence: %v", err)
	}
}

func TestEvidenceGapIsInconclusiveNeverAPass(t *testing.T) {
	gap := Invariant{Name: InvEastQuayHold, Passed: false, Inconclusive: true}
	fail := Invariant{Name: InvFloodEscalates, Passed: false}
	pass := Invariant{Name: InvPumpCommanded, Passed: true}
	for name, tc := range map[string]struct {
		invs []Invariant
		want int
	}{
		"gap alone":       {[]Invariant{pass, gap}, ExitInconclusive},
		"gap and failure": {[]Invariant{gap, fail}, ExitFail},
		"failure alone":   {[]Invariant{pass, fail}, ExitFail},
		"all pass":        {[]Invariant{pass}, ExitPass},
	} {
		if got := (&Report{Invariants: tc.invs}).ExitCode(); got != tc.want {
			t.Errorf("%s: exit %d, want %d", name, got, tc.want)
		}
	}
}

func TestEvaluateMarksOnlyAGapInconclusive(t *testing.T) {
	hold := func(o Observations) Invariant {
		for _, inv := range Evaluate(o) {
			if inv.Name == InvEastQuayHold {
				return inv
			}
		}
		t.Fatal("no east-quay-hold invariant")
		return Invariant{}
	}
	o := cleanDay().observe()
	s := cleanHarborpulseHold(o)
	o.Shadow = s
	if inv := hold(o); !inv.Passed || inv.Inconclusive {
		t.Fatalf("clean evidence: %+v", inv)
	}
	gapRows(s, "dim", "CLAIM_STORE_UNAVAILABLE", "command_enqueue", "campaign_firing")
	if inv := hold(o); inv.Passed || !inv.Inconclusive || !strings.Contains(inv.Detail, "CLAIM_STORE_UNAVAILABLE") {
		t.Fatalf("a gap: %+v", inv)
	}
	gapRows(s, "dim", "READER_PANIC", "command_enqueue", "campaign_firing")
	if inv := hold(o); inv.Passed || inv.Inconclusive {
		t.Fatalf("another reason: %+v", inv)
	}
}
