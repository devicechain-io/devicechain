// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-device-management/model"
	dcconfig "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

// currentTokensRead reads which of a tenant's devices still exist and the token each holds now,
// keyed by device ID, with one statement (model.Api.CurrentDeviceTokens).
type currentTokensRead func(ctx context.Context, tenant string, ids []uint) (map[uint]string, error)

const (
	// Limit the size and number of distinct shapes of the SQL IN list.
	maxDeviceCurrentBatch = 64
	// A batch shares a deadline independent of its callers. A stalled driver can outlive it.
	deviceCurrentReadTimeout = 15 * time.Second
)

var (
	errDeviceCurrentReadTimedOut = errors.New("the device token-current read did not return in time")
	errDeviceCurrentReadsStalled = errors.New("the device token-current reads are stalled: an abandoned read has not returned")
)

// deviceCurrentReads answers whether a device still holds its token, using one statement per
// batch.
//
// 🔴 NO ANSWER IS EVER KEPT, AND NO CHECK IS ANSWERED BY A READ THAT STARTED BEFORE IT ASKED.
// A batch takes only checks already queued for its own tenant and is sealed (its membership
// fixed, under mu) before its statement is launched. It is the only read that can answer those
// checks, regardless of the order in which the tenant's reads finish, and a check queued while
// a read is in flight waits for a batch sealed after it. Each statement therefore starts after
// every check it answers was asked, so an event received after its device's delete or retoken
// committed is refused exactly as v1.12's per-event read refused it. An error or a deadline
// fails the whole batch (never "current"), and an answer arriving after the deadline is dropped.
//
// A tenant runs at most maxPerTenant reads at once, and the pod at most maxReads across every
// tenant (see deviceCurrentReadCap and deviceCurrentTenantReadCap). Both limits count physical
// reads, including reads whose batches have already timed out: only a return from the
// underlying read frees its slots.
//
// 🔴 ONE HOT TENANT CANNOT STARVE THE REST. A tenant may take every pod slot but one, so while
// a single tenant saturates its limit another tenant's check starts its read at once. When the
// pod is full (several busy tenants), a slot freed by a returning read goes first to a waiting
// tenant with the fewest reads running: a tenant with none is served by the next read to return
// (unless another tenant with none was also waiting), never behind a busier tenant's queue.
type deviceCurrentReads struct {
	read         currentTokensRead
	timeout      time.Duration
	now          func() time.Time
	maxPerTenant int
	maxReads     int

	// Test hooks run before waiting for the result and after the read hands on its result.
	beforeWait func()
	afterRead  func()

	mu        sync.Mutex
	tenants   map[string]*deviceCurrentQueue
	running   int
	abandoned int
}

type deviceCurrentQueue struct {
	waiting   []*deviceCurrentCheck
	running   int
	abandoned int
}

type deviceCurrentCheck struct {
	ctx   context.Context
	id    uint
	token string
	// done is closed once current and err are set.
	done    chan struct{}
	current bool
	err     error
}

// deviceCurrentReadCap is the most token-current reads a pod runs at once across every tenant:
// one per resolver, but never more than the database pool has left after config.PoolHeadroom,
// the connections kept for everything else that draws on the pool (GraphQL, the MQTT connect
// checks, the other consumers). It is at least 1, so a pool too small to leave the headroom
// still reads.
//
// Fewer live reads than resolvers are never needed, since every waiting check holds a resolver.
// The pool bound is for the reads that outlive their checks: an abandoned read keeps its
// connection until the driver returns, and no more than this many can pile up. With the
// defaults (10 resolvers, a pool of 20) it is 10; it is not capped at a fixed number, so a pod
// given more resolvers and a pool to match keeps one read per resolver.
func deviceCurrentReadCap(resolvers, poolConnections int) int {
	return max(1, min(resolvers, poolConnections-config.PoolHeadroom))
}

// deviceCurrentTenantReadCap is the most token-current reads one tenant runs at once: the pod's
// cap less one slot kept for every other tenant, and at least 1. Load concentrates in a few
// tenants, so a fixed small number per tenant leaves most of the pod's cap unused while that
// tenant's checks queue; the reserved slot is what keeps a quiet tenant from queuing behind a
// hot one. It is derived, not configured, and it never raises the pod's total, so the reads
// stay within the database pool the pod cap was derived from.
func deviceCurrentTenantReadCap(podCap int) int {
	return max(1, podCap-1)
}

// setReadCap sets the pod's cap and the per-tenant limit derived from it.
func (r *deviceCurrentReads) setReadCap(podCap int) {
	r.maxReads = podCap
	r.maxPerTenant = deviceCurrentTenantReadCap(podCap)
}

// newDeviceCurrentReads starts with the cap of the default resolver pool and database pool.
// NewInboundEventsProcessor replaces it with the cap of the pools it was configured with.
func newDeviceCurrentReads(read currentTokensRead) *deviceCurrentReads {
	r := &deviceCurrentReads{
		read: read, timeout: deviceCurrentReadTimeout, now: time.Now,
		tenants: make(map[string]*deviceCurrentQueue),
	}
	r.setReadCap(deviceCurrentReadCap(config.DefaultResolutionWorkers, rdb.EffectiveMaxOpenConnections(dcconfig.MicroserviceDatastoreConfiguration{})))
	return r
}

func (r *deviceCurrentReads) check(ctx context.Context, device *model.Device) (bool, error) {
	c := &deviceCurrentCheck{ctx: ctx, id: device.ID, token: device.Token, done: make(chan struct{})}
	tenant := device.TenantId
	r.mu.Lock()
	q := r.tenants[tenant]
	if q == nil {
		q = &deviceCurrentQueue{}
		r.tenants[tenant] = q
	}
	q.waiting = append(q.waiting, c)
	r.dispatch(tenant, q)
	r.mu.Unlock()

	select {
	case <-c.done:
		return c.current, c.err
	case <-ctx.Done():
		// A check already sealed into a batch stays there. A queued check whose caller
		// has gone away does not have to wait for a slot to be removed.
		r.mu.Lock()
		if i := slices.Index(q.waiting, c); i >= 0 {
			q.waiting = slices.Delete(q.waiting, i, i+1)
			r.dropIdle(tenant, q)
		}
		r.mu.Unlock()
		return false, ctx.Err()
	}
}

// dispatch requires mu. It can fail queued checks if all slots at either limit are abandoned
// and there is no live read at that limit to wait on.
func (r *deviceCurrentReads) dispatch(tenant string, q *deviceCurrentQueue) {
	if q.abandoned >= r.maxPerTenant || r.abandoned >= r.maxReads {
		for _, c := range q.waiting {
			c.err = errDeviceCurrentReadsStalled
			close(c.done)
		}
		q.waiting = nil
		r.dropIdle(tenant, q)
		return
	}
	for len(q.waiting) > 0 && q.running < r.maxPerTenant && r.running < r.maxReads {
		r.startBatch(tenant, q)
	}
}

// startBatch requires mu and a free slot at both limits. It seals the oldest queued checks of
// the tenant into one batch and starts its read.
func (r *deviceCurrentReads) startBatch(tenant string, q *deviceCurrentQueue) {
	n := min(len(q.waiting), maxDeviceCurrentBatch)
	batch := q.waiting[:n:n]
	q.waiting = q.waiting[n:]
	if len(q.waiting) == 0 {
		q.waiting = nil
	}
	q.running++
	r.running++
	go r.answer(tenant, q, batch)
}

// dispatchFreed requires mu. It hands free pod slots out one batch at a time, each to the
// waiting tenant with the fewest reads running, so a tenant with none goes before every tenant
// that already holds a read. A returning read frees one slot, so once the pod is full a tenant
// with no read running starts one when the next read returns. A tenant whose slots are all
// abandoned holds no waiting checks (dispatch fails them as it stalls), so none is skipped here.
func (r *deviceCurrentReads) dispatchFreed() {
	for r.running < r.maxReads {
		var tenant string
		var next *deviceCurrentQueue
		for name, q := range r.tenants {
			if len(q.waiting) == 0 || q.running >= r.maxPerTenant {
				continue
			}
			if next == nil || q.running < next.running {
				tenant, next = name, q
			}
		}
		if next == nil {
			return
		}
		r.startBatch(tenant, next)
	}
}

func (r *deviceCurrentReads) dropIdle(tenant string, q *deviceCurrentQueue) {
	if q.running == 0 && len(q.waiting) == 0 {
		delete(r.tenants, tenant)
	}
}

type currentTokensResult struct {
	tokens map[uint]string
	err    error
}

// deviceCurrentRead tracks the race between the physical return and the deadline, under mu.
type deviceCurrentRead struct {
	returned  bool
	abandoned bool
}

// readBounded fails the batch at the deadline even if the driver's context cancellation is
// ignored. The clock also rejects an answer received after the deadline if the timer fires late.
func (r *deviceCurrentReads) readBounded(ctx context.Context, tenant string, q *deviceCurrentQueue, ids []uint) (map[uint]string, error) {
	started := r.now()
	deadline := started.Add(r.timeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	inFlight := &deviceCurrentRead{}
	result := make(chan currentTokensResult, 1)

	go func() {
		tokens, err := r.read(ctx, tenant, ids)
		r.mu.Lock()
		inFlight.returned = true
		q.running--
		r.running--
		wasAbandoned := inFlight.abandoned
		if wasAbandoned {
			q.abandoned--
			r.abandoned--
		}
		r.dropIdle(tenant, q)
		r.dispatchFreed()
		r.mu.Unlock()

		if wasAbandoned {
			log.Warn().Str("tenant", tenant).Dur("after", r.now().Sub(started)).
				Msg("An abandoned device token-current read returned; its result was discarded")
		} else {
			result <- currentTokensResult{tokens, err}
		}
		if r.afterRead != nil {
			r.afterRead()
		}
	}()

	if r.beforeWait != nil {
		r.beforeWait()
	}
	select {
	case got := <-result:
		if r.now().Before(deadline) {
			return got.tokens, got.err
		}
		return nil, fmt.Errorf("%w (%s)", errDeviceCurrentReadTimedOut, r.timeout)
	case <-ctx.Done():
	}

	r.mu.Lock()
	if !inFlight.returned {
		inFlight.abandoned = true
		q.abandoned++
		r.abandoned++
		if r.abandoned == r.maxReads {
			for name, waiting := range r.tenants {
				r.dispatch(name, waiting)
			}
		} else {
			r.dispatch(tenant, q)
		}
	}
	n := r.abandoned
	abandoned := inFlight.abandoned
	r.mu.Unlock()

	if abandoned {
		log.Warn().Str("tenant", tenant).Dur("timeout", r.timeout).Int("abandoned", n).
			Msg("A device token-current read did not return in time; its checks fail and the read is abandoned")
	}
	return nil, fmt.Errorf("%w (%s): %w", errDeviceCurrentReadTimedOut, r.timeout, context.Cause(ctx))
}

func (r *deviceCurrentReads) answer(tenant string, q *deviceCurrentQueue, batch []*deviceCurrentCheck) {
	ids := make([]uint, 0, len(batch))
	seen := make(map[uint]struct{}, len(batch))
	for _, c := range batch {
		if _, dup := seen[c.id]; !dup {
			seen[c.id] = struct{}{}
			ids = append(ids, c.id)
		}
	}
	ctx := core.WithTenant(context.WithoutCancel(batch[0].ctx), tenant)
	tokens, err := r.readBounded(ctx, tenant, q, ids)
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
