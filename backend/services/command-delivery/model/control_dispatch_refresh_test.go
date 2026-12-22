// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
)

// heldClockReader answers every dispatch question with the same standing hold, observed at the
// worker clock plus the read's latency, and the claim floor at the worker clock.
type heldClockReader struct {
	clock    *time.Time
	latency  *time.Duration
	reads    *int
	coverage *int64 // the device coverage generation, when not nil
}

func (r heldClockReader) ReadControlEvidence(_ context.Context, devices []string, _ string, _ ControlEffect) (ControlEvidenceAnswer, error) {
	*r.reads++
	generation := int64(7)
	observed, until := r.clock.Add(*r.latency), r.clock.Add(time.Hour)
	decisions := make(map[string]control.Decision, len(devices))
	for _, device := range devices {
		decision := control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold,
			ClaimToken: "hold", CoverageEpoch: "held", Generation: &generation, ObservedAt: &observed, ValidUntil: &until}
		if r.coverage != nil {
			decision.DeviceCoverage = &control.DeviceCoverageVersion{Device: 1, Generation: *r.coverage}
		}
		decisions[device] = decision
	}
	return ControlEvidenceAnswer{Decisions: decisions}, nil
}

func (r heldClockReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	tenant, _ := core.TenantFromContext(ctx)
	return control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 7, ObservedAt: *r.clock}, nil
}

// heldDispatchFixture queues n commands for tenant A before any hold is read, then installs a
// reader whose hold never lapses. It returns the commands and their dispatch-floor keys.
func heldDispatchFixture(t *testing.T, n int) (*Api, []*Command, []dispatchFloorKey, *time.Time, *time.Duration, *int) {
	t.Helper()
	api := newBatchTestApi(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	pool.SetMaxOpenConns(1)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{},
		&commandControlFloor{}, &commandControlVerdict{}))
	commands := make([]*Command, n)
	for i := range commands {
		commands[i], err = api.CreateCommand(ctx, &CommandCreateRequest{Token: fmt.Sprintf("held-%03d", i),
			DeviceToken: fmt.Sprintf("lamp-%03d", i), Name: "setDim"})
		require.NoError(t, err)
	}
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	// The worker clock runs in the past so the floor's corrective sync time is never capped.
	clock := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)
	latency, reads := time.Duration(0), 0
	api.dispatchNow = func() time.Time { return clock }
	api.ControlEvidence = heldClockReader{clock: &clock, latency: &latency, reads: &reads}
	tctx := core.WithTenant(context.Background(), "A")
	placement := api.RDB.EvidencePlacementOf(tctx)
	incarnation, err := controljournal.EvidenceIncarnation(api.ControlJournal.EvidenceDB(tctx, placement), "A", clock)
	require.NoError(t, err)
	keys := make([]dispatchFloorKey, n)
	for i, cmd := range commands {
		keys[i] = dispatchFloorKey{tenant: dispatchEpoch("A", placement, incarnation), id: cmd.ID}
	}
	return api, commands, keys, &clock, &latency, &reads
}

// TestAStandingHoldIsRefusedAtEveryDispatchBetweenWorkerTicks is the harborpulse east-quay-hold
// race: a command queued before a hold, whose hold is still in force, must be journalled
// WOULD_REFUSE / CONTROL_HOLD whenever it is dispatched — never WOULD_DEFER / VERDICT_EXPIRED
// because the re-verdict worker let the cached verdict lapse before refreshing it.
//
// Each tick models the re-verdict worker's real cadence. The evidence read takes a varying
// latency, so a refreshed verdict is observed (and usable) only that long after the tick starts;
// the verdict the previous tick left must still cover a dispatch in that gap.
func TestAStandingHoldIsRefusedAtEveryDispatchBetweenWorkerTicks(t *testing.T) {
	api, commands, keys, clock, latency, reads := heldDispatchFixture(t, 1)
	requireHeldTicks(t, api, commands, keys, clock, latency)
	require.Positive(t, *reads)
}

// TestAStandingHoldIsRefusedAcrossAMultiPageScan: more active commands than one locator page
// must not stretch the revisit beyond the verdict's freshness.
func TestAStandingHoldIsRefusedAcrossAMultiPageScan(t *testing.T) {
	// Keep the worker's context deadlines on simulated time too. SQLite work
	// under -race must not consume the tick while the dispatch clock stands still.
	synctest.Test(t, func(t *testing.T) {
		api, commands, keys, clock, latency, _ := heldDispatchFixture(t, 2*dispatchFloorPage+3)
		requireHeldTicks(t, api, commands, keys, clock, latency)
	})
}

func requireHeldTicks(t *testing.T, api *Api, commands []*Command, keys []dispatchFloorKey, clock *time.Time, latency *time.Duration) {
	t.Helper()
	start := *clock
	var floorCursor controlFloorScan
	var cursor dispatchScan
	observe := func(tick int, at time.Time) {
		t.Helper()
		for i, cmd := range commands {
			decision, _ := api.dispatchFloor.observe(keys[i], cmd, CommandQueued.String(), sql.NullString{},
				dispatchCapture{at: at, revision: api.dispatchFloor.version()}, at)
			require.Equal(t, control.OutcomeWouldRefuse, decision.Result,
				"tick %d, %s after its start, command %d: %s", tick, at.Sub(start.Add(time.Duration(tick)*dispatchFloorInterval)), i, decision.Reason)
			require.Equal(t, control.ReasonControlHold, decision.Reason)
		}
	}
	// The read latency varies from tick to tick, and stays under half an interval.
	for tick, lag := range []time.Duration{100, 100, 400, 100, 400, 400, 100, 250, 450, 100} {
		*clock = start.Add(time.Duration(tick) * dispatchFloorInterval)
		*latency = lag * time.Millisecond
		_, _, ok := api.syncControlFloors(context.Background(), 0, &floorCursor)
		require.True(t, ok)
		if tick > 0 {
			// The refresh this tick starts has not landed yet: the last tick's verdict still answers.
			observe(tick, clock.Add(*latency-time.Millisecond))
		}
		api.syncDispatchEvidence(context.Background(), 0, &cursor)
		for _, after := range []time.Duration{*latency + time.Millisecond, dispatchFloorInterval - time.Millisecond} {
			observe(tick, clock.Add(after))
		}
	}
}

// TestADeviceCoverageBumpDoesNotLapseAStandingHold: a posted intent plan writes a desired
// revision on the held lamp, which moves the device's coverage version. A verdict read for
// another command on the lamp after that carries the new version, and the queued command's own
// verdict must follow within the same visit rather than answer VERDICT_EXPIRED until it lapses.
func TestADeviceCoverageBumpDoesNotLapseAStandingHold(t *testing.T) {
	api, commands, keys, clock, latency, _ := heldDispatchFixture(t, 1)
	coverage := int64(1)
	reader := api.ControlEvidence.(heldClockReader)
	reader.coverage = &coverage
	api.ControlEvidence = reader
	start := *clock
	var floorCursor controlFloorScan
	var cursor dispatchScan
	*latency = 100 * time.Millisecond
	tick := func(n int) {
		*clock = start.Add(time.Duration(n) * dispatchFloorInterval)
		_, _, ok := api.syncControlFloors(context.Background(), 0, &floorCursor)
		require.True(t, ok)
		api.syncDispatchEvidence(context.Background(), 0, &cursor)
	}
	tick(0)
	tick(1)
	// The plan posts, and a second effect on the same lamp is queued and read at the new version.
	coverage++
	_, err := api.CreateCommand(as(core.WithTenant(context.Background(), "A"), personClaims()),
		&CommandCreateRequest{Token: "after-plan", DeviceToken: commands[0].DeviceToken, Name: "setColour"})
	require.NoError(t, err)
	tick(2)
	at := clock.Add(dispatchFloorInterval / 2)
	decision, _ := api.dispatchFloor.observe(keys[0], commands[0], CommandQueued.String(), sql.NullString{},
		dispatchCapture{at: at, revision: api.dispatchFloor.version()}, at)
	require.Equal(t, control.OutcomeWouldRefuse, decision.Result, decision.Reason)
	require.Equal(t, coverage, decision.DeviceCoverage.Generation)
}

// slowHeldReader is a heldClockReader whose every read takes more than half a tick.
type slowHeldReader struct{ heldClockReader }

func (r slowHeldReader) ReadControlEvidence(ctx context.Context, devices []string, point string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	*r.clock = r.clock.Add(dispatchFloorInterval/2 + time.Millisecond)
	return r.heldClockReader.ReadControlEvidence(ctx, devices, point, effect)
}

// TestAScanThatOverrunsHalfATickResumesOnTheNext: paging on within a tick is bounded, so a slow
// device-management leaves the rest of the shard to the next tick instead of overrunning it.
func TestAScanThatOverrunsHalfATickResumesOnTheNext(t *testing.T) {
	api, commands, _, _, _, reads := heldDispatchFixture(t, 2*dispatchFloorPage+3)
	api.ControlEvidence = slowHeldReader{api.ControlEvidence.(heldClockReader)}
	var floorCursor controlFloorScan
	_, _, ok := api.syncControlFloors(context.Background(), 0, &floorCursor)
	require.True(t, ok)
	var cursor dispatchScan
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.Equal(t, 1, *reads, "one page is read before the tick's paging budget is spent")
	require.Equal(t, commands[dispatchFloorPage-1].ID, cursor.after, "the next tick resumes after the first page")
}

// pointStallReader answers like heldClockReader, except that a question about the stalled
// point waits out the whole tick, as a device-management that keeps timing out does.
type pointStallReader struct {
	heldClockReader
	stalled string
	asked   *[]string
}

func (r pointStallReader) ReadControlEvidence(ctx context.Context, devices []string, point string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	*r.asked = append(*r.asked, point)
	if point == r.stalled {
		<-ctx.Done()
		return ControlEvidenceAnswer{}, ctx.Err()
	}
	return r.heldClockReader.ReadControlEvidence(ctx, devices, point, effect)
}

// TestAStalledQuestionCannotStarveTheTenantsOtherQuestions: one tenant's questions share the
// tick's deadline. If the question asked first always uses it up, a fixed command-ID order
// would leave the later question unasked on every tick; each visit starts one question later
// instead (see TestAStalledQuestionGetsNoMoreThanItsShareOfFirstTurns for the page shapes and
// shard interleavings a tick counter got wrong).
func TestAStalledQuestionCannotStarveTheTenantsOtherQuestions(t *testing.T) {
	api, _, _, _, _, _ := heldDispatchFixture(t, 0)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	for i, name := range []string{"setDim", "setColor"} {
		_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: fmt.Sprintf("stall-%d", i),
			DeviceToken: "lamp-stall", Name: name})
		require.NoError(t, err)
	}
	var asked []string
	api.ControlEvidence = pointStallReader{api.ControlEvidence.(heldClockReader), "setDim", &asked}
	var floorCursor controlFloorScan
	_, _, ok := api.syncControlFloors(context.Background(), 0, &floorCursor)
	require.True(t, ok)
	var cursor dispatchScan
	for range 2 {
		api.syncDispatchEvidence(context.Background(), 0, &cursor)
	}
	require.Contains(t, asked, "setColor", "two ticks asked only %v", asked)
}
