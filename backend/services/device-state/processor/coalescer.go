// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-state/internal/coalesce"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
)

const (
	coalesceMaxDevices = 64
	coalesceMaxBytes   = 1 << 20
	coalesceMaxMembers = 256

	flushWindow   = "window"
	flushDevices  = "devices"
	flushBytes    = "bytes"
	flushMembers  = "members"
	flushDrain    = "drain"
	flushCanceled = "canceled"
)

func deviceKey(p pendingMerge) coalesce.Key {
	return coalesce.Key{Tenant: p.update.Tenant, Device: p.update.DeviceToken}
}

// projectionWindow retains legacy batch boundaries, so a fleet with no repeats
// retains its transaction shapes, including the choice of claim vs heartbeat path.
// The collector owns one window; the writer pool owns at most one job per writer.
type projectionWindow struct {
	batches    [][]pendingMerge
	current    []pendingMerge
	devices    map[coalesce.Key]struct{}
	bytes      int
	members    int
	raw        int
	batchStart time.Time
}

func (w *projectionWindow) finishBatch(sp *StateProcessor) {
	if w.raw == 0 {
		return
	}
	sp.metrics.collected(w.raw, sp.projection.MaxBatch, len(sp.messages))
	if len(w.current) != 0 {
		w.batches = append(w.batches, w.current)
	}
	w.current = nil
	w.raw = 0
}

// charge counts the source delivery and the expanded payloads retained by it.
// The member cap separately bounds decoded objects and acknowledgement handles.
func charge(msg messaging.Message, admitted []pendingMerge) int {
	n := len(msg.Subject) + len(msg.Key) + len(msg.Value)
	for k, v := range msg.Headers {
		n += len(k) + len(v)
	}
	if msg.IsEnvelope() {
		for _, p := range admitted {
			n += len(p.msg.Value)
		}
	}
	return n
}

func projectionCapacity(devices, bytes, members int) string {
	switch {
	case devices >= coalesceMaxDevices:
		return flushDevices
	case bytes >= coalesceMaxBytes:
		return flushBytes
	case members >= coalesceMaxMembers:
		return flushMembers
	default:
		return ""
	}
}

// projectionWriteOrder tracks only live jobs. A writer can commit in parallel
// with jobs for other devices. Within one key, the next job waits for the previous
// commit or disposition, including its fallback. The collector reserves jobs in
// receipt order, so predecessor relationships cannot form a cycle.
type projectionWriteOrder struct {
	mu   sync.Mutex
	last map[coalesce.Key]chan struct{}
}

type projectionWrite struct {
	batch []pendingMerge
	keys  map[coalesce.Key]struct{}
	wait  []<-chan struct{}
	done  chan struct{}
}

func (o *projectionWriteOrder) reserve(batch []pendingMerge) projectionWrite {
	job := projectionWrite{batch: batch, keys: make(map[coalesce.Key]struct{}), done: make(chan struct{})}
	for _, p := range batch {
		job.keys[deviceKey(p)] = struct{}{}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for key := range job.keys {
		if previous := o.last[key]; previous != nil {
			job.wait = append(job.wait, previous)
		}
		o.last[key] = job.done
	}
	return job
}

func (o *projectionWriteOrder) release(job projectionWrite) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for key := range job.keys {
		if o.last[key] == job.done {
			delete(o.last, key)
		}
	}
	close(job.done)
}

func (sp *StateProcessor) writeCoalesced(ctx context.Context, job projectionWrite, order *projectionWriteOrder) {
	defer order.release(job)
	for _, previous := range job.wait {
		select {
		case <-previous:
		case <-ctx.Done():
			leaveUnacked(job.batch)
			return
		}
	}
	if ctx.Err() != nil {
		leaveUnacked(job.batch)
		return
	}
	sp.mergeBatch(ctx, job.batch)
}

func (sp *StateProcessor) processCoalesced(ctx context.Context) {
	var workers sync.WaitGroup
	jobs := make(chan projectionWrite)
	order := &projectionWriteOrder{last: make(map[coalesce.Key]chan struct{})}
	for range max(sp.projection.Writers, 1) {
		workers.Go(func() {
			for job := range jobs {
				sp.writeCoalesced(ctx, job, order)
			}
		})
	}
	sp.collectWindows(ctx, func(batch []pendingMerge) {
		if len(batch) == 0 {
			return
		}
		job := order.reserve(batch)
		select {
		case jobs <- job:
		case <-ctx.Done():
			leaveUnacked(batch)
			order.release(job)
		}
	})
	close(jobs)
	workers.Wait()
}

func (sp *StateProcessor) collectWindows(ctx context.Context, submit func([]pendingMerge)) {
	window := time.Duration(sp.projection.CoalesceWindowMillis) * time.Millisecond
	linger := sp.projection.Linger()
	for ctx.Err() == nil {
		var first messaging.Message
		select {
		case msg, ok := <-sp.messages:
			if !ok {
				return
			}
			first = msg
		case <-ctx.Done():
			return
		}
		if !sp.collectWindow(ctx, first, window, linger, submit) {
			return
		}
	}
}

// collectWindow stops at the first bound. A delivery that would overflow the
// window is sent immediately through the normal batch merge after the buffered
// work, with its envelope acknowledgement still shared by all its members.
func (sp *StateProcessor) collectWindow(ctx context.Context, msg messaging.Message, window, linger time.Duration, submit func([]pendingMerge)) bool {
	now := time.Now()
	deadline := now.Add(window)
	timer := time.NewTimer(window)
	defer timer.Stop()
	w := projectionWindow{devices: make(map[coalesce.Key]struct{})}
	flush := func(reason string, send bool) {
		w.finishBatch(sp)
		sp.metrics.flushWindow(reason, len(w.devices), w.bytes)
		if send {
			coalesce.Join(w.batches, deviceKey)
		}
		for _, batch := range w.batches {
			if send {
				submit(batch)
			} else {
				leaveUnacked(batch)
			}
		}
	}
	for {
		if ctx.Err() != nil {
			flush(flushCanceled, false)
			return false
		}
		admitted := sp.admitAllStarted(ctx, nil, msg, sp.metrics.start())
		// The timer and a receive can become ready together. A delivery received
		// at the deadline goes straight to a write without joining the old window.
		if !now.Before(deadline) {
			flush(flushWindow, true)
			submit(admitted)
			return true
		}
		if len(admitted) > 0 {
			n := charge(msg, admitted)
			oldDevices := len(w.devices)
			newKeys := make(map[coalesce.Key]struct{})
			for _, p := range admitted {
				key := deviceKey(p)
				if _, seen := w.devices[key]; !seen {
					newKeys[key] = struct{}{}
				}
			}
			devices, bytes, members := oldDevices+len(newKeys), w.bytes+n, w.members+len(admitted)
			if devices > coalesceMaxDevices || bytes > coalesceMaxBytes || members > coalesceMaxMembers {
				flush(projectionCapacity(devices, bytes, members), true)
				submit(admitted)
				return true
			}
			for key := range newKeys {
				w.devices[key] = struct{}{}
			}
			w.bytes, w.members = bytes, members
			w.current = append(w.current, admitted...)
			sp.metrics.bufferWindow(len(newKeys), n)
		}
		if w.raw == 0 {
			w.batchStart = now
		}
		w.raw++
		if w.raw >= max(1, sp.projection.MaxBatch) {
			w.finishBatch(sp)
		}
		if reason := projectionCapacity(len(w.devices), w.bytes, w.members); reason != "" {
			flush(reason, true)
			return true
		}
		if !time.Now().Before(deadline) {
			flush(flushWindow, true)
			return true
		}

		select {
		case next, ok := <-sp.messages:
			if !ok {
				flush(flushDrain, true)
				return false
			}
			msg, now = next, time.Now()
			continue
		default:
		}
		select {
		case next, ok := <-sp.messages:
			if !ok {
				flush(flushDrain, true)
				return false
			}
			now = time.Now()
			if !now.Before(w.batchStart.Add(linger)) {
				w.finishBatch(sp)
			}
			msg = next
		case <-timer.C:
			flush(flushWindow, true)
			return true
		case <-ctx.Done():
			flush(flushCanceled, false)
			return false
		}
	}
}

func leaveUnacked(batch []pendingMerge) {
	for _, p := range batch {
		p.done(core.ResultRetry)
	}
}

func waitForMergeRetry(ctx context.Context, d time.Duration) bool {
	if ctx.Done() == nil {
		time.Sleep(d)
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}
