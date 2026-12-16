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
	pending                              *messaging.LeaderReadKV

	// Serialize idle votes with local deliveries, never with broker or database I/O.
	mu     sync.Mutex
	active int
	epoch  uint64

	// replayCursor rotates the idle poll's replay. Only the poll loop uses it.
	replayCursor uint64
}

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

// Only an idle probe begun after the last local delivery may restore freshness.
// An outstanding delivery can disappear from the broker on eviction, even while
// its handler is still retrying here.
func (c *AgentKillConsumer) poll(ctx context.Context) {
	r, ok := c.Reader.(interface {
		Backlog(context.Context) (uint64, uint64, error)
	})
	if !ok {
		return
	}
	c.mu.Lock()
	epoch := c.epoch
	busy := c.active != 0
	c.mu.Unlock()
	if busy {
		return
	}
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	pending, unacked, err := r.Backlog(probe)
	if err != nil {
		return
	}
	if pending > 0 || unacked > 0 || !c.reconciled(ctx, probe) {
		c.Feed.Invalidate()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch == epoch && c.active == 0 && probe.Err() == nil {
		c.Feed.Beat(c.Feed.Now())
	}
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
	// Invalidate at admission. A poll already in flight cannot vouch for
	// this delivery, even if it returns after the worker finishes.
	c.mu.Lock()
	c.epoch++
	c.active++
	c.Feed.Invalidate()
	c.mu.Unlock()
	if !msg.CanProgress() {
		c.process(ctx, msg)
		return
	}
	// The capacity reader reserved a worker before fetching. Never queue a
	// batch behind a slow application or a malformed message's dead letter.
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.process(ctx, msg)
	}()
}

func (c *AgentKillConsumer) process(ctx context.Context, msg messaging.Message) {
	defer func() {
		c.mu.Lock()
		c.active--
		c.mu.Unlock()
	}()
	defer msg.Release()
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
	recorded, err := c.hold(msgctx, msg, ev)
	if err == nil || errors.Is(err, rdb.ErrTenantPurged) {
		_ = msg.Ack()
	} else if ctx.Err() == nil {
		c.unheld(msgctx, msg, tenant, err, recorded)
	}
}

// unheld judges a kill that failed and could not be held, as every kill was judged before holds:
// left unacknowledged for redelivery, or on its final delivery latched, dead-lettered and settled.
// A kill recorded in the pending bucket is not latched: the record keeps every upgraded replica's
// feed stale until the idle poll applies it, and a latch would outlive that recovery.
func (c *AgentKillConsumer) unheld(msgctx context.Context, msg messaging.Message, tenant string, err error, recorded bool) {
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
	if recorded {
		log.Error().Err(err).Str("tenant", tenant).Msg("Agent kill was not applied by its final delivery; it stays recorded and agent execution and agent-command dispatch stay fenced until a replica applies it")
	} else {
		c.Feed.Latch()
		log.Error().Err(err).Str("tenant", tenant).Msg("Agent kill was not applied by its final delivery; agent execution and agent-command dispatch are fenced in this process until restart; repeat the kill")
	}
	if c.dead != nil {
		payload := msg.Value[:min(len(msg.Value), 4096)]
		if e := c.dead.WriteFor(msgctx, msg, deadletter.Envelope{Reason: deadletter.ReasonUnprocessable,
			Summary: "agent kill not applied by its final delivery; repeat the kill", Detail: err.Error(), OccurredAt: c.Feed.Now(), Payload: payload}); e != nil {
			return
		}
	}
	_ = msg.Ack()
}

// hold renews from admission through the initial attempt and every retry.
// Join the renewer before acknowledging or releasing the reader's slot.
// It reports whether the kill is covered by a record in the pending bucket,
// its own or a newer generation's.
func (c *AgentKillConsumer) hold(ctx context.Context, msg messaging.Message, ev actiongate.KillEvent) (bool, error) {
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
	// Record before the first attempt. The stream can evict the delivery while
	// the attempt runs, and a crash then would leave nothing to replay.
	var revision uint64
	var covered bool
	record := func() {
		if c.pending != nil && !covered {
			revision, covered = c.remember(ev, msg.Value)
		}
	}
	record()
	settle := func(err error) (bool, error) {
		if err == nil || errors.Is(err, rdb.ErrTenantPurged) {
			if revision != 0 {
				c.forget(ev, revision)
			}
			return false, err
		}
		return covered, err
	}
	if !msg.CanProgress() || msg.InProgress() != nil {
		err := c.apply(ctx, ev)
		if err != nil && !errors.Is(err, rdb.ErrTenantPurged) {
			record()
		}
		return settle(err)
	}
	retryCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		beats := time.NewTicker(beat)
		defer beats.Stop()
		for {
			select {
			case <-retryCtx.Done():
				return
			case <-beats.C:
				if err := msg.InProgress(); err != nil {
					log.Error().Err(err).Str("tenant", ev.Tenant).Msg("Lost the hold on an agent kill")
					cancel()
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		<-done
	}()

	for {
		err := c.apply(retryCtx, ev)
		if err == nil || errors.Is(err, rdb.ErrTenantPurged) {
			return settle(err)
		}
		record()
		log.Warn().Err(err).Str("tenant", ev.Tenant).Int("delivery", msg.NumDelivered).
			Msg("Agent kill not applied, retrying while the delivery can be renewed")
		select {
		case <-retryCtx.Done():
			return settle(err)
		case <-time.After(backoff):
			backoff = min(2*backoff, ceiling)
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
