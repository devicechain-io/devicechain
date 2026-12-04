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
		name, device, point, batch, class, route string
		campaign, preHold, rule                  bool
	}{
		{name: "night dim", device: sim.HarborpulseIntentLamp, point: sim.HarborpulseSetDimKey, batch: campaignBatch, class: "SCHEDULE", campaign: true},
		{name: "start pump", device: sim.HarborpulseAirLockPump, point: sim.HarborpulseStartPumpKey, class: "SCHEDULE", rule: true},
		{name: "pre-hold batch", device: sim.HarborpulseHoldPullLamp, point: sim.HarborpulseSetDimKey,
			batch: sim.HarborpulseHoldBatch, class: "MANUAL", route: "PULL_CLAIM", preHold: true},
	} {
		found := false
		claim := claims[tc.device]
		for _, c := range evidence.Commands {
			if c.Device != tc.device || c.Name != tc.point || c.Batch != tc.batch || c.Class != tc.class || c.Status != "SUCCESSFUL" || c.Token == "" {
				continue
			}
			if claim == "" || (tc.rule && c.Cause != "RULE" && c.Cause != "ALARM") {
				continue
			}
			var enqueued, dispatched, fired bool
			for _, row := range evidence.Rows {
				if row.Device != tc.device || row.Point != tc.point {
					continue
				}
				switch row.Stage {
				case enqueue:
					if row.EffectID == c.Token {
						if tc.preHold {
							enqueued = enqueued || row.matches("ADMITTED", "", "", "COMMITTED")
						} else {
							enqueued = enqueued || row.matches("WOULD_REFUSE", "CONTROL_HOLD", claim, "COMMITTED")
						}
					}
				case dispatch:
					if (tc.route == "" || row.Route == tc.route) && row.RelatedEffect == c.Token &&
						strings.HasPrefix(row.EffectID, c.Token+"/") && len(row.EffectID) > len(c.Token)+1 {
						dispatched = dispatched || row.matches("WOULD_REFUSE", "CONTROL_HOLD", claim, "COMMITTED") ||
							(!tc.preHold && row.matchesDispatchDefer())
					}
				case firing:
					fired = fired || (row.EffectID != "" && row.RelatedEffect == c.Token &&
						row.matches("WOULD_REFUSE", "CONTROL_HOLD", claim, "DISPATCHED"))
				}
			}
			found = enqueued && dispatched && (!tc.campaign || fired)
			if found {
				break
			}
		}
		if !found {
			return fmt.Errorf("%s has no successful effect with all its SHADOW stage decisions", tc.name)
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
