// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package messaging connects DeviceChain services to the broker.
//
// Pattern: expire unsent tenant messages waiting in a local publish queue
// Use: PublishQueueExpired
// Replaces: starting a new timeout after dequeue or checking only one clock
// Example: backend/services/event-sources/processor/decode_worker.go messaging.PublishQueueExpired(raw.queuedAt)
// Not for: durable redelivery, event timestamps or acknowledgement deadlines
// Tags: NATS, MQTT, outage, queue, monotonic, wall clock
package messaging

import (
	"fmt"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
)

// Stagger pods, not connections in the same pod. Even a full window
// followed by a full disconnect is well inside the 12h token hold.
var publishHoldLimit = time.Hour + rand.N(time.Minute)

// PublishQueueExpired checks local queue residence before decode results
// can take a second publish path, including failed-decode.
func PublishQueueExpired(start time.Time) bool {
	return outagePolicy{}.remaining(start) <= 0
}

type outagePolicy struct {
	limit    time.Duration
	wallStep func() time.Duration
}

func (p outagePolicy) remaining(start time.Time) time.Duration {
	limit := p.limit
	if limit == 0 {
		limit = publishHoldLimit
	}
	now := time.Now()
	wall := now.Round(0).Sub(start)
	if p.wallStep != nil {
		wall += p.wallStep()
	}
	return limit - max(now.Sub(start), wall)
}

// One watch per main, device or identity connection.
// nats.go holds its connection lock through the handshake and pending flush.
// An asynchronous disconnect callback can run late and ReconnectedCB always
// runs too late. Stamp the socket close synchronously, close the client from
// a timer, and refuse writes underneath TLS if a reconnect beats the timer.
//
// No process-local check can recall bytes already handed to the OS, or
// prevent suspension between the final check and the write. A pause before
// disconnect detection isn't timed. Sleep missed by BOTH clocks (e.g. the
// wall clock also rolls back) is invisible.
type publisherWatch struct {
	policy      outagePolicy
	name        string
	requested   *atomic.Bool
	markNotLive func(error)
	dialer      nats.CustomDialer

	// Never call into nats.Conn under mu. The socket methods run with
	// the client lock held and take mu in that order.
	mu         sync.Mutex
	nc         *nats.Conn
	connected  <-chan nats.Status
	start      time.Time
	generation uint64
	timer      *time.Timer
	expired    bool
}

func (nmgr *NatsManager) publisherWatch(name string, requested *atomic.Bool) *publisherWatch {
	return &publisherWatch{policy: nmgr.outage, name: name, requested: requested, markNotLive: nmgr.Microservice.MarkNotLive}
}

// Apply last, preserving the existing stall detector and lifecycle handlers.
func (w *publisherWatch) option(o *nats.Options) error {
	w.dialer = o.CustomDialer
	if w.dialer == nil {
		w.dialer = &net.Dialer{Timeout: o.Timeout}
	}
	o.CustomDialer = w
	reconnected, closed := o.ReconnectedCB, o.ClosedCB
	o.ReconnectedCB = func(nc *nats.Conn) {
		w.check()
		if reconnected != nil {
			reconnected(nc)
		}
	}
	o.ClosedCB = func(nc *nats.Conn) {
		w.mu.Lock()
		w.nc = nil
		w.stop()
		expired := w.expired
		w.mu.Unlock()
		if expired && !w.requested.Load() {
			// The existing liveness latch logs the reason once per pod.
			w.markNotLive(fmt.Errorf("NATS outage limit reached on %s connection; discarded pending publishes and closed permanently", w.name))
		} else if closed != nil {
			closed(nc)
		}
	}
	return nil
}

// Only attach after first contact. Startup against an unavailable broker
// keeps RetryOnFailedConnect and the original waitForConnected deadline.
func (w *publisherWatch) attach(nc *nats.Conn) {
	// nats.go increments Stats().Reconnects before the handshake. CONNECTED
	// is emitted synchronously under the client lock only after it succeeds.
	connected := nc.StatusChanged(nats.CONNECTED)
	w.mu.Lock()
	w.connected = connected
	w.nc = nc
	w.mu.Unlock()
	if nc.IsReconnecting() {
		w.disconnected()
	}
}

func (w *publisherWatch) disconnected() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.nc == nil || w.requested.Load() || w.expired {
		return
	}
	w.generation++
	// Consume the signal at socket close, never on Write: CONNECTED
	// precedes the pending flush, which must still pass the old deadline.
	// Even a connection lost before the callback runs ends its outage.
	// Only the presence of a recovery since the last close matters.
	if n := len(w.connected); n > 0 {
		for range n {
			<-w.connected
		}
		w.stop()
	}
	if w.timer == nil {
		w.start = time.Now()
		w.timer = time.AfterFunc(min(time.Second, w.policy.remaining(w.start)), w.check)
	}
}

func (w *publisherWatch) stop() {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

// Recheck wall time even on hosts where sleeping stops monotonic timers.
// A delayed recovery callback must never disarm a subsequent outage.
func (w *publisherWatch) check() {
	w.mu.Lock()
	nc, generation := w.nc, w.generation
	w.mu.Unlock()
	if nc == nil {
		return
	}
	status := nc.Status()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer == nil || w.expired {
		return
	}
	// A shutdown request alone doesn't mean the client has stopped
	// reconnecting yet. Keep the write check armed until actual closure.
	if status == nats.CLOSED || (generation == w.generation && status == nats.CONNECTED) {
		w.stop()
		return
	}
	if left := w.policy.remaining(w.start); left > 0 {
		w.timer.Reset(min(left, time.Second))
	} else {
		w.expire()
	}
}

// Also called by Write with the NATS lock held. Latch refusal before
// scheduling Close, which itself needs that lock.
func (w *publisherWatch) expire() {
	w.expired = true
	w.stop()
	go w.nc.Close()
}

func (w *publisherWatch) Dial(network, address string) (net.Conn, error) {
	c, err := w.dialer.Dial(network, address)
	if err != nil {
		return nil, err
	}
	return &publisherSocket{Conn: c, watch: w}, nil
}

type publisherSocket struct {
	net.Conn
	watch *publisherWatch
}

func (c *publisherSocket) Close() error {
	c.watch.disconnected()
	return c.Conn.Close()
}

func (c *publisherSocket) Write(b []byte) (int, error) {
	w := c.watch
	w.mu.Lock()
	if w.timer != nil && w.policy.remaining(w.start) <= 0 {
		w.expire()
	}
	expired := w.expired
	w.mu.Unlock()
	if expired {
		_ = c.Conn.Close()
		return 0, net.ErrClosed
	}
	return c.Conn.Write(b)
}
