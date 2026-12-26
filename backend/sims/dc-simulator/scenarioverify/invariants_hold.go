// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-simulator/sim"
)

const InvEastQuayHold = "east-quay-hold"

type holdStorage struct {
	Commands []heldEffectCommand
	Rows     []holdJournalRow
	Lines    []heldEffectLine
}

type heldEffectLine struct {
	EffectID, Target, Posting, Value string
	Revision                         int
}

type heldEffectCommand struct {
	Token, Batch, Device, Name, Status, Class, Cause string
}

type holdJournalRow struct {
	Stage, Device, Point, Result, Reason, Mode, Action, Baseline string

	EffectID      string `json:"effect_id"`
	RelatedEffect string `json:"related_effect_id"`
	ClaimToken    string `json:"claim_token"`
	Route         string `json:"baseline_reason"`
}

// eastQuayHold names the raw rows it read in every failure, so that a command that was not
// delivered can be told from one whose SHADOW decision was unread or wrong.
func eastQuayHold(o Observations) error {
	err := judgeEastQuayHold(o)
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w; read: %s", err, describeHold(o.Shadow))
}

func judgeEastQuayHold(o Observations) error {
	s := o.Shadow
	if s.Ledger == nil || s.Ledger.Hold == nil || s.Storage == nil || s.Storage.Hold == nil || s.Storage.At.Before(s.To) {
		return fmt.Errorf("missing holds or end-of-watch stage evidence")
	}
	j, err := jobOf(o, sim.HarborpulseJobNightDim)
	if err != nil {
		return err
	}
	_, _, elements, err := jobCycle(o, j)
	if err != nil {
		return err
	}
	for _, e := range elements {
		if e.Device == sim.HarborpulseIntentLamp && e.Status == "DISPATCHED" && e.CommandOutcome == "SUCCEEDED" && e.BatchToken != "" {
			return matchHoldEvidence(s, e.BatchToken)
		}
	}
	return fmt.Errorf("held East Quay campaign element did not dispatch successfully")
}

func matchHoldEvidence(s *shadowNight, campaignBatch string) error {
	evidence, claims := s.Storage.Hold, s.Ledger.Hold.Claims
	const (
		enqueue   = "command_enqueue"
		dispatch  = "command_dispatch"
		firing    = "campaign_firing"
		attribute = "attribute_observation"
	)
	var gaps []string
	for _, tc := range []struct {
		name, device, point, batch, class, route string
		campaign, preHold, rule                  bool
	}{
		{name: "night dim", device: sim.HarborpulseIntentLamp, point: sim.HarborpulseSetDimKey, batch: campaignBatch, class: "SCHEDULE", campaign: true},
		{name: "start pump", device: sim.HarborpulseAirLockPump, point: sim.HarborpulseStartPumpKey, class: "SCHEDULE", rule: true},
		{name: "pre-hold batch", device: sim.HarborpulseHoldPullLamp, point: sim.HarborpulseSetDimKey,
			batch: sim.HarborpulseHoldBatch, class: "MANUAL", route: "PULL_CLAIM", preHold: true},
	} {
		claim := claims[tc.device]
		var candidates int
		var gap, bad string
		found := false
		for _, c := range evidence.Commands {
			if c.Device != tc.device || c.Name != tc.point || c.Batch != tc.batch || c.Class != tc.class || c.Status != "SUCCESSFUL" || c.Token == "" {
				continue
			}
			if claim == "" || (tc.rule && c.Cause != "RULE" && c.Cause != "ALARM") {
				continue
			}
			candidates++
			stages := []stageVerdict{{stage: enqueue}, {stage: dispatch}}
			if tc.campaign {
				stages = append(stages, stageVerdict{stage: firing})
			}
			for i := range stages {
				st := &stages[i]
				for _, row := range evidence.Rows {
					if row.Device != tc.device || row.Point != tc.point || row.Stage != st.stage {
						continue
					}
					var mine, ok bool
					switch st.stage {
					case enqueue:
						mine = row.EffectID == c.Token
						if tc.preHold {
							ok = row.matches("ADMITTED", "", "", "COMMITTED")
						} else {
							ok = row.matches("WOULD_REFUSE", "CONTROL_HOLD", claim, "COMMITTED")
						}
					case dispatch:
						mine = (tc.route == "" || row.Route == tc.route) && row.RelatedEffect == c.Token &&
							strings.HasPrefix(row.EffectID, c.Token+"/") && len(row.EffectID) > len(c.Token)+1
						ok = row.matches("WOULD_REFUSE", "CONTROL_HOLD", claim, "COMMITTED") ||
							(!tc.preHold && row.matchesDispatchDefer())
					case firing:
						mine = row.EffectID != "" && row.RelatedEffect == c.Token
						ok = row.matches("WOULD_REFUSE", "CONTROL_HOLD", claim, "DISPATCHED")
					}
					if !mine {
						continue
					}
					st.ok = st.ok || ok
					st.seen = append(st.seen, row.Result+"/"+row.Reason)
					st.gap = st.gap || row.isEvidenceGap()
				}
			}
			var gapped, missing []string
			for _, st := range stages {
				switch {
				case st.ok:
				case st.gap:
					gapped = append(gapped, st.String())
				default:
					missing = append(missing, st.String())
				}
			}
			switch {
			case len(missing) == 0 && len(gapped) == 0:
				found = true
			case len(missing) == 0:
				gap = strings.Join(gapped, ", ")
			case bad == "":
				bad = strings.Join(append(missing, gapped...), ", ")
			}
			if found {
				break
			}
		}
		switch {
		case found:
		case candidates == 0:
			return fmt.Errorf("%s has no successful effect with all its SHADOW stage decisions: no SUCCESSFUL %s command on %s matched", tc.name, tc.point, tc.device)
		case gap != "":
			gaps = append(gaps, fmt.Sprintf("%s: %s", tc.name, gap))
		default:
			return fmt.Errorf("%s has no successful effect with all its SHADOW stage decisions: %s", tc.name, bad)
		}
	}
	lamp := sim.HarborpulseIntentLamp
	// Initial seed, bulk post, reset to seed, and the existing intent drift edit.
	if len(evidence.Lines) != 1 || evidence.Lines[0].Target != lamp || evidence.Lines[0].Posting != "POSTED" ||
		evidence.Lines[0].Revision != 2 || evidence.Lines[0].Value != sim.HarborpulseHoldBulkDim || evidence.Lines[0].EffectID == "" {
		return fmt.Errorf("held bulk change did not post exactly one new desired revision on %s", lamp)
	}
	posted := stageVerdict{stage: attribute}
	for _, row := range evidence.Rows {
		if row.Stage != attribute || row.EffectID != evidence.Lines[0].EffectID || row.Device != lamp || row.Point != sim.HarborpulseIntentDim {
			continue
		}
		posted.ok = posted.ok || (claims[lamp] != "" && row.matches("WOULD_REFUSE", "CONTROL_HOLD", claims[lamp], "COMMITTED"))
		posted.gap = posted.gap || row.isEvidenceGap()
		posted.seen = append(posted.seen, row.Result+"/"+row.Reason)
	}
	switch {
	case posted.ok:
	case posted.gap && claims[lamp] != "":
		gaps = append(gaps, "held bulk line: "+posted.String())
	default:
		return fmt.Errorf("held bulk line has no matching SHADOW decision: %s", posted)
	}
	if len(gaps) > 0 {
		return &evidenceGapError{detail: "the effects succeeded but their SHADOW evidence was not read (" + strings.Join(gaps, "; ") + ")"}
	}
	return nil
}

const holdDetailRows = 40

// describeHold prints the fields the judge compares. It names a dispatch by its command, never by
// its nonce, and a claim only as this device's own hold, another one or none.
func describeHold(s *shadowNight) string {
	if s == nil || s.Storage == nil || s.Storage.Hold == nil {
		return "no hold evidence"
	}
	var claims map[string]string
	if s.Ledger != nil && s.Ledger.Hold != nil {
		claims = s.Ledger.Hold.Claims
	}
	h := s.Storage.Hold
	preHold := "absent"
	var commands, lines, rows []string
	for _, c := range h.Commands {
		if c.Batch == sim.HarborpulseHoldBatch {
			preHold = c.Status
		}
		commands = append(commands, fmt.Sprintf("%s %s %s status=%s class=%s cause=%s batch=%s", c.Token, c.Device, c.Name, c.Status, c.Class, c.Cause, c.Batch))
	}
	for _, l := range h.Lines {
		lines = append(lines, fmt.Sprintf("%s %s posting=%s revision=%d value=%s", l.EffectID, l.Target, l.Posting, l.Revision, l.Value))
	}
	for _, r := range h.Rows {
		effect, _, _ := strings.Cut(r.EffectID, "/")
		if r.Stage == "attribute_observation" {
			effect = r.EffectID
		}
		claim := "other"
		switch r.ClaimToken {
		case "":
			claim = "none"
		case claims[r.Device]:
			claim = "own"
		}
		rows = append(rows, fmt.Sprintf("%s %s %s effect=%s for=%s %s/%s claim=%s mode=%s action=%s baseline=%s route=%s",
			r.Stage, r.Device, r.Point, effect, r.RelatedEffect, r.Result, r.Reason, claim, r.Mode, r.Action, r.Baseline, r.Route))
	}
	list := func(name string, all []string) string {
		shown := all
		if len(all) > holdDetailRows {
			shown = append(slices.Clone(all[:holdDetailRows]), fmt.Sprintf("and %d more", len(all)-holdDetailRows))
		}
		return fmt.Sprintf("%d %s [%s]", len(all), name, strings.Join(shown, "; "))
	}
	return fmt.Sprintf("pre-queued command %s; %s; %s; %s", preHold, list("bulk lines", lines), list("commands", commands), list("decisions", rows))
}

// stageVerdict is what one stage of one successful effect showed.
type stageVerdict struct {
	stage   string
	ok, gap bool
	seen    []string
}

func (v stageVerdict) String() string {
	if len(v.seen) == 0 {
		return v.stage + " has no row"
	}
	return fmt.Sprintf("%s %s", v.stage, strings.Join(v.seen, ", "))
}

// An evidence gap is a SHADOW decision the platform could not read, not one it got wrong: the
// journal records UNKNOWN with the reason the read failed, and the write went on.
var evidenceGapReasons = []control.Reason{
	control.ReasonClaimStoreUnavailable, control.ReasonTimeout,
	control.ReasonBudgetExhausted, control.ReasonWriteBoundaryUnverified,
}

func (r holdJournalRow) isEvidenceGap() bool {
	return r.Result == "UNKNOWN" && r.Mode == "SHADOW" && r.Action == "CONTINUE" &&
		slices.Contains(evidenceGapReasons, control.Reason(r.Reason))
}

// evidenceGapError marks a verdict the run cannot reach: it is not a pass, and the rig reruns it.
type evidenceGapError struct{ detail string }

func (e *evidenceGapError) Error() string { return "evidence gap: " + e.detail }

func (r holdJournalRow) matchesDispatchDefer() bool {
	// A new push can win before the background worker observes its command.
	switch r.Reason {
	case "FLOOR_UNINITIALIZED", "FLOOR_STALE", "VERDICT_EXPIRED":
		return r.matches("WOULD_DEFER", r.Reason, "", "COMMITTED")
	default:
		return false
	}
}

func (r holdJournalRow) matches(result, reason, claim, baseline string) bool {
	return r.Result == result && (reason == "" || r.Reason == reason) && r.ClaimToken == claim &&
		r.Mode == "SHADOW" && r.Action == "CONTINUE" && r.Baseline == baseline
}
