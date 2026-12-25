// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
)

// Limits on computed values waiting to be written, one per reading. Over either the newest is
// dropped and counted: it is missing from storage, while the rules have already seen it.
const (
	maxOutputPerSeries = 5_000
	maxOutputPerTenant = 50_000
)

const (
	outputConcurrency = 64
	outputSendTimeout = 10 * time.Second
	outputBackoffBase = 250 * time.Millisecond
	outputBackoffMax  = 30 * time.Second
)

// windowedOutput writes the values the Stage computed to resolved-events.
//
// A value is written only after a checkpoint that holds it has been committed, and leaves the
// snapshot only once the broker has it. So a crash writes the same bytes again and never a value
// that a replay would compute differently. The writes run on a goroutine of their own: one that
// fails is retried for as long as the term lasts and holds back neither the loop nor a checkpoint.
//
// Everything but the goroutine belongs to the loop.
type windowedOutput struct {
	writer  messaging.MessageWriter
	dropped func(n int)

	items    []*outputItem
	byTenant map[string]int
	bySeries map[outputSeries]int
	written  atomic.Bool // something was stored since the last sweep

	term   context.Context    // of the last committed call
	ctx    context.Context    // of the writes, under term
	cancel context.CancelFunc // of ctx; nil while stopped
	wg     sync.WaitGroup
	mu     sync.Mutex
	queue  []*outputItem // committed and not yet taken by the goroutine
	active bool
}

type outputSeries struct{ rule, device string }

type outputItem struct {
	runtime.WindowedOutput
	durable bool        // loop only: a committed snapshot holds it
	queued  bool        // loop only: handed to the goroutine since the last stop
	stored  atomic.Bool // set by the goroutine once the broker has it
}

func newWindowedOutput(writer messaging.MessageWriter, dropped func(n int)) *windowedOutput {
	return &windowedOutput{writer: writer, dropped: dropped, byTenant: map[string]int{}, bySeries: map[outputSeries]int{}}
}

func (o *windowedOutput) add(out runtime.WindowedOutput) {
	series := outputSeries{out.Rule, out.Device}
	if o.byTenant[out.Tenant] >= maxOutputPerTenant || o.bySeries[series] >= maxOutputPerSeries {
		o.sweep() // some may have been stored since the last checkpoint
		if o.byTenant[out.Tenant] >= maxOutputPerTenant || o.bySeries[series] >= maxOutputPerSeries {
			o.dropped(1)
			return
		}
	}
	o.items = append(o.items, &outputItem{WindowedOutput: out})
	o.byTenant[out.Tenant]++
	o.bySeries[series]++
}

// sweep forgets what has been stored. With nothing stored since the last one it costs nothing, so
// a full output does not make each further value walk the whole list.
func (o *windowedOutput) sweep() {
	if o.written.Swap(false) {
		o.remove(func(it *outputItem) bool { return it.stored.Load() })
	}
}

func (o *windowedOutput) remove(match func(*outputItem) bool) int {
	kept := o.items[:0]
	for _, it := range o.items {
		if !match(it) {
			kept = append(kept, it)
			continue
		}
		series := outputSeries{it.Rule, it.Device}
		if o.byTenant[it.Tenant]--; o.byTenant[it.Tenant] == 0 {
			delete(o.byTenant, it.Tenant)
		}
		if o.bySeries[series]--; o.bySeries[series] == 0 {
			delete(o.bySeries, series)
		}
	}
	n := len(o.items) - len(kept)
	clear(o.items[len(kept):])
	o.items = kept
	return n
}

func (o *windowedOutput) len() int {
	if o == nil {
		return 0
	}
	return len(o.items)
}

// pending is what a snapshot must hold.
func (o *windowedOutput) pending() []runtime.WindowedOutput {
	if o == nil {
		return nil
	}
	o.sweep()
	out := make([]runtime.WindowedOutput, len(o.items))
	for i, it := range o.items {
		out[i] = it.WindowedOutput
	}
	return out
}

// committed starts writing everything held. The caller has just committed a snapshot taken with
// nothing added since, or has nothing to commit.
func (o *windowedOutput) committed(term context.Context) {
	if o == nil || len(o.items) == 0 {
		return
	}
	for _, it := range o.items {
		it.durable = true
	}
	o.term = term
	o.start()
}

func (o *windowedOutput) start() {
	if o.writer == nil || o.term == nil || o.term.Err() != nil {
		return
	}
	if o.cancel == nil {
		o.ctx, o.cancel = context.WithCancel(o.term)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, it := range o.items {
		if it.durable && !it.queued {
			it.queued = true
			o.queue = append(o.queue, it)
		}
	}
	if len(o.queue) > 0 && !o.active {
		o.active = true
		ctx := o.ctx
		o.wg.Go(func() { o.write(ctx) })
	}
}

// stop ends the writes and waits for the ones in flight. What was not stored stays held.
func (o *windowedOutput) stop() {
	if o == nil || o.cancel == nil {
		return
	}
	o.cancel()
	o.wg.Wait()
	o.cancel, o.queue = nil, nil
	for _, it := range o.items {
		it.queued = false
	}
}

// removeMatching drops what matching entries computed. Nothing of theirs is written after it
// returns.
func (o *windowedOutput) removeMatching(match func(rule string) bool) int {
	hit := func(it *outputItem) bool { return match(it.Rule) }
	if o == nil || !slices.ContainsFunc(o.items, hit) {
		return 0
	}
	o.stop()
	n := o.remove(hit)
	o.start()
	return n
}

// write sends the queue until it is empty.
func (o *windowedOutput) write(ctx context.Context) {
	backoff := time.Duration(0)
	for {
		o.mu.Lock()
		n := min(len(o.queue), outputConcurrency)
		if n == 0 || ctx.Err() != nil {
			o.active = false
			o.mu.Unlock()
			return
		}
		batch := append([]*outputItem(nil), o.queue[:n]...)
		o.queue = o.queue[n:]
		o.mu.Unlock()

		var wg sync.WaitGroup
		errs := make([]error, n)
		for i, it := range batch {
			wg.Go(func() {
				sctx, cancel := context.WithTimeout(core.WithTenant(ctx, it.Tenant), outputSendTimeout)
				defer cancel()
				errs[i] = o.writer.WriteMessages(sctx, messaging.Message{Value: it.Payload, DedupID: it.DedupID})
			})
		}
		wg.Wait()
		var failed []*outputItem
		var lastErr error
		for i, err := range errs {
			if err == nil {
				batch[i].stored.Store(true)
				o.written.Store(true) // after the item's own mark, which the sweep it causes reads
				continue
			}
			failed, lastErr = append(failed, batch[i]), err
		}
		if len(failed) == 0 {
			backoff = 0
			continue
		}
		o.mu.Lock()
		o.queue = append(o.queue, failed...)
		o.mu.Unlock()
		if len(failed) < n {
			continue // the stream takes writes: go on, and come back to these
		}
		if ctx.Err() == nil && backoff == 0 {
			log.Warn().Err(lastErr).Msg("Values of calculated metrics with a time function could not be stored; retrying. " +
				"If this follows an upgrade, run it again with the instance infrastructure included.")
		}
		backoff = min(max(2*backoff, outputBackoffBase), outputBackoffMax)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
	}
}
