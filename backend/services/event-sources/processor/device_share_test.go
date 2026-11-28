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
			return share.AllowN("acme", device, clk.t, 1) && tenant.AllowNAt("acme", time.Time{}, 1)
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
		require.Truef(t, share.AllowN("acme", "d1", sent, 1), "message %d sent within the share was shed on the drain", i)
	}
	// And a device that sent ABOVE its share is shed by the amount it exceeded, on the same timeline.
	shed := 0
	for i := 0; i < 300; i++ {
		if !share.AllowN("acme", "d2", start.Add(time.Duration(i)*100*time.Millisecond), 1) {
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
		require.True(t, share.AllowN("acme", "d", at, 1))
	}
	// Ten seconds EARLIER: were the clock to rewind and re-accrue, this would refill.
	assert.False(t, share.AllowN("acme", "d", at.Add(-10*time.Second), 1))
	assert.False(t, share.AllowN("acme", "d", at.Add(-time.Hour), 1))
	// Back at the latest time: a bucket whose clock had rewound would re-accrue the hour and admit.
	assert.False(t, share.AllowN("acme", "d", at, 1), "an older append time rewound the bucket's clock and minted tokens")
}

// The table holds only devices whose bucket is short of full: the sweep drops a refilled bucket,
// and past the hard cap a new device is admitted untracked (falling through to the tenant ceiling)
// and counted.
func TestTheDeviceTableIsBounded(t *testing.T) {
	clk := newShareClock()
	untracked := 0
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(10, 10), WithDeviceShareClock(clk.now),
		WithDeviceShareBuckets(2), WithDeviceShareUntracked(func() { untracked++ }))
	require.True(t, share.AllowN("acme", "a", time.Time{}, 1))
	require.True(t, share.AllowN("acme", "b", time.Time{}, 1))
	assert.Equal(t, 2, share.Tracked())

	// The table is full: a third device is admitted, untracked, every time.
	for i := 0; i < 20; i++ {
		require.True(t, share.AllowN("acme", "c", time.Time{}, 1))
	}
	assert.Equal(t, 20, untracked)
	assert.Equal(t, 2, share.Tracked())

	// Past the refill time and the sweep interval, both buckets are full again and dropped.
	clk.t = clk.t.Add(deviceShareSweepInterval + time.Second)
	require.True(t, share.AllowN("acme", "c", time.Time{}, 1))
	assert.Equal(t, 1, share.Tracked(), "refilled buckets must be swept, leaving only the device just charged")
	assert.Equal(t, 20, untracked)
}

// A bucket still short of full survives the sweep: dropping it would hand the device a fresh burst.
func TestASweepKeepsABucketStillRefilling(t *testing.T) {
	clk := newShareClock()
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(1, 10), WithDeviceShareClock(clk.now))
	for i := 0; i < 5; i++ {
		require.True(t, share.AllowN("acme", "d", time.Time{}, 1))
	}
	// Five tokens short at half a token a second: ten seconds to refill. Sweep after two.
	clk.t = clk.t.Add(2 * time.Second)
	require.True(t, share.AllowN("acme", "other", time.Time{}, 1))
	assert.Equal(t, 2, share.Tracked())
	assert.True(t, share.AllowN("acme", "d", time.Time{}, 1))
	assert.False(t, share.AllowN("acme", "d", time.Time{}, 1), "the bucket kept its deficit across the sweep")
}

// The reading share's burst is floored at the most readings one event may carry, so a device's
// single full event fits its idle share however small the fraction.
func TestAFullEventAlwaysFitsAnIdleReadingShare(t *testing.T) {
	clk := newShareClock()
	share := NewReadingDeviceShare(0.1, core.StaticCeiling(100, eventlimit.MaxReadingsPerEvent), WithDeviceShareClock(clk.now))
	assert.True(t, share.AllowN("acme", "d", time.Time{}, eventlimit.MaxReadingsPerEvent))
	assert.False(t, share.AllowN("acme", "d", time.Time{}, 1))
}

// Each shed is reported with its tenant and device; an admitted charge reports nothing. A charge
// with no device token is not metered here, and a nil share meters nothing.
func TestAShedChargeIsReportedAndADeviceLessOneIsNotMetered(t *testing.T) {
	clk := newShareClock()
	var shed []string
	share := NewDeviceShare(0.5, 1, core.StaticCeiling(2, 2), WithDeviceShareClock(clk.now),
		WithDeviceShareShed(func(tenant, device string) { shed = append(shed, tenant+"/"+device) }))
	assert.True(t, share.AllowN("acme", "d", time.Time{}, 1))
	assert.False(t, share.AllowN("acme", "d", time.Time{}, 1))
	assert.Equal(t, []string{"acme/d"}, shed)
	for i := 0; i < 10; i++ {
		assert.True(t, share.AllowN("acme", "", time.Time{}, 1))
	}
	assert.Equal(t, 1, share.Tracked())
	var none *DeviceShare
	assert.True(t, none.AllowN("acme", "d", time.Time{}, 1))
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
