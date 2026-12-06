// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync"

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
	read currentTokensRead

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
	return &deviceCurrentReads{read: read, tenants: map[string]*deviceCurrentQueue{}}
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
	lead := !running
	if lead {
		// This check's own read runs on this goroutine. Whatever queued meanwhile is read by a
		// drain it hands the queue to, so this resolver never waits on other resolvers' checks.
		ctx := context.WithoutCancel(ctx)
		r.answer(ctx, tenant, r.take(tenant))
		if next := r.take(tenant); next != nil {
			go r.drain(ctx, tenant, next)
		}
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

// drain reads the tenant's queue, one statement per batch, until it is empty.
func (r *deviceCurrentReads) drain(ctx context.Context, tenant string, batch []*deviceCurrentCheck) {
	for ; batch != nil; batch = r.take(tenant) {
		r.answer(ctx, tenant, batch)
	}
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
	tokens, err := r.read(core.WithTenant(ctx, tenant), tenant, ids)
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
