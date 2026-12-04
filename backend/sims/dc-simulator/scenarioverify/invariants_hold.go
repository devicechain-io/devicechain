// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"fmt"
	"slices"
	"strings"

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

func eastQuayHold(o Observations) error {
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
	for _, tc := range []struct {
		name, device, point, batch, class, stage, baseline, route string
	}{
		{"night dim", sim.HarborpulseIntentLamp, sim.HarborpulseSetDimKey, campaignBatch, "SCHEDULE", firing, "DISPATCHED", ""},
		{"start pump", sim.HarborpulseAirLockPump, sim.HarborpulseStartPumpKey, "", "SCHEDULE", enqueue, "COMMITTED", ""},
		{"pre-hold batch", sim.HarborpulseHoldPullLamp, sim.HarborpulseSetDimKey, sim.HarborpulseHoldBatch, "MANUAL", dispatch, "COMMITTED", "PULL_CLAIM"},
	} {
		found := false
		for _, c := range evidence.Commands {
			if c.Device != tc.device || c.Name != tc.point || c.Batch != tc.batch || c.Class != tc.class || c.Status != "SUCCESSFUL" || c.Token == "" {
				continue
			}
			if tc.stage == enqueue && c.Cause != "RULE" && c.Cause != "ALARM" {
				continue
			}
			if tc.stage == dispatch && !slices.ContainsFunc(evidence.Rows, func(row holdJournalRow) bool {
				return row.Stage == enqueue && row.EffectID == c.Token && row.Device == tc.device &&
					row.Point == tc.point && row.matches("ADMITTED", "", "", "COMMITTED")
			}) {
				continue
			}
			found = slices.ContainsFunc(evidence.Rows, func(row holdJournalRow) bool {
				if row.Stage != tc.stage || row.Device != tc.device || row.Point != tc.point ||
					claims[tc.device] == "" || !row.matches("WOULD_REFUSE", "CONTROL_HOLD", claims[tc.device], tc.baseline) {
					return false
				}
				switch tc.stage {
				case dispatch:
					return row.Route == tc.route && row.RelatedEffect == c.Token && strings.HasPrefix(row.EffectID, c.Token+"/")
				case firing:
					return row.EffectID != "" && row.RelatedEffect == c.Token
				default:
					return row.EffectID == c.Token
				}
			})
			if found {
				break
			}
		}
		if !found {
			return fmt.Errorf("%s has no successful effect with its matching SHADOW %s decision", tc.name, tc.stage)
		}
	}
	lamp := sim.HarborpulseIntentLamp
	// Initial seed, bulk post, reset to seed, and the existing intent drift edit.
	if len(evidence.Lines) != 1 || evidence.Lines[0].Target != lamp || evidence.Lines[0].Posting != "POSTED" ||
		evidence.Lines[0].Revision != 2 || evidence.Lines[0].Value != sim.HarborpulseHoldBulkDim || evidence.Lines[0].EffectID == "" {
		return fmt.Errorf("held bulk change did not post exactly one new desired revision on %s", lamp)
	}
	if claims[lamp] == "" || !slices.ContainsFunc(evidence.Rows, func(row holdJournalRow) bool {
		return row.Stage == attribute && row.EffectID == evidence.Lines[0].EffectID && row.Device == lamp &&
			row.Point == sim.HarborpulseIntentDim && row.matches("WOULD_REFUSE", "CONTROL_HOLD", claims[lamp], "COMMITTED")
	}) {
		return fmt.Errorf("held bulk line has no matching SHADOW %s decision", attribute)
	}
	return nil
}

func (r holdJournalRow) matches(result, reason, claim, baseline string) bool {
	return r.Result == result && (reason == "" || r.Reason == reason) && r.ClaimToken == claim &&
		r.Mode == "SHADOW" && r.Action == "CONTINUE" && r.Baseline == baseline
}
