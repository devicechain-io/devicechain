// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/rs/zerolog/log"
)

type KillEventAPI interface {
	ApplyKillEvent(context.Context, actiongate.KillEvent) error
}

type AgentKillConsumer struct {
	Reader messaging.MessageReader
	// BindReader is optional for an already-built reader. Production binds here so
	// an old broker auth callout cannot make this release fail service startup.
	BindReader func() (messaging.MessageReader, error)
	Api        KillEventAPI
	Feed       *model.KillFeed
	dead       *deadletter.Sink
	ms         *core.Microservice
	lifecycle  core.LifecycleManager
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup

	// Tests can shorten these intervals to match a shortened AckWait.
	attemptTimeout                       time.Duration
	holdBeat, holdRetryMin, holdRetryMax time.Duration
	holdOnce                             sync.Once
	holds                                chan struct{}
}

// holdOutcome is how a hold on an unapplied kill ended.
type holdOutcome int

const (
	// holdApplied: the kill applied (or its tenant was purged); acknowledge it.
	holdApplied holdOutcome = iota
	// holdStopped: the consumer is stopping; the kill is left unacknowledged, and the broker
	// redelivers it to another replica once its ack-wait lapses.
	holdStopped
	// holdLost: the broker could not be told the kill is still in progress, so it may already
	// have let it go; the caller judges the delivery as it did before holds existed.
	holdLost
)

func NewAgentKillConsumer(ms *core.Microservice, reader messaging.MessageReader, api KillEventAPI, feed *model.KillFeed, dead *deadletter.Sink) *AgentKillConsumer {
	c := &AgentKillConsumer{Reader: reader, Api: api, Feed: feed, dead: dead, ms: ms}
	c.lifecycle = core.NewLifecycleManager(ms.FunctionalArea+"-agent-kills", c, core.NewNoOpLifecycleCallbacks())
	return c
}

func (c *AgentKillConsumer) Initialize(ctx context.Context) error { return c.lifecycle.Initialize(ctx) }
func (c *AgentKillConsumer) Start(ctx context.Context) error      { return c.lifecycle.Start(ctx) }
func (c *AgentKillConsumer) Stop(ctx context.Context) error       { return c.lifecycle.Stop(ctx) }
func (c *AgentKillConsumer) Terminate(ctx context.Context) error  { return c.lifecycle.Terminate(ctx) }
func (c *AgentKillConsumer) ExecuteInitialize(ctx context.Context) error {
	c.ctx, c.cancel = context.WithCancel(ctx)
	return nil
}
func (c *AgentKillConsumer) ExecuteStart(context.Context) error {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		if !c.bindReader() {
			return
		}
		var poller sync.WaitGroup
		poller.Add(1)
		go func() {
			defer poller.Done()
			c.pollLoop()
		}()
		messaging.RunConsumer(c.ctx, c.Reader, core.NewReadPacer(c.ms, "agent-kills"), func(msg messaging.Message) bool {
			c.handle(c.ctx, msg)
			return true
		})
		// A stopped read loop must never leave the quiet-stream probe running.
		c.cancel()
		poller.Wait()
	}()
	return nil
}

func (c *AgentKillConsumer) bindReader() bool {
	backoff := time.Second
	for c.Reader == nil {
		if c.ctx.Err() != nil {
			return false
		}
		var err error
		if c.BindReader != nil {
			var reader messaging.MessageReader
			reader, err = c.BindReader()
			if err == nil {
				c.Reader = reader
			}
		}
		if err == nil && c.Reader != nil {
			return true
		}
		// No heartbeat before a successful bind and caught-up backlog probe.
		log.Warn().Err(err).Msg("Agent kill subscription unavailable; retrying with execution fenced")
		timer := time.NewTimer(backoff)
		select {
		case <-c.ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
		backoff = min(2*backoff, time.Minute)
	}
	return true
}

func (c *AgentKillConsumer) pollLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		c.poll(c.ctx)
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Backlog is a broker round trip, safe alongside ReadMessage. Only a caught-up
// durable proves an idle stream healthy: an unhandled or failed kill invalidates the beat while
// it is redelivered or held (handle). A kill nobody holds does NOT stop it forever: after the
// final delivery the broker moves the ack floor past it, which is why handle latches the feed
// then (KillFeed.Latch).
func (c *AgentKillConsumer) poll(ctx context.Context) {
	r, ok := c.Reader.(interface {
		Backlog(context.Context) (uint64, uint64, error)
	})
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	pending, unacked, err := r.Backlog(ctx)
	if err != nil {
		return
	}
	if pending > 0 || unacked > 0 {
		c.Feed.Invalidate()
		return
	}
	c.Feed.Beat(c.Feed.Now())
}

func (c *AgentKillConsumer) apply(ctx context.Context, ev actiongate.KillEvent) error {
	timeout := c.attemptTimeout
	if timeout <= 0 {
		timeout = messaging.AckWait / 2
	}
	attempt, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.Api.ApplyKillEvent(attempt, ev)
}

func (c *AgentKillConsumer) handle(ctx context.Context, msg messaging.Message) {
	msgctx, tenant, ok := messaging.TenantContextFromSubject(ctx, msg.Subject)
	ev, err := actiongate.DecodeKillEvent(msg.Value)
	parts := strings.Split(msg.Subject, ".")
	if !ok || len(parts) != 3 || parts[2] != streams.AgentActuationKills || (err == nil && tenant != ev.Tenant) {
		err = fmt.Errorf("kill event subject/tenant mismatch")
	}
	if err != nil {
		log.Warn().Err(err).Str("subject", msg.Subject).Msg("Malformed agent kill event")
		if c.dead != nil {
			payload := msg.Value[:min(len(msg.Value), 4096)]
			if e := c.dead.WriteFor(msgctx, msg, deadletter.Envelope{Reason: deadletter.ReasonUnprocessable,
				Summary: "malformed agent kill", Detail: err.Error(), OccurredAt: c.Feed.Now(), Payload: payload}); e != nil {
				return
			}
		}
		_ = msg.Ack()
		return
	}
	if err := c.apply(msgctx, ev); err != nil {
		if errors.Is(err, rdb.ErrTenantPurged) {
			// Erasure already reclaimed this tenant, so there is no fence to close.
			// Keeping its kill unacked would stop the caught-up beat and fail every
			// other tenant's executions closed.
			log.Info().Err(err).Str("tenant", tenant).Msg("Acknowledging agent kill for a purged tenant")
			_ = msg.Ack()
			return
		}
		// 🔴 HOLD THE KILL, DO NOT LET IT EXHAUST. The durable is shared by every replica of this
		// area, and each replica's feed is fresh only while the durable reads caught up. A kill
		// left to the broker's redelivery is retired after its final delivery whether or not it
		// was applied, and from then on EVERY OTHER replica (and this one, once restarted) reads
		// the durable caught up and dispatches agent commands past a fence the kill never closed.
		// Held unacknowledged, with its ack-wait renewed, the kill keeps the durable's
		// unacknowledged count above zero for every replica, of this build or an older one, and
		// spends no delivery while it is retried here. If this process stops, the broker
		// redelivers it to another replica, which holds it in turn.
		//
		// The hold runs beside the read loop, not in it: the reader fetches kills in batches, and
		// a loop stopped on one held kill would leave the rest of its batch spending deliveries
		// on ack-waits nobody answers. At capacity, use the normal unheld delivery path.
		if msg.CanProgress() {
			select {
			case c.holdSlots() <- struct{}{}:
				c.wg.Add(1)
				go func() {
					defer c.wg.Done()
					defer func() { <-c.holdSlots() }()
					switch c.hold(msgctx, msg, ev, tenant, err) {
					case holdApplied:
						_ = msg.Ack()
					case holdLost:
						c.unheld(msgctx, msg, tenant, err)
					}
				}()
				return
			default:
				log.Warn().Str("tenant", tenant).Msg("Agent kill hold capacity is full")
			}
		}
		c.unheld(msgctx, msg, tenant, err)
		return
	}
	// No Beat here. Freshness means "the durable has nothing pending or unacknowledged" (poll), so a
	// message that applied cleanly must not vouch for another tenant's kill that is still failing.
	_ = msg.Ack()
}

// maxKillHolds bounds the kills one replica holds on goroutines of their own (see handle).
const maxKillHolds = 256

func (c *AgentKillConsumer) holdSlots() chan struct{} {
	c.holdOnce.Do(func() { c.holds = make(chan struct{}, maxKillHolds) })
	return c.holds
}

// unheld judges a kill that failed and could not be held, as every kill was judged before holds:
// left unacknowledged for redelivery, or on its final delivery latched, dead-lettered and settled.
func (c *AgentKillConsumer) unheld(msgctx context.Context, msg messaging.Message, tenant string, err error) {
	if !messaging.FinalDelivery(msg) {
		// Left unacknowledged, it is redelivered; until then the durable has an
		// unacknowledged message, so the poll cannot vouch for the feed.
		log.Warn().Err(err).Str("tenant", tenant).Msg("Agent kill was not applied; leaving it unacknowledged for redelivery")
		return
	}
	// 🔴 THE FINAL DELIVERY. The stream caps deliveries (MaxDeliver) and the broker then moves
	// the ack floor past this kill whether or not it is acknowledged, so "never acknowledge a
	// storage failure" would NOT keep it: the durable would read caught up and the feed fresh,
	// with this tenant's fence never closed. Instead: latch the feed stale for the life of the
	// process (execution and agent-command dispatch stay refused) and dead-letter the kill so
	// an operator repeats it.
	c.Feed.Latch()
	log.Error().Err(err).Str("tenant", tenant).Msg("Agent kill was not applied by its final delivery; agent execution and agent-command dispatch are fenced in this process until restart; repeat the kill")
	if c.dead != nil {
		payload := msg.Value[:min(len(msg.Value), 4096)]
		if e := c.dead.WriteFor(msgctx, msg, deadletter.Envelope{Reason: deadletter.ReasonUnprocessable,
			Summary: "agent kill not applied by its final delivery; repeat the kill", Detail: err.Error(), OccurredAt: c.Feed.Now(), Payload: payload}); e != nil {
			return
		}
	}
	_ = msg.Ack()
}

// hold keeps msg, a kill whose application failed with first, unacknowledged and alive at the
// broker while it retries the application. It renews the ack-wait at once and then every holdBeat
// (a third of AckWait), and retries with a backoff from holdRetryMin up to holdRetryMax. It returns
// when the kill applies, when ctx ends, or when the broker cannot be told the kill is in progress.
func (c *AgentKillConsumer) hold(ctx context.Context, msg messaging.Message, ev actiongate.KillEvent, tenant string, first error) holdOutcome {
	beat, backoff, ceiling := c.holdBeat, c.holdRetryMin, c.holdRetryMax
	if beat <= 0 {
		beat = messaging.AckWait / 3
	}
	if backoff <= 0 {
		backoff = time.Second
	}
	if ceiling <= 0 {
		ceiling = 30 * time.Second
	}
	// Renew at once: the failed application may have spent most of this delivery's ack-wait.
	if err := msg.InProgress(); err != nil {
		log.Error().Err(err).Str("tenant", tenant).Msg("Could not hold an unapplied agent kill at the broker")
		return holdLost
	}
	log.Error().Err(first).Str("tenant", tenant).Int("delivery", msg.NumDelivered).
		Msg("Agent kill was not applied; holding it unacknowledged and retrying. Agent-command dispatch stays fenced on every replica until it applies")
	// A database lock can outlast an ack-wait. Renew independently until the outcome
	// is known, and join the renewer before the caller can acknowledge the message.
	retryCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		beats := time.NewTicker(beat)
		defer beats.Stop()
		for {
			select {
			case <-stop:
				return
			case <-beats.C:
				if err := msg.InProgress(); err != nil {
					log.Error().Err(err).Str("tenant", tenant).Msg("Lost the hold on an unapplied agent kill")
					cancel()
					return
				}
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	retry := time.NewTimer(backoff)
	defer retry.Stop()
	for {
		select {
		case <-retryCtx.Done():
			if ctx.Err() != nil {
				return holdStopped
			}
			return holdLost
		case <-retry.C:
			err := c.apply(retryCtx, ev)
			if err == nil {
				log.Info().Str("tenant", tenant).Msg("Held agent kill applied")
				return holdApplied
			}
			if errors.Is(err, rdb.ErrTenantPurged) {
				log.Info().Err(err).Str("tenant", tenant).Msg("Acknowledging held agent kill for a purged tenant")
				return holdApplied
			}
			if retryCtx.Err() != nil {
				continue
			}
			log.Warn().Err(err).Str("tenant", tenant).Msg("Held agent kill still not applied; retrying")
			backoff = min(2*backoff, ceiling)
			retry.Reset(backoff)
		}
	}
}

func (c *AgentKillConsumer) ExecuteStop(context.Context) error {
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
	return nil
}
func (c *AgentKillConsumer) ExecuteTerminate(context.Context) error { return nil }
