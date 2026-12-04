// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-simulator/sim"
)

const (
	InvIntentShadowObserves = "intent-shadow-observes"
	InvIntentNoEffect       = "intent-no-effect"
)

func intentShadowObserves(o Observations) error {
	s := o.Shadow
	if s.Ledger == nil || s.Ledger.PublishedAt.IsZero() || !s.From.After(s.Ledger.PublishedAt) ||
		s.From.Before(o.at(sim.HarborpulseIntentEditHour).Add(-time.Second)) || !s.From.Before(s.To) {
		return fmt.Errorf("missing publication, timed manual edit or SHADOW evidence window for day %d", o.Day)
	}
	in := s.Served.Intent
	if in == nil || in.Lifecycle != "SHADOW" || in.Status == nil || !in.Status.Shadow ||
		in.Status.State != "CONVERGING" || in.Status.Plan == nil || in.Status.EvaluatedAt.Before(s.From) {
		return fmt.Errorf("intent has no converging SHADOW evaluation after the manual edit at %s", s.From)
	}
	if s.Storage == nil || len(s.Members) == 0 {
		return fmt.Errorf("missing resolved East Quay membership or persisted plan evidence")
	}
	var drift []string
	for _, lamp := range s.Members {
		head, ok := s.Storage.Heads[lamp]
		if !ok || head.Revision < 1 || head.Value == "" {
			return fmt.Errorf("no desired dim head for group member %s", lamp)
		}
		if head.Value != sim.HarborpulseIntentPin {
			drift = append(drift, lamp)
		}
	}
	if !slices.Equal(drift, []string{sim.HarborpulseIntentLamp}) ||
		s.Ledger.Heads[sim.HarborpulseIntentLamp].Value != sim.HarborpulseIntentDrift {
		return fmt.Errorf("desired drift is %v, want the manual edit of %s", drift, sim.HarborpulseIntentLamp)
	}
	plans := s.Served.IntentPlans
	if plans == nil || plans.Pagination.TotalRecords != len(plans.Results) {
		return fmt.Errorf("missing or incomplete served plan history")
	}
	statusPlan := in.Status.Plan
	observations := 0
	for _, plan := range plans.Results {
		if plan.EvaluatedAt.Before(s.From) || !plan.EvaluatedAt.Before(s.To) {
			continue
		}
		observations++
		if !plan.Shadow || plan.Version < 1 || plan.Epoch < 1 ||
			plan.Version != statusPlan.Version || plan.Epoch != statusPlan.Epoch ||
			!plan.EvaluatedAt.Equal(statusPlan.EvaluatedAt) ||
			!shadowCountIs(plan.MemberCount, len(s.Members)) ||
			!shadowCountIs(plan.InSyncCount, len(s.Members)-len(drift)) ||
			!shadowCountIs(plan.DriftedCount, len(drift)) || !shadowCountIs(plan.PlannedLines, len(drift)) {
			return fmt.Errorf("SHADOW plan at %s disagrees with status or desired drift for %v", plan.EvaluatedAt, drift)
		}
		if !slices.ContainsFunc(s.Storage.Plans, func(row shadowPlanSample) bool {
			return row.Version == plan.Version && row.Epoch == plan.Epoch &&
				row.EvaluatedAt.Equal(plan.EvaluatedAt) &&
				slices.Equal(row.Devices, drift)
		}) {
			return fmt.Errorf("recorded plan at %s does not name the drifted devices %v", plan.EvaluatedAt, drift)
		}
	}
	if observations != 1 {
		return fmt.Errorf("recorded %d SHADOW plans in the stable drift window, want 1", observations)
	}
	report := s.Served.IntentShadowReport
	if report == nil || !report.From.Equal(s.From) || !report.To.Equal(s.To) ||
		!shadowCountIs(report.PlansRecorded, 1) || !shadowCountIs(report.WouldBeBulkChanges, 1) ||
		!shadowCountIs(report.WouldBeLines, len(drift)) || len(report.Refusals) != 0 {
		return fmt.Errorf("SHADOW report must cover %s .. %s with 1 plan, 1 would-be bulk change and %d would-be lines, with zero refusals", s.From, s.To, len(drift))
	}
	return nil
}

func intentNoEffect(o Observations) error {
	s := o.Shadow
	if s.Ledger == nil || s.Ledger.PublishedAt.IsZero() || s.Storage == nil || s.Storage.At.Before(s.To) {
		return fmt.Errorf("missing publication or storage evidence from the end of the SHADOW watch")
	}
	if !shadowCountIs(s.Storage.Posts, 0) || !shadowCountIs(s.Storage.Lines, 0) {
		return fmt.Errorf("wanted zero bulk-change posts and lines during SHADOW, observed posts=%s lines=%s",
			showShadowCount(s.Storage.Posts), showShadowCount(s.Storage.Lines))
	}
	lamps := sim.HarborpulseGroupMembers()[sim.HarborpulseAllLightsGroup]
	if len(s.Storage.Heads) != len(lamps) || len(s.Ledger.Heads) != len(lamps) {
		return fmt.Errorf("expected desired dim records for the %d seeded lamps, observed %d records", len(lamps), len(s.Storage.Heads))
	}
	for _, lamp := range lamps {
		want, recorded := s.Ledger.Heads[lamp]
		got, observed := s.Storage.Heads[lamp]
		if !recorded || !observed || want.Revision < 1 || want.LastUpdated.IsZero() ||
			want.Revision != got.Revision || want.Value != got.Value ||
			!want.LastUpdated.Equal(got.LastUpdated) {
			return fmt.Errorf("desired dim head for %s differs from the sim's writes: revision %d, value %q, time %s; want %d, %q, %s",
				lamp, got.Revision, got.Value, got.LastUpdated, want.Revision, want.Value, want.LastUpdated)
		}
	}
	return nil
}

func shadowCountIs(n *int, want int) bool { return n != nil && *n == want }

func showShadowCount(n *int) string {
	if n == nil {
		return "missing"
	}
	return fmt.Sprint(*n)
}
