// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	scaleImage  = "localhost:5000/device-management:candidate"
	scaleDigest = "localhost:5000/device-management@sha256:" + "aa00000000000000000000000000000000000000000000000000000000000000"
)

func scalePod(uid string) SnapshotScalePod {
	return SnapshotScalePod{UID: uid, Image: scaleImage, ImageID: scaleDigest, OptedIn: true}
}

func TestSnapshotScalePreviewOptInFailsClosed(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		got, err := SnapshotScalePreviewEnabled(func(string) string { return value })
		require.NoError(t, err, value)
		require.Equal(t, want, got, value)
	}
	for _, value := range []string{"TRUE", "1", "yes", " true", "on"} {
		_, err := SnapshotScalePreviewEnabled(func(string) string { return value })
		require.Error(t, err, value)
	}
}

type scaleClock struct{ now time.Time }

func (c *scaleClock) advance(d time.Duration) { c.now = c.now.Add(d) }

// The clock starts at the real present: census leases bound real transaction contexts in
// the route tests, so a fixed date would turn them into already-expired deadlines one day.
func newScaleCensus() (*snapshotScaleCensus, *scaleClock) {
	clock := &scaleClock{now: time.Now().Truncate(time.Second)}
	return &snapshotScaleCensus{self: "self", now: func() time.Time { return clock.now }}, clock
}

// census takes one census at the clock's current time, read in no time at all.
func census(c *snapshotScaleCensus, clock *scaleClock, pods []SnapshotScalePod, err error) {
	c.observe(clock.now, pods, err)
}

// settle runs clean censuses one period apart until activation opens.
func settle(t *testing.T, c *snapshotScaleCensus, clock *scaleClock, pods []SnapshotScalePod) {
	t.Helper()
	for range snapshotScaleSettle / SnapshotScaleCensusPeriod {
		census(c, clock, pods, nil)
		require.False(t, c.activated(), "open before the settle period")
		clock.advance(SnapshotScaleCensusPeriod)
	}
	census(c, clock, pods, nil)
	require.True(t, c.activated())
}

// Open only after a full settle period of clean censuses, and only for a lease counted
// from the start of the read that renewed it.
func TestSnapshotScaleCensusSettlesThenLeases(t *testing.T) {
	c, clock := newScaleCensus()
	clean := []SnapshotScalePod{scalePod("self"), scalePod("peer")}
	settle(t, c, clock, clean)
	clock.advance(snapshotScaleLease - time.Nanosecond)
	require.True(t, c.activated())
	clock.advance(time.Nanosecond)
	require.False(t, c.activated(), "a census that stops renewing must lapse")
	clock.advance(time.Nanosecond)
	census(c, clock, clean, nil)
	require.False(t, c.activated(), "a clean read after a gap longer than the lease restarts the settle period")
	c, clock = newScaleCensus()
	settle(t, c, clock, clean)
	c.withdraw()
	require.False(t, c.activated())
	census(c, clock, clean, nil)
	require.False(t, c.activated(), "withdraw restarts the settle period")
}

// A read that answers late describes a cluster that may have moved on: it closes, and
// the lease is counted from when the read started.
func TestSnapshotScaleCensusRefusesAStaleRead(t *testing.T) {
	c, clock := newScaleCensus()
	clean := []SnapshotScalePod{scalePod("self")}
	settle(t, c, clock, clean)
	started := clock.now
	clock.advance(snapshotScaleReadBound + time.Nanosecond)
	c.observe(started, clean, nil)
	require.False(t, c.activated(), "a read slower than the bound must close")

	c, clock = newScaleCensus()
	settle(t, c, clock, clean)
	started = clock.now.Add(SnapshotScaleCensusPeriod)
	clock.advance(SnapshotScaleCensusPeriod + snapshotScaleReadBound)
	c.observe(started, clean, nil)
	require.True(t, c.activated())
	clock.now = started.Add(snapshotScaleLease)
	require.False(t, c.activated(), "the lease runs from the read's start, not its answer")
}

// A read that started inside the lease but answers after it ran out must not renew it:
// the lapse closes the generation, so a guard taken before it stays dead even after the
// census converges again.
func TestSnapshotScaleCensusDoesNotBridgeALapsedLease(t *testing.T) {
	c, clock := newScaleCensus()
	clean := []SnapshotScalePod{scalePod("self")}
	settle(t, c, clock, clean)
	last := clock.now
	guard := c.guard()
	started := last.Add(9 * time.Second) // within the lease, and within the gap rule
	clock.now = last.Add(snapshotScaleLease + 500*time.Millisecond)
	require.False(t, c.activated(), "the lease has run out")
	c.observe(started, clean, nil) // answered inside the read bound
	require.False(t, c.activated(), "an answer after the lapse must not renew it")
	require.False(t, guard(), "nor bring back a guard taken before the lapse")
	clock.advance(snapshotScaleLease + time.Second) // start the next run afresh
	settle(t, c, clock, clean)
	require.False(t, guard(), "a later convergence opens a new generation")
	require.True(t, c.guard()())
}

// The read itself is bounded, so a hung inventory cannot hold the census open.
func TestSnapshotScaleCensusBoundsTheRead(t *testing.T) {
	var opted Api
	opted.EnableSnapshotScalePreview("self", func(ctx context.Context) ([]SnapshotScalePod, error) {
		deadline, ok := ctx.Deadline()
		require.True(t, ok, "the inventory read must carry a deadline")
		require.LessOrEqual(t, time.Until(deadline), snapshotScaleReadBound)
		return nil, ctx.Err()
	})
	require.NoError(t, opted.RunSnapshotScaleCensus(context.Background()))
}

// A post that checked activation must fail its final check once the census closed,
// even if a later census has opened it again.
func TestSnapshotScaleGuardIsBoundToItsGeneration(t *testing.T) {
	c, clock := newScaleCensus()
	clean := []SnapshotScalePod{scalePod("self")}
	settle(t, c, clock, clean)
	guard := c.guard()
	require.True(t, guard())
	census(c, clock, append(clean, SnapshotScalePod{UID: "old", Image: "old"}), nil)
	require.False(t, guard(), "withdrawn under the post")
	settle(t, c, clock, clean)
	require.True(t, c.activated())
	require.False(t, guard(), "a reopening must not validate a post checked before the close")
	require.True(t, c.guard()())
	fresh := c.guard()
	c.withdraw()
	require.False(t, fresh(), "withdrawn")
}

// Every dirty census closes at once and restarts the settle period.
func TestSnapshotScaleCensusRefusesAnyOtherWriter(t *testing.T) {
	other := func(f func(*SnapshotScalePod)) []SnapshotScalePod {
		p := scalePod("old")
		f(&p)
		return []SnapshotScalePod{scalePod("self"), p}
	}
	for _, tc := range []struct {
		name string
		pods []SnapshotScalePod
		err  error
	}{
		{"previous release", other(func(p *SnapshotScalePod) {
			p.Image = "ghcr.io/devicechain-io/device-management:v1.16.0"
			p.ImageID = "ghcr.io/devicechain-io/device-management@sha256:" + "bb00000000000000000000000000000000000000000000000000000000000000"
		}), nil},
		{"same tag, another digest", other(func(p *SnapshotScalePod) {
			p.ImageID = "localhost:5000/device-management@sha256:" + "cc00000000000000000000000000000000000000000000000000000000000000"
		}), nil},
		{"not started yet", other(func(p *SnapshotScalePod) { p.ImageID = "" }), nil},
		{"self missing", []SnapshotScalePod{scalePod("peer")}, nil},
		{"same build, not opted in", other(func(p *SnapshotScalePod) { p.OptedIn = false }), nil},
		{"self not opted in", []SnapshotScalePod{{UID: "self", Image: scaleImage, ImageID: scaleDigest}}, nil},
		{"self without a digest", []SnapshotScalePod{{UID: "self", Image: scaleImage, OptedIn: true}}, nil},
		{"self pod carries a second writer", []SnapshotScalePod{scalePod("self"), {UID: "self", Image: "old", OptedIn: true}}, nil},
		{"self finished", []SnapshotScalePod{{UID: "self", Image: scaleImage, ImageID: scaleDigest, OptedIn: true, Finished: true}}, nil},
		{"empty inventory", nil, nil},
		{"read failed", []SnapshotScalePod{scalePod("self")}, errors.New("boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, clock := newScaleCensus()
			clean := []SnapshotScalePod{scalePod("self")}
			settle(t, c, clock, clean)
			census(c, clock, tc.pods, tc.err)
			require.False(t, c.activated())
			clock.advance(SnapshotScaleCensusPeriod)
			census(c, clock, clean, nil)
			require.False(t, c.activated(), "a dirty census must restart the settle period")
		})
	}
}

// A finished predecessor runs nothing and must not hold activation closed forever.
func TestSnapshotScaleCensusIgnoresFinishedPods(t *testing.T) {
	old := SnapshotScalePod{UID: "old", Image: "ghcr.io/devicechain-io/device-management:v1.16.0", Finished: true}
	c, _ := newScaleCensus()
	require.True(t, c.clean([]SnapshotScalePod{scalePod("self"), old}))
}

func TestBuildingsAloneKeepsBulkChangesClosed(t *testing.T) {
	var api Api
	pod := scalePod("self")
	pod.OptedIn, pod.Buildings = false, true
	pods := []SnapshotScalePod{pod}
	api.EnableBuildingCensus("self", func(context.Context) ([]SnapshotScalePod, error) { return pods, nil })
	c, clock := newScaleCensus()
	api.buildingCensus.now = c.now
	ctx := context.Background()
	require.False(t, api.ConfirmBuildingWrite(ctx))
	settle(t, api.buildingCensus, clock, pods)
	require.True(t, api.ConfirmBuildingWrite(ctx))
	require.False(t, api.SnapshotScalePreview())
	require.False(t, api.fleetDriver.scale)
	require.False(t, api.FleetScalePacing())
	require.Equal(t, FleetSnapshotCapabilities(), api.SnapshotCapabilities())
	api.WithdrawSnapshotScale()
	require.False(t, api.ConfirmBuildingWrite(ctx))
}

func TestBuildingWriteRequiresFreshInventory(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		peer SnapshotScalePod
		lag  time.Duration
	}{
		{"old image", SnapshotScalePod{UID: "old", Image: "dm:old", ImageID: "dm@sha256:old", Buildings: true}, 0},
		{"bulk only", scalePod("peer"), 0},
		{"stale read", SnapshotScalePod{}, snapshotScaleReadBound + time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var api Api
			c, clock := newScaleCensus()
			self := scalePod("self")
			self.Buildings = true
			pods := []SnapshotScalePod{self}
			var delay time.Duration
			inventory := func(context.Context) ([]SnapshotScalePod, error) {
				clock.advance(delay)
				return pods, nil
			}
			api.EnableBuildingCensus("self", inventory)
			api.buildingCensus.now = c.now
			settle(t, api.buildingCensus, clock, pods)
			require.True(t, api.ConfirmBuildingWrite(ctx))

			// The periodic lease is still live. The write must read again.
			if tc.peer.UID != "" {
				pods = append(pods, tc.peer)
			}
			delay = tc.lag
			require.False(t, api.ConfirmBuildingWrite(ctx), "a settled lease cannot excuse a mixed or slow list")
			if tc.peer.UID != "" {
				pods = pods[:1]
				require.False(t, api.ConfirmBuildingWrite(ctx), "mixed writers must settle again")
			}
			delay = 0
			clock.advance(snapshotScaleLease)
			require.False(t, api.ConfirmBuildingWrite(ctx), "a fresh list cannot revive an expired lease")
		})
	}
}

func TestWriterCensusSharesReadButChecksEachOptIn(t *testing.T) {
	var api Api
	self, peer := scalePod("self"), scalePod("peer")
	self.Buildings = true
	pods := []SnapshotScalePod{self, peer}
	reads := 0
	inventory := func(context.Context) ([]SnapshotScalePod, error) {
		reads++
		return pods, nil
	}
	api.EnableSnapshotScalePreview("self", inventory)
	api.EnableBuildingCensus("self", inventory)
	c, clock := newScaleCensus()
	api.snapshotScale.now, api.buildingCensus.now = c.now, c.now
	ctx := context.Background()
	pass := func() {
		before := reads
		require.NoError(t, api.RunSnapshotScaleCensus(ctx))
		require.Equal(t, before+1, reads)
		clock.advance(SnapshotScaleCensusPeriod)
	}
	for range snapshotScaleSettle/SnapshotScaleCensusPeriod + 1 {
		pass()
	}
	require.True(t, api.SnapshotCapabilities().StartActivated)
	require.False(t, api.ConfirmBuildingWrite(ctx))
	pods[1].Buildings = true
	for range snapshotScaleSettle/SnapshotScaleCensusPeriod + 1 {
		pass()
	}
	require.True(t, api.ConfirmBuildingWrite(ctx))
	require.True(t, api.SnapshotCapabilities().StartActivated)
	pods[1].OptedIn = false
	pass()
	require.True(t, api.ConfirmBuildingWrite(ctx))
	require.False(t, api.SnapshotCapabilities().StartActivated)
}

// Without the opt-in nothing changes: the legacy cap, activation closed. With it, only
// a passed census lifts the cap.
func TestSnapshotScalePreviewOnlyLiftsTheCapForAnOptedInConvergedInstall(t *testing.T) {
	var plain Api
	require.False(t, plain.SnapshotScalePreview())
	require.False(t, plain.FleetScalePacing())
	caps := plain.SnapshotCapabilities()
	require.False(t, caps.StartActivated)
	require.EqualValues(t, fleetSnapshotLegacyCap, caps.MaxTargets)

	var pods []SnapshotScalePod
	var opted Api
	opted.EnableSnapshotScalePreview("self", func(context.Context) ([]SnapshotScalePod, error) { return pods, nil })
	require.True(t, opted.SnapshotScalePreview())
	require.False(t, opted.FleetScalePacing(), "scale pacing waits for convergence, beside replicas that count permits the earlier way")
	clock := &scaleClock{now: time.Now().Truncate(time.Second)}
	opted.snapshotScale.now = func() time.Time { return clock.now }
	require.False(t, opted.snapshotActivated(), "opting in alone must not activate")
	pods = []SnapshotScalePod{scalePod("self")}
	for range snapshotScaleSettle / SnapshotScaleCensusPeriod {
		require.NoError(t, opted.RunSnapshotScaleCensus(context.Background()))
		clock.advance(SnapshotScaleCensusPeriod)
	}
	require.NoError(t, opted.RunSnapshotScaleCensus(context.Background()))
	require.True(t, opted.FleetScalePacing())
	caps = opted.SnapshotCapabilities()
	require.True(t, caps.StartActivated)
	require.EqualValues(t, MaxFleetTargetSnapshotMembers, caps.MaxTargets)
	pods = append(pods, SnapshotScalePod{UID: "old", Image: "ghcr.io/devicechain-io/device-management:v1.16.0"})
	require.NoError(t, opted.RunSnapshotScaleCensus(context.Background()))
	require.False(t, opted.SnapshotCapabilities().StartActivated)
	require.EqualValues(t, fleetSnapshotLegacyCap, opted.SnapshotCapabilities().MaxTargets)
	require.False(t, opted.FleetScalePacing(), "a mixed census returns to the earlier accounting")
}

// A census that closes while a snapshot post is inside its transaction rolls the post
// back at the final step, through the real posting path.
func TestSnapshotScaleWithdrawalUnderAPostRollsItBack(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	c, clock := newScaleCensus()
	e.api.fleetSnapshots, e.api.snapshotScale = nil, c
	settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "claimed" {
			c.withdraw()
			settle(t, c, clock, []SnapshotScalePod{scalePod("self")}) // reopened, in a new generation
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	facts, desired := &captureAttr{}, &recordingDesired{}
	e.api.DeviceAttributePublisher, e.api.DeviceDesiredPublisher = facts, desired
	require.Equal(t, FleetPostFenceRefused, e.post(t).Outcome)
	require.Empty(t, facts.events)
	require.Empty(t, desired.snapshot())
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
	assertNoSnapshotEffect(t, e)

	fleetPostHook = nil
	require.Equal(t, FleetPosted, e.post(t).Outcome, "the control: an undisturbed census posts")
}

// The same for a refusal: withdrawn and reopened inside its transaction, with the
// post's own deadline still good, it rolls back and leaves the line PLANNED.
func TestSnapshotScaleWithdrawalUnderARefusalRollsItBack(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	c, clock := newScaleCensus()
	e.api.fleetSnapshots, e.api.snapshotScale = nil, c
	settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "claimed" {
			c.withdraw()
			settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	refuse := func() FleetPostResult {
		line := e.reload(t)
		got, err := e.api.recordFleetRefusal(e.ctx, "acme", e.op.ID, e.line.ID, e.lease,
			fleetDecision{FleetPostingRefused, "X", "refused"}, &line)
		require.NoError(t, err)
		return got
	}
	require.True(t, time.Now().Before(e.lease.Deadline))
	require.Equal(t, FleetPostFenceRefused, refuse().Outcome)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
	assertNoSnapshotEffect(t, e)

	fleetPostHook = nil
	require.Equal(t, FleetPostRefused, refuse().Outcome, "the control: an undisturbed refusal commits")
	require.Equal(t, FleetPostingRefused, e.reload(t).Posting)
}

// An opted-in replica whose census is not open drives nothing, an explicit device list
// included, so it never counts permits the earlier way beside peers that count them the
// scale way. Once open, the same pass posts.
func TestSnapshotScaleUnconvergedReplicaDrivesNothing(t *testing.T) {
	e := driveFixture(t, 3, FleetSafetyRequest{})
	scaleDriver(t, e)
	c, clock := newScaleCensus()
	e.api.snapshotScale = c
	require.Equal(t, FleetDriveResult{}, *e.drive(t), "an unconverged opted-in replica must not drive")
	require.EqualValues(t, 3, e.count(t, FleetPostingPlanned))

	settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	require.Positive(t, e.drive(t).Posted, "the control: a converged replica drives")
}

// The gauges count a running snapshot operation whether or not activation is open, so a
// withdrawn census does not make running work vanish from them.
func TestSnapshotOperationsStayInTheGaugesWhenActivationCloses(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	running := func() float64 {
		require.NoError(t, e.api.refreshFleetMetrics(e.ctx))
		return testutil.ToFloat64(bulkMetrics.operations.WithLabelValues(FleetDispatchRunning))
	}
	require.Equal(t, 1.0, running())
	e.api.fleetSnapshots = nil
	require.False(t, e.api.snapshotActivated())
	require.Equal(t, 1.0, running(), "activation closed, the operation still runs")
}
