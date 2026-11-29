// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventlimit"
)

// shareClock is a fixed clock a test advances by hand, so no wall time accrues tokens.
type shareClock struct{ t time.Time }

func (c *shareClock) now() time.Time { return c.t }

func newShareClock() *shareClock {
	return &shareClock{t: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
}

// THE DEFECT. One device at line rate empties its tenant's bucket and every other device of the
// tenant is shed. With the share in front, the hot device is shed against ITSELF and its quiet
// sibling is admitted; without it (the control), the same traffic sheds the sibling.
func TestOneHotDeviceIsShedAgainstItselfNotItsSiblings(t *testing.T) {
	run := func(withShare bool) (hotAdmitted, quietAdmitted int) {
		clk := newShareClock()
		ceiling := core.StaticCeiling(10, 10)
		tenant := core.NewTenantRateLimiter(ceiling, core.WithClock(clk.now))
		var share *DeviceShare
		if withShare {
			share = NewDeviceShare(0.5, 1, ceiling, WithDeviceShareClock(clk.now))
		}
		admit := func(device string) bool {
			return share.AllowN("acme", device, StreamCapture, clk.t, 1) && tenant.AllowNAt("acme", time.Time{}, 1)
		}
		for i := 0; i < 50; i++ {
			if admit("hot") {
				hotAdmitted++
			}
		}
		for i := 0; i < 5; i++ {
			if admit("quiet") {
				quietAdmitted++
			}
		}
		return
	}

	hot, quiet := run(true)
	assert.Equal(t, 5, hot, "the hot device is admitted its share (half the burst) and no more")
	assert.Equal(t, 5, quiet, "the quiet device must not be shed for the hot device's traffic")

	hot, quiet = run(false)
	assert.Equal(t, 10, hot, "control: without the share the hot device takes the whole burst")
	assert.Equal(t, 0, quiet, "control: without the share the quiet device is shed, which is the defect")
}

// A device is metered on the broker's append time: a backlog a device sent WITHIN its share,
// drained in an instant after an outage, is admitted in full. Metered at now it would look like
// one vast burst and be shed.
func TestABacklogWithinTheShareIsAdmittedInFull(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now))
	// Five messages a second (exactly the share) for a minute, an hour ago.
	start := clk.t.Add(-time.Hour)
	for i := 0; i < 300; i++ {
		sent := start.Add(time.Duration(i) * 200 * time.Millisecond)
		require.Truef(t, share.AllowN("acme", "d1", StreamCapture, sent, 1), "message %d sent within the share was shed on the drain", i)
	}
	// And a device that sent ABOVE its share is shed by the amount it exceeded, on the same timeline.
	shed := 0
	for i := 0; i < 300; i++ {
		if !share.AllowN("acme", "d2", StreamCapture, start.Add(time.Duration(i)*100*time.Millisecond), 1) {
			shed++
		}
	}
	assert.InDelta(t, 145, shed, 2, "ten a second against a share of five: about half shed, less the burst")
}

// A bucket's clock does not run backwards: an older append time is charged at the latest time the
// bucket has seen, so out-of-order delivery cannot mint tokens.
func TestAnOlderAppendTimeMintsNothing(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now))
	at := clk.t.Add(-time.Minute)
	for i := 0; i < 5; i++ {
		require.True(t, share.AllowN("acme", "d", StreamCapture, at, 1))
	}
	// Ten seconds EARLIER: were the clock to rewind and re-accrue, this would refill.
	assert.False(t, share.AllowN("acme", "d", StreamCapture, at.Add(-10*time.Second), 1))
	assert.False(t, share.AllowN("acme", "d", StreamCapture, at.Add(-time.Hour), 1))
	// Back at the latest time: a bucket whose clock had rewound would re-accrue the hour and admit.
	assert.False(t, share.AllowN("acme", "d", StreamCapture, at, 1), "an older append time rewound the bucket's clock and minted tokens")
}

// The table holds only devices whose bucket is short of full: the sweep drops a refilled bucket,
// and past the hard cap a new device is admitted untracked (falling through to the tenant ceiling)
// and counted.
func TestTheDeviceTableIsBounded(t *testing.T) {
	clk := newShareClock()
	untracked := 0
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now),
		WithDeviceShareBuckets(2), WithDeviceShareUntracked(func() { untracked++ }))
	require.True(t, share.AllowN("acme", "a", StreamCapture, time.Time{}, 1))
	require.True(t, share.AllowN("acme", "b", StreamCapture, time.Time{}, 1))
	assert.Equal(t, 2, share.Tracked())

	// The table is full: a third device is admitted, untracked, every time.
	for i := 0; i < 20; i++ {
		require.True(t, share.AllowN("acme", "c", StreamCapture, time.Time{}, 1))
	}
	assert.Equal(t, 20, untracked)
	assert.Equal(t, 2, share.Tracked())

	// Past the refill time and the sweep interval, both buckets are full again and dropped.
	clk.t = clk.t.Add(deviceShareSweepInterval + time.Second)
	require.True(t, share.AllowN("acme", "c", StreamCapture, time.Time{}, 1))
	assert.Equal(t, 1, share.Tracked(), "refilled buckets must be swept, leaving only the device just charged")
	assert.Equal(t, 20, untracked)
}

// A bucket still short of full survives the sweep: dropping it would hand the device a fresh burst.
func TestASweepKeepsABucketStillRefilling(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(1, 10), WithDeviceShareClock(clk.now))
	for i := 0; i < 5; i++ {
		require.True(t, share.AllowN("acme", "d", StreamCapture, time.Time{}, 1))
	}
	// Five tokens short at half a token a second: ten seconds to refill. Sweep after two.
	clk.t = clk.t.Add(2 * time.Second)
	require.True(t, share.AllowN("acme", "other", StreamCapture, time.Time{}, 1))
	assert.Equal(t, 2, share.Tracked())
	assert.True(t, share.AllowN("acme", "d", StreamCapture, time.Time{}, 1))
	assert.False(t, share.AllowN("acme", "d", StreamCapture, time.Time{}, 1), "the bucket kept its deficit across the sweep")
}

// The reading share's burst is floored at the most readings one event may carry, so a device's
// single full event fits its idle share however small the fraction.
func TestAFullEventAlwaysFitsAnIdleReadingShare(t *testing.T) {
	clk := newShareClock()
	share := NewReadingDeviceShare(0.1, core.StaticCeiling(100, eventlimit.MaxReadingsPerEvent), WithDeviceShareClock(clk.now))
	assert.True(t, share.AllowN("acme", "d", StreamCapture, time.Time{}, eventlimit.MaxReadingsPerEvent))
	assert.False(t, share.AllowN("acme", "d", StreamCapture, time.Time{}, 1))
}

// Each shed is reported with its tenant and device; an admitted charge reports nothing. A charge
// with no device token is not metered here, and a nil share meters nothing.
func TestAShedChargeIsReportedAndADeviceLessOneIsNotMetered(t *testing.T) {
	clk := newShareClock()
	var shed []string
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(2, 2), WithDeviceShareClock(clk.now),
		WithDeviceShareShed(func(tenant, device string) { shed = append(shed, tenant+"/"+device) }))
	assert.True(t, share.AllowN("acme", "d", StreamCapture, time.Time{}, 1))
	assert.False(t, share.AllowN("acme", "d", StreamCapture, time.Time{}, 1))
	assert.Equal(t, []string{"acme/d"}, shed)
	for i := 0; i < 10; i++ {
		assert.True(t, share.AllowN("acme", "", StreamCapture, time.Time{}, 1))
	}
	assert.Equal(t, 1, share.Tracked())
	var none *DeviceShare
	assert.True(t, none.AllowN("acme", "d", StreamCapture, time.Time{}, 1))
}

// A fraction outside (0, 1) is a construction error: 1 means no share, which is expressed by
// building none.
func TestNewDeviceShareRefusesAFractionOutsideTheOpenUnitInterval(t *testing.T) {
	for _, f := range []float64{0, 1, -1, 2} {
		assert.Panics(t, func() { NewDeviceShare(f, 1, core.StaticCeiling(1, 1)) }, "fraction %v", f)
	}
}

// ---- the capture source (the caller) ----

const (
	hotSubject   = "inst-1.acme.devices.sensor-001.events"
	quietSubject = "inst-1.acme.devices.sensor-002.events"
)

// tinyShare admits one unit per device and effectively never refills during a test.
func tinyShare() *DeviceShare { return NewDeviceShare(0.5, 1, core.StaticCeiling(0.002, 2)) }

// The capture source sheds a device over its share at the MESSAGE stage (acked, never decoded,
// never counted received) while another device of the same tenant is admitted; a redelivery is
// exempt, since it paid on delivery 1.
func TestTheCaptureSourceShedsADeviceOverItsShare(t *testing.T) {
	h := newCaptureHarnessWith(t, func(s *GatewayJetStreamSource) {
		s.UseDeviceShares(&DeviceShares{Messages: tinyShare()})
	})
	quietEvent := strings.Replace(validEvent, "sensor-001", "sensor-002", 1)

	first, second, redelivered, quiet := &recordingAck{}, &recordingAck{}, &recordingAck{}, &recordingAck{}
	h.source.handle(capturedMsg(hotSubject, validEvent, 1, 1, first))
	h.source.handle(capturedMsg(hotSubject, validEvent, 1, 2, second))
	require.True(t, second.settled(t), "a shed capture message must be acked (the ACK TRAP)")
	h.source.handle(capturedMsg(hotSubject, validEvent, 2, 3, redelivered))
	h.source.handle(capturedMsg(quietSubject, quietEvent, 1, 4, quiet))
	h.quiesce(t, 3)

	published, _, received, _ := h.counts()
	assert.Equal(t, 3, published, "the first hot message, the redelivery and the quiet device's message are published")
	assert.Equal(t, 3, received, "the shed message is not counted as received")
}

// The READING stage charges the device's share too, before the tenant's: a device whose readings
// exceed its share is shed after decode while it is still within its message share, and the
// shed charge never reaches the tenant's reading gate.
func TestTheCaptureSourceShedsADeviceOverItsReadingShare(t *testing.T) {
	h := newCaptureHarnessWith(t, func(s *GatewayJetStreamSource) {
		s.UseDeviceShares(&DeviceShares{Readings: tinyShare()})
	})
	acks := []*recordingAck{{}, {}, {}}
	for i, a := range acks {
		h.source.handle(capturedMsg(hotSubject, validEvent, 1, uint64(i+1), a))
	}
	for _, a := range acks {
		require.True(t, a.settled(t), "every message must be settled, shed or published")
	}
	h.quiesce(t, 1)
	published, _, received, _ := h.counts()
	assert.Equal(t, 3, received, "all three cleared the message stage")
	assert.Equal(t, 1, published, "only the first fit the device's reading share")
	h.mu.Lock()
	defer h.mu.Unlock()
	assert.Len(t, h.readingCalls, 1, "a reading charge shed at the device's share never reaches the tenant's reading gate")
}

// ---- independently drained streams ----

// The capture stream and the message store drain independently, so a device's messages reach the
// share in append order on each stream but not across them. A backlog the message store drains
// (sent within the share an hour ago) interleaved with the device's fresh traffic on the capture
// stream must be admitted in full: a fresh message must not move the mark the store's backlog is
// charged at. With one mark for both streams, every store message after the first fresh one was
// charged at now with nothing accrued for its real spacing, and the backlog was shed once the burst
// was spent.
func TestFreshCaptureTrafficDoesNotShedACompliantStoreBacklog(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now))
	start := clk.t.Add(-time.Hour)
	fresh := 0
	for i := 0; i < 300; i++ {
		// Five a second (exactly the share) on the store's timeline.
		sent := start.Add(time.Duration(i) * 200 * time.Millisecond)
		require.Truef(t, share.AllowN("acme", "d", StreamStore, sent, 1),
			"store backlog message %d, sent within the share, was shed after fresh capture traffic", i)
		if i%60 == 0 {
			// The device's current traffic on the capture stream, well within its share.
			require.True(t, share.AllowN("acme", "d", StreamCapture, clk.t, 1), "fresh message %d", fresh)
			fresh++
		}
	}
	assert.Equal(t, 5, fresh)
}

// Two backlogs draining at once, one per stream, are each metered on their own timeline: the
// capture stream's (half an hour old) does not move the mark the store's (an hour old) is charged at.
func TestTwoBacklogsDrainingAtOnceAreEachAdmittedInFull(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now))
	storeStart, captureStart := clk.t.Add(-time.Hour), clk.t.Add(-30*time.Minute)
	for i := 0; i < 300; i++ {
		step := time.Duration(i) * 200 * time.Millisecond
		require.Truef(t, share.AllowN("acme", "d", StreamCapture, captureStart.Add(step), 1), "capture backlog message %d", i)
		require.Truef(t, share.AllowN("acme", "d", StreamStore, storeStart.Add(step), 1), "store backlog message %d", i)
	}
}

// The counterweight: separating the streams must not double a device's CURRENT allowance. Fresh
// traffic is charged on one live bucket whichever stream it is read from, so a device spreading
// its traffic over both is still held to one share.
func TestFreshTrafficOnBothStreamsIsHeldToOneShare(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now))
	admitted := 0
	for i := 0; i < 20; i++ {
		stream := StreamCapture
		if i%2 == 1 {
			stream = StreamStore
		}
		if share.AllowN("acme", "d", stream, clk.t, 1) {
			admitted++
		}
	}
	assert.Equal(t, 5, admitted, "fresh traffic on two streams must share one burst of five")
}

// A backlog bucket refills on its stream's append time, so the sweep judges "refilled" on that
// timeline, not on the wall clock. A drain that pauses while the stream's append time stands still
// must not drop an exhausted bucket and hand the device a fresh burst; once the stream's append time
// has moved past the refill time, the bucket is dropped and the table stays bounded.
func TestAPausedDrainDoesNotRefillAnExhaustedBacklogBucket(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now))
	dense := clk.t.Add(-time.Hour) // a backlog far above the share: twenty messages in one instant
	admitted := 0
	for i := 0; i < 20; i++ {
		if share.AllowN("acme", "d", StreamStore, dense, 1) {
			admitted++
		}
	}
	require.Equal(t, 5, admitted, "the share's burst, and no more")

	// The drain pauses for ten seconds of wall time (ten times the refill time); the stream's append
	// time does not move.
	clk.t = clk.t.Add(10 * time.Second)
	assert.False(t, share.AllowN("acme", "d", StreamStore, dense, 1),
		"a paused drain swept an exhausted backlog bucket on the wall clock and granted a fresh burst")
	assert.Equal(t, 1, share.Tracked())

	// The stream's append time moves on, past the refill time and the reorder margin (another
	// device's message), and the next sweep drops the refilled bucket.
	later := dense.Add(time.Second + deviceShareReorderMargin + time.Second)
	clk.t = clk.t.Add(deviceShareSweepInterval)
	require.True(t, share.AllowN("acme", "other", StreamStore, later, 1))
	assert.Equal(t, 1, share.Tracked(), "a backlog bucket refilled on its stream's timeline must be swept")
}

// The capture source and the message-store source charge their own streams, at both stages: two
// backlogs drained at once, one through each source, sharing one DeviceShares, are admitted in full.
func TestTheCaptureAndStoreSourcesChargeTheirOwnStreams(t *testing.T) {
	clk := &shareClock{t: time.Now()}
	shed := 0
	shares := &DeviceShares{Messages: NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now),
		WithDeviceShareShed(func(string, string) { shed++ }))}
	capture := newCaptureHarnessWith(t, func(s *GatewayJetStreamSource) { s.UseDeviceShares(shares) })
	store := newCaptureHarnessWith(t, func(s *GatewayJetStreamSource) {
		s.UseMessageStore()
		s.UseDeviceShares(shares)
	})
	require.Equal(t, StreamCapture, capture.source.shareStream())
	require.Equal(t, StreamStore, store.source.shareStream())
	storeStart, captureStart := clk.t.Add(-time.Hour), clk.t.Add(-30*time.Minute)
	const n = 20
	for i := 0; i < n; i++ {
		step := time.Duration(i) * 200 * time.Millisecond
		capture.source.handle(capturedMsgAt(hotSubject, validEvent, uint64(i+1), captureStart.Add(step), &recordingAck{}))
		store.source.handle(capturedMsgAt(hotSubject, validEvent, uint64(i+1), storeStart.Add(step), &recordingAck{}))
	}
	capture.quiesce(t, n)
	store.quiesce(t, n)
	assert.Zero(t, shed, "a backlog within the share was shed because the two sources share a mark")
}

// The reading stage charges the stream the message was read from (rawMessage.stream), so the two
// streams' backlogs are kept apart there too.
func TestTheReadingStageChargesTheMessagesStream(t *testing.T) {
	clk := newShareClock()
	m := eventlimit.MaxReadingsPerEvent
	// A share of one full event a second, with a burst of one full event.
	shares := &DeviceShares{Readings: NewReadingDeviceShare(0.5, core.StaticCeiling(float64(2*m), 2*m), WithDeviceShareClock(clk.now))}
	storeStart, captureStart := clk.t.Add(-time.Hour), clk.t.Add(-30*time.Minute)
	for i := 0; i < 30; i++ {
		step := time.Duration(i) * time.Second
		capture := rawMessage{tenant: "acme", device: "d", shares: shares, stream: StreamCapture, receivedAt: captureStart.Add(step)}
		store := rawMessage{tenant: "acme", device: "d", shares: shares, stream: StreamStore, receivedAt: storeStart.Add(step)}
		require.Truef(t, capture.chargeDeviceReadings(m), "capture event %d", i)
		require.Truef(t, store.chargeDeviceReadings(m), "store event %d", i)
	}
}

// ---- out-of-order charges and the sweep ----

// The sweep drops a backlog bucket once its stream's NEWEST charge is past the bucket's refill
// time, but charges complete out of order (concurrent decode workers, a slow plan lookup), so an
// older charge for an exhausted device may still be in flight when its bucket is dropped. That
// late charge must not start a fresh backlog burst: were it to, every sweep that raced a delayed
// message would hand the device another burst on top of its share. It is metered on the device's
// live bucket instead, so however many sweeps race it, the device is held to its backlog allowance
// plus its live one.
func TestALateChargeAfterASweepGetsNoFreshBacklogBurst(t *testing.T) {
	clk := newShareClock()
	// Half a token a second with a burst of five: ten seconds to refill on any timeline.
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(1, 10), WithDeviceShareClock(clk.now))
	sent := clk.t.Add(-time.Hour)
	admitted := 0
	charge := func() {
		for i := 0; i < 5; i++ {
			if share.AllowN("acme", "d", StreamStore, sent, 1) {
				admitted++
			}
		}
	}
	charge()
	require.Equal(t, 5, admitted, "the backlog burst")
	start := clk.t
	const cycles = 5
	for c := 1; c <= cycles; c++ {
		// Another tenant's newer message completes on the same stream, past d's refill time and the
		// margin, and a sweep runs: d's exhausted backlog bucket is dropped.
		clk.t = clk.t.Add(deviceShareSweepInterval)
		later := sent.Add(time.Duration(c) * 15 * time.Second)
		require.True(t, share.AllowN("other", "x", StreamStore, later, 1))
		// Then d's delayed messages, sent at the same moment as its exhausted burst, are charged.
		charge()
	}
	elapsed := clk.t.Sub(start).Seconds()
	bound := 5 + 5 + int(0.5*elapsed) // the backlog burst, the live burst, the live refill
	assert.LessOrEqualf(t, admitted, bound,
		"late charges after %d sweeps were admitted %d; the backlog and live allowances allow %d", cycles, admitted, bound)
}

// The counterweight: a charge at or after the refill time of every bucket the sweep dropped is safe
// on a fresh backlog bucket (a dropped bucket would have refilled by then), so a compliant backlog
// that resumes after a sweep is still metered on its own timeline, not on the live bucket.
func TestABacklogResumingAfterASweepStaysOnItsTimeline(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(1, 10), WithDeviceShareClock(clk.now))
	sent := clk.t.Add(-time.Hour)
	for i := 0; i < 5; i++ {
		require.True(t, share.AllowN("acme", "d", StreamStore, sent, 1))
	}
	clk.t = clk.t.Add(deviceShareSweepInterval)
	require.True(t, share.AllowN("other", "x", StreamStore, sent.Add(15*time.Second), 1))
	// d's backlog resumes twelve seconds on, after its refill time: a full burst on the backlog
	// timeline, then five more at its rate over the next ten seconds of that timeline. On the live
	// bucket (wall clock standing still) the second five would be shed.
	resume := sent.Add(12 * time.Second)
	for i := 0; i < 10; i++ {
		at := resume
		if i >= 5 {
			at = resume.Add(time.Duration(2*(i-4)) * time.Second)
		}
		require.Truef(t, share.AllowN("acme", "d", StreamStore, at, 1), "resumed backlog message %d", i)
	}
}

// ---- a gateway's children ----

// A gateway's child is not verified until after the share has charged, so the share is keyed by the
// gateway as well: a gateway naming a child token draws only on its own share for that child, never
// on the share of a device of that token sending directly or behind another gateway.
func TestAGatewayDrawsOnlyOnSharesInItsOwnNamespace(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(2, 2), WithDeviceShareClock(clk.now))
	require.True(t, share.AllowGatewayN("acme", "g1", "victim", StreamCapture, clk.t, 1))
	for i := 0; i < 10; i++ {
		assert.False(t, share.AllowGatewayN("acme", "g1", "victim", StreamCapture, clk.t, 1), "g1's share for the child is spent")
	}
	assert.True(t, share.AllowN("acme", "victim", StreamCapture, clk.t, 1), "the device sending directly kept its share")
	assert.True(t, share.AllowGatewayN("acme", "g2", "victim", StreamCapture, clk.t, 1), "the child behind another gateway kept its share")
	assert.Equal(t, 3, share.Tracked())
}

// The capture source charges a gateway's child to that gateway's share at the message stage, and the
// reading stage charges the same share (raw.assertion carries the gateway).
func TestTheCaptureSourceKeysAGatewaysChildByTheGateway(t *testing.T) {
	shed := 0
	messages := NewDeviceShare(0.5, 1, core.StaticCeiling(0.002, 2), WithDeviceShareShed(func(string, string) { shed++ }))
	h := newCaptureHarnessWith(t, func(s *GatewayJetStreamSource) {
		s.UseDeviceShares(&DeviceShares{Messages: messages})
	})
	const viaGateway = "inst-1.acme.gateways.g1.devices.sensor-001.events"
	acks := []*recordingAck{{}, {}, {}}
	h.source.handle(capturedMsg(viaGateway, validEvent, 1, 1, acks[0]))
	h.source.handle(capturedMsg(viaGateway, validEvent, 1, 2, acks[1]))
	require.Equal(t, 1, shed, "the gateway's second message for the child is over its share")
	h.source.handle(capturedMsg(hotSubject, validEvent, 1, 3, acks[2]))
	assert.Equal(t, 1, shed, "the device's own message was shed against a share a gateway spent")
	for _, a := range acks {
		require.True(t, a.settled(t))
	}

	m := eventlimit.MaxReadingsPerEvent
	readings := &DeviceShares{Readings: NewReadingDeviceShare(0.5, core.StaticCeiling(0.002, 2*m))}
	gw := rawMessage{tenant: "acme", device: "victim", shares: readings, stream: StreamCapture,
		assertion: brokerAssertion{asserted: true, gateway: "g1", child: "victim"}}
	require.True(t, gw.chargeDeviceReadings(m))
	require.False(t, gw.chargeDeviceReadings(m))
	direct := rawMessage{tenant: "acme", device: "victim", shares: readings, stream: StreamCapture}
	assert.True(t, direct.chargeDeviceReadings(m), "the reading stage charged a gateway's child to the device's own share")
}
