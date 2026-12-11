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

// currentTokensRead reads each device's current token and graph version in one statement.
type currentTokensRead func(ctx context.Context, tenant string, ids []uint) (map[uint]model.CurrentDeviceToken, error)

const (
	// Limit the size and number of distinct shapes of the SQL IN list.
	maxDeviceCurrentBatch       = 64
	deviceCurrentReadsPerTenant = 2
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
// tenant (see deviceCurrentReadCap). Both limits count physical reads, including reads whose
// batches have already timed out: only a return from the underlying read frees its slots.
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
	// done is closed once the answer is set.
	done         chan struct{}
	current      bool
	scopeVersion string
	err          error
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

// newDeviceCurrentReads starts with the cap of the default resolver pool and database pool.
// NewInboundEventsProcessor replaces it with the cap of the pools it was configured with.
func newDeviceCurrentReads(read currentTokensRead) *deviceCurrentReads {
	return &deviceCurrentReads{
		read: read, timeout: deviceCurrentReadTimeout, now: time.Now,
		maxPerTenant: deviceCurrentReadsPerTenant,
		maxReads:     deviceCurrentReadCap(config.DefaultResolutionWorkers, rdb.EffectiveMaxOpenConnections(dcconfig.MicroserviceDatastoreConfiguration{})),
		tenants:      make(map[string]*deviceCurrentQueue),
	}
}

func (r *deviceCurrentReads) check(ctx context.Context, device *model.Device) (bool, string, error) {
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
		return c.current, c.scopeVersion, c.err
	case <-ctx.Done():
		// A check already sealed into a batch stays there. A queued check whose caller
		// has gone away does not have to wait for a slot to be removed.
		r.mu.Lock()
		if i := slices.Index(q.waiting, c); i >= 0 {
			q.waiting = slices.Delete(q.waiting, i, i+1)
			r.dropIdle(tenant, q)
		}
		r.mu.Unlock()
		return false, "", ctx.Err()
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
}

func (r *deviceCurrentReads) dropIdle(tenant string, q *deviceCurrentQueue) {
	if q.running == 0 && len(q.waiting) == 0 {
		delete(r.tenants, tenant)
	}
}

type currentTokensResult struct {
	tokens map[uint]model.CurrentDeviceToken
	err    error
}

// deviceCurrentRead tracks the race between the physical return and the deadline, under mu.
type deviceCurrentRead struct {
	returned  bool
	abandoned bool
}

// readBounded fails the batch at the deadline even if the driver's context cancellation is
// ignored. The clock also rejects an answer received after the deadline if the timer fires late.
func (r *deviceCurrentReads) readBounded(ctx context.Context, tenant string, q *deviceCurrentQueue, ids []uint) (map[uint]model.CurrentDeviceToken, error) {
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
		for name, waiting := range r.tenants {
			if r.running >= r.maxReads {
				break
			}
			r.dispatch(name, waiting)
		}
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
			c.current = exists && held.Token == c.token
			if c.current {
				c.scopeVersion = held.ScopeVersion
			}
		}
		close(c.done)
	}
}
