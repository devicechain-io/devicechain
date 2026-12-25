// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// Undecoded batches the "this uplink had nothing to read" markers an integration carries, so
// the write to device-management happens at most about once a minute per integration however
// many uplinks arrive.
//
// 🔴 A COUNT THAT IS NOT WRITTEN IS NOT LOST SILENTLY. A flush that fails keeps its tally for the
// next attempt; only the bound on how many integrations are held (a sender chose their names)
// drops a tally, and that drop is counted by Dropped.
type Undecoded struct {
	backend  Backend
	interval time.Duration
	max      int
	now      func() time.Time

	mu        sync.Mutex
	pending   map[string]*undecodedEntry
	closed    bool
	done      chan struct{}
	closeDone chan struct{}
	lifetime  context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	dropped   func()
}

type undecodedEntry struct {
	tenant, integration, bearer string
	count                       int
	sample                      string
	sampleOwner                 string
	lastFlush                   time.Time
	flushing                    bool
}

// NewUndecoded builds the recorder. interval <= 0 means a minute; dropped, when non-nil, is
// called for each tally refused because too many integrations are pending.
func NewUndecoded(backend Backend, interval time.Duration, now func() time.Time, dropped func()) *Undecoded {
	if interval <= 0 {
		interval = time.Minute
	}
	if now == nil {
		now = time.Now
	}
	lifetime, cancel := context.WithCancel(context.Background())
	return &Undecoded{backend: backend, interval: interval, max: 1024, now: now,
		lifetime: lifetime, cancel: cancel, done: make(chan struct{}), closeDone: make(chan struct{}),
		pending: make(map[string]*undecodedEntry), dropped: dropped}
}

// Note records one undecoded uplink. The first one for an integration is written at once (an
// operator looking at a new integration sees it), later ones are batched. The bearer token is
// kept only until the batch is written, because device-management authenticates the write with
// it. Note is a no-op once Close starts.
func (u *Undecoded) Note(tenant, integration, bearer, sampleHex string) {
	key := tenant + "\x00" + integration
	owner := cacheKey(tenant, integration, bearer)
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	e, ok := u.pending[key]
	if !ok {
		if len(u.pending) >= u.max {
			for k, old := range u.pending {
				if old.count == 0 && !old.flushing {
					delete(u.pending, k)
				}
			}
		}
		if len(u.pending) >= u.max {
			u.mu.Unlock()
			if u.dropped != nil {
				u.dropped()
			}
			return
		}
		e = &undecodedEntry{tenant: tenant, integration: integration}
		u.pending[key] = e
	}
	e.bearer = bearer
	e.count++
	// A replacement (or bearer rotation) must start with its own sample, even
	// when the first frame carries none. Keep the tally and flush cadence by slug.
	if e.sampleOwner != owner {
		e.sampleOwner, e.sample = owner, ""
	}
	if sampleHex != "" {
		e.sample = sampleHex
	}
	due := !e.flushing && u.now().Sub(e.lastFlush) >= u.interval
	if due {
		e.flushing = true
		u.wg.Add(1)
	}
	u.mu.Unlock()
	if due {
		go func() {
			defer u.wg.Done()
			u.flush(u.lifetime, e)
		}()
	}
}

// Run flushes tallies that are due until ctx ends, so a tally noted just after a flush is
// written without waiting for the next uplink.
func (u *Undecoded) Run(ctx context.Context) {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	u.wg.Add(1)
	u.mu.Unlock()
	defer u.wg.Done()
	t := time.NewTicker(u.interval / 2)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.done:
			return
		case <-t.C:
			u.flushDue()
		}
	}
}

func (u *Undecoded) flushDue() {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	var due []*undecodedEntry
	for _, e := range u.pending {
		if e.count > 0 && !e.flushing && u.now().Sub(e.lastFlush) >= u.interval {
			e.flushing = true
			u.wg.Add(1)
			due = append(due, e)
		}
	}
	u.mu.Unlock()
	for _, e := range due {
		u.flush(u.lifetime, e)
		u.wg.Done()
	}
}

// Close stops admission and Run, waits for admitted writes, then writes the remaining tallies.
// It is idempotent; ctx bounds both the wait and the final writes.
func (u *Undecoded) Close(ctx context.Context) {
	u.mu.Lock()
	if !u.closed {
		u.closed = true
		close(u.done)
		// Keep admitted writes alive while draining, but let the stop deadline cancel them.
		stop := context.AfterFunc(ctx, u.cancel)
		go func() {
			defer close(u.closeDone)
			defer u.cancel()
			defer stop()
			u.wg.Wait()
			for _, e := range u.pending {
				if ctx.Err() != nil {
					return
				}
				if e.count > 0 {
					u.flush(ctx, e)
				}
			}
		}()
	}
	u.mu.Unlock()
	select {
	case <-u.closeDone:
	case <-ctx.Done():
		u.cancel()
	}
}

func (u *Undecoded) flush(parent context.Context, e *undecodedEntry) {
	u.mu.Lock()
	count, sample, bearer, owner := e.count, e.sample, e.bearer, e.sampleOwner
	// Hand the sample to this flush. A sample noted during the write belongs to
	// the next batch, even if its bytes match this one.
	e.sample = ""
	u.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	err := u.backend.RecordUndecoded(ctx, e.tenant, e.integration, bearer, count, sample)

	u.mu.Lock()
	defer u.mu.Unlock()
	e.flushing = false
	e.lastFlush = u.now()
	if err != nil {
		if e.sampleOwner == owner && e.sample == "" {
			e.sample = sample
		}
		log.Warn().Err(err).Str("integration", e.integration).
			Msg("Could not record undecoded uplinks on the integration; the tally is kept for the next attempt.")
		return
	}
	e.count -= count
	if e.count <= 0 {
		// Nothing left to write: the bearer token goes, the entry stays so the next uplink is
		// held to the interval. Idle entries are evicted when the table fills (see Note).
		e.count, e.bearer, e.sampleOwner = 0, "", ""
	}
}
