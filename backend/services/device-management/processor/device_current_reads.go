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
	"github.com/prometheus/client_golang/prometheus"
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
	// A tenant running fewer live reads than this starts one at once for whatever it has
	// queued, even a single check. Two is the per-tenant limit v1.14 ran, so no tenant waits
	// longer for its first reads than it did there.
	deviceCurrentImmediateReads = 2
	// The most times a pod slot goes to another tenant while a tenant could have started a
	// read in it, before that tenant goes ahead of every tenant not passed over as often.
	deviceCurrentMaxBypass = 4
)

var (
	errDeviceCurrentReadTimedOut = errors.New("the device token-current read did not return in time")
	errDeviceCurrentReadsStalled = errors.New("the device token-current reads are stalled: an abandoned read has not returned")
)

// deviceCurrentReadStart is what let a read start. It labels the started-reads counter.
type deviceCurrentReadStart int

const (
	// One of the tenant's first immediateReads live reads.
	deviceCurrentReadFirst deviceCurrentReadStart = iota
	// A further read: every resolver was waiting on the tenant, so nothing more could be
	// queued before one of its reads returned.
	deviceCurrentReadAllWaiting
	// A further read for a full batch.
	deviceCurrentReadFullBatch
	deviceCurrentReadStarts
)

var deviceCurrentReadStartNames = [deviceCurrentReadStarts]string{"first", "all_waiting", "full_batch"}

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
// 🔴 A FURTHER READ NEVER MAKES A BATCH SMALLER THAN TWO READS A TENANT WOULD. A tenant's first
// immediateReads live reads start at once, whatever is queued, as v1.14's two reads a tenant
// did. With those running, v1.14 sealed everything queued into one statement when either
// returned. A further read starts only when it takes exactly what that statement would have
// taken: when every resolver (askers) is waiting on this tenant, so that no check can join the
// queue before one of its reads returns, or when the queue fills a batch, which v1.14 would have
// split there too. Nothing waits on a clock, and how slow the database is changes nothing: a
// further read moves a statement earlier and never splits one. Every check queued while a
// resolver is still free, however long it has waited, waits for a return as it did in v1.14.
// A resolver waiting on another tenant is not counted, since that tenant's return can free it
// to ask for this one. A check whose context has ended is neither counted nor read for once its
// queue is next looked at; one already sealed is counted until its caller leaves.
//
// 🔴 ONE HOT TENANT CANNOT STARVE THE REST. A tenant may take every pod slot but one, so while
// a single tenant saturates its limit another tenant's check starts its read at once. When the
// pod is full (several busy tenants), a slot freed by a returning read goes first to a tenant
// that could start a read with the fewest reads running, so a tenant with none is not queued
// behind a busier tenant.
//
// 🔴 NO WAITING TENANT IS PASSED OVER FOREVER. Fewest-reads-first alone would let tenants that
// keep finishing their reads (and so keep dropping to none) take every freed slot ahead of a
// tenant whose read is stuck, and that tenant's queued check would not even start its deadline.
// A tenant that could start a read but sees the slot go to another tenant deviceCurrentMaxBypass
// times goes ahead of every tenant passed over fewer times; among those passed over that often,
// the one whose oldest check asked first goes first. A tenant that starts a read takes all it has
// queued, so its next oldest check is newer than any check still waiting from before, and it
// cannot go first again. So a tenant is passed over at most deviceCurrentMaxBypass times, plus
// once for each other tenant passed over that often at the same time. Every scheduling decision runs under mu at the moment a
// tenant could start (its own check, or a return freeing a slot), so no tenant that can start is
// ever left waiting while a slot is free.
type deviceCurrentReads struct {
	read         currentTokensRead
	timeout      time.Duration
	now          func() time.Time
	maxPerTenant int
	maxReads     int
	// askers is how many callers can wait on a check at once: one per resolver, since each
	// resolver asks one check at a time. Too high only means fewer further reads.
	askers int
	// immediateReads is deviceCurrentImmediateReads, a field so a test can set it.
	immediateReads int

	metrics *deviceCurrentReadMetrics

	// Test hooks run before waiting for the result and after the read hands on its result.
	beforeWait func()
	afterRead  func()

	mu        sync.Mutex
	tenants   map[string]*deviceCurrentQueue
	running   int
	abandoned int
	asked     uint64 // numbers the checks in the order they were asked
}

type deviceCurrentQueue struct {
	waiting   []*deviceCurrentCheck
	running   int
	abandoned int
	// asking counts the tenant's checks whose callers are still waiting for an answer, queued
	// or sealed into a live read.
	asking int
	// bypassed counts the slots given to other tenants while this one could have started a
	// read. It resets when the tenant starts a read or has nothing waiting.
	bypassed int
}

type deviceCurrentCheck struct {
	ctx   context.Context
	seq   uint64
	id    uint
	token string
	// left is set, under mu, once the check no longer counts in asking: its answer is decided,
	// or its caller has gone.
	left bool
	// done is closed once current and err are set.
	done    chan struct{}
	current bool
	err     error
}

// deviceCurrentReadMetrics counts the reads started, by what started them, and the distinct
// devices each named. No tenant or device is a label.
type deviceCurrentReadMetrics struct {
	started [deviceCurrentReadStarts]prometheus.Counter
	devices prometheus.Observer
}

func newDeviceCurrentReadMetrics(ms *core.Microservice) *deviceCurrentReadMetrics {
	vec := ms.NewCounterVec("resolve_token_reads_started_total",
		"Device token-currency reads started, by what started them: first (one of a tenant's first reads), all_waiting (every resolver was waiting on the tenant), full_batch (a full batch was waiting)",
		[]string{"reason"})
	m := &deviceCurrentReadMetrics{
		devices: ms.NewHistogramVec("resolve_token_read_devices",
			"Distinct devices named by each device token-currency read",
			nil, []float64{1, 2, 3, 4, 6, 8, 12, 16, 32, 64}).WithLabelValues(),
	}
	for why, name := range deviceCurrentReadStartNames {
		m.started[why] = vec.WithLabelValues(name)
	}
	return m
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
// cap less one slot kept for every other tenant, and at least 1. The reserved slot is what keeps
// a quiet tenant from queuing behind a hot one, at any pod cap above 1. It is derived, not
// configured, and it never raises the pod's total, so the reads stay within the database pool
// the pod cap was derived from. When a tenant starts more than its first reads is decided
// separately (see deviceCurrentReads).
func deviceCurrentTenantReadCap(podCap int) int {
	return max(1, podCap-1)
}

// setReadCap sets the pod's cap and the per-tenant limit derived from it.
func (r *deviceCurrentReads) setReadCap(podCap int) {
	r.maxReads = podCap
	r.maxPerTenant = deviceCurrentTenantReadCap(podCap)
}

// newDeviceCurrentReads starts with the default resolver pool and the cap of it and the default
// database pool. NewInboundEventsProcessor replaces both with the pools it was configured with.
func newDeviceCurrentReads(read currentTokensRead) *deviceCurrentReads {
	r := &deviceCurrentReads{
		read: read, timeout: deviceCurrentReadTimeout, now: time.Now,
		askers:         config.DefaultResolutionWorkers,
		immediateReads: deviceCurrentImmediateReads,
		tenants:        make(map[string]*deviceCurrentQueue),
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
	r.asked++
	c.seq = r.asked
	q.waiting = append(q.waiting, c)
	q.asking++
	r.dispatch(tenant, q)
	r.mu.Unlock()

	select {
	case <-c.done:
		return c.current, c.err
	case <-ctx.Done():
		// A check already sealed into a batch stays there. A queued check whose caller
		// has gone away does not have to wait for a slot to be removed.
		r.mu.Lock()
		leave(q, c)
		if i := slices.Index(q.waiting, c); i >= 0 {
			q.waiting = slices.Delete(q.waiting, i, i+1)
			if len(q.waiting) == 0 {
				q.waiting = nil
				q.bypassed = 0
			}
			r.dropIdle(tenant, q)
		}
		r.mu.Unlock()
		return false, ctx.Err()
	}
}

// leave requires mu. The check stops counting as a caller waiting on its tenant.
func leave(q *deviceCurrentQueue, c *deviceCurrentCheck) {
	if !c.left {
		c.left = true
		q.asking--
	}
}

// prune requires mu. It drops the queued checks whose context has ended before their callers
// have taken mu to leave: they are not read for, and their resolvers are not waiting.
func (r *deviceCurrentReads) prune(tenant string, q *deviceCurrentQueue) {
	live := q.waiting[:0]
	for _, c := range q.waiting {
		if c.ctx.Err() != nil {
			leave(q, c)
			continue
		}
		live = append(live, c)
	}
	clear(q.waiting[len(live):])
	q.waiting = live
	if len(q.waiting) == 0 {
		q.waiting = nil
		q.bypassed = 0
	}
	r.dropIdle(tenant, q)
}

// dispatch requires mu. It starts the tenant's reads that may start now. Only this tenant's
// queue changed, and no other tenant could start a read in a free slot before it did (see
// deviceCurrentReads), so this one passes nobody over. It fails queued checks if all slots at
// either limit are abandoned and there is no live read at that limit to wait on.
func (r *deviceCurrentReads) dispatch(tenant string, q *deviceCurrentQueue) {
	if q.abandoned >= r.maxPerTenant || r.abandoned >= r.maxReads {
		for _, c := range q.waiting {
			leave(q, c)
			c.err = errDeviceCurrentReadsStalled
			close(c.done)
		}
		q.waiting = nil
		q.bypassed = 0
		r.dropIdle(tenant, q)
		return
	}
	r.prune(tenant, q)
	for r.running < r.maxReads {
		why, ok := r.canStart(q)
		if !ok {
			break
		}
		r.startBatch(tenant, q, why)
	}
}

// schedule requires mu. It hands free pod slots out one batch at a time. Each goes to a tenant
// that can start a read, in the order goesBefore gives. Every other such tenant counts the slot
// as passing it over. A tenant whose slots are all abandoned holds no waiting checks (dispatch
// fails them as it stalls), so none is skipped here.
func (r *deviceCurrentReads) schedule() {
	for name, q := range r.tenants {
		r.prune(name, q)
	}
	for r.running < r.maxReads {
		var tenant string
		var next *deviceCurrentQueue
		var why deviceCurrentReadStart
		for name, q := range r.tenants {
			w, ok := r.canStart(q)
			if ok && (next == nil || r.goesBefore(q, next)) {
				tenant, next, why = name, q, w
			}
		}
		if next == nil {
			break
		}
		for _, q := range r.tenants {
			if _, ok := r.canStart(q); ok && q != next {
				q.bypassed++
			}
		}
		r.startBatch(tenant, next, why)
	}
}

// canStart requires mu. It reports whether the tenant can start a read now, and what lets it:
// a check waiting, a slot of its own, and either fewer than immediateReads live reads running
// (an abandoned read still holds its slot, but is no read to wait on), a full batch waiting, or
// every resolver waiting on the tenant. The pod's limit is the caller's.
func (r *deviceCurrentReads) canStart(q *deviceCurrentQueue) (deviceCurrentReadStart, bool) {
	switch {
	case len(q.waiting) == 0 || q.running >= r.maxPerTenant:
		return 0, false
	case q.running-q.abandoned < r.immediateReads:
		return deviceCurrentReadFirst, true
	case len(q.waiting) >= maxDeviceCurrentBatch:
		return deviceCurrentReadFullBatch, true
	case q.asking >= r.askers:
		return deviceCurrentReadAllWaiting, true
	}
	return 0, false
}

// goesBefore requires mu and two tenants that can start a read. It orders them for a free slot.
func (r *deviceCurrentReads) goesBefore(a, b *deviceCurrentQueue) bool {
	if aDue, bDue := a.bypassed >= deviceCurrentMaxBypass, b.bypassed >= deviceCurrentMaxBypass; aDue != bDue {
		return aDue
	} else if !aDue && a.running != b.running {
		return a.running < b.running
	}
	return a.waiting[0].seq < b.waiting[0].seq
}

// startBatch requires mu and a free slot at both limits. It seals the oldest queued checks of
// the tenant into one batch and starts its read.
func (r *deviceCurrentReads) startBatch(tenant string, q *deviceCurrentQueue, why deviceCurrentReadStart) {
	n := min(len(q.waiting), maxDeviceCurrentBatch)
	batch := q.waiting[:n:n]
	q.waiting = q.waiting[n:]
	if len(q.waiting) == 0 {
		q.waiting = nil
	}
	ids := make([]uint, 0, len(batch))
	for _, c := range batch {
		if !slices.Contains(ids, c.id) {
			ids = append(ids, c.id)
		}
	}
	q.bypassed = 0
	q.running++
	r.running++
	go r.answer(tenant, q, batch, ids, why)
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
func (r *deviceCurrentReads) readBounded(ctx context.Context, tenant string, q *deviceCurrentQueue, batch []*deviceCurrentCheck, ids []uint) (map[uint]string, error) {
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
		} else {
			// Its callers are answered next: none of them is waiting any more.
			for _, c := range batch {
				leave(q, c)
			}
		}
		r.dropIdle(tenant, q)
		r.schedule()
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
		for _, c := range batch {
			leave(q, c)
		}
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

func (r *deviceCurrentReads) answer(tenant string, q *deviceCurrentQueue, batch []*deviceCurrentCheck, ids []uint, why deviceCurrentReadStart) {
	if r.metrics != nil {
		r.metrics.started[why].Inc()
		r.metrics.devices.Observe(float64(len(ids)))
	}
	ctx := core.WithTenant(context.WithoutCancel(batch[0].ctx), tenant)
	tokens, err := r.readBounded(ctx, tenant, q, batch, ids)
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
