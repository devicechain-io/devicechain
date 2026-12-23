// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package deadletters

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// 🔴 THERE IS DELIBERATELY NO IN-PROCESS RETRY OF AN ORDINARY FAILURE HERE, and an earlier
// version of this file had one. It does not work at this seam, because the reader FETCHES IN
// BATCHES whose AckWait timers all start at the fetch: a per-message budget multiplies by the
// batch size, and the buffered copies would carry a stale NumDelivered, so the final-attempt
// decision, which declares a loss, would rest on a count that no longer matches the broker's.
//
// The delivery attempts are the retry for an ordinary failure: five of them, AckWait apart,
// about five minutes. A database OUTAGE is different and is held (core/storehold): the letter
// stays unacked and beaten, outside its delivery budget, until the store answers again.
// dead_letters_unstored_total and its alert report what is left, a letter that failed on its
// last delivery for a reason that is not an outage.

// Consumer drains the platform's dead-letter stream into the store.
//
// 🔑 IT IS THE ONE CONSUMER THAT MUST NOT DEAD-LETTER ITS OWN FAILURES. Everywhere else
// giving up at the redelivery cap is safe BECAUSE the giving-up is recorded; this is where
// that recording happens, so a give-up here is the failure with nothing behind it.
//
// 🔴 A STORE OUTAGE IS HELD, NOT SPENT. Every reader gets messaging.MaxDeliver (5), pinned in
// consumerConfig, so declining to ack buys five delivery attempts and no more. The hold keeps
// the letter's ack window open while the database refuses writes, so an outage does not use
// them up. What remains below is for failures that are not an outage.
//
// What is available is spending those five attempts well, and saying so when they run out:
//
//   - A store failure below the cap leaves the message unacked, which buys the next
//     delivery attempt. Five of them, AckWait apart, is about five minutes — enough for
//     an ordinary blip and not enough for an outage, which is the honest shape of it.
//   - A message on its FINAL attempt that still cannot be stored is a LOSS. It is counted
//     and logged as one rather than left to look like a retry, because after this no
//     redelivery follows and nothing else will ever record that failure.
type Consumer struct {
	Microservice *core.Microservice
	reader       messaging.MessageReader
	store        *Store

	// Metrics is EMBEDDED BY VALUE, and built ONCE in the initialize phase rather than
	// here. The consumer itself is constructed inside the NATS manager's oncreate
	// callback, which is connection-scoped and is entered again by any start
	// retried after a failed one; a collector belongs to the PROCESS, and MustRegister
	// panics on the second registration.
	//
	// By value rather than by pointer because this struct is also assembled by literal in
	// tests that never run the constructor: a zero value gives them the all-nil
	// instruments the readers already tolerate, where a nil pointer would be dereferenced.
	Metrics

	// readPacer spaces out retries after a failing read and ends the loop once the
	// failures stop looking transient. Built on first use by pacer(), because this
	// struct is also assembled by literal in tests that never run the constructor.
	readPacer *core.ReadPacer

	procCtx    context.Context
	procCancel context.CancelFunc
	wg         sync.WaitGroup

	// Hold keeps a letter unacked, outside its delivery budget, while the database cannot
	// take writes. Nil holds nothing and stores as before (tests assembled by literal).
	Hold *storehold.Holder

	// record is the store write; a test replaces it. Nil means store.Record.
	record func(ctx context.Context, tenant string, streamSeq uint64, appendTime time.Time, e deadletter.Envelope) error

	lifecycle core.LifecycleManager
}

// Metrics is every Prometheus instrument the dead-letter consumer exports.
//
// It is a type of its own so it can be built in a DIFFERENT PHASE from the consumer
// that reads it. See NewMetrics.
type Metrics struct {
	stored     prometheus.Counter
	unstorable prometheus.Counter
	// unstored counts letters that reached their final delivery attempt and still could
	// not be written. It is the only outcome here where a failure the platform recorded
	// once is then lost, so it is counted apart from every other error on this path.
	unstored prometheus.Counter
}

// NewMetrics builds the dead-letter consumer's instruments.
//
// 🔴 CALL IT FROM THE INITIALIZE PHASE, WHICH RUNS ONCE. The consumer is built inside
// the NATS manager's oncreate callback — it has to be, because it holds a reader bound
// to the connection — and that callback runs on EVERY start. A Prometheus collector
// built there belongs to the wrong lifetime: it is registered again whenever that
// callback is entered again — which any start retried after a failed one does — and
// MustRegister panics on the duplicate.
func NewMetrics(ms *core.Microservice) Metrics {
	return Metrics{
		stored: ms.NewCounter("dead_letters_stored_total",
			"Dead letters written to the queryable store, so a failure a consumer gave up on "+
				"outlives the stream's own seven-day window (ADR-024)."),
		unstorable: ms.NewCounter("dead_letters_unstorable_total",
			"Dead-letter messages this consumer could not make sense of — no parseable tenant, "+
				"or a body that is not an envelope. They are ACKED and counted rather than "+
				"retried, because no redelivery makes a malformed message parse."),
		unstored: ms.NewCounter("dead_letters_unstored_total",
			"Dead letters that exhausted every delivery attempt without being stored — the "+
				"store was unreachable for longer than the retries last. The failure they "+
				"described is now recorded nowhere, which is the one thing this consumer "+
				"exists to prevent."),
	}
}

// NewConsumer builds the consumer over the dead-letter reader.
//
// metrics is built once in the initialize phase (see NewMetrics) and shared by every
// consumer this service constructs, because that callback is connection-scoped and the
// instruments are not.
func NewConsumer(ms *core.Microservice, reader messaging.MessageReader, store *Store,
	callbacks core.LifecycleCallbacks, metrics Metrics) *Consumer {
	c := &Consumer{
		Microservice: ms,
		reader:       reader,
		store:        store,
		Metrics:      metrics,
	}
	c.lifecycle = core.NewLifecycleManager(
		fmt.Sprintf("%s-%s", ms.FunctionalArea, "dead-letter-consumer"), c, callbacks)
	return c
}

func (c *Consumer) Initialize(ctx context.Context) error { return c.lifecycle.Initialize(ctx) }
func (c *Consumer) ExecuteInitialize(ctx context.Context) error {
	c.procCtx, c.procCancel = context.WithCancel(context.Background())
	return nil
}
func (c *Consumer) Start(ctx context.Context) error { return c.lifecycle.Start(ctx) }
func (c *Consumer) ExecuteStart(context.Context) error {
	c.wg.Add(1)
	go c.loop()
	return nil
}
func (c *Consumer) Stop(ctx context.Context) error { return c.lifecycle.Stop(ctx) }
func (c *Consumer) ExecuteStop(context.Context) error {
	if c.procCancel != nil {
		c.procCancel()
	}
	c.wg.Wait()
	return nil
}
func (c *Consumer) Terminate(ctx context.Context) error    { return c.lifecycle.Terminate(ctx) }
func (c *Consumer) ExecuteTerminate(context.Context) error { return nil }

// loop reads dead letters until shutdown, the stream ends, or the read errors stop
// clearing.
//
// 🔴 ENDING IS THE POINT, NOT A CONCESSION, and this consumer is the reason it is worth
// saying twice. It is the one that records everything ELSE's give-ups, so a copy of it
// spinning silently on an error it will never clear is the single failure with nothing
// behind it: letters age off the stream unstored while the pod reports ready and nothing
// counts the loss. messaging.RunConsumer ends the loop once the pacer's budget is spent,
// by which time the process has already been reported unfit.
func (c *Consumer) loop() {
	defer c.wg.Done()
	messaging.RunConsumer(c.procCtx, c.reader, c.pacer(), func(msg messaging.Message) bool {
		c.handle(msg)
		return true
	})
}

// pacer returns the read loop's error pacer, building it on first use. It is touched only
// by the single read goroutine, which is the pacer's own contract.
func (c *Consumer) pacer() *core.ReadPacer {
	if c.readPacer == nil {
		c.readPacer = core.NewReadPacer(c.Microservice, "dead letters")
	}
	return c.readPacer
}

// handle stores one letter.
//
// Two dispositions, and the asymmetry is the design:
//
//   - A message that cannot be MADE SENSE OF is acked and counted. No redelivery makes a
//     body parse or gives a subject a tenant it never had, so retrying it only holds the
//     stream's consumer behind something that will never move.
//   - A message that could not be STORED is left unacked. That is a database saying no,
//     and the whole value of this consumer is that it does not give up on the record of
//     something else giving up.
func (c *Consumer) handle(msg messaging.Message) {
	tenant, ok := messaging.ParseTenantFromSubject(msg.Subject)
	if !ok {
		log.Warn().Str("subject", msg.Subject).
			Msg("Dropping a dead letter with no parseable tenant in its subject.")
		c.unstorable.Inc()
		c.ack(msg)
		return
	}
	e, err := deadletter.Unmarshal(msg.Value)
	if err != nil {
		log.Warn().Err(err).Str("subject", msg.Subject).
			Msg("Dropping a dead letter whose body is not an envelope.")
		c.unstorable.Inc()
		c.ack(msg)
		return
	}
	record := c.store.Record
	if c.record != nil {
		record = c.record
	}
	if err := c.Hold.RunCtx(c.procCtx, c.procCtx, []messaging.Message{msg}, func(ctx context.Context) error {
		return record(ctx, tenant, msg.StreamSeq, msg.AppendTime, e)
	}); err != nil {
		switch messaging.Dispose(msg, err) {
		case messaging.TenantErased:
			// Unreachable today: the dead-letter table is fence-exempt.
			log.Debug().Err(err).Msg("Dropping message for an erased tenant")
			c.ack(msg)
			return
		case messaging.Exhausted:
			// 🔴 NO REDELIVERY FOLLOWS. This is the loss, and it is said plainly rather
			// than logged as something that will be retried. Acked so the message is not
			// left dangling on a consumer that will never look at it again.
			log.Error().Err(err).Str("tenant", tenant).Str("kind", string(e.Kind)).
				Int("attempts", msg.NumDelivered).
				Msg("LOST a dead letter: every delivery attempt failed to store it, and the " +
					"failure it recorded is now recorded nowhere.")
			c.unstored.Inc()
			c.ack(msg)
			return
		}
		// Below the cap: leave it UNACKED so AckWait paces the next attempt.
		log.Warn().Err(err).Str("tenant", tenant).Str("kind", string(e.Kind)).
			Int("attempts", msg.NumDelivered).
			Msg("Could not store a dead letter; leaving it unacked for another delivery attempt.")
		return
	}
	c.stored.Inc()
	c.ack(msg)
}

func (c *Consumer) ack(msg messaging.Message) {
	if err := msg.Ack(); err != nil {
		log.Warn().Err(err).Msg("Failed to ack a dead letter; a redelivery re-stores it idempotently.")
	}
}
