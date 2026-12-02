// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package adapter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
)

var (
	ErrRetryBufferFull    = errors.New("adapter: retry buffer byte quota exceeded")
	ErrRetryBufferClosed  = errors.New("adapter: retry buffer closed")
	ErrRetryBufferRunning = errors.New("adapter: retry buffer already running")
)

// Both quota refusals wrap ErrRetryBufferFull for callers testing the shared limit.
var (
	ErrRetryBufferTenantFull = fmt.Errorf("%w: tenant share", ErrRetryBufferFull)
	ErrRetryBufferTotalFull  = fmt.Errorf("%w: total cap", ErrRetryBufferFull)
)

// RetryBufferOptions sets hard byte quotas. TenantBytes is a fixed share: tenants
// cannot borrow unused shares or evict existing work. MaxBytes is the aggregate
// backstop when more tenants arrive than fit. RetryInterval paces failed attempts,
// including backpressure refusals; every attempt uses the supplied writer's gate.
type RetryBufferOptions struct {
	MaxBytes      int64
	TenantBytes   int64
	RetryInterval time.Duration
}

// RetryBufferSnapshot counts publications, not messages or samples. BacklogBytes
// includes in-flight work. Overflow, Expired and Abandoned are disjoint losses;
// none calls Publication.Delivered. An ambiguous acknowledgment can mean a lost
// publication was partly stored, so these are local outcomes, not storage counts.
type RetryBufferSnapshot struct {
	BacklogBytes int64
	OldestAge    time.Duration
	Overflow     uint64
	Expired      uint64
	Abandoned    uint64
	Delivered    uint64
}

type retryEntry struct {
	pub    Publication
	bytes  int64
	added  time.Time
	next   time.Time
	active bool
	cancel context.CancelFunc
	result chan error
}

type retryAttempt struct {
	ctx    context.Context
	entry  *retryEntry
	result chan error
}

type retryLoss struct {
	dropped func(string, error)
	reason  string
	err     error
}

// notifyLosses is always called after releasing mu. A callback may inspect the
// buffer, including expiring other entries through Snapshot or Enqueue.
func (b *RetryBuffer) notifyLosses(losses []retryLoss) {
	for _, loss := range losses {
		if loss.dropped != nil {
			loss.dropped(loss.reason, loss.err)
		}
	}
}

// RetryBuffer owns built telemetry Publications for one lease/session. Enqueue
// copies their message storage, never rebuilds them, and returns without waiting
// for the writer. Callers must not also publish or count an accepted Publication.
// Presence transitions belong outside this age-capped path.
//
// Run schedules a separate, single admission worker and must run off the protocol
// receive goroutine. It retains each entry through Submit until its ack, selecting
// tenants round-robin and their oldest ready entry. At most one attempt per tenant
// is queued or in flight. Attempts reserve bounded admission turns within their
// entry lifetime, so a blocked admission or dispatch yields to other tenants while
// Run continues processing acknowledgments and expiry. Cancellation closes it and
// abandons/counts all remaining entries, including those in flight. The caller
// still owns the writer and its lease-release/Settle barrier.
//
// Quotas account for retained tenant/subject/key/value/dedup/header bytes, entry,
// attempt and message structs, in-flight context slots, and a header-map allowance.
// Allocator overhead and memory captured by the caller's callbacks are outside
// this accounting. Empty
// payloads still have a positive cost, bounding entry/message counts as well.
// No Prometheus collectors are registered by this component.
type RetryBuffer struct {
	writer AsyncEventWriter
	opts   RetryBufferOptions
	maxAge time.Duration
	now    func() time.Time

	mu      sync.Mutex
	entries []*retryEntry
	tenant  map[string]int64
	order   []string
	pending map[string]*retryEntry
	stats   RetryBufferSnapshot
	running bool
	closed  bool
	wake    chan struct{}
}

// NewRetryBuffer derives its maximum lifetime from the ACTUAL inbound stream
// definition. Half the duplicate window leaves margin for a publish in flight;
// every attempt is also bounded by the entry's original expiry.
// There is deliberately no caller override that could outlive stream dedup.
func NewRetryBuffer(writer AsyncEventWriter, opts RetryBufferOptions) (*RetryBuffer, error) {
	return newRetryBuffer(writer, opts, streams.InboundEvents)
}

// Keep the suffix internal: callers cannot supply an arbitrary age override.
func newRetryBuffer(writer AsyncEventWriter, opts RetryBufferOptions, suffix string) (*RetryBuffer, error) {
	age := time.Duration(streams.DuplicateWindowSecondsFor(suffix)) * time.Second / 2
	if writer == nil || opts.MaxBytes <= 0 || opts.TenantBytes <= 0 || opts.TenantBytes > opts.MaxBytes ||
		opts.RetryInterval <= 0 || age <= 0 || opts.RetryInterval >= age {
		return nil, errors.New("adapter: invalid retry buffer writer, quotas or retry interval")
	}
	return &RetryBuffer{writer: writer, opts: opts, maxAge: age, now: time.Now,
		tenant: make(map[string]int64), pending: make(map[string]*retryEntry), wake: make(chan struct{}, 1)}, nil
}

func retryPublicationBytes(pub *Publication) int64 {
	n := int64(unsafe.Sizeof(retryEntry{})) + int64(unsafe.Sizeof(retryAttempt{})) +
		int64(unsafe.Sizeof([1]context.Context{})) + int64(len(pub.Tenant))
	for _, m := range pub.Messages {
		n += int64(unsafe.Sizeof(m)) + int64(len(m.Subject)) + int64(len(m.Key)) + int64(len(m.Value)) + int64(len(m.DedupID))
		if m.Headers != nil {
			// Include a fixed map allowance and key/value string descriptors.
			n += 64
			for k, v := range m.Headers {
				n += 64 + int64(len(k)) + int64(len(v))
			}
		}
	}
	return n
}

func copyRetryPublication(pub *Publication) Publication {
	out := Publication{Tenant: strings.Clone(pub.Tenant), Delivered: pub.Delivered, Dropped: pub.Dropped,
		Messages: make([]messaging.Message, len(pub.Messages))}
	for i, m := range pub.Messages {
		m.Subject = strings.Clone(m.Subject)
		m.Key = bytes.Clone(m.Key)
		m.Value = bytes.Clone(m.Value)
		m.DedupID = strings.Clone(m.DedupID)
		if m.Headers != nil {
			h := make(map[string]string, len(m.Headers))
			for k, v := range m.Headers {
				h[strings.Clone(k)] = strings.Clone(v)
			}
			m.Headers = h
		}
		out.Messages[i] = m
	}
	return out
}

// Enqueue admits a whole built Publication, or refuses it and counts one overflow.
// Invalid input and submissions after closure are errors, not overflow. An accepted
// Publication must have a stable dedup id on EVERY piece because a failed attempt
// may already have stored an arbitrary subset. The caller must not mutate input
// concurrently with Enqueue; afterwards the retained message storage is independent.
func (b *RetryBuffer) Enqueue(pub *Publication) error {
	if pub == nil || pub.Tenant == "" || len(pub.Messages) == 0 || pub.Delivered == nil {
		return errors.New("adapter: retry buffer needs a built publication, tenant and delivery callback")
	}
	for _, m := range pub.Messages {
		if m.DedupID == "" {
			return errors.New("adapter: retry buffer needs a dedup id on every message")
		}
	}
	cost := retryPublicationBytes(pub)
	b.mu.Lock()
	var losses []retryLoss
	defer func() {
		b.mu.Unlock()
		b.notifyLosses(losses)
	}()
	if b.closed {
		return ErrRetryBufferClosed
	}
	now := b.now()
	losses = b.expireLocked(now)
	var refusal error
	if cost > b.opts.MaxBytes-b.stats.BacklogBytes {
		refusal = ErrRetryBufferTotalFull
	} else if cost > b.opts.TenantBytes-b.tenant[pub.Tenant] {
		refusal = ErrRetryBufferTenantFull
	}
	if refusal != nil {
		b.stats.Overflow++
		losses = append(losses, retryLoss{pub.Dropped, "overflow", refusal})
		return refusal
	}
	e := &retryEntry{pub: copyRetryPublication(pub), bytes: cost, added: now, next: now, active: true}
	b.entries = append(b.entries, e)
	if b.tenant[e.pub.Tenant] == 0 {
		b.order = append(b.order, e.pub.Tenant)
	}
	b.tenant[e.pub.Tenant] += cost
	b.stats.BacklogBytes += cost
	b.signal()
	return nil
}

func (b *RetryBuffer) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// removeLocked frees quota exactly once, including for callbacks arriving after
// expiry. Clearing the slice tail releases payloads as soon as they retire.
func (b *RetryBuffer) removeLocked(e *retryEntry) {
	for i, it := range b.entries {
		if it == e {
			copy(b.entries[i:], b.entries[i+1:])
			b.entries[len(b.entries)-1] = nil
			b.entries = b.entries[:len(b.entries)-1]
			break
		}
	}
	e.active = false
	b.stats.BacklogBytes -= e.bytes
	b.tenant[e.pub.Tenant] -= e.bytes
	if b.tenant[e.pub.Tenant] == 0 {
		delete(b.tenant, e.pub.Tenant)
		for i, tenant := range b.order {
			if tenant == e.pub.Tenant {
				copy(b.order[i:], b.order[i+1:])
				b.order[len(b.order)-1] = ""
				b.order = b.order[:len(b.order)-1]
				break
			}
		}
	}
	if b.pending[e.pub.Tenant] == e {
		delete(b.pending, e.pub.Tenant)
	}
	if e.cancel != nil {
		e.cancel()
	}
}

func (b *RetryBuffer) expireLocked(now time.Time) []retryLoss {
	var losses []retryLoss
	for i := 0; i < len(b.entries); {
		e := b.entries[i]
		if now.Sub(e.added) >= b.maxAge {
			b.removeLocked(e)
			b.stats.Expired++
			losses = append(losses, retryLoss{e.pub.Dropped, "expired", context.DeadlineExceeded})
		} else {
			i++
		}
	}
	return losses
}

// Snapshot also discards expired work, so age and backlog remain meaningful even
// before Run starts. Loss/delivery counters are cumulative for this buffer's life.
func (b *RetryBuffer) Snapshot() RetryBufferSnapshot {
	b.mu.Lock()
	now := b.now()
	losses := b.expireLocked(now)
	defer func() {
		b.mu.Unlock()
		b.notifyLosses(losses)
	}()
	out := b.stats
	for _, e := range b.entries {
		if age := now.Sub(e.added); age > out.OldestAge {
			out.OldestAge = age
		}
	}
	return out
}

// Entries stay in enqueue order; only tenants rotate after an attempt.
func (b *RetryBuffer) readyLocked(now time.Time) *retryEntry {
	for i, tenant := range b.order {
		if b.pending[tenant] != nil {
			continue
		}
		for _, e := range b.entries {
			if e.pub.Tenant == tenant && !e.next.After(now) {
				copy(b.order[i:], b.order[i+1:])
				b.order[len(b.order)-1] = tenant
				return e
			}
		}
	}
	return nil
}

// admit is the writer's single submitter. Each attempt reserves a quarter-lifetime
// turn after earlier outstanding attempts' deadlines, capped by its own expiry.
// Bound the publish as well as the handoff: messaging.AsyncWriter has one serial
// dispatcher, and a multi-message call can hold it after Submit has returned.
// Its ordered writer reads deadlines (not cancellation) after acquiring capacity.
// Giving B the SAME deadline as A could repeatedly time B's handoff out just as A
// releases that dispatcher. Reserving B a later deadline leaves it time to enter.
// Completed/cancelled attempts release their reservations. Retries keep dedup IDs.
func (b *RetryBuffer) admit(ctx context.Context, attempts <-chan retryAttempt) {
	var inFlight []context.Context
	for {
		select {
		case <-ctx.Done():
			return
		case attempt := <-attempts:
			ack := attempt.result
			done := func(err error) {
				ack <- err
				b.signal()
			}
			if err := attempt.ctx.Err(); err != nil {
				done(err)
				continue
			}
			notBefore := time.Now()
			kept := inFlight[:0]
			for _, pending := range inFlight {
				if pending.Err() != nil {
					continue
				}
				kept = append(kept, pending)
				if deadline, _ := pending.Deadline(); deadline.After(notBefore) {
					notBefore = deadline
				}
			}
			clear(inFlight[len(kept):])
			inFlight = kept
			attemptCtx, cancel := context.WithDeadline(attempt.ctx, notBefore.Add(max(time.Nanosecond, b.maxAge/4)))
			inFlight = append(inFlight, attemptCtx)
			b.writer.Submit(attemptCtx, attempt.entry.pub.Messages, func(err error) {
				cancel()
				done(err)
			})
		}
	}
}

// Run retries errors (including refusals) until acknowledged, expired or cancelled.
// The writer must honor AsyncEventWriter's context and exactly-once done contract.
// Delivered runs on this goroutine, outside the buffer lock, and must be quick.
func (b *RetryBuffer) Run(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrRetryBufferClosed
	}
	if b.running {
		b.mu.Unlock()
		return ErrRetryBufferRunning
	}
	b.running = true
	b.mu.Unlock()
	attempts := make(chan retryAttempt)
	var queued []retryAttempt
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		b.admit(ctx, attempts)
	}()
	defer func() {
		b.mu.Lock()
		var losses []retryLoss
		b.closed = true
		for len(b.entries) > 0 {
			e := b.entries[0]
			b.removeLocked(e)
			b.stats.Abandoned++
			losses = append(losses, retryLoss{e.pub.Dropped, "abandoned", ctx.Err()})
		}
		b.entries = nil
		b.mu.Unlock()
		<-workerDone
		b.notifyLosses(losses)
	}()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		now := b.now()
		losses := b.expireLocked(now)
		// Snapshot/Enqueue may retire an entry while its attempt is queued.
		// Drop those references before admitting or retaining any more work.
		kept := queued[:0]
		for _, attempt := range queued {
			if attempt.entry.active {
				kept = append(kept, attempt)
			}
		}
		clear(queued[len(kept):])
		queued = kept
		var delivered []func()
		// Drain completed attempts before selecting another tenant. The callback
		// writes to a private buffered channel, so late acknowledgments never block.
		for i := 0; i < len(b.entries); {
			pending := b.entries[i]
			select {
			case err := <-pending.result:
				pending.cancel()
				pending.cancel, pending.result = nil, nil
				delete(b.pending, pending.pub.Tenant)
				if ctx.Err() == nil {
					if err == nil {
						b.removeLocked(pending)
						b.stats.Delivered++
						delivered = append(delivered, pending.pub.Delivered)
						continue
					}
					pending.next = now.Add(b.opts.RetryInterval)
				}
			default:
			}
			i++
		}
		start := b.readyLocked(now)
		var until time.Time
		for _, e := range b.entries {
			due := e.added.Add(b.maxAge)
			if b.pending[e.pub.Tenant] == nil && e.next.Before(due) {
				due = e.next
			}
			if until.IsZero() || due.Before(until) {
				until = due
			}
		}
		if start != nil {
			attemptCtx, cancel := context.WithDeadline(core.WithTenant(ctx, start.pub.Tenant), start.added.Add(b.maxAge))
			start.cancel = cancel
			b.pending[start.pub.Tenant] = start
			start.result = make(chan error, 1)
			ack := start.result
			b.mu.Unlock()
			b.notifyLosses(losses)
			for _, done := range delivered {
				done()
			}
			if ctx.Err() != nil {
				continue
			}
			queued = append(queued, retryAttempt{attemptCtx, start, ack})
			continue
		}
		b.mu.Unlock()
		b.notifyLosses(losses)
		for _, done := range delivered {
			done()
		}
		var timer *time.Timer
		var tick <-chan time.Time
		if !until.IsZero() {
			timer = time.NewTimer(max(time.Duration(0), until.Sub(now)))
			tick = timer.C
		}
		var admission chan<- retryAttempt
		var next retryAttempt
		if len(queued) > 0 {
			admission, next = attempts, queued[0]
		}
		select {
		case <-ctx.Done():
		case <-b.wake:
		case <-tick:
		case admission <- next:
			queued[0] = retryAttempt{}
			queued = queued[1:]
		}
		if timer != nil {
			timer.Stop()
		}
	}
}
