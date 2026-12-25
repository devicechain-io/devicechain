// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claims_dormant

// The shipped build cannot dispatch without PostgreSQL (the update issuer), so on SQLite these run
// in the claims_dormant pass; rollout_schedule_integration_test.go covers the shipped build.
package model

import (
	"context"
	"errors"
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
}

func (f *fakeZones) DeviceTimezone(_ context.Context, _, device string, _ []string) (string, error) {
	return f.zones[device], f.err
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
	_, err = e.api.AdvanceWindows(context.Background())
	require.NoError(t, err)
}

// lastWindow is the newest update.window sent to a device.
func (e *rolloutEnv) lastWindow(t *testing.T, device string) (opensAt, closesAt time.Time) {
	t.Helper()
	for i := len(e.desired.sent) - 1; i >= 0; i-- {
		m, err := ota.DecodeDesiredUpdate(e.desired.sent[i].body)
		require.NoError(t, err)
		if e.desired.sent[i].device == device && m.Window != nil {
			opensAt, closesAt, err = m.Window.Bounds()
			require.NoError(t, err)
			return opensAt, closesAt
		}
	}
	t.Fatalf("no window was sent to %s", device)
	return
}

func (e *rolloutEnv) current(t *testing.T, device string) *UpdateAssignmentView {
	t.Helper()
	views, err := e.api.CurrentUpdates(tenantCtx("acme"), device)
	require.NoError(t, err)
	require.Len(t, views, 1)
	return &views[0]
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

	e.clock = opens
	e.pass(t)
	require.Equal(t, []string{ota.KindUpdateWindow, ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"),
		"the window goes ahead of the assignment it limits")
	from, to := e.lastWindow(t, "dev-0")
	require.True(t, from.Equal(opens) && to.Equal(closes))
	until, err = e.api.RolloutWaitingUntil(e.rollout(t, "r1").Rollout)
	require.NoError(t, err)
	require.Nil(t, until)

	e.finishCurrent(t, ota.StateUpdated, "dev-0")
	e.clock = closes
	e.pass(t)
	require.Empty(t, e.desired.kinds(t, "dev-1"), "a slot freed after the close waits for the next opening")
	e.clock = opensAgain
	e.pass(t)
	require.Len(t, e.desired.kinds(t, "dev-1"), 2)
}

// The window closes while a device downloads: the download goes on, the device is told not to
// install before the next opening, and no deadline ends the attempt while it waits.
func TestAWindowClosingMidDownloadHoldsTheInstallAndNotTheDownload(t *testing.T) {
	e := newRolloutEnv(t, 1)
	e.schedule(t, 1, nil, utcWindow())
	e.clock = closes.Add(-time.Minute)
	e.pass(t)
	v := e.current(t, "dev-0")
	e.mustApply(t, "acme", "dev-0", progress(v, 1, ota.StageDownloading, "b1"), ota.VerdictApplied)

	e.clock = closes.Add(time.Minute)
	e.pass(t)
	from, _ := e.lastWindow(t, "dev-0")
	require.True(t, from.Equal(opensAgain), "the device is told about the next opening, got %v", from)
	_, err := e.api.GrantDownload(tenantCtx("acme"), "dev-0", v.Assignment.Token)
	require.NoError(t, err, "a download may go on outside the window")
	sent := len(e.desired.sent)
	e.pass(t)
	require.Len(t, e.desired.sent, sent, "it is told once")

	e.mustApply(t, "acme", "dev-0", progress(v, 2, ota.StageVerified, "b1"), ota.VerdictApplied)
	sweep := func() {
		t.Helper()
		_, err := e.api.SweepDeadlines(context.Background(), 100)
		require.NoError(t, err)
	}
	e.clock = closes.Add(48 * time.Hour)
	sweep()
	require.Equal(t, ota.StateVerified, e.state(t, "acme", v), "waiting for the window is not silence")
	require.Equal(t, 1, e.rollout(t, "r1").Progress.InFlight, "a waiting device keeps its place")

	e.clock = opensAgain.Add(testPolicy.Verify - time.Second)
	e.pass(t)
	sweep()
	require.Equal(t, ota.StateVerified, e.state(t, "acme", v))
	e.clock = opensAgain.Add(testPolicy.Verify)
	sweep()
	require.Equal(t, ota.StateTimedOut, e.state(t, "acme", v), "an opening it does not use does end it")
}

func TestAnInstallThatHasBegunIsNoLongerWindowed(t *testing.T) {
	e := newRolloutEnv(t, 1)
	e.schedule(t, 1, nil, utcWindow())
	e.clock = closes.Add(-time.Minute)
	e.pass(t)
	v := e.current(t, "dev-0")
	e.mustApply(t, "acme", "dev-0", progress(v, 1, ota.StageInstalling, "b1"), ota.VerdictApplied)
	sent := len(e.desired.sent)
	e.clock = closes.Add(testPolicy.Install)
	e.pass(t)
	require.Len(t, e.desired.sent, sent, "nothing is sent to a device that is installing")
	_, err := e.api.SweepDeadlines(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, ota.StateUnknown, e.state(t, "acme", v), "the install deadline is not held")
}

func TestADeviceThatWasAwayIsOfferedTheUpdateAtTheNextOpening(t *testing.T) {
	e := newRolloutEnv(t, 1)
	e.schedule(t, 1, nil, utcWindow())
	e.clock = opens
	e.pass(t)
	e.desired.sent = nil // it was offline: nothing arrived

	e.clock = closes.Add(time.Hour)
	e.pass(t)
	ctx := tenantCtx("acme")
	views, err := e.api.CurrentUpdates(ctx, "dev-0")
	require.NoError(t, err)
	require.NoError(t, e.api.PublishSyncAnswer(ctx, "dev-0", views))
	require.Empty(t, e.desired.sent, "a sync outside the window offers nothing new")

	e.clock = opensAgain
	e.pass(t)
	require.Equal(t, []string{ota.KindUpdateWindow, ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
}

func TestAWindowThatCouldNotBeSentIsRetriedAndSentByOneReplica(t *testing.T) {
	e := newRolloutEnv(t, 1)
	e.schedule(t, 1, nil, utcWindow())
	e.clock = opens
	e.pass(t)
	e.mustApply(t, "acme", "dev-0", progress(e.current(t, "dev-0"), 1, ota.StageDownloading, "b1"), ota.VerdictApplied)
	e.clock = closes
	e.desired.sent, e.desired.err = nil, errors.New("broker away")
	res, err := e.api.AdvanceWindows(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res.Failed)
	e.desired.err = nil
	e.pass(t)
	require.Empty(t, e.desired.sent, "the claim holds until its lease ends")
	e.advance(windowLease)
	e.pass(t)
	e.pass(t)
	require.Len(t, e.desired.sent, 2)
}

// Two replicas list the same assignment as due; the second finds it claimed.
func TestADueWindowIsClaimedOnce(t *testing.T) {
	e := newRolloutEnv(t, 1)
	e.schedule(t, 1, nil, utcWindow())
	e.clock = opens
	e.pass(t)
	v := e.current(t, "dev-0")
	e.mustApply(t, "acme", "dev-0", progress(v, 1, ota.StageDownloading, "b1"), ota.VerdictApplied)
	e.desired.sent = nil
	for range 2 {
		require.NoError(t, e.api.advanceWindow(tenantCtx("acme"), "acme", v.Assignment.ID, closes))
	}
	require.Len(t, e.desired.sent, 2, "one window and one assignment")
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
	require.Len(t, e.desired.kinds(t, "dev-0"), 2)
	require.Empty(t, e.desired.kinds(t, "dev-1"))
	opening, err := e.api.InstallOpeningNow(*e.current(t, "dev-0"))
	require.NoError(t, err)
	require.Equal(t, "Asia/Tokyo", opening.Timezone)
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

func TestWindowExpiry(t *testing.T) {
	s, err := utcWindow().schedule("UTC")
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		last     time.Time
		deadline time.Duration
		want     time.Time
	}{
		{"runs out inside its opening", opens.Add(time.Minute), time.Hour, opens.Add(61 * time.Minute)},
		{"the opening ends first", closes.Add(-time.Minute), time.Hour, opensAgain.Add(time.Hour)},
		{"last heard while closed", closes.Add(time.Hour), time.Hour, opensAgain.Add(time.Hour)},
		{"a deadline longer than an opening gets a whole one", closes.Add(time.Hour), 24 * time.Hour, opensAgain.Add(2 * time.Hour)},
	} {
		require.True(t, windowExpiry(s, tc.last, tc.deadline).Equal(tc.want), tc.name)
	}
}
