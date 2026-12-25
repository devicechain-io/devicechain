// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// A FINAL delivery whose resolved fan-out was refused for shard placement (ErrUnplacedTenant)
// is HELD here rather than left unacked. Left unacked, the broker never redelivers it (the
// delivery budget is spent): the max-delivery recorder letters the source and its events are
// never resolved. While held, the source is kept alive with InProgress, and once the tenant's
// placement answers again ONLY the outputs that were refused are handed back to the resolved
// loop, through the same path, with the same source, tenant, fan-out index and correlation: the
// same dedup id, or the same envelope key and member index walked as a redelivery. Outputs
// already stored are not published again. The source is acked by settleResolved once every
// re-sent output is stored; a second placement refusal holds it again, and any other failure
// releases it unacked (exhausted, as before).
//
// Every final delivery is WATCHED from the moment its fan-out is handed to the resolved loop,
// not from the moment its last output settles: a publish can wait behind the writer's window
// or for an envelope walker for longer than AckWait, and a final delivery whose AckWait lapses
// meanwhile is given up on by the broker before it could be held. A watched source is beaten
// like a held one; it is polled for placement only once its outputs have all settled.
//
// The guarantee is at-least-once, not exactly-once. A refused output was not stored by THIS
// attempt (the refusal is decided before the send), but an earlier delivery may have stored it
// and lost the PubAck; once the hold outlasts the duplicate window (and, for envelopes, the
// round engine's memory of the round) that output can be stored a second time.
//
// The hold belongs to one processor run and is bounded in sources. Shutdown abandons what it
// holds UNACKED: a final delivery then exhausts and is lettered, the same residual as
// core/storehold.
//
// Placement readiness is placement only, never backpressure: the resolved writer refuses a
// publish for placement but not for backpressure (the readers park before the fetch for that).
// The check must be local and cheap (the router's in-memory placement): the loop that runs it
// also beats every source.

// placementHoldLimit bounds the sources one processor run watches.
const placementHoldLimit = 4096

// defaultPlacementHoldMaxAge bounds how long one source is held, from its FIRST hold. A placement
// that has not returned by then is not a blip, and a tenant whose placement never returns must
// not keep spending the placementHoldLimit slots other tenants' final deliveries need. Past it
// the source falls back to the unheld behaviour: left unacked, then recorded by the max-delivery
// recorder. A source whose outputs are queued or being re-sent is judged only once idle again.
const defaultPlacementHoldMaxAge = 15 * time.Minute

// placementErrorLogEvery spaces the hold's "full" and "not wired" errors; what is held back in
// between is counted and reported with the next one.
const placementErrorLogEvery = time.Minute

// Reasons, on the fallback counter, that a final delivery was not held or stopped being held. Each
// is left unacked for the max-delivery recorder.
const (
	placementFallbackFull     = "full"     // the hold was full
	placementFallbackExpired  = "expired"  // held past the maximum age
	placementFallbackReleased = "released" // a re-send failed for a reason that is not placement
	placementFallbackShutdown = "shutdown" // the run stopped while it was held
)

// logLimiter lets one log line through per placementErrorLogEvery and counts the rest.
type logLimiter struct {
	mu         sync.Mutex
	last       time.Time
	suppressed int
}

// allow reports whether to log at now, and how many were held back since the last one logged.
func (l *logLimiter) allow(now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.last.IsZero() && now.Sub(l.last) < placementErrorLogEvery {
		l.suppressed++
		return false, 0
	}
	n := l.suppressed
	l.last, l.suppressed = now, 0
	return true, n
}

// unwiredLog limits the "no placement hold is wired" error, which has no hold to keep it on.
var unwiredLog logLimiter

// heldOutput is a refused output kept for re-sending: its place in the source's fan-out and the
// resolved event itself.
type heldOutput struct {
	index int
	event *resolvedevent.ResolvedEvent
}

// holdEntry is one watched source. idle: every output has settled and some were refused, so it
// waits for placement; otherwise its outputs are in flight (first attempt, queued, or re-sent).
// held: it has been refused at least once (the gauge counts it), first at since.
type holdEntry struct {
	idle, held bool
	since      time.Time
}

type placementHolds struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	entries map[*ackCoord]*holdEntry
	queue   chan *ackCoord

	check    func(tenant string) error
	gauge    prometheus.Gauge
	fallback *prometheus.CounterVec
	maxAge   time.Duration
	now      func() time.Time
	fullLog  logLimiter
}

// placementHoldConfig is a hold's wiring and timing. Zero durations take the defaults: beats every
// AckWait/3, polls every second, a maximum age of defaultPlacementHoldMaxAge. Nil instruments are
// supported.
type placementHoldConfig struct {
	check      func(tenant string) error
	gauge      prometheus.Gauge
	fallback   *prometheus.CounterVec // label: reason
	beat, poll time.Duration
	maxAge     time.Duration
	// now is the clock a hold's age is read from (its first hold, and every expiry poll); nil is
	// time.Now. Tests inject one so an age is decided by the test, not by a race with a sleep.
	now func() time.Time
}

// startPlacementHolds starts the hold of one processor run: a loop that beats, expires and polls,
// and a worker that re-sends with send. send must return false once it gave up (shutdown).
func startPlacementHolds(cfg placementHoldConfig, send func(ctx context.Context, item resolvedItem) bool) *placementHolds {
	ctx, cancel := context.WithCancel(context.Background())
	h := &placementHolds{ctx: ctx, cancel: cancel, done: make(chan struct{}),
		entries: make(map[*ackCoord]*holdEntry), queue: make(chan *ackCoord, placementHoldLimit),
		check: cfg.check, gauge: cfg.gauge, fallback: cfg.fallback, maxAge: cfg.maxAge}
	if h.maxAge <= 0 {
		h.maxAge = defaultPlacementHoldMaxAge
	}
	h.now = cfg.now
	if h.now == nil {
		h.now = time.Now
	}
	beat, poll := cfg.beat, cfg.poll
	if beat <= 0 {
		beat = messaging.AckWait / 3
	}
	if poll <= 0 {
		poll = time.Second
	}
	var running sync.WaitGroup
	running.Add(2)
	go func() { defer running.Done(); h.loop(beat, poll) }()
	go func() {
		defer running.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-h.queue:
				// Only a held entry is queued, and only an idle one expires; a queued entry that
				// is no longer in the table is not re-sent.
				h.mu.Lock()
				_, held := h.entries[c]
				h.mu.Unlock()
				if held {
					h.resend(c, send)
				}
			}
		}
	}()
	go func() {
		running.Wait()
		// Abandoned, whether or not their outputs ever settle: a cancelled walk or an
		// interrupted re-send may never call back.
		h.mu.Lock()
		held := 0
		for _, e := range h.entries {
			if e.held {
				held++
			}
		}
		// Counted before the gauge drops, so the two never disagree.
		h.countFallback(placementFallbackShutdown, held)
		if h.gauge != nil {
			h.gauge.Sub(float64(held))
		}
		clear(h.entries)
		h.mu.Unlock()
		close(h.done)
	}()
	return h
}

// watch starts beating c, a final delivery whose fan-out is about to be handed to the resolved
// loop. Past the limit it is not watched (it can still be held when it is refused).
func (h *placementHolds) watch(c *ackCoord) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil || len(h.entries) >= placementHoldLimit {
		return
	}
	h.entries[c] = &holdEntry{}
	// Renew at once: the next beat can be AckWait/3 away, and this delivery may already have
	// spent most of its AckWait waiting for a resolver. Under mu, like every beat, so none
	// follows finish.
	_ = c.src.InProgress()
}

// hold makes c, whose outputs have all settled with only placement refusals, wait for placement:
// it is registered if it was not watched, or marked idle again when it was (a re-send refused
// again). It reports whether c is held; false leaves the source unacked for the max-delivery
// recorder. The caller holds c.mu.
func (h *placementHolds) hold(c *ackCoord) bool {
	if h == nil {
		if ok, suppressed := unwiredLog.allow(time.Now()); ok {
			log.Error().Str("tenant", c.tenant).Int("suppressed", suppressed).
				Msg("A final delivery's resolved event was refused for shard placement and no placement hold is wired; leaving it unacked for the max-delivery recorder.")
		}
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return false
	}
	e, ok := h.entries[c]
	if !ok {
		if len(h.entries) >= placementHoldLimit {
			h.countFallback(placementFallbackFull, 1)
			if ok, suppressed := h.fullLog.allow(time.Now()); ok {
				log.Error().Str("tenant", c.tenant).Int("limit", placementHoldLimit).Int("suppressed", suppressed).
					Msg("Resolved-event placement hold is full; leaving the final delivery unacked for the max-delivery recorder.")
			}
			return false
		}
		e = &holdEntry{}
		h.entries[c] = e
		// Renew at once: the publish may already have spent most of AckWait.
		_ = c.src.InProgress()
	}
	e.idle = true
	if !e.held {
		e.held, e.since = true, h.now()
		if h.gauge != nil {
			h.gauge.Inc()
		}
	}
	return true
}

// finish ends c's watch, if it has one, and reports whether c had been held. It is called
// before the source is acked, so no beat follows the ack.
func (h *placementHolds) finish(c *ackCoord) bool {
	return h.end(c, "")
}

// release ends c's watch on a failure the hold cannot cure, counting a source it had held as
// fallen back.
func (h *placementHolds) release(c *ackCoord) {
	h.end(c, placementFallbackReleased)
}

// end removes c's entry; a held one is counted under reason (if any) BEFORE the gauge drops, so
// the two never disagree.
func (h *placementHolds) end(c *ackCoord, reason string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.entries[c]
	if !ok {
		return false
	}
	delete(h.entries, c)
	if e.held {
		if reason != "" {
			h.countFallback(reason, 1)
		}
		if h.gauge != nil {
			h.gauge.Dec()
		}
	}
	return e.held
}

func (h *placementHolds) countFallback(reason string, n int) {
	if h.fallback != nil && n > 0 {
		h.fallback.WithLabelValues(reason).Add(float64(n))
	}
}

// poll gives up on idle sources older than maxAge (from their first hold) and queues the others
// whose tenant has placement again. An expired source leaves the table, so it is no longer beaten
// and frees its slot, WITHOUT being acked: it is left to exhaust and be recorded by the
// max-delivery recorder, exactly as an unheld one. A source that is not idle (its outputs are
// queued, being re-sent, or settling) is neither expired nor queued: the hold stays its heartbeat
// owner until it settles or is held again, and it is judged on a later poll.
//
// Placement is checked outside mu. A re-send can be refused while it is checked, so expiry and
// queueing are decided together, under one hold of mu, from the state each source has then: a
// source past its age is never queued again.
func (h *placementHolds) poll() {
	h.mu.Lock()
	ready := make(map[string]bool)
	for c, e := range h.entries {
		if e.idle {
			ready[c.tenant] = false
		}
	}
	h.mu.Unlock()
	for tenant := range ready {
		if h.ctx.Err() != nil {
			return
		}
		ready[tenant] = h.check(tenant) == nil
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return
	}
	now := h.now()
	expired := 0
	var tenant string
	for c, e := range h.entries {
		if !e.idle {
			continue
		}
		if now.Sub(e.since) >= h.maxAge {
			delete(h.entries, c)
			expired++
			tenant = c.tenant
			h.countFallback(placementFallbackExpired, 1)
			if h.gauge != nil {
				h.gauge.Dec()
			}
		} else if ready[c.tenant] {
			e.idle = false
			// At most placementHoldLimit entries exist, each queued at most once at a time:
			// this send never blocks, and so never keeps mu from a settle.
			select {
			case h.queue <- c:
			case <-h.ctx.Done():
				return
			}
		}
	}
	if expired > 0 {
		log.Warn().Str("tenant", tenant).Int("expired", expired).Dur("maxAge", h.maxAge).
			Msg("Resolved-event placement holds exceeded their maximum age; leaving the final deliveries unacked for the max-delivery recorder.")
	}
}

func (h *placementHolds) loop(beat, poll time.Duration) {
	beats, polls := time.NewTicker(beat), time.NewTicker(poll)
	defer beats.Stop()
	defer polls.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-beats.C:
			// Every watched source, idle or in flight. Under mu, so no beat follows finish
			// (and so the ack).
			h.mu.Lock()
			for c := range h.entries {
				_ = c.src.InProgress()
			}
			h.mu.Unlock()
		case <-polls.C:
			h.poll()
		}
	}
}

// resend hands c's refused outputs back to the resolved loop. They are taken, and the
// outstanding count reset, under c.mu: nothing of c is in flight while it is held, so every
// settle after this belongs to the re-send. No lock is held while sending.
func (h *placementHolds) resend(c *ackCoord, send func(context.Context, resolvedItem) bool) {
	c.mu.Lock()
	outputs := c.refused
	c.refused = nil
	c.resending = outputs
	c.remaining = len(outputs)
	c.mu.Unlock()
	if len(outputs) == 0 {
		// Not reachable: a coord is held only with refusals. Never leave it beaten forever.
		h.release(c)
		return
	}
	for _, o := range outputs {
		item := resolvedItem{tenant: c.tenant, event: *o.event, coord: c, index: o.index, correlation: c.correlation}
		if !send(h.ctx, item) {
			return
		}
	}
}
