// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func newFallbackCounter() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fallback"}, []string{"reason"})
}

func heldCoord(seq uint64, ack *beatAck) *ackCoord {
	return &ackCoord{src: holdSource(seq, messaging.MaxDeliver, ack), tenant: holdTenant,
		refused: []heldOutput{{index: 0, event: gateEvent(0).Resolved}}}
}

// A tenant whose placement never answers must not keep its final deliveries forever: they
// would be beaten without end and fill the hold every other tenant needs. Past the maximum age
// (from the first hold) a source is dropped unacked, for the max-delivery recorder, and counted.
func TestAHeldSourceExpiresAfterTheMaximumAge(t *testing.T) {
	gauge := prometheus.NewGauge(prometheus.GaugeOpts{Name: "held"})
	fallback := newFallbackCounter()
	h := startPlacementHolds(placementHoldConfig{check: func(string) error { return unplaced() },
		gauge: gauge, fallback: fallback, beat: time.Millisecond, poll: time.Millisecond, maxAge: 50 * time.Millisecond},
		func(context.Context, resolvedItem) bool { return true })
	defer func() { h.cancel(); <-h.done }()
	ack := &beatAck{}
	c := heldCoord(1, ack)
	c.mu.Lock()
	require.True(t, h.hold(c))
	c.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	require.EqualValues(t, 1, testutil.ToFloat64(gauge), "still held before the maximum age")
	require.Eventually(t, func() bool { return testutil.ToFloat64(gauge) == 0 }, 2*time.Second, time.Millisecond)
	require.EqualValues(t, 1, testutil.ToFloat64(fallback.WithLabelValues(placementFallbackExpired)))
	h.mu.Lock()
	require.Empty(t, h.entries, "its slot is free for other tenants")
	h.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	beats := ack.beats.Load()
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, beats, ack.beats.Load(), "no longer beaten")
	require.Zero(t, ack.acks.Load(), "left unacked for the max-delivery recorder")
}

// The age runs from the FIRST hold: a source held again after a refused re-send is not renewed.
func TestTheMaximumAgeRunsFromTheFirstHold(t *testing.T) {
	h := startPlacementHolds(placementHoldConfig{check: func(string) error { return unplaced() },
		beat: time.Hour, poll: time.Hour, maxAge: time.Minute},
		func(context.Context, resolvedItem) bool { return true })
	defer func() { h.cancel(); <-h.done }()
	c := heldCoord(1, &beatAck{})
	require.True(t, h.hold(c))
	h.mu.Lock()
	first := h.entries[c].since
	h.entries[c].idle = false // re-sent
	h.mu.Unlock()
	time.Sleep(5 * time.Millisecond)
	require.True(t, h.hold(c), "refused again")
	h.mu.Lock()
	defer h.mu.Unlock()
	require.Equal(t, first, h.entries[c].since)
}

// Drive the poll and worker steps directly, including the real refusal and success
// callbacks. The second source makes placement ready for the same tenant in both orders.
func TestABusyHoldIsNotExpiredUntilIdle(t *testing.T) {
	for _, order := range []string{"before placement check", "between placement check and scan"} {
		t.Run(order, func(t *testing.T) {
			now := time.Unix(1700000000, 0)
			gauge := prometheus.NewGauge(prometheus.GaugeOpts{Name: "held"})
			fallback := newFallbackCounter()
			h := &placementHolds{ctx: t.Context(), entries: make(map[*ackCoord]*holdEntry),
				queue: make(chan *ackCoord, placementHoldLimit), check: func(string) error { return nil },
				gauge: gauge, fallback: fallback, maxAge: time.Minute, now: func() time.Time { return now }}
			iproc := &InboundEventsProcessor{}
			ack := &beatAck{}
			c := heldCoord(1, ack)
			c.holds = h
			require.True(t, h.hold(c))
			h.poll()
			require.Len(t, h.queue, 1)
			var sending resolvedItem
			h.resend(<-h.queue, func(_ context.Context, item resolvedItem) bool {
				sending = item
				return true
			})

			now = now.Add(10 * time.Minute)
			h.poll()
			require.EqualValues(t, 1, testutil.ToFloat64(gauge), "the in-flight resend keeps its hold")
			require.Zero(t, testutil.ToFloat64(fallback.WithLabelValues(placementFallbackExpired)))
			require.Empty(t, h.queue)

			freshAck := &beatAck{}
			fresh := heldCoord(2, freshAck)
			fresh.holds = h
			require.True(t, h.hold(fresh))
			refuse := func() { iproc.settleResolved(sending.coord, sending.index, unplaced()) }
			if order == "before placement check" {
				refuse()
			} else {
				h.check = func(string) error {
					refuse()
					return nil
				}
			}
			h.poll()
			require.EqualValues(t, 1, testutil.ToFloat64(fallback.WithLabelValues(placementFallbackExpired)))
			require.NotContains(t, h.entries, c)
			require.Zero(t, ack.acks.Load(), "the expired source is left for the max-delivery recorder")
			require.Len(t, h.queue, 1)
			next := <-h.queue
			require.Same(t, fresh, next, "only the fresh hold is sent")
			h.resend(next, func(_ context.Context, item resolvedItem) bool {
				iproc.settleResolved(item.coord, item.index, nil)
				return true
			})
			require.EqualValues(t, 1, freshAck.acks.Load())
			require.Empty(t, h.entries)
			require.Zero(t, testutil.ToFloat64(gauge))
		})
	}
}

// A full hold counts every source it turns away, by reason.
func TestAFullHoldCountsWhatItTurnsAway(t *testing.T) {
	fallback := newFallbackCounter()
	h := startPlacementHolds(placementHoldConfig{check: func(string) error { return unplaced() },
		fallback: fallback, beat: time.Hour, poll: time.Hour},
		func(context.Context, resolvedItem) bool { return true })
	defer func() { h.cancel(); <-h.done }()
	for seq := uint64(1); seq <= placementHoldLimit; seq++ {
		require.True(t, h.hold(heldCoord(seq, &beatAck{})))
	}
	for seq := uint64(0); seq < 3; seq++ {
		require.False(t, h.hold(heldCoord(placementHoldLimit+1+seq, &beatAck{})))
	}
	require.EqualValues(t, 3, testutil.ToFloat64(fallback.WithLabelValues(placementFallbackFull)))
	h.fullLog.mu.Lock()
	defer h.fullLog.mu.Unlock()
	require.Equal(t, 2, h.fullLog.suppressed, "one logged, the rest held back for the next")
}

// With no hold wired the error is rate-limited too.
func TestTheUnwiredHoldErrorIsRateLimited(t *testing.T) {
	unwiredLog.mu.Lock()
	unwiredLog.last, unwiredLog.suppressed = time.Time{}, 0
	unwiredLog.mu.Unlock()
	var h *placementHolds
	for seq := uint64(1); seq <= 3; seq++ {
		require.False(t, h.hold(heldCoord(seq, &beatAck{})))
	}
	unwiredLog.mu.Lock()
	defer unwiredLog.mu.Unlock()
	require.Equal(t, 2, unwiredLog.suppressed)
}

// A held source whose re-send fails for a reason other than placement is released and counted.
func TestAReleasedHoldIsCounted(t *testing.T) {
	var refusals atomic.Int32
	w := newPlacementWriter(func(messaging.Message) error {
		if refusals.Add(1) == 1 {
			return unplaced()
		}
		return errors.New("stream refused the append")
	})
	fallback := newFallbackCounter()
	gauge := prometheus.NewGauge(prometheus.GaugeOpts{Name: "held"})
	iproc := startHoldProcessorWith(t, w, func(string) error { return nil },
		ResolveMetrics{placementHeld: gauge, placementFallback: fallback})
	ack := &beatAck{}
	iproc.OnResolvedEvent(holdSource(5, messaging.MaxDeliver, ack), holdTenant, []EventResolutionResults{gateEvent(0)})
	// The release counts before it drops the gauge: wait for both, not for the first.
	require.Eventually(t, func() bool {
		return testutil.ToFloat64(fallback.WithLabelValues(placementFallbackReleased)) == 1 &&
			testutil.ToFloat64(gauge) == 0
	}, 2*time.Second, time.Millisecond)
	stopWithin(t, iproc, 5*time.Second)
	require.Zero(t, ack.acks.Load())
}

// A stop counts every source it abandons while held.
func TestAShutdownCountsTheSourcesItAbandons(t *testing.T) {
	w := newPlacementWriter(func(messaging.Message) error { return unplaced() })
	fallback := newFallbackCounter()
	gauge := prometheus.NewGauge(prometheus.GaugeOpts{Name: "held"})
	iproc := startHoldProcessorWith(t, w, func(string) error { return unplaced() },
		ResolveMetrics{placementHeld: gauge, placementFallback: fallback})
	for seq := uint64(1); seq <= 3; seq++ {
		iproc.OnResolvedEvent(holdSource(seq, messaging.MaxDeliver, &beatAck{}), holdTenant, []EventResolutionResults{gateEvent(0)})
	}
	require.Eventually(t, func() bool { return testutil.ToFloat64(gauge) == 3 }, 2*time.Second, time.Millisecond)
	stopWithin(t, iproc, 5*time.Second)
	require.EqualValues(t, 3, testutil.ToFloat64(fallback.WithLabelValues(placementFallbackShutdown)))
	require.Zero(t, testutil.ToFloat64(gauge))
}

// The "hold is full" (and "no hold wired") errors are logged at most once a minute; what is held
// back is counted and reported with the next one.
func TestTheHoldsErrorLogsAreRateLimited(t *testing.T) {
	var l logLimiter
	start := time.Unix(1700000000, 0)
	ok, suppressed := l.allow(start)
	require.True(t, ok)
	require.Zero(t, suppressed)
	for i := 1; i <= 5; i++ {
		ok, _ = l.allow(start.Add(time.Duration(i) * time.Second))
		require.False(t, ok, "within the minute")
	}
	ok, suppressed = l.allow(start.Add(time.Minute))
	require.True(t, ok, "a minute later")
	require.Equal(t, 5, suppressed)
	ok, suppressed = l.allow(start.Add(2 * time.Minute))
	require.True(t, ok)
	require.Zero(t, suppressed, "the count restarts")
}
