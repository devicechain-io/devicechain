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
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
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
	_, err = e.api.AdvanceWindows(context.Background())
	require.NoError(t, err)
}

// lastAssignment is the newest assignment sent to a device.
func (e *rolloutEnv) lastAssignment(t *testing.T, device string) *ota.UpdateAssignment {
	t.Helper()
	for i := len(e.desired.sent) - 1; i >= 0; i-- {
		if e.desired.sent[i].device != device {
			continue
		}
		m, err := ota.DecodeDesiredUpdate(e.desired.sent[i].body)
		require.NoError(t, err)
		return m.Assignment
	}
	t.Fatalf("nothing was sent to %s", device)
	return nil
}

func (e *rolloutEnv) lastWindow(t *testing.T, device string) (opensAt, closesAt time.Time) {
	t.Helper()
	w, err := e.lastAssignment(t, device).Window()
	require.NoError(t, err)
	require.NotNil(t, w, "the assignment carries no window")
	return w.Opens, w.Closes
}

// sync is a device that connects, or asks at the opening of its window.
func (e *rolloutEnv) sync(t *testing.T, device string) {
	t.Helper()
	views, err := e.api.CurrentUpdates(tenantCtx("acme"), device)
	require.NoError(t, err)
	require.NoError(t, e.api.PublishSyncAnswer(tenantCtx("acme"), device, views))
}

func (e *rolloutEnv) due(t *testing.T, id uint) time.Time {
	t.Helper()
	var row UpdateAssignment
	require.NoError(t, e.api.RDB.DB(tenantCtx("acme")).First(&row, id).Error)
	return row.WindowDueAt.Time.UTC()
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
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"),
		"one message, so the device cannot miss the window it is limited to")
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
	require.Len(t, e.desired.kinds(t, "dev-1"), 1)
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
	sent := len(e.desired.sent)
	e.pass(t)
	require.Len(t, e.desired.sent, sent, "a device that answered asks for itself")
	e.sync(t, "dev-0")
	from, _ := e.lastWindow(t, "dev-0")
	require.True(t, from.Equal(opensAgain), "the device is told about the next opening, got %v", from)
	_, err := e.api.GrantDownload(tenantCtx("acme"), "dev-0", v.Assignment.Token)
	require.NoError(t, err, "a download may go on outside the window")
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
	e.sync(t, "dev-0")
	require.Empty(t, e.desired.sent, "a sync outside the window offers nothing new")

	e.clock = opensAgain
	e.pass(t)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
}

// Nothing was sent: the broker is away, or the policy that admits the update cannot be read. Both are
// failures, and the offer is made again within a lease, not only when the opening ends.
func TestAnOfferThatWasNotSentIsMadeAgainWithinALease(t *testing.T) {
	for name, breakIt := range map[string]func(*rolloutEnv, error){
		"broker": func(e *rolloutEnv, err error) { e.desired.err = err },
		"policy": func(e *rolloutEnv, err error) {
			e.api.updateControl = func(_ context.Context, tenant, _, _ string) (updateAdmission, error) {
				return updateAdmission{active: control.Activation{Mode: control.ModeShadow, Verified: true, PolicyStamp: control.PolicyStamp{Tenant: tenant}}}, err
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, id := unsentOffer(t)
			require.Equal(t, opens, e.due(t, id), "due from the moment it was assigned")
			breakIt(e, errors.New("away"))
			res, err := e.api.AdvanceWindows(context.Background())
			require.NoError(t, err)
			require.Equal(t, AdvanceResult{Stepped: 1, Failed: 1}, res)
			breakIt(e, nil)
			e.pass(t)
			require.Empty(t, e.desired.sent, "the claim holds until its lease ends")
			e.advance(windowLease)
			e.pass(t)
			e.pass(t)
			require.Len(t, e.desired.sent, 1)
			require.Equal(t, closes, e.due(t, id))
		})
	}
}

// The broker acknowledges only after the close. The device may not have got it in time, so it is
// offered the update at the next opening, not the one after.
func TestASendThatEndsAfterTheCloseDoesNotSkipTheNextOpening(t *testing.T) {
	e, id := unsentOffer(t)
	e.clock = closes.Add(-time.Second)
	e.api.Desired = publishFunc(func(context.Context, string, []byte) error { e.clock = closes.Add(time.Second); return nil })
	require.NoError(t, e.api.advanceWindow(tenantCtx("acme"), id))
	e.api.Desired = e.desired
	e.pass(t)
	require.Empty(t, e.desired.sent)
	e.clock = opensAgain
	e.pass(t)
	require.Len(t, e.desired.sent, 1)
}

// The rollout is paused, or aborted, while the writer waits for the device's turn: nothing goes out.
func TestAnOfferIsNotSentOnceItsRolloutStoppedDuringTheWritersWait(t *testing.T) {
	for name, stop := range map[string]func(*Api, context.Context, string) (*UpdateRolloutView, error){
		"paused": (*Api).PauseRollout, "aborted": (*Api).AbortRollout,
	} {
		t.Run(name, func(t *testing.T) {
			e, id := unsentOffer(t)
			e.desired.wait = func() {
				_, err := stop(e.api, tenantCtx("acme"), "r1")
				require.NoError(t, err)
			}
			require.ErrorIs(t, e.api.advanceWindow(tenantCtx("acme"), id), errOfferHeld)
			require.Empty(t, e.desired.sent)
			if name == "aborted" {
				return
			}
			e.desired.wait = nil
			_, err := e.api.ResumeRollout(tenantCtx("acme"), "r1", nil)
			require.NoError(t, err)
			e.advance(windowLease)
			e.pass(t)
			require.Len(t, e.desired.sent, 1)
		})
	}
}

// Two replicas list the same assignment as due; the second finds it claimed.
func TestADueOfferIsClaimedOnce(t *testing.T) {
	e, id := unsentOffer(t)
	for range 2 {
		require.NoError(t, e.api.advanceWindow(tenantCtx("acme"), id))
	}
	require.Len(t, e.desired.sent, 1)
}

// A send that outlasts its lease lets a second replica send too. Both send the same assignment, the
// same bytes, which a device takes as one update (examples/ota-device: TestTheSameOfferTwiceIsOneInstall).
func TestASecondReplicaSendsTheSameAssignment(t *testing.T) {
	e, id := unsentOffer(t)
	e.desired.wait = func() {
		e.desired.wait = nil
		e.advance(windowLease)
		require.NoError(t, e.api.advanceWindow(tenantCtx("acme"), id))
	}
	require.NoError(t, e.api.advanceWindow(tenantCtx("acme"), id))
	require.Len(t, e.desired.sent, 2)
	require.Equal(t, string(e.desired.sent[0].body), string(e.desired.sent[1].body))
	require.EqualValues(t, 1, e.assignmentCount(t, "dev-0"))
	require.Equal(t, closes, e.due(t, id))
}

// The answer to a sync permits the install only while the window is open by the platform's clock.
func TestASyncIsAnsweredWithItsIdOnlyWhileTheWindowIsOpen(t *testing.T) {
	e := newRolloutEnv(t, 1)
	e.schedule(t, 1, nil, utcWindow())
	e.clock = opens
	e.pass(t)
	require.Empty(t, e.lastAssignment(t, "dev-0").SyncID, "an offer answers no question")
	e.mustApply(t, "acme", "dev-0", progress(e.current(t, "dev-0"), 1, ota.StageDownloading, "b1"), ota.VerdictApplied)
	for at, want := range map[time.Time]string{closes.Add(-time.Second): "ask-1", closes: "", opensAgain: "ask-1"} {
		e.clock = at
		v := e.current(t, "dev-0")
		v.SyncID = "ask-1"
		require.NoError(t, e.api.PublishSyncAnswer(tenantCtx("acme"), "dev-0", []UpdateAssignmentView{*v}))
		require.Equal(t, want, e.lastAssignment(t, "dev-0").SyncID, at)
	}
}

// unsentOffer is a rollout r1 whose device dev-0 was dispatched to but not told yet: due now.
func unsentOffer(t *testing.T) (*rolloutEnv, uint) {
	e := newRolloutEnv(t, 1)
	e.schedule(t, 1, nil, utcWindow())
	e.clock = opens
	e.step(t, "r1")
	require.Empty(t, e.desired.sent, "only the offer loop sends it")
	return e, e.current(t, "dev-0").Assignment.ID
}

type publishFunc func(ctx context.Context, device string, body []byte) error

func (f publishFunc) PublishDesired(ctx context.Context, device string, body []byte, _ func() error) error {
	return f(ctx, device, body)
}

// Admission, the ticket and the unit check take time. An offer that was in the window before them and
// is not after them is not sent, and one that is sent may wait for the broker until the close at most.
func TestAnOfferIsNotSentOnceItsWindowClosedDuringTheWaits(t *testing.T) {
	e, id := unsentOffer(t)
	late := closes
	e.api.updateControl = func(_ context.Context, tenant, _, _ string) (updateAdmission, error) {
		e.clock = late
		return updateAdmission{active: control.Activation{Mode: control.ModeShadow, Verified: true, PolicyStamp: control.PolicyStamp{Tenant: tenant}}}, nil
	}
	require.ErrorIs(t, e.api.advanceWindow(tenantCtx("acme"), id), errOfferHeld)
	require.Empty(t, e.desired.sent)

	e.clock, late = opensAgain, opensAgain.Add(2*time.Hour-time.Second)
	var left time.Duration
	e.api.Desired = publishFunc(func(ctx context.Context, _ string, _ []byte) error {
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		left = time.Until(deadline)
		return nil
	})
	require.NoError(t, e.api.advanceWindow(tenantCtx("acme"), id))
	require.LessOrEqual(t, left, time.Second)
}

func TestAPausedRolloutMakesNoFirstOffer(t *testing.T) {
	e, _ := unsentOffer(t)
	ctx := tenantCtx("acme")
	_, err := e.api.PauseRollout(ctx, "r1")
	require.NoError(t, err)
	e.pass(t)
	e.sync(t, "dev-0")
	e.clock = opensAgain
	e.pass(t)
	require.Empty(t, e.desired.sent)
	_, err = e.api.ResumeRollout(ctx, "r1", nil)
	require.NoError(t, err)
	e.pass(t)
	require.Len(t, e.desired.sent, 1)
}

func TestAnAbortedRolloutMakesNoFirstOffer(t *testing.T) {
	e := newRolloutEnv(t, 2)
	e.schedule(t, 2, nil, utcWindow())
	e.clock = opens
	e.pass(t)
	answered, silent := e.current(t, "dev-0"), e.current(t, "dev-1")
	e.mustApply(t, "acme", "dev-0", progress(answered, 1, ota.StageDownloading, "b1"), ota.VerdictApplied)
	e.desired.sent = nil
	ctx := tenantCtx("acme")
	_, err := e.api.AbortRollout(ctx, "r1")
	require.NoError(t, err)
	require.Equal(t, ota.StateDownloading, e.state(t, "acme", answered), "a device at work is left to finish")
	require.Equal(t, ota.StateCancelled, e.state(t, "acme", silent))
	e.clock = opensAgain
	e.pass(t)
	e.sync(t, "dev-1")
	require.Empty(t, e.desired.sent)

	// The offer did arrive and only the answer is late: the download is refused as gone.
	_, err = e.api.GrantDownload(ctx, "dev-1", silent.Assignment.Token)
	var refusal *GrantRefusal
	require.ErrorAs(t, err, &refusal)
	require.True(t, refusal.Stale)
}

// A second rollout took over the same assignment, so aborting the first does not end it.
func TestAbortLeavesAnUpdateAnotherRolloutWants(t *testing.T) {
	e, _ := unsentOffer(t)
	ctx := tenantCtx("acme")
	e.create(t, "r2", 1, nil)
	_, err := e.api.StartRollout(ctx, "r2")
	require.NoError(t, err)
	_, err = e.api.AbortRollout(ctx, "r1")
	require.NoError(t, err)
	e.pass(t)
	require.Len(t, e.desired.sent, 1)
}

// One tenant with more waiting devices than a pass takes, all due earlier, does not keep another
// tenant's device from its offer in the same pass.
func TestOneTenantDoesNotUseUpAnothersWindow(t *testing.T) {
	e := newRolloutEnv(t, offersPerTenant+10)
	e.api.Desired = publishFunc(func(context.Context, string, []byte) error { return errors.New("broker away") })
	e.schedule(t, 100, nil, utcWindow())
	e.clock = opens
	e.step(t, "r1")
	e.step(t, "r1")
	e.advance(time.Second)
	other := tenantCtx("globex")
	e.availableArtifact(t, "globex", "fw-2", "2.0.0", []byte("firmware two"))
	_, err := e.api.CreateRollout(other, RolloutCreateRequest{Token: "r1", ArtifactToken: "fw-2", GroupToken: "fleet", MaxInFlight: 1, Window: utcWindow()})
	require.NoError(t, err)
	_, err = e.api.StartRollout(other, "r1")
	require.NoError(t, err)

	e.advance(2 * windowLease)
	var mu sync.Mutex
	var sent []string
	e.api.Desired = publishFunc(func(ctx context.Context, _ string, _ []byte) error {
		mu.Lock()
		defer mu.Unlock()
		tenant, _ := core.TenantFromContext(ctx)
		sent = append(sent, tenant)
		return nil
	})
	_, err = e.api.AdvanceWindows(context.Background())
	require.NoError(t, err)
	require.Len(t, sent, offersPerTenant+1)
	require.Contains(t, sent[:2], "globex", "its offer is in the first round, not after the other tenant's")
	_, err = e.api.AdvanceWindows(context.Background())
	require.NoError(t, err)
	require.Len(t, sent, offersPerTenant+11, "the rest follows in the next pass")
}

// A pass may be slow. Each claim is leased from the clock at that moment, and a replica whose lease
// was taken over does not write the due time the other one set.
func TestALeaseIsCurrentAndItsOwnersToWrite(t *testing.T) {
	e := newRolloutEnv(t, 2)
	e.schedule(t, 2, nil, utcWindow())
	e.clock = opens
	e.step(t, "r1")
	first, second := e.current(t, "dev-0").Assignment.ID, e.current(t, "dev-1").Assignment.ID
	broker := func(context.Context) error {
		e.advance(2 * windowLease)
		return errors.New("broker slow")
	}
	e.api.Desired = publishFunc(func(ctx context.Context, _ string, _ []byte) error { return broker(ctx) })
	for _, id := range []uint{first, second} {
		require.Error(t, e.api.advanceWindow(tenantCtx("acme"), id))
	}
	require.Equal(t, opens.Add(windowLease), e.due(t, first))
	require.Equal(t, opens.Add(3*windowLease), e.due(t, second), "the lease starts when the claim is made")

	theirs := closes.Add(-time.Minute)
	broker = func(ctx context.Context) error {
		return e.api.RDB.DB(ctx).Model(&assignmentWindowDue{}).Where("id = ?", first).Update("window_due_at", theirs).Error
	}
	require.NoError(t, e.api.advanceWindow(tenantCtx("acme"), first))
	require.Equal(t, theirs, e.due(t, first))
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
