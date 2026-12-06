// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
)

// currentTokensRead reads which of a tenant's devices still exist and the token each holds now,
// keyed by device ID, with one statement (model.Api.CurrentDeviceTokens).
type currentTokensRead func(ctx context.Context, tenant string, ids []uint) (map[uint]string, error)

// maxDeviceCurrentBatch bounds the devices one read names. The resolver pool is far narrower
// (resolution.workers, 10 by default), so in practice a read names at most one device per
// resolver; the bound keeps a misconfigured pool from building an unbounded IN list, and keeps
// the number of distinct statement shapes small.
const maxDeviceCurrentBatch = 64

// deviceCurrentReadTimeout bounds the wait for one read. A read answers several resolvers'
// checks, so it cannot run under any one of their contexts; this bound is what stops a stalled
// statement from holding the tenant's queue (and so every later check of that tenant)
// indefinitely, whether or not the statement honours its cancelled context (readBounded). A
// read that outlives it fails its checks, as a failed per-event read did, and is abandoned
// (readBounded bounds how many abandoned reads may run). Each check also stops waiting when its
// own context ends.
const deviceCurrentReadTimeout = 15 * time.Second

// deviceCurrentReads answers "does this device still hold its token" for every resolver of the
// pool, ONE STATEMENT PER READ rather than one per event.
//
// 🔴 NO ANSWER IS EVER KEPT, AND NO CHECK IS ANSWERED BY A READ THAT STARTED BEFORE IT ASKED.
// A check joins the tenant's queue and waits. When no read of that tenant is running, the
// check starts one at once (an idle pool pays exactly what one read per event paid); while one
// is running, every check that arrives waits for the NEXT read, which takes the whole queue
// when the running one ends. Each statement therefore starts after every check it answers was
// asked, so its snapshot is at least as fresh as the read each check would have made on its
// own: an event received after its device's delete committed is refused exactly as the per-
// event read refused it, with no eviction, broadcast or window involved. What is saved is the
// statement count under load, when resolvers ask while another's read is in flight.
//
// A tenant's checks are read together and never with another tenant's: the statement is
// tenant-scoped (and placed on the tenant's shard), like the per-event read it replaces.
type deviceCurrentReads struct {
	read    currentTokensRead
	timeout time.Duration
	// now is the clock the bound is decided by (time.Now; tests replace it).
	now func() time.Time
	// maxAbandoned bounds the abandoned reads still running (maxAbandonedDeviceCurrentReads).
	maxAbandoned int
	// beforeWait, when set (tests only), runs between starting a read and waiting for it;
	// afterRead, when set (tests only), runs once a read has returned and handed on its result.
	beforeWait func()
	afterRead  func()

	mu      sync.Mutex
	tenants map[string]*deviceCurrentQueue
	// abandoned holds each tenant whose abandoned read has not returned yet.
	abandoned map[string]struct{}
}

// deviceCurrentQueue is one tenant's waiting checks. It exists exactly while a read of that
// tenant is running (or about to): the read's owner takes the queue when its read ends, and
// removes it when it finds the queue empty.
type deviceCurrentQueue struct {
	waiting []*deviceCurrentCheck
}

type deviceCurrentCheck struct {
	id    uint
	token string
	// done is closed once current and err are set.
	done    chan struct{}
	current bool
	err     error
}

func newDeviceCurrentReads(read currentTokensRead) *deviceCurrentReads {
	return &deviceCurrentReads{read: read, timeout: deviceCurrentReadTimeout, now: time.Now,
		maxAbandoned: maxAbandonedDeviceCurrentReads, tenants: map[string]*deviceCurrentQueue{},
		abandoned: map[string]struct{}{}}
}

// check answers whether the device still holds its token, from a read that starts after it
// was called.
func (r *deviceCurrentReads) check(ctx context.Context, device *model.Device) (bool, error) {
	c := &deviceCurrentCheck{id: device.ID, token: device.Token, done: make(chan struct{})}
	tenant := device.TenantId
	r.mu.Lock()
	q, running := r.tenants[tenant]
	if !running {
		q = &deviceCurrentQueue{}
		r.tenants[tenant] = q
	}
	q.waiting = append(q.waiting, c)
	r.mu.Unlock()
	if !running {
		// This check starts the tenant's reads. They run on a drain goroutine, not here, so
		// this check, like every other, stops waiting when its own context ends, and none
		// of the reads runs under its context (it answers other checks too). The drain keeps
		// this context's values, not its cancellation or deadline.
		go r.drain(context.WithoutCancel(ctx), tenant)
	}
	select {
	case <-c.done:
		return c.current, c.err
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// take removes up to maxDeviceCurrentBatch of the tenant's waiting checks, for the caller to
// read. With none waiting it gives the tenant up (no read is running any more) and returns nil,
// so the next check to arrive starts its own read.
func (r *deviceCurrentReads) take(tenant string) []*deviceCurrentCheck {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := r.tenants[tenant]
	if len(q.waiting) == 0 {
		delete(r.tenants, tenant)
		return nil
	}
	n := min(len(q.waiting), maxDeviceCurrentBatch)
	batch := q.waiting[:n:n]
	q.waiting = append([]*deviceCurrentCheck(nil), q.waiting[n:]...)
	return batch
}

// drain reads the tenant's queue, one statement per batch, until it is empty. It is the queue's
// only owner while it runs: a check that finds the queue present joins it, and the next check
// after drain gives the tenant up starts a new drain.
func (r *deviceCurrentReads) drain(ctx context.Context, tenant string) {
	for batch := r.take(tenant); batch != nil; batch = r.take(tenant) {
		r.answer(ctx, tenant, batch)
	}
}

// currentTokensResult is what one read returned.
type currentTokensResult struct {
	tokens map[uint]string
	err    error
}

// errDeviceCurrentReadTimedOut fails the checks of a read that did not return within its bound.
var errDeviceCurrentReadTimedOut = errors.New("the device token-current read did not return in time")

// errDeviceCurrentReadsStalled fails, without a statement, the checks of a tenant whose last
// read was abandoned and has not returned yet, or of any tenant while
// maxAbandonedDeviceCurrentReads abandoned reads are still running.
var errDeviceCurrentReadsStalled = errors.New("the device token-current reads are stalled: an abandoned read has not returned")

// maxAbandonedDeviceCurrentReads bounds the abandoned reads still running across every tenant.
// A tenant has at most one (its checks fail without a statement while it runs), so this is the
// bound when many tenants stall at once: with that many statements stuck, the database is
// failing everyone, and starting more would only take connections the rest of the service
// needs. It matches the resolver pool's default width, which bounded v1.12's stuck statements
// (one per resolver).
const maxAbandonedDeviceCurrentReads = 10

// readBounded runs one read and waits for it no longer than r.timeout.
//
// The bound is decided by the clock, not by the read's context: a context's error is set by a
// timer that can fire after the deadline has passed, so a result is used only if it is in hand
// before the deadline (r.now). A read need not honour its cancelled context either, so the
// wait does not depend on the read: at the bound the batch fails (never "current"), and the
// read is ABANDONED. It keeps running on its own goroutine until it returns, and what it
// returns then is discarded: it answers no check, because the checks it was read for were
// already failed and every later check waits for a read that started after it asked.
//
// 🔴 ABANDONED READS DO NOT ACCUMULATE. While a tenant's abandoned read is still running, that
// tenant's checks fail at once WITHOUT a statement (errDeviceCurrentReadsStalled), so a tenant
// never has more than one statement in flight, stuck or not; and while
// maxAbandonedDeviceCurrentReads are running across all tenants, every tenant's checks fail
// the same way. Each abandonment, and each abandoned read's return, is logged.
func (r *deviceCurrentReads) readBounded(ctx context.Context, tenant string, ids []uint) (map[uint]string, error) {
	r.mu.Lock()
	if _, stalled := r.abandoned[tenant]; stalled || len(r.abandoned) >= r.maxAbandoned {
		n := len(r.abandoned)
		r.mu.Unlock()
		return nil, fmt.Errorf("%w (tenant %q stalled: %t; %d abandoned in all)", errDeviceCurrentReadsStalled, tenant, stalled, n)
	}
	r.mu.Unlock()

	started := r.now()
	deadline := started.Add(r.timeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	inFlight := &deviceCurrentRead{}
	result := make(chan currentTokensResult, 1) // buffered: an abandoned read never blocks
	go func() {
		tokens, err := r.read(ctx, tenant, ids)
		r.mu.Lock()
		inFlight.returned = true
		wasAbandoned := inFlight.abandoned
		if wasAbandoned {
			delete(r.abandoned, tenant)
		}
		r.mu.Unlock()
		if wasAbandoned {
			log.Warn().Str("tenant", tenant).Dur("after", r.now().Sub(started)).
				Msg("An abandoned device token-current read returned; its result was discarded")
		}
		result <- currentTokensResult{tokens, err}
		if r.afterRead != nil {
			r.afterRead()
		}
	}()
	if r.beforeWait != nil {
		r.beforeWait()
	}
	select {
	case got := <-result:
		// A result and the bound can be ready together, or the result can arrive after the
		// deadline but before the context's timer has fired: the clock decides.
		if r.now().Before(deadline) {
			return got.tokens, got.err
		}
		return nil, fmt.Errorf("%w (%s)", errDeviceCurrentReadTimedOut, r.timeout)
	case <-ctx.Done():
	}
	r.mu.Lock()
	if !inFlight.returned {
		inFlight.abandoned = true
		r.abandoned[tenant] = struct{}{}
	}
	n := len(r.abandoned)
	r.mu.Unlock()
	log.Warn().Str("tenant", tenant).Dur("timeout", r.timeout).Int("abandoned", n).
		Msg("A device token-current read did not return in time; its checks fail and the read is abandoned")
	return nil, fmt.Errorf("%w (%s): %w", errDeviceCurrentReadTimedOut, r.timeout, context.Cause(ctx))
}

// deviceCurrentRead is one read's state, guarded by deviceCurrentReads.mu: whether it has
// returned, and whether its waiter gave up on it first.
type deviceCurrentRead struct {
	returned  bool
	abandoned bool
}

// answer reads one batch of one tenant and answers each of its checks.
func (r *deviceCurrentReads) answer(ctx context.Context, tenant string, batch []*deviceCurrentCheck) {
	ids := make([]uint, 0, len(batch))
	seen := make(map[uint]struct{}, len(batch))
	for _, c := range batch {
		if _, dup := seen[c.id]; !dup {
			seen[c.id] = struct{}{}
			ids = append(ids, c.id)
		}
	}
	tokens, err := r.readBounded(core.WithTenant(ctx, tenant), tenant, ids)
	for _, c := range batch {
		if err != nil {
			c.err = err
		} else {
			held, exists := tokens[c.id]
			c.current = exists && held == c.token
		}
		close(c.done)
	}
}
