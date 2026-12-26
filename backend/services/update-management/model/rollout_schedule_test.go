// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claims_dormant

// The shipped build cannot dispatch without PostgreSQL (the update issuer), so on SQLite these run
// in the claims_dormant pass; rollout_schedule_integration_test.go covers the shipped build.
package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
)

func (e *rolloutEnv) schedule(t *testing.T, maxInFlight int, startAt *time.Time) {
	t.Helper()
	ctx := tenantCtx("acme")
	_, err := e.api.CreateRollout(ctx, RolloutCreateRequest{Token: "r1", ArtifactToken: "fw-2", GroupToken: "fleet",
		MaxInFlight: maxInFlight, StartAt: startAt})
	require.NoError(t, err)
	_, err = e.api.StartRollout(ctx, "r1")
	require.NoError(t, err)
}

func (e *rolloutEnv) pass(t *testing.T) {
	t.Helper()
	_, err := e.api.AdvanceRollouts(context.Background())
	require.NoError(t, err)
}

func TestARolloutTellsNobodyBeforeItsStartTime(t *testing.T) {
	e := newRolloutEnv(t, 2)
	at := e.clock.Add(3 * time.Hour)
	e.schedule(t, 5, &at)
	e.groups.set("acme", "fleet", "dev-0", "dev-1", "dev-2")
	e.pass(t)
	r := e.rollout(t, "r1")
	require.Equal(t, RolloutRunning, r.Rollout.State)
	require.Equal(t, 2, r.Progress.Pending, "the group was frozen at the start, not at the start time")
	require.True(t, e.api.RolloutWaitingUntil(r.Rollout).Equal(at))
	require.Empty(t, e.desired.sent)
	require.Equal(t, 5, r.Rollout.MaxInFlight)

	e.advance(3 * time.Hour)
	e.pass(t)
	require.Equal(t, 2, e.rollout(t, "r1").Progress.InFlight)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
}

// storedRollout reads the two columns as a pod of a release without schedules would.
func (e *rolloutEnv) storedRollout(t *testing.T, token string) (limit, cohort int) {
	t.Helper()
	var row struct{ MaxInFlight, CurrentCohort int }
	require.NoError(t, e.api.RDB.DB(tenantCtx("acme")).Raw(
		"SELECT max_in_flight, current_cohort FROM update_rollouts WHERE token = ?", token).Scan(&row).Error)
	return row.MaxInFlight, row.CurrentCohort
}

// A pod of a release without schedules drives every RUNNING rollout it finds. It must find no free slot
// and no current cohort in one with a schedule, at every point of its life.
func TestAScheduledRolloutIsStoredSoThatAnOlderPodLeavesItAlone(t *testing.T) {
	for _, manual := range []bool{true, false} {
		t.Run(fmt.Sprintf("manual=%v", manual), func(t *testing.T) { scheduledRolloutLife(t, manual) })
	}
}

func scheduledRolloutLife(t *testing.T, manual bool) {
	t.Helper()
	e := newRolloutEnv(t, 4)
	ctx := tenantCtx("acme")
	at := e.clock.Add(-time.Hour)
	hidden := func(when string, cohort int) {
		t.Helper()
		limit, stored := e.storedRollout(t, "r1")
		require.Equal(t, []int{-2, -cohort - 1}, []int{limit, stored}, when)
		r := e.rollout(t, "r1").Rollout
		require.Equal(t, []int{2, cohort}, []int{r.MaxInFlight, r.CurrentCohort}, when)
	}
	v, err := e.api.CreateRollout(ctx, RolloutCreateRequest{Token: "r1", ArtifactToken: "fw-2", GroupToken: "fleet", MaxInFlight: 2, StartAt: &at,
		Cohorts: []RolloutCohort{{Name: "half", Percentage: 50, ManualPromotion: manual}, {Name: "rest", Percentage: 100}}})
	require.NoError(t, err)
	require.Equal(t, 2, v.Rollout.MaxInFlight)
	hidden("created", 0)
	_, err = e.api.StartRollout(ctx, "r1")
	require.NoError(t, err)
	hidden("started", 0)
	_, err = e.api.PauseRollout(ctx, "r1")
	require.NoError(t, err)
	_, err = e.api.ResumeRollout(ctx, "r1", nil)
	require.NoError(t, err)
	hidden("resumed", 0)
	e.finishCurrent(t, ota.StateUpdated, "dev-0", "dev-1")
	e.pass(t)
	if manual {
		require.Equal(t, PauseCohortReady, e.rollout(t, "r1").Rollout.PauseReason)
		_, err = e.api.PromoteRollout(ctx, "r1", 0, false)
		require.NoError(t, err)
	}
	e.pass(t)
	hidden("promoted", 1)
	require.Equal(t, 2, e.rollout(t, "r1").Progress.InFlight, "this release goes on with the next cohort")

	_, err = e.api.CreateRollout(ctx, RolloutCreateRequest{Token: "plain", ArtifactToken: "fw-2", GroupToken: "fleet", MaxInFlight: 2})
	require.NoError(t, err)
	limit, cohort := e.storedRollout(t, "plain")
	require.Equal(t, []int{2, 0}, []int{limit, cohort}, "a rollout without a schedule is stored as before")
}
