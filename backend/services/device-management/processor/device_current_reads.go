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
	// A tenant running fewer reads than this starts one for whatever it has queued, even a
	// single check. Two is the per-tenant limit v1.14 ran, so no tenant waits longer for its
	// first reads than it did there.
	deviceCurrentImmediateReads = 2
	// A tenant's further reads start only once their batch names this many distinct devices,
	// or its oldest check has waited deviceCurrentCoalesceWait. More reads at once must not
	// mean fewer devices a statement: one statement for every event is what saturated the
	// database when every slot started a read for whatever was queued.
	deviceCurrentCoalesceDevices = 3
	deviceCurrentCoalesceWait    = 2 * time.Millisecond
	// Further reads start only while the recent read latency (an average over about the last
	// deviceCurrentLatencySmoothing reads) is at most this many times the lowest that average
	// reached over the last one to two windows: past it the database is queueing, and more
	// statements at once would only make every read slower.
	deviceCurrentLatencyHeadroom  = 1.25
	deviceCurrentLatencyWindow    = 10 * time.Second
	deviceCurrentLatencySmoothing = 16
	deviceCurrentLatencyStraggler = 4
	// The most times a pod slot goes to another tenant while a tenant could have started a
	// read in it. The next slot is that tenant's.
	deviceCurrentMaxBypass = 4
)

var (
	errDeviceCurrentReadTimedOut = errors.New("the device token-current read did not return in time")
	errDeviceCurrentReadsStalled = errors.New("the device token-current reads are stalled: an abandoned read has not returned")
)

// deviceCurrentReadStart is what let a read start. It labels the started-reads counter.
type deviceCurrentReadStart int

const (
	// One of the tenant's first immediateReads reads.
	deviceCurrentReadFirst deviceCurrentReadStart = iota
	// A further read whose batch names coalesceDevices distinct devices.
	deviceCurrentReadDevices
	// A further read whose oldest check waited coalesceWait.
	deviceCurrentReadWaited
	// The pod is stopping, and holds nothing back.
	deviceCurrentReadDraining
	deviceCurrentReadStarts
)

var deviceCurrentReadStartNames = [deviceCurrentReadStarts]string{"first", "devices", "waited", "draining"}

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
// 🔴 MORE READS AT ONCE, NOT FEWER DEVICES A STATEMENT. A tenant's first immediateReads reads
// start at once for whatever is queued. A further read starts only when its batch names
// coalesceDevices distinct devices, or when its oldest check has waited coalesceWait, so the
// hold is bounded by the clock, and a check asked later never pushes it out. A held check takes
// no slot, its tenant's returning read ends the hold at once (the tenant is back below its first
// reads), and a draining pod holds nothing. Without the hold, every slot a tenant could take
// started a read for the one or two checks queued, and nearly every statement named one device.
//
// 🔴 NO FURTHER READS WHILE THE DATABASE QUEUES. Further reads start only while reads return
// about as fast as they have recently been seen to (latencyHeadroom). Once the database slows,
// each tenant runs only its first reads, each taking everything queued when it starts, which is
// what v1.14 did: the slower the reads, the more devices each names, so the statements a second
// stop growing with the load.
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
// times takes the next one; among such tenants, and between tenants running equally many reads,
// the one whose oldest check asked first goes first. A tenant still holding its checks to gather
// more devices could not have started, so it is not passed over.
type deviceCurrentReads struct {
	read         currentTokensRead
	timeout      time.Duration
	now          func() time.Time
	maxPerTenant int
	maxReads     int

	// The coalescing rule: see deviceCurrentImmediateReads and deviceCurrentCoalesceDevices.
	// Fields so a test can set them; nothing configures them.
	immediateReads  int
	coalesceDevices int
	coalesceWait    time.Duration
	latencyHeadroom float64

	metrics *deviceCurrentReadMetrics

	// Test hooks run before waiting for the result and after the read hands on its result.
	beforeWait func()
	afterRead  func()

	mu        sync.Mutex
	tenants   map[string]*deviceCurrentQueue
	running   int
	abandoned int
	asked     uint64 // numbers the checks in the order they were asked
	draining  bool
	// wake reruns the scheduler when the earliest held batch's wait ends. wakeGen discards a
	// timer that was replaced after it had already fired.
	wake    *time.Timer
	dueAt   time.Time
	wakeGen uint64
	// recent is the read latency averaged over about the last deviceCurrentLatencySmoothing
	// reads; floorNow and floorPrev are the lowest it reached in this deviceCurrentLatencyWindow
	// and the one before (see extrasOpen).
	floorNow, floorPrev time.Duration
	floorSince          time.Time
	recent              time.Duration
}

type deviceCurrentQueue struct {
	waiting   []*deviceCurrentCheck
	running   int
	abandoned int
	// devices is the distinct devices the tenant's running reads name, together.
	devices int
	// bypassed counts the slots given to other tenants while this one could have started a
	// read. It resets when the tenant starts a read or has nothing waiting.
	bypassed int
}

type deviceCurrentCheck struct {
	ctx   context.Context
	seq   uint64
	asked time.Time
	id    uint
	token string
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
		"Device token-currency reads started, by what started them: first (one of a tenant's first reads), devices (enough distinct devices were waiting), waited (the oldest waiting check reached the coalescing wait), draining (the pod is stopping)",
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
// the pod cap was derived from. How many of those reads a tenant starts for few devices is
// bounded separately (deviceCurrentCoalesceDevices).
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
		immediateReads:  deviceCurrentImmediateReads,
		coalesceDevices: deviceCurrentCoalesceDevices,
		coalesceWait:    deviceCurrentCoalesceWait,
		latencyHeadroom: deviceCurrentLatencyHeadroom,
		tenants:         make(map[string]*deviceCurrentQueue),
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
	c.asked = r.now()
	q.waiting = append(q.waiting, c)
	r.dispatch(tenant, q)
	r.mu.Unlock()

	select {
	case <-c.done:
		return c.current, c.err
	case <-ctx.Done():
		// A check already sealed into a batch stays there. A queued check whose caller
		// has gone away does not have to wait for a slot to be removed. A wake set for its
		// hold finds nothing due and sets the next one.
		r.mu.Lock()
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

// drain stops holding checks back: the pod is stopping, and what its resolvers still hold is
// read as soon as a slot allows.
func (r *deviceCurrentReads) drain() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.draining = true
	if r.wake != nil {
		r.wake.Stop()
		r.wake = nil
		r.wakeGen++
	}
	r.schedule()
}

// dispatch requires mu. It starts the tenant's reads that may start now, and sets a wake for a
// batch it holds, if a slot is free to start it in. Only this tenant's queue changed, so another
// tenant could start a read in a free slot only if its hold has ended and its wake has not run
// yet; it is not counted as passed over then, and the next schedule orders it as usual. It fails queued checks if
// all slots at either limit are abandoned and there is no live read at that limit to wait on.
func (r *deviceCurrentReads) dispatch(tenant string, q *deviceCurrentQueue) {
	if q.abandoned >= r.maxPerTenant || r.abandoned >= r.maxReads {
		for _, c := range q.waiting {
			c.err = errDeviceCurrentReadsStalled
			close(c.done)
		}
		q.waiting = nil
		q.bypassed = 0
		r.dropIdle(tenant, q)
		return
	}
	now := r.now()
	for r.running < r.maxReads {
		why, ok := r.canStart(q, now)
		if !ok {
			break
		}
		r.startBatch(tenant, q, why)
	}
	if at, held := r.heldUntil(q); held && r.running < r.maxReads {
		r.wakeBy(at)
	}
}

// schedule requires mu. It hands free pod slots out one batch at a time. Each goes to a tenant
// that can start a read: first one passed over deviceCurrentMaxBypass times, then the one with
// the fewest reads running, and between equals the one whose oldest check asked first. Every
// other such tenant counts the slot as passing it over. A tenant whose slots are all abandoned
// holds no waiting checks (dispatch fails them as it stalls), so none is skipped here. With a
// slot still free, it wakes when the earliest held batch's wait ends.
func (r *deviceCurrentReads) schedule() {
	now := r.now()
	for r.running < r.maxReads {
		var tenant string
		var next *deviceCurrentQueue
		var why deviceCurrentReadStart
		for name, q := range r.tenants {
			w, ok := r.canStart(q, now)
			if ok && (next == nil || r.goesBefore(q, next)) {
				tenant, next, why = name, q, w
			}
		}
		if next == nil {
			break
		}
		for _, q := range r.tenants {
			if _, ok := r.canStart(q, now); ok && q != next {
				q.bypassed++
			}
		}
		r.startBatch(tenant, next, why)
	}
	if r.running >= r.maxReads {
		return
	}
	var earliest time.Time
	for _, q := range r.tenants {
		if at, held := r.heldUntil(q); held && (earliest.IsZero() || at.Before(earliest)) {
			earliest = at
		}
	}
	if !earliest.IsZero() {
		r.wakeBy(earliest)
	}
}

// canStart requires mu. It reports whether the tenant can start a read now, and what lets it:
// a check waiting, a slot of its own, and either fewer than immediateReads live reads running
// (an abandoned read still holds its slot, but is no read to wait on), a
// draining pod, a batch naming coalesceDevices distinct devices, or an oldest check that has
// waited coalesceWait. The pod's limit is the caller's.
func (r *deviceCurrentReads) canStart(q *deviceCurrentQueue, now time.Time) (deviceCurrentReadStart, bool) {
	switch {
	case len(q.waiting) == 0 || q.running >= r.maxPerTenant:
		return 0, false
	case q.running-q.abandoned < r.immediateReads:
		return deviceCurrentReadFirst, true
	case r.draining:
		return deviceCurrentReadDraining, true
	case !r.extrasOpen():
		return 0, false
	case r.namesDevices(q.waiting, r.coalesceDevices):
		return deviceCurrentReadDevices, true
	case !now.Before(q.waiting[0].asked.Add(r.coalesceWait)):
		return deviceCurrentReadWaited, true
	}
	return 0, false
}

// heldUntil requires mu. A tenant with checks waiting and a slot of its own that cannot start a
// read only because its batch is still gathering devices is held until its oldest check has
// waited coalesceWait; that check is first in the queue, so later checks never move it.
func (r *deviceCurrentReads) heldUntil(q *deviceCurrentQueue) (time.Time, bool) {
	if r.draining || len(q.waiting) == 0 || q.running >= r.maxPerTenant || q.running-q.abandoned < r.immediateReads || !r.extrasOpen() {
		return time.Time{}, false
	}
	return q.waiting[0].asked.Add(r.coalesceWait), true
}

// extrasOpen requires mu. It reports whether reads past a tenant's first may start: while the
// recent read latency is within latencyHeadroom of the lowest it reached over the last one to two
// windows. Before any read has returned there is nothing to compare, and they may.
func (r *deviceCurrentReads) extrasOpen() bool {
	floor := r.latencyFloor()
	return floor == 0 || float64(r.recent) <= float64(floor)*r.latencyHeadroom
}

func (r *deviceCurrentReads) latencyFloor() time.Duration {
	switch {
	case r.floorPrev == 0:
		return r.floorNow
	case r.floorNow == 0:
		return r.floorPrev
	}
	return min(r.floorNow, r.floorPrev)
}

// observeLatency requires mu. It records how long a read took, from its start to its return.
// The floor follows the average, not single reads, so one fast read does not close the gate.
func (r *deviceCurrentReads) observeLatency(now time.Time, took time.Duration) {
	took = max(took, time.Nanosecond)
	if r.recent > 0 {
		// One straggler (an abandoned read returning after its deadline) moves the average by
		// at most a few reads' worth, rather than closing the gate for a hundred returns.
		took = min(took, deviceCurrentLatencyStraggler*r.recent)
	}
	if r.recent == 0 {
		r.recent = took
	} else {
		r.recent += (took - r.recent) / deviceCurrentLatencySmoothing
	}
	if r.floorSince.IsZero() || now.Sub(r.floorSince) >= deviceCurrentLatencyWindow {
		r.floorPrev, r.floorNow, r.floorSince = r.floorNow, r.recent, now
	} else {
		r.floorNow = min(r.floorNow, r.recent)
	}
}

// namesDevices reports whether the checks one batch would take name at least n distinct devices.
func (r *deviceCurrentReads) namesDevices(waiting []*deviceCurrentCheck, n int) bool {
	var buf [maxDeviceCurrentBatch]uint
	seen := buf[:0]
	for _, c := range waiting[:min(len(waiting), maxDeviceCurrentBatch)] {
		if !slices.Contains(seen, c.id) {
			seen = append(seen, c.id)
			if len(seen) >= n {
				return true
			}
		}
	}
	return false
}

// wakeBy requires mu. It makes sure the scheduler runs by at: a wake already due no later is
// kept, and a later one is replaced. A wake that runs early finds nothing due and sets the next.
func (r *deviceCurrentReads) wakeBy(at time.Time) {
	if r.wake != nil && !r.dueAt.After(at) {
		return
	}
	if r.wake != nil {
		r.wake.Stop()
	}
	r.wakeGen++
	gen := r.wakeGen
	r.dueAt = at
	r.wake = time.AfterFunc(at.Sub(r.now()), func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if gen != r.wakeGen {
			return
		}
		r.wake = nil
		r.schedule()
	})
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
	q.devices += len(ids)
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
		q.devices -= len(ids)
		r.running--
		wasAbandoned := inFlight.abandoned
		if wasAbandoned {
			q.abandoned--
			r.abandoned--
		}
		r.dropIdle(tenant, q)
		now := r.now()
		r.observeLatency(now, now.Sub(started))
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
