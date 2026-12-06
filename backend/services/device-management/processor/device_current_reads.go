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
// read that outlives it fails its checks, as a failed per-event read did, and the queue moves
// on to a fresh read. Each check also stops waiting when its own context ends.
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
	// beforeWait, when set (tests only), runs between starting a read and waiting for it.
	beforeWait func()

	mu      sync.Mutex
	tenants map[string]*deviceCurrentQueue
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
	return &deviceCurrentReads{read: read, timeout: deviceCurrentReadTimeout, tenants: map[string]*deviceCurrentQueue{}}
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

// readBounded runs one read and waits for it no longer than r.timeout. The read's context is
// cancelled at the bound, but a read need not honour that, so the wait does not depend on it:
// at the bound the batch fails (never "current") and the drain moves on to a fresh read. An
// abandoned read keeps running on its own goroutine until it returns, and what it returns then
// is discarded: it answers no check, because the checks it was read for were already failed
// and every later check waits for a read that started after it asked.
func (r *deviceCurrentReads) readBounded(ctx context.Context, tenant string, ids []uint) (map[uint]string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	result := make(chan currentTokensResult, 1) // buffered: an abandoned read never blocks
	go func() {
		tokens, err := r.read(ctx, tenant, ids)
		result <- currentTokensResult{tokens, err}
	}()
	if r.beforeWait != nil {
		r.beforeWait()
	}
	select {
	case got := <-result:
		// A result and the bound can be ready together (the drain was descheduled past the
		// bound while the read returned), and select then picks either. The bound wins: a
		// result is used only while the bound has not passed.
		if ctx.Err() == nil {
			return got.tokens, got.err
		}
	case <-ctx.Done():
	}
	return nil, fmt.Errorf("%w (%s): %w", errDeviceCurrentReadTimedOut, r.timeout, context.Cause(ctx))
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
