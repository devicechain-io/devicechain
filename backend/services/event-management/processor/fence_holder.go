// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/rs/zerolog/log"
)

// maxFenceHeld bounds the events held for ONE tenant's fence conflict across every writer, so
// one tenant's conflict cannot push another tenant's events into the failed record. The
// reader allows 65536 unacknowledged messages, so this never stops delivery; it only decides
// when a conflict stops being held and starts being reported.
var maxFenceHeld = 512

// fenceHolder holds the events a tenant write fence refused while the tenant is active or
// unverifiable. It is the processor's, not a writer's: a writer that held them itself would
// stop collecting, so one tenant's conflict would stop every other tenant's writes once
// writers-many batches were stuck. Whole-store outages are still held by the writer
// (persist_hold.go); this holds only what is wrong with one tenant.
//
// One goroutine retries the held events one at a time through a writer of its own, so a retry
// that fails again lands back here, and a deterministic failure or a store outage found on the
// retry is disposed of like any other. A second goroutine beats everything held or in flight.
// Shutdown releases the events unacknowledged.
type fenceHolder struct {
	rw   *EventPersistenceWorker
	mu   sync.Mutex
	held []pendingEvent
	// inflight is the batch being retried; it is still beaten and still counted.
	inflight []pendingEvent
	counted  int
	started  sync.Once
	// goroutines lets a test wait for the holder's goroutines to end after Halt closes.
	goroutines sync.WaitGroup
	wake       chan struct{}
}

func newFenceHolder(w *EventPersistenceWorker) *fenceHolder {
	h := &fenceHolder{wake: make(chan struct{}, 1)}
	rw := NewEventPersistenceWorker(0, w.Api, nil, w.Invalid, w.Failed, w.metrics)
	rw.replayEnabled, rw.incarnationFloor, rw.Halt, rw.collector = w.replayEnabled, w.incarnationFloor, w.Halt, w.collector
	rw.fence = h
	rw.holder() // built here: the beat loop reads it from another goroutine
	h.rw = rw
	return h
}

// fenceHolder is the worker's holder, built from the worker on first use when the processor
// did not share one (a worker built by literal).
func (ep *EventPersistenceWorker) fenceHolder() *fenceHolder {
	if ep.fence == nil {
		ep.fence = newFenceHolder(ep)
	}
	return ep.fence
}

// take holds p and reports true, or reports false when the cap is reached. An event already
// held once (fenceConflict) is taking its place back and is never refused.
func (h *fenceHolder) take(ep *EventPersistenceWorker, p pendingEvent) bool {
	select {
	case <-h.rw.Halt:
		return true // stopping: the event stays unacknowledged for the next pod, nothing starts
	default:
	}
	h.mu.Lock()
	mine := 0
	for _, list := range [][]pendingEvent{h.held, h.inflight} {
		for i := range list {
			if list[i].tenant == p.tenant {
				mine++
			}
		}
	}
	full := !p.fenceConflict && mine >= maxFenceHeld
	h.mu.Unlock()
	if full {
		return false
	}
	p.fenceConflict = true
	ep.prepareHeld(&p) // a broker call: not under the lock
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.rw.Halt:
		return true
	default:
	}
	h.held = append(h.held, p)
	h.syncGauge()
	h.started.Do(func() {
		h.goroutines.Add(2)
		go func() { defer h.goroutines.Done(); h.run() }()
		go func() { defer h.goroutines.Done(); h.beatLoop() }()
	})
	select {
	case h.wake <- struct{}{}:
	default:
	}
	return true
}

func (h *fenceHolder) syncGauge() {
	n := len(h.held) + len(h.inflight)
	if d := n - h.counted; d != 0 && h.rw.metrics != nil && h.rw.metrics.fenceHeld != nil {
		h.rw.metrics.fenceHeld.Add(float64(d))
		h.counted = n
	}
}

// beatLoop keeps every held or in-flight event's acknowledgement window open.
func (h *fenceHolder) beatLoop() {
	tick := time.NewTicker(max(time.Millisecond, holdTuning.ProgressEvery/2))
	defer tick.Stop()
	for {
		select {
		case <-h.rw.Halt:
			return
		case <-tick.C:
			h.mu.Lock()
			for _, list := range [][]pendingEvent{h.held, h.inflight} {
				for i := range list {
					if !list[i].acking.Load() {
						h.rw.holder().Beat(list[i].msg, &list[i].progressAt, false)
					}
				}
			}
			h.mu.Unlock()
		}
	}
}

// run retries the held events on a jittered, doubling backoff, one at a time.
func (h *fenceHolder) run() {
	defer h.release()
	wait := holdTuning.ProbeMin
	for {
		h.mu.Lock()
		idle := len(h.held) == 0
		h.mu.Unlock()
		if idle {
			select {
			case <-h.rw.Halt:
				return
			case <-h.wake:
			}
		}
		select {
		case <-h.rw.Halt:
			return
		case <-time.After(storehold.Jitter(wait)):
		}
		h.mu.Lock()
		batch := h.held
		h.held, h.inflight = nil, batch
		h.mu.Unlock()
		for i := range batch {
			select {
			case <-h.rw.Halt:
				return
			default:
			}
			// The beat loop writes progressAt in this array under the lock: copy under it too.
			h.mu.Lock()
			p := batch[i]
			h.mu.Unlock()
			h.rw.persistOne(p)
			// Whatever this retry left is no longer held for the fence: it is stored, settled, held
			// again above, or held for a store outage by the retry writer.
			h.mu.Lock()
			h.inflight = batch[i+1:]
			h.syncGauge()
			h.mu.Unlock()
			h.rw.settleHeld(context.Background())
		}
		h.mu.Lock()
		h.inflight = nil
		h.syncGauge()
		if len(h.held) < len(batch) {
			wait = holdTuning.ProbeMin
		} else {
			wait = min(wait*2, holdTuning.ProbeMax)
		}
		h.mu.Unlock()
	}
}

// release drops what is held, still unacknowledged: the next pod receives it.
func (h *fenceHolder) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held, h.inflight = nil, nil
	h.syncGauge()
}

// reportFenceOverflow reports an event past the cap to failed-events and acknowledges it once
// that report is durable, so a conflict never blocks a writer and an event is never acked
// without a record.
func (ep *EventPersistenceWorker) reportFenceOverflow(p pendingEvent, err error) {
	log.Error().Str("tenant_token", p.tenant).Int("worker", ep.WorkerId).Int("cap", maxFenceHeld).
		Msg("Too many events held for tenant write fences; reporting this one to failed-events instead of holding it")
	ep.Failed(p.tenant, uint(resolvedevent.FailureReason_ApiCallFailed), *p.event, err, p.msg.CorrelationID(),
		failedReportID(p.msg, p.tenant), completeFailure(p.msg, p.done, core.ResultFailed))
}
