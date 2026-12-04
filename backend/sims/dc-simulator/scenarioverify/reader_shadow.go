// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/devicechain-io/dc-simulator/sim"
)

const queryShadowNight = `query HarborpulseShadow($token:String!,$from:String!,$to:String!){
  intent(token:$token){ lifecycle status{ shadow state evaluatedAt plan{ epoch version evaluatedAt } } }
  intentPlans(token:$token,criteria:{pageNumber:1,pageSize:100}){
    pagination{totalRecords}
    results{version epoch shadow evaluatedAt memberCount inSyncCount driftedCount plannedLines}
  }
  intentShadowReport(token:$token,from:$from,to:$to){
    from to plansRecorded wouldBeBulkChanges wouldBeLines refusals{code count}
  }
}`

type shadowPlan struct {
	Version, Epoch                                       int
	Shadow                                               bool
	EvaluatedAt                                          time.Time
	MemberCount, InSyncCount, DriftedCount, PlannedLines *int
}

type shadowRead struct {
	Intent             *shadowIntent
	IntentPlans        *shadowPlans
	IntentShadowReport *shadowReport
}

type shadowIntent struct {
	Lifecycle string
	Status    *shadowStatus
}

type shadowStatus struct {
	Shadow      bool
	State       string
	EvaluatedAt time.Time
	Plan        *shadowPlan
}

type shadowPlans struct {
	Results    []shadowPlan
	Pagination struct{ TotalRecords int }
}

type shadowReport struct {
	From, To                                        time.Time
	PlansRecorded, WouldBeBulkChanges, WouldBeLines *int
	Refusals                                        []struct {
		Code  string
		Count int
	}
}

// The rig collects the persisted evidence omitted by the served API in its isolated cluster.
type shadowStorage struct {
	Tenant       string
	At           time.Time
	Heads        map[string]sim.ScenarioShadowHead
	Plans        []shadowPlanSample
	Posts, Lines *int
	Hold         *holdStorage
}

type shadowPlanSample struct {
	EvaluatedAt    time.Time
	Version, Epoch int
	Devices        []string
}

type shadowNight struct {
	Ledger      *sim.ScenarioShadowNight
	From, To    time.Time
	Members     []string
	Served      shadowRead
	Storage     *shadowStorage
	RequireHold bool
}

func readShadowNight(ctx context.Context, r *Reader, o *Observations, ledger *sim.ScenarioShadowNight, file string, defects []string) error {
	requireHold := os.Getenv("DC_SIM_HARBORPULSE_HOLDS") == "1" || (ledger != nil && ledger.Hold != nil)
	o.Shadow = &shadowNight{Ledger: ledger, To: o.at(WatchTo), RequireHold: requireHold}
	s := o.Shadow
	if ledger == nil || ledger.DriftFrom.IsZero() || ledger.PublishedAt.IsZero() {
		return nil // The judges report missing setup and an absent window as failures.
	}
	s.From = ledger.DriftFrom
	if !s.From.Before(s.To) {
		return nil
	}
	endpoint, err := r.endpoints.ResolveAutomation()
	if err != nil {
		return err
	}
	vars := map[string]any{"token": sim.HarborpulseIntentToken, "from": s.From.Format(time.RFC3339Nano), "to": s.To.Format(time.RFC3339Nano)}
	if err := r.session.Query(ctx, endpoint, queryShadowNight, vars, &s.Served); err != nil {
		return fmt.Errorf("read Harborpulse SHADOW evidence: %w", err)
	}
	if report := s.Served.IntentShadowReport; report != nil && report.WouldBeLines != nil && sliceHas(defects, sim.HarborpulseDefectIntentWrongReport) {
		// Plant the report defect at the evidence boundary, after reading the real report.
		lines := *report.WouldBeLines + 1
		report.WouldBeLines = &lines
	}
	s.Members, err = r.GroupTargets(ctx, sim.HarborpulseEastLightsGroup)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		data, err := os.ReadFile(file)
		if err == nil {
			if err := json.Unmarshal(data, &s.Storage); err != nil {
				return fmt.Errorf("decode rig SHADOW storage evidence: %w", err)
			}
			break
		}
		if file == "" || !os.IsNotExist(err) || time.Now().After(deadline) {
			return fmt.Errorf("read rig SHADOW storage evidence: %w", err)
		}
		if err := sleepUntil(ctx, time.Now().Add(time.Second)); err != nil {
			return err
		}
	}
	if s.Storage == nil || s.Storage.Tenant != r.tenant {
		return fmt.Errorf("rig SHADOW storage evidence does not name tenant %s", r.tenant)
	}
	if s.Storage.Hold != nil && sliceHas(defects, sim.HarborpulseDefectHoldStageMissing) {
		s.Storage.Hold.Rows = slices.DeleteFunc(s.Storage.Hold.Rows, func(row holdJournalRow) bool {
			return row.Stage == "command_dispatch" && row.Device == sim.HarborpulseHoldPullLamp
		})
	}
	return nil
}
