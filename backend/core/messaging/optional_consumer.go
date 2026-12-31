// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/writerbatch"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

const (
	// optionalInFlight is how many batches of messages an optional consumer may hold.
	optionalInFlight = 4
	// optionalLinger is how long a batch that is not full waits for more.
	optionalLinger = 10 * time.Millisecond
)

// Tests shorten these.
var (
	// optionalRetry is how long RunOptionalConsumer waits before it looks for its stream again.
	optionalRetry = time.Minute
	// optionalHold is how often the messages a handler gave back are handed to it again.
	optionalHold = time.Second
	// optionalRenew is how often the broker is told that every fetched message is in progress.
	optionalRenew = AckWait / 4
)

// RunOptionalConsumer consumes a stream that exists only while a setting is on (streams.Stream.Switch).
// It waits for the stream, opens its durable reader, and calls handle with up to writerbatch.MaxSize
// messages at a time, from one goroutine, until ctx ends.
//
// The pods that read such a stream do not restart when the setting is turned on, so the stream has to
// be looked for while they run. A missing stream is waited for quietly. Any other failure is logged
// once and tried again: a short broker fault must not stop the consumer until the next restart, and
// the failure of an optional stream must not end the process.
//
// handle settles each message, or releases it unacked for a later delivery, or returns it. A returned
// message is held, and handle gets it again a second later. The broker is told that every fetched
// message is in progress for as long as it waits or is being handled, so neither uses up a delivery.
// While every message the consumer may hold is waiting it fetches no more.
func (nmgr *NatsManager) RunOptionalConsumer(ctx context.Context, suffix string, handle func([]Message) []Message) {
	reader := nmgr.awaitOptionalReader(ctx, suffix)
	if reader == nil {
		return
	}
	q := &heldQueue{arrived: make(chan struct{}, 1)}
	var reading sync.WaitGroup
	defer reading.Wait()
	reading.Go(func() {
		for ctx.Err() == nil {
			// A pacer without a service reports an exhausted retry budget by ending the loop only.
			RunConsumer(ctx, reader, core.NewReadPacer(nil, suffix), q.put)
			waitOptional(ctx)
		}
	})
	reading.Go(func() { q.renew(ctx) })
	q.run(ctx, handle)
}

// heldQueue is every message an optional consumer has fetched and not finished with. The reader's
// capacity bounds it.
type heldQueue struct {
	mu      sync.Mutex
	fresh   []Message // not handled yet
	working []Message // in the handler now
	held    []Message // given back by the handler
	arrived chan struct{}
}

// put takes a message from the reader at once, so none waits where renew does not see it.
func (q *heldQueue) put(msg Message) bool {
	q.mu.Lock()
	q.fresh = append(q.fresh, msg)
	q.mu.Unlock()
	q.signal()
	return true
}

func (q *heldQueue) signal() {
	select {
	case q.arrived <- struct{}{}:
	default:
	}
}

func (q *heldQueue) count(list *[]Message) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(*list)
}

// take moves up to one batch from the front of list to working and returns it.
func (q *heldQueue) take(list *[]Message, limit int) []Message {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := min(limit, len(*list), writerbatch.MaxSize)
	q.working = slices.Clone((*list)[:n])
	*list = slices.Delete(*list, 0, n)
	return q.working
}

// renew tells the broker that everything in the queue is in progress. It does not depend on the
// handler, which may take longer over a batch than the acknowledgement window.
func (q *heldQueue) renew(ctx context.Context) {
	tick := time.NewTicker(optionalRenew)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		q.mu.Lock()
		all := slices.Concat(q.fresh, q.working, q.held)
		q.mu.Unlock()
		for _, msg := range all {
			// One of the current batch may be settled already, which is not a fault.
			if err := msg.InProgress(); err != nil && !errors.Is(err, nats.ErrMsgAlreadyAckd) {
				log.Warn().Err(err).Msg("Could not extend a message's acknowledgement window")
			}
		}
	}
}

// run hands over the messages that arrive and, every optionalHold, those given back.
func (q *heldQueue) run(ctx context.Context, handle func([]Message) []Message) {
	work := func(list *[]Message, limit int) int {
		batch := q.take(list, limit)
		if len(batch) == 0 {
			return 0
		}
		back := handle(batch)
		q.mu.Lock()
		q.held, q.working = append(q.held, back...), nil
		q.mu.Unlock()
		return len(batch)
	}
	again := time.NewTicker(optionalHold)
	defer again.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.arrived:
			if q.count(&q.fresh) < writerbatch.MaxSize { // wait a little for more
				select {
				case <-ctx.Done():
					return
				case <-time.After(optionalLinger):
				}
			}
			// One batch, so that a steady stream does not keep the held ones from their turn.
			if work(&q.fresh, writerbatch.MaxSize); q.count(&q.fresh) > 0 {
				q.signal()
			}
		case <-again.C:
			for waiting := q.count(&q.held); waiting > 0 && ctx.Err() == nil; {
				waiting -= work(&q.held, waiting)
			}
		}
	}
}

// awaitOptionalReader opens the reader once the stream exists. It is nil only when ctx ended.
// NewReader would create a missing stream, which is the setting's decision and not the reader's, so
// the stream is looked for first.
func (nmgr *NatsManager) awaitOptionalReader(ctx context.Context, suffix string) MessageReader {
	logged := false
	for ctx.Err() == nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := nmgr.StreamFirstSequence(probe, suffix)
		cancel()
		if err == nil {
			var reader MessageReader
			if reader, err = nmgr.NewReader(suffix, ReaderWithCapacity(optionalInFlight*writerbatch.MaxSize)); err == nil {
				log.Info().Str("stream", suffix).Msg("Reading optional stream")
				return reader
			}
		}
		if !errors.Is(err, nats.ErrStreamNotFound) && ctx.Err() == nil && !logged {
			logged = true
			log.Warn().Err(err).Str("stream", suffix).Msg("Cannot open optional stream; trying again")
		}
		waitOptional(ctx)
	}
	return nil
}

func waitOptional(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(optionalRetry):
	}
}
