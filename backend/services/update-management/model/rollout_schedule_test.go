// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claims_dormant

// The shipped build cannot dispatch without PostgreSQL (the update issuer), so on SQLite these run
// in the claims_dormant pass; rollout_schedule_integration_test.go covers the shipped build.
package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/maintwindow"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
)

// The env's clock starts on Sunday 2026-10-11 12:00 UTC. mondayNight opens fourteen hours later.
var (
	mondayNight = maintwindow.Slot{Day: "MONDAY", Start: "02:00", DurationMinutes: 120}
	opens       = time.Date(2026, 10, 12, 2, 0, 0, 0, time.UTC)
	closes      = opens.Add(2 * time.Hour)
	opensAgain  = opens.AddDate(0, 0, 7)
)

type fakeZones struct {
	zones map[string]string
	err   error
	calls int
}

func (f *fakeZones) DeviceTimezones(_ context.Context, _ string, devices []string) (map[string]string, error) {
	f.calls++
	out := map[string]string{}
	for _, d := range devices {
		if z := f.zones[d]; z != "" {
			out[d] = z
		}
	}
	return out, f.err
}

func (e *rolloutEnv) schedule(t *testing.T, maxInFlight int, startAt *time.Time, w *RolloutWindow) {
	t.Helper()
	ctx := tenantCtx("acme")
	_, err := e.api.CreateRollout(ctx, RolloutCreateRequest{Token: "r1", ArtifactToken: "fw-2", GroupToken: "fleet",
		MaxInFlight: maxInFlight, StartAt: startAt, Window: w})
	require.NoError(t, err)
	_, err = e.api.StartRollout(ctx, "r1")
	require.NoError(t, err)
}

func utcWindow() *RolloutWindow {
	return &RolloutWindow{Timezone: "UTC", Slots: []maintwindow.Slot{mondayNight}}
}

func (e *rolloutEnv) pass(t *testing.T) {
	t.Helper()
	_, err := e.api.AdvanceRollouts(context.Background())
	require.NoError(t, err)
}

func TestARolloutTellsNobodyBeforeItsStartTime(t *testing.T) {
	e := newRolloutEnv(t, 2)
	at := e.clock.Add(3 * time.Hour)
	e.schedule(t, 5, &at, nil)
	e.groups.set("acme", "fleet", "dev-0", "dev-1", "dev-2")
	e.pass(t)
	r := e.rollout(t, "r1")
	require.Equal(t, RolloutRunning, r.Rollout.State)
	require.Equal(t, 2, r.Progress.Pending, "the group was frozen at the start, not at the start time")
	until, err := e.api.RolloutWaitingUntil(r.Rollout)
	require.NoError(t, err)
	require.True(t, until.Equal(at))
	require.Empty(t, e.desired.sent)
	require.Equal(t, 5, r.Rollout.MaxInFlight)

	e.advance(3 * time.Hour)
	e.pass(t)
	require.Equal(t, 2, e.rollout(t, "r1").Progress.InFlight)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"), "no window, so none is sent")
}

func TestAWindowedRolloutWorksOnlyWhileTheWindowIsOpen(t *testing.T) {
	e := newRolloutEnv(t, 3)
	e.schedule(t, 1, nil, utcWindow())
	e.pass(t)
	require.Empty(t, e.desired.sent)
	until, err := e.api.RolloutWaitingUntil(e.rollout(t, "r1").Rollout)
	require.NoError(t, err)
	require.True(t, until.Equal(opens))
	limit, cohort := e.storedRollout(t, "r1")
	require.Negative(t, limit, "a pod that does not know windows must find no free slot")
	require.Negative(t, cohort)

	e.clock = opens
	e.pass(t)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
	until, err = e.api.RolloutWaitingUntil(e.rollout(t, "r1").Rollout)
	require.NoError(t, err)
	require.Nil(t, until)

	e.finishCurrent(t, ota.StateUpdated, "dev-0")
	e.clock = closes
	e.pass(t)
	require.Empty(t, e.desired.kinds(t, "dev-1"), "a slot freed after the close waits for the next opening")
	e.clock = opensAgain
	e.pass(t)
	require.Len(t, e.desired.kinds(t, "dev-1"), 1)
}

type countingDevices struct {
	DeviceLookup
	calls int
}

func (c *countingDevices) DeviceOf(ctx context.Context, tenant, device string) (DeviceFacts, bool, error) {
	c.calls++
	return c.DeviceLookup.DeviceOf(ctx, tenant, device)
}

// The zones of a step's targets are one request, and only devices that may take a free slot are looked
// up, so the lookups cannot outlast a short window.
func TestTimeZonesAreReadTogetherAndDevicesOnlyForFreeSlots(t *testing.T) {
	const fleet = 40
	e := newRolloutEnv(t, fleet)
	zones := &fakeZones{}
	devices := &countingDevices{DeviceLookup: e.api.Devices}
	e.api.Timezones, e.api.Devices = zones, devices
	w := utcWindow()
	w.UseDeviceTimezone = true
	e.schedule(t, 1, nil, w)
	require.Equal(t, 1, zones.calls)
	require.Zero(t, devices.calls, "every window is closed")

	e.clock = opens
	devices.calls, zones.calls = 0, 0
	require.Equal(t, 1, e.step(t, "r1").Dispatched)
	require.Equal(t, 1, zones.calls)
	require.LessOrEqual(t, devices.calls, 1+rolloutLookupSpare+1, "the free slot, the spare ones and the check before the send")

	// The devices that were open but not needed come next, not after the whole circle.
	e.finishCurrent(t, ota.StateUpdated, "dev-0")
	require.Equal(t, 1, e.step(t, "r1").Dispatched)
	require.EqualValues(t, 1, e.assignmentCount(t, fmt.Sprintf("dev-%d", 1+rolloutLookupSpare)))
}

func TestEachDeviceIsJudgedInItsOwnTimeZone(t *testing.T) {
	e := newRolloutEnv(t, 4)
	zones := &fakeZones{zones: map[string]string{"dev-0": "Asia/Tokyo", "dev-2": "Mars/Base", "dev-3": "America/New_York"}}
	e.api.Timezones = zones
	w := utcWindow()
	w.UseDeviceTimezone = true
	e.schedule(t, 1, nil, w)
	e.pass(t)
	byDevice := map[string]RolloutTargetView{}
	for _, v := range e.targets(t, "r1", nil) {
		byDevice[v.Target.DeviceToken] = v
	}
	tokyo := time.Date(2026, 10, 11, 17, 0, 0, 0, time.UTC) // Monday 02:00 in Tokyo
	require.True(t, byDevice["dev-0"].Target.NotBefore.Time.Equal(tokyo))
	require.True(t, byDevice["dev-1"].Target.NotBefore.Time.Equal(opens), "a device without a zone uses the rollout's")
	require.Equal(t, CodeInvalidTimezone, byDevice["dev-2"].Target.SkipCode)
	require.True(t, byDevice["dev-3"].Target.NotBefore.Time.Equal(opens.Add(4*time.Hour)))

	e.clock = tokyo
	zones.err = errors.New("device-management is away")
	_, err := e.api.StepRollout(tenantCtx("acme"), e.rollout(t, "r1").Rollout.ID)
	require.Error(t, err, "an unread zone is retried, never guessed")
	require.Empty(t, e.desired.sent)
	zones.err = nil
	e.pass(t)
	require.Len(t, e.desired.kinds(t, "dev-0"), 1)
	require.Empty(t, e.desired.kinds(t, "dev-1"))
}

func TestARolloutWindowIsValidatedWhenItIsCreated(t *testing.T) {
	e := newRolloutEnv(t, 1)
	for name, w := range map[string]RolloutWindow{
		"zone":            {Timezone: "Nowhere/City", Slots: []maintwindow.Slot{mondayNight}},
		"no slots":        {Timezone: "UTC"},
		"slot":            {Timezone: "UTC", Slots: []maintwindow.Slot{{Day: "MON", Start: "02:00", DurationMinutes: 5}}},
		"holiday":         {Timezone: "UTC", Slots: []maintwindow.Slot{mondayNight}, Holidays: []string{"2026-13-01"}},
		"unwired lookup ": {Timezone: "UTC", Slots: []maintwindow.Slot{mondayNight}, UseDeviceTimezone: true},
	} {
		_, err := e.api.CreateRollout(tenantCtx("acme"), RolloutCreateRequest{Token: "bad", ArtifactToken: "fw-2",
			GroupToken: "fleet", MaxInFlight: 1, Window: &w})
		var refusal *RefusalError
		require.ErrorAs(t, err, &refusal, name)
		require.Equal(t, CodeInvalidRollout, refusal.Code)
		require.ErrorContains(t, err, "window", name)
	}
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
