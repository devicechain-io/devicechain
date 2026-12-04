// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// The plans and the report are served from what the production writers recorded. (IntentPlan's
// fields are held to codes, counts, flags and times by TestTheFullStatusSelectionIsTheWholeType.)
func TestPlansAndReportAreServedFromTheRecord(t *testing.T) {
	s := newStore(t)
	in := s.published("acme", "lamps")
	s.evaluated("acme", in, converging())

	data := s.must("acme", `{ intentPlans(token: "lamps", criteria: {pageNumber: 1, pageSize: 10}) {
		results { version epoch shadow memberCount driftedCount plannedLines } pagination { totalRecords } } }`)
	plans := data["intentPlans"].(map[string]any)
	require.Equal(t, map[string]any{"totalRecords": float64(1)}, plans["pagination"])
	require.Equal(t, []any{map[string]any{"version": float64(1), "epoch": float64(in.Epoch), "shadow": true,
		"memberCount": float64(5), "driftedCount": float64(2), "plannedLines": float64(2)}}, plans["results"])

	from := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	data = s.must("acme", `{ intentShadowReport(token: "lamps", from: "`+from+`") {
		from to plansRecorded wouldBeBulkChanges wouldBeLines refusals { code count }
		statusTimes { state code seconds } ownerStandingChanges { code count } shadowDwellSeconds } }`)
	rep := data["intentShadowReport"].(map[string]any)
	require.Equal(t, []any{float64(1), float64(1), float64(2)},
		[]any{rep["plansRecorded"], rep["wouldBeBulkChanges"], rep["wouldBeLines"]})
	require.Equal(t, []any{}, rep["refusals"])
	require.NotNil(t, rep["shadowDwellSeconds"])
	states := map[any]bool{}
	for _, st := range rep["statusTimes"].([]any) {
		states[st.(map[string]any)["state"]] = true
	}
	require.True(t, states[nil], "no status until the evaluation completed")
}

// A window end that is not an RFC 3339 timestamp is refused INVALID_WINDOW, before anything is read.
func TestTheReportRefusesAMalformedWindow(t *testing.T) {
	s := newStore(t)
	s.published("acme", "lamps")
	for _, doc := range []string{
		`{ intentShadowReport(token: "lamps", from: "yesterday") { plansRecorded } }`,
		`{ intentShadowReport(token: "lamps", from: "2026-01-01T00:00:00Z", to: "2026-01-01") { plansRecorded } }`,
		`{ intentShadowReport(token: "lamps", from: "2026-01-02T00:00:00Z", to: "2026-01-01T00:00:00Z") { plansRecorded } }`,
	} {
		errs := exec(t, s.r, person("acme", auth.IntentRead), doc)
		require.Equal(t, model.CodeInvalidWindow, code(t, errs), doc)
	}
	errs := exec(t, s.r, person("acme", auth.IntentRead),
		`{ intentShadowReport(token: "lamps", from: "2026-01-01T00:00:00Z", to: "2026-01-02T00:00:00Z") { plansRecorded } }`)
	require.Empty(t, errs, "control: a well-formed window is answered")
}

// The status times of a report are labelled with a state of the served enum, or null.
func TestReportStatusTimeStateIsTheEnum(t *testing.T) {
	r := &IntentShadowStatusTimeResolver{m: model.StatusTime{State: intent.StateBlocked, Code: intent.StatusNotActivated, Seconds: 3}}
	require.Equal(t, "BLOCKED", *r.State())
	require.Equal(t, intent.StatusNotActivated, *r.Code())
	none := &IntentShadowStatusTimeResolver{m: model.StatusTime{Seconds: 2}}
	require.Nil(t, none.State())
	require.Nil(t, none.Code())
}
