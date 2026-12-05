// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-simulator/sim"
)

func cleanHarborpulseShadow(o Observations) *shadowNight {
	from, to := o.at(sim.HarborpulseIntentEditHour), o.at(WatchTo)
	heads := map[string]sim.ScenarioShadowHead{}
	members := sim.HarborpulseGroupMembers()
	for _, lamp := range members[sim.HarborpulseAllLightsGroup] {
		heads[lamp] = sim.ScenarioShadowHead{Value: sim.HarborpulseIntentPin, Revision: 1, LastUpdated: from.Add(-5 * time.Minute)}
	}
	heads[sim.HarborpulseIntentLamp] = sim.ScenarioShadowHead{Value: sim.HarborpulseIntentDrift, Revision: 2, LastUpdated: from}
	east := members[sim.HarborpulseEastLightsGroup]
	one, zero, count, inSync := 1, 0, len(east), len(east)-1
	plan := shadowPlan{Version: 1, Epoch: 1, Shadow: true, EvaluatedAt: from.Add(time.Minute),
		MemberCount: &count, InSyncCount: &inSync, DriftedCount: &one, PlannedLines: &one}
	plans := &shadowPlans{Results: []shadowPlan{plan}}
	plans.Pagination.TotalRecords = 1
	return &shadowNight{
		Ledger:  &sim.ScenarioShadowNight{PublishedAt: from.Add(-2 * time.Minute), DriftFrom: from, Heads: heads},
		Members: east, From: from, To: to,
		Served: shadowRead{
			Intent: &shadowIntent{Lifecycle: "SHADOW", Status: &shadowStatus{
				State: "CONVERGING", Shadow: true, EvaluatedAt: to.Add(-10 * time.Second), Plan: &plan,
			}},
			IntentPlans:        plans,
			IntentShadowReport: &shadowReport{From: from, To: to, PlansRecorded: &one, WouldBeBulkChanges: &one, WouldBeLines: &one},
		},
		Storage: &shadowStorage{
			At: to.Add(time.Second), Posts: &zero, Lines: &zero, Heads: maps.Clone(heads),
			Plans: []shadowPlanSample{{EvaluatedAt: plan.EvaluatedAt, Version: 1, Epoch: 1, Devices: []string{sim.HarborpulseIntentLamp}}},
		},
	}
}

func TestHarborpulseShadowControls(t *testing.T) {
	one, two := 1, 2
	for _, tc := range []struct {
		name, want, detail string
		plant              func(*shadowNight)
	}{
		{"clean", "", "", func(*shadowNight) {}},
		{"not evaluated", InvIntentShadowObserves, "no converging SHADOW evaluation", func(s *shadowNight) {
			s.Served.Intent.Status = nil
		}},
		{"stale tick", InvIntentShadowObserves, "no converging SHADOW evaluation", func(s *shadowNight) {
			s.Served.Intent.Status.EvaluatedAt = s.From.Add(-time.Second)
		}},
		{"no edit window", InvIntentShadowObserves, "evidence window", func(s *shadowNight) {
			s.From = time.Time{}
		}},
		{"manual edit skipped", InvIntentShadowObserves, "want the manual edit", func(s *shadowNight) {
			h := s.Ledger.Heads[sim.HarborpulseIntentLamp]
			h.Value, h.Revision = sim.HarborpulseIntentPin, 1
			s.Ledger.Heads[sim.HarborpulseIntentLamp] = h
			s.Storage.Heads[sim.HarborpulseIntentLamp] = h
		}},
		{"wrong group", InvIntentShadowObserves, "disagrees with status or desired drift", func(s *shadowNight) {
			wrongCount := len(s.Members) + 1
			s.Served.IntentPlans.Results[0].MemberCount = &wrongCount
		}},
		{"wrong planned device", InvIntentShadowObserves, "does not name the drifted devices", func(s *shadowNight) {
			s.Storage.Plans[0].Devices = []string{"hp-light-east-2"}
		}},
		{"incomplete plans", InvIntentShadowObserves, "incomplete served plan history", func(s *shadowNight) {
			s.Served.IntentPlans.Results = nil
		}},
		{"wrong report", InvIntentShadowObserves, "SHADOW report must cover", func(s *shadowNight) {
			s.Served.IntentShadowReport.WouldBeLines = &two
		}},
		{"report window clipped", InvIntentShadowObserves, "SHADOW report must cover", func(s *shadowNight) {
			s.Served.IntentShadowReport.From = s.From.Add(time.Second)
		}},
		{"posted plan", InvIntentNoEffect, "zero bulk-change posts", func(s *shadowNight) {
			s.Storage.Posts = &one
		}},
		{"bulk line", InvIntentNoEffect, "zero bulk-change posts", func(s *shadowNight) {
			s.Storage.Lines = &one
		}},
		{"same value rewritten", InvIntentNoEffect, "differs from the sim's writes", func(s *shadowNight) {
			h := s.Storage.Heads[sim.HarborpulseIntentLamp]
			h.Revision++
			s.Storage.Heads[sim.HarborpulseIntentLamp] = h
		}},
		{"desired head timestamp moved", InvIntentNoEffect, "differs from the sim's writes", func(s *shadowNight) {
			h := s.Storage.Heads[sim.HarborpulseIntentLamp]
			h.LastUpdated = h.LastUpdated.Add(time.Second)
			s.Storage.Heads[sim.HarborpulseIntentLamp] = h
		}},
		{"storage read too early", InvIntentNoEffect, "end of the SHADOW watch", func(s *shadowNight) {
			s.Storage.At = s.To.Add(-time.Second)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := cleanDay().observe()
			o.Shadow = cleanHarborpulseShadow(o)
			tc.plant(o.Shadow)
			invs := Evaluate(o)
			if tc.want == "" {
				if fails := failing(invs); len(fails) != 0 {
					t.Fatalf("clean SHADOW night failed %v", fails)
				}
				return
			}
			fails := failing(invs)
			if len(fails) != 1 || !strings.HasPrefix(fails[0], tc.want+": ") || !strings.Contains(fails[0], tc.detail) {
				t.Fatalf("failed %v, want only %s with %q", fails, tc.want, tc.detail)
			}
		})
	}
	for _, inv := range []string{InvIntentShadowObserves, InvIntentNoEffect} {
		if Controls[inv] == "" {
			t.Errorf("%s has no planted control", inv)
		}
	}
}

func TestHarborpulseHoldRequiresEvidence(t *testing.T) {
	o := cleanDay().observe()
	o.Shadow = cleanHarborpulseShadow(o)
	o.Shadow.RequireHold = true
	// A selected hold run must fail closed even when the intent observation passes.
	for _, failure := range failing(Evaluate(o)) {
		if strings.HasPrefix(failure, InvEastQuayHold+": ") {
			return
		}
	}
	t.Fatal("the selected hold run passed without a hold or any stage evidence")
}
