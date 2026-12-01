// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package adapter

import (
	"bytes"
	"context"
	"errors"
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
}

// RetryBuffer owns built telemetry Publications for one lease/session. Enqueue
// copies their message storage, never rebuilds them, and returns without waiting
// for the writer. Callers must not also publish or count an accepted Publication.
// Presence transitions belong outside this age-capped path.
//
// Run is the single submitter and must run off the protocol receive goroutine.
// It retains each entry through Submit until its ack, rotating failed entries to
// let other tenants progress. Cancellation closes the buffer permanently and
// abandons/counts all remaining entries, including those in flight. The caller
// still owns the writer and its lease-release/Settle barrier.
//
// Quotas account for retained tenant/subject/key/value/dedup/header bytes, entry
// and message structs, and a header-map allowance. Allocator overhead and memory
// captured by the caller's Delivered closure are outside this accounting. Empty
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
	stats   RetryBufferSnapshot
	running bool
	closed  bool
	wake    chan struct{}
}

// NewRetryBuffer derives its maximum lifetime from the ACTUAL inbound stream
// definition. Half the duplicate window leaves margin for a publish in flight;
// every attempt also has the entry's original expiry as its context deadline.
// There is deliberately no caller override that could outlive stream dedup.
func NewRetryBuffer(writer AsyncEventWriter, opts RetryBufferOptions) (*RetryBuffer, error) {
	age := time.Duration(streams.DuplicateWindowSecondsFor(streams.InboundEvents)) * time.Second / 2
	if writer == nil || opts.MaxBytes <= 0 || opts.TenantBytes <= 0 || opts.TenantBytes > opts.MaxBytes ||
		opts.RetryInterval <= 0 || age <= 0 || opts.RetryInterval >= age {
		return nil, errors.New("adapter: invalid retry buffer writer, quotas or retry interval")
	}
	return &RetryBuffer{writer: writer, opts: opts, maxAge: age, now: time.Now,
		tenant: make(map[string]int64), wake: make(chan struct{}, 1)}, nil
}

func retryPublicationBytes(pub *Publication) int64 {
	n := int64(unsafe.Sizeof(retryEntry{})) + int64(len(pub.Tenant))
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
	out := Publication{Tenant: strings.Clone(pub.Tenant), Delivered: pub.Delivered,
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
	defer b.mu.Unlock()
	if b.closed {
		return ErrRetryBufferClosed
	}
	now := b.now()
	b.expireLocked(now)
	if cost > b.opts.MaxBytes-b.stats.BacklogBytes || cost > b.opts.TenantBytes-b.tenant[pub.Tenant] {
		b.stats.Overflow++
		return ErrRetryBufferFull
	}
	e := &retryEntry{pub: copyRetryPublication(pub), bytes: cost, added: now, next: now, active: true}
	b.entries = append(b.entries, e)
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
	}
	if e.cancel != nil {
		e.cancel()
	}
}

func (b *RetryBuffer) expireLocked(now time.Time) {
	for i := 0; i < len(b.entries); {
		e := b.entries[i]
		if now.Sub(e.added) >= b.maxAge {
			b.removeLocked(e)
			b.stats.Expired++
		} else {
			i++
		}
	}
}

// Snapshot also discards expired work, so age and backlog remain meaningful even
// before Run starts. Loss/delivery counters are cumulative for this buffer's life.
func (b *RetryBuffer) Snapshot() RetryBufferSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.expireLocked(now)
	out := b.stats
	for _, e := range b.entries {
		if age := now.Sub(e.added); age > out.OldestAge {
			out.OldestAge = age
		}
	}
	return out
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
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.closed = true
		for len(b.entries) > 0 {
			b.removeLocked(b.entries[0])
			b.stats.Abandoned++
		}
		b.entries = nil
	}()

	var pending *retryEntry
	var result chan error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		now := b.now()
		b.expireLocked(now)
		if pending != nil && !pending.active {
			pending, result = nil, nil
		}
		var start *retryEntry
		var until time.Time
		for i, e := range b.entries {
			if pending == nil && !e.next.After(now) {
				start = e
				// Move the attempted entry behind other ready work, whether it
				// succeeds or fails. No entry is retired here.
				copy(b.entries[i:], b.entries[i+1:])
				b.entries[len(b.entries)-1] = e
				break
			}
			due := e.added.Add(b.maxAge)
			if pending == nil && e.next.Before(due) {
				due = e.next
			}
			if until.IsZero() || due.Before(until) {
				until = due
			}
		}
		if start != nil {
			attemptCtx, cancel := context.WithDeadline(core.WithTenant(ctx, start.pub.Tenant), start.added.Add(b.maxAge))
			start.cancel = cancel
			pending = start
			result = make(chan error, 1)
			ack := result
			b.mu.Unlock()
			b.writer.Submit(attemptCtx, start.pub.Messages, func(err error) { ack <- err })
			continue
		}
		b.mu.Unlock()
		var timer *time.Timer
		var tick <-chan time.Time
		if !until.IsZero() {
			timer = time.NewTimer(max(time.Duration(0), until.Sub(now)))
			tick = timer.C
		}
		select {
		case <-ctx.Done():
		case <-b.wake:
		case <-tick:
		case err := <-result:
			b.mu.Lock()
			b.expireLocked(b.now())
			var delivered func()
			if ctx.Err() == nil && pending.active {
				if err == nil {
					b.removeLocked(pending)
					b.stats.Delivered++
					delivered = pending.pub.Delivered
				} else {
					pending.cancel()
					pending.next = b.now().Add(b.opts.RetryInterval)
				}
			}
			pending, result = nil, nil
			b.mu.Unlock()
			if delivered != nil {
				delivered()
			}
		}
		if timer != nil {
			timer.Stop()
		}
	}
}
