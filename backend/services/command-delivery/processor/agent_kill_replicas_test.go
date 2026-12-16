// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// switchedKills applies kills through the real model, or fails every one while failing is set,
// as a tenant whose kill cannot be applied on any replica does (a lock timeout, a database outage).
type switchedKills struct {
	api     *model.Api
	failing atomic.Bool
	calls   atomic.Int64
}

func (k *switchedKills) ApplyKillEvent(ctx context.Context, ev actiongate.KillEvent) error {
	k.calls.Add(1)
	if k.failing.Load() {
		return errors.New("kill cannot be applied")
	}
	return k.api.ApplyKillEvent(ctx, ev)
}

func startKillBroker(t *testing.T) (string, uint32) {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t)})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second))
	t.Cleanup(srv.Shutdown)
	u, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	return u.Hostname(), uint32(port)
}

const (
	killReplicaAckWait = 300 * time.Millisecond
	// killReplicaFeedTTL is short so a feed that stops being beaten goes stale inside the test.
	killReplicaFeedTTL = time.Second
	// killExhausted is past the moment the broker retires a kill nobody holds: MaxDeliver
	// deliveries an ack-wait apart, plus a poll.
	killExhausted = time.Duration(messaging.MaxDeliver+2)*killReplicaAckWait + 2*time.Second
)

type killReplica struct {
	name     string
	nmgr     *messaging.NatsManager
	feed     *model.KillFeed
	api      *model.Api
	consumer *AgentKillConsumer
}

func killManager(t *testing.T, instance, host string, port uint32) *messaging.NatsManager {
	t.Helper()
	ms := &core.Microservice{InstanceId: instance, FunctionalArea: "command-delivery"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ms.InstanceConfiguration.Infrastructure.Nats = config.NatsConfiguration{Hostname: host, Port: port}
	nmgr := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*messaging.NatsManager) error { return nil })
	nmgr.SetAckWaitForTesting(t, killReplicaAckWait)
	require.NoError(t, nmgr.Initialize(context.Background()))
	require.NoError(t, nmgr.Start(context.Background()))
	t.Cleanup(func() { nmgr.Conn().Close() })
	return nmgr
}

func startKillReplica(t *testing.T, name, instance, host string, port uint32, store *rdb.RdbManager, kills KillEventAPI) *killReplica {
	t.Helper()
	nmgr := killManager(t, instance, host, port)
	feed := model.NewKillFeed(killReplicaFeedTTL, nil)
	api := model.NewApi(store)
	api.KillFeed = feed
	c := NewAgentKillConsumer(nmgr.Microservice, nil, kills, feed, nil)
	c.holdBeat, c.holdRetryMin, c.holdRetryMax = killReplicaAckWait/3, 50*time.Millisecond, time.Second
	c.attemptTimeout = killReplicaAckWait / 2
	c.BindReader = func() (messaging.MessageReader, error) {
		return c.NewKillReader(nmgr)
	}
	require.NoError(t, c.Initialize(context.Background()))
	require.NoError(t, c.Start(context.Background()))
	t.Cleanup(func() {
		_ = c.Stop(context.Background())
	})
	return &killReplica{name: name, nmgr: nmgr, feed: feed, api: api, consumer: c}
}

// Two replicas share one kill durable. A kill that no replica can apply would exhaust its
// deliveries, and the replica holding the final delivery latches only its OWN feed: the OTHER
// replica then reads the caught-up durable as proof that every kill landed and dispatches an agent
// command whose tenant's fence the kill never closed. Held instead, the kill keeps every replica
// fenced, survives the replica holding it stopping, and is applied once storage recovers.
func TestAnUnappliedKillOnOneReplicaKeepsTheOtherReplicaFenced(t *testing.T) {
	host, port := startKillBroker(t)
	instance := fmt.Sprintf("killrep%d", time.Now().UnixNano())

	store := realApi(t)
	require.NoError(t, store.RDB.Database.AutoMigrate(&model.AgentActuationFence{}, &model.AgentProposal{}))
	ctx := core.WithTenant(context.Background(), "acme")
	require.NoError(t, store.RDB.DB(ctx).Create(withOriginClass(&model.AgentActuationFence{Enabled: true, Epoch: 1, UpdatedAt: time.Now().UTC()})).Error)
	mk := func(token string, agent bool) *model.Command {
		c := &model.Command{TokenReference: rdb.TokenReference{Token: token}, DeviceToken: "dev-1", Name: "reboot",
			Status: model.CommandQueued.String(), QueuedTime: time.Now().UTC()}
		if agent {
			c.ProposalToken = sql.NullString{String: "proposal-" + token, Valid: true}
			c.CauseKind = sql.NullString{String: model.CauseKindProposal, Valid: true}
		}
		require.NoError(t, store.RDB.DB(ctx).Create(withOriginClass(c)).Error)
		return c
	}
	agentCmd, ordinary := mk("agent-cmd", true), mk("ordinary-cmd", false)

	kills := []*switchedKills{{api: store}, {api: store}}
	for _, k := range kills {
		k.failing.Store(true)
	}
	replicas := []*killReplica{
		startKillReplica(t, "a", instance, host, port, store.RDB, kills[0]),
		startKillReplica(t, "b", instance, host, port, store.RDB, kills[1]),
	}
	require.Eventually(t, func() bool {
		return replicas[0].feed.Fresh(time.Now()) && replicas[1].feed.Fresh(time.Now())
	}, 15*time.Second, 50*time.Millisecond, "both replicas vouch for an idle kill feed")

	body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k1", Tenant: "acme", ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now().UTC()})
	require.NoError(t, err)
	js, err := replicas[0].nmgr.Conn().JetStream()
	require.NoError(t, err)
	_, err = js.Publish(messaging.ScopedSubject(instance, "acme", streams.AgentActuationKills), body, nats.MsgId("k1"))
	require.NoError(t, err)

	// fencedFor asserts, past the point where an unheld kill is retired, that no live replica
	// vouches for the feed and none dispatches the agent command.
	fencedFor := func(live []*killReplica, phase string) {
		t.Helper()
		time.Sleep(killExhausted)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			for _, r := range live {
				require.False(t, r.feed.Fresh(time.Now()), "%s: replica %s vouched for the kill feed while a kill stood unapplied", phase, r.name)
			}
			time.Sleep(100 * time.Millisecond)
		}
		for _, r := range live {
			_, won, err := r.api.MarkSent(ctx, agentCmd.ID)
			require.NoError(t, err)
			require.False(t, won, "%s: replica %s dispatched an agent command past a kill that was never applied", phase, r.name)
		}
	}
	fencedFor(replicas, "held")

	// Stop the actual holder and prove redelivery while storage is still unavailable.
	holder, survivor := 0, 1
	if kills[1].calls.Load() > 0 {
		holder, survivor = 1, 0
	}
	require.GreaterOrEqual(t, kills[holder].calls.Load(), int64(2), "the holder retried the kill")
	require.Zero(t, kills[survivor].calls.Load(), "the held kill stayed on one replica")
	require.NoError(t, replicas[holder].consumer.Stop(context.Background()))
	replicas[holder].nmgr.Conn().Close()
	require.Eventually(t, func() bool { return kills[survivor].calls.Load() > 0 }, 15*time.Second, 50*time.Millisecond,
		"the survivor must take the kill before storage recovers")
	live := replicas[survivor]
	fencedFor([]*killReplica{live}, "after the holder stopped")

	// Storage recovers: the held kill applies, closes the fence and cancels the agent command.
	kills[survivor].failing.Store(false)
	require.Eventually(t, func() bool { return live.feed.Fresh(time.Now()) }, 15*time.Second, 50*time.Millisecond,
		"once the held kill applies the durable is caught up and the feed vouches again")
	var recovered model.Command
	require.NoError(t, store.RDB.DB(ctx).First(&recovered, agentCmd.ID).Error)
	require.Equal(t, model.CommandCancelled.String(), recovered.Status)
	require.Equal(t, sql.NullString{String: model.OutcomeNotDelivered.String(), Valid: true}, recovered.Outcome)
	_, won, err := live.api.MarkSent(ctx, agentCmd.ID)
	require.NoError(t, err)
	require.False(t, won, "the applied kill cancelled the agent command")
	_, won, err = live.api.MarkSent(ctx, ordinary.ID)
	require.NoError(t, err)
	require.True(t, won, "ordinary commands are untouched")
}

// progressKillAck is an acknowledger the consumer can hold: it records acks and in-progress beats.
type progressKillAck struct{ acks, beats atomic.Int64 }

func (a *progressKillAck) Ack() error        { a.acks.Add(1); return nil }
func (a *progressKillAck) InProgress() error { a.beats.Add(1); return nil }

type blockedKill struct {
	release chan struct{}
	calls   int
	initial time.Duration
	retry   context.Context
}

func (k *blockedKill) ApplyKillEvent(ctx context.Context, _ actiongate.KillEvent) error {
	k.calls++
	if k.calls == 1 {
		deadline, _ := ctx.Deadline()
		k.initial = time.Until(deadline)
		return errors.New("database locked")
	}
	k.retry = ctx
	<-k.release // Simulate a lock that does not return even when the attempt times out.
	return nil
}

func TestHeldKillRenewsDuringBlockedApply(t *testing.T) {
	for _, timeout := range []time.Duration{0, 2 * time.Second} {
		t.Run(timeout.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				kills := &blockedKill{release: make(chan struct{}, 1)}
				defer close(kills.release)
				c := &AgentKillConsumer{Api: kills, Feed: model.NewKillFeed(0, nil), holdBeat: time.Second, holdRetryMin: time.Second, attemptTimeout: timeout}
				body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k", Tenant: "acme", ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now()})
				require.NoError(t, err)
				ack := &progressKillAck{}
				c.handle(t.Context(), messaging.NewConsumedMessage(messaging.ScopedSubject("test", "acme", streams.AgentActuationKills), body, 1, nil, ack))
				synctest.Wait()
				want := timeout
				if want == 0 {
					want = messaging.AckWait / 2
				}
				require.Equal(t, want, kills.initial)
				require.EqualValues(t, 1, ack.beats.Load(), "renew immediately")
				time.Sleep(time.Second)
				synctest.Wait()
				require.Equal(t, 2, kills.calls)
				deadline, ok := kills.retry.Deadline()
				require.True(t, ok)
				require.Equal(t, want, time.Until(deadline))
				before := ack.beats.Load()
				time.Sleep(5 * time.Second)
				synctest.Wait()
				beats := ack.beats.Load()
				kills.release <- struct{}{}
				c.wg.Wait()
				require.GreaterOrEqual(t, beats-before, int64(4), "renew while the retry is blocked")
				require.EqualValues(t, 1, ack.acks.Load())
				time.Sleep(2 * time.Second)
				synctest.Wait()
				require.Equal(t, beats, ack.beats.Load(), "renewal stopped before acknowledgement")
			})
		})
	}
}

type slowKillBatch struct {
	started atomic.Int64
	final   atomic.Int64
	release chan struct{}
}

func (b *slowKillBatch) ApplyKillEvent(ctx context.Context, ev actiongate.KillEvent) error {
	if ev.EventID == "final" {
		if b.final.Add(1) == 1 {
			return errors.New("last delivery failed")
		}
		return nil
	}
	b.started.Add(1)
	<-b.release // Even a database ignoring its deadline must not cost another delivery.
	return nil
}

func TestSlowFirstKillBatchReservesCapacityAndRenews(t *testing.T) {
	host, port := startKillBroker(t)
	const instance = "killbatch"
	nmgr := killManager(t, instance, host, port)
	batch := &slowKillBatch{release: make(chan struct{})}
	c := NewAgentKillConsumer(nmgr.Microservice, nil, batch, model.NewKillFeed(0, nil), nil)
	c.holdBeat = killReplicaAckWait / 4
	r, err := c.NewKillReader(nmgr)
	require.NoError(t, err)
	js, err := nmgr.Conn().JetStream()
	require.NoError(t, err)
	publish := func(id string) string {
		t.Helper()
		body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: id, Tenant: "acme", Cause: actiongate.KillCauseTenantDisabled, At: time.Now()})
		require.NoError(t, err)
		ack, err := js.Publish(messaging.ScopedSubject(instance, "acme", streams.AgentActuationKills), body)
		require.NoError(t, err)
		return ack.Stream
	}
	// Spend the first four deliveries before starting our reader. Delay the
	// fifth until the entire first batch is inside slow initial applications.
	stream := publish("final")
	durable := messaging.ReaderDurableName(instance, "command-delivery", streams.AgentActuationKills)
	info, err := js.ConsumerInfo(stream, durable)
	require.NoError(t, err)
	sub, err := js.PullSubscribe(info.Config.FilterSubject, durable, nats.Bind(stream, durable))
	require.NoError(t, err)
	for i := 1; i < messaging.MaxDeliver; i++ {
		msgs, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
		require.NoError(t, err)
		if i == messaging.MaxDeliver-1 {
			require.NoError(t, msgs[0].NakWithDelay(2*killReplicaAckWait))
		} else {
			require.NoError(t, msgs[0].Nak())
		}
	}
	require.NoError(t, sub.Unsubscribe())
	for i := range maxKillHolds {
		publish(strconv.Itoa(i))
	}
	c.holdRetryMin = 50 * time.Millisecond
	c.Reader = r
	require.NoError(t, c.Initialize(t.Context()))
	require.NoError(t, c.Start(t.Context()))
	defer c.Stop(context.Background())
	defer close(batch.release)
	require.Eventually(t, func() bool { return batch.started.Load() >= maxKillHolds }, 4*time.Second, 10*time.Millisecond)
	require.Never(t, func() bool { return batch.final.Load() != 0 }, 4*killReplicaAckWait, 20*time.Millisecond,
		"the broker must keep the final delivery until a worker is available")
	info, err = js.ConsumerInfo(stream, durable)
	require.NoError(t, err)
	require.EqualValues(t, maxKillHolds+messaging.MaxDeliver-1, info.Delivered.Consumer)
	batch.release <- struct{}{}
	require.Eventually(t, func() bool { return batch.final.Load() >= 2 }, 3*time.Second, 10*time.Millisecond)
	require.False(t, c.Feed.Latched(), "the final delivery was held and retried")
	info, err = js.ConsumerInfo(stream, durable)
	require.NoError(t, err)
	require.EqualValues(t, maxKillHolds+messaging.MaxDeliver, info.Delivered.Consumer, "no blocked first delivery was redelivered")
}

type flakyKills struct {
	failures atomic.Int64 // calls that fail before one succeeds; -1 fails forever
	calls    atomic.Int64
	purged   bool
}

func (k *flakyKills) ApplyKillEvent(context.Context, actiongate.KillEvent) error {
	n := k.calls.Add(1)
	if f := k.failures.Load(); f < 0 || n <= f {
		if k.purged && n > 1 {
			return rdb.ErrTenantPurged
		}
		return errors.New("kill cannot be applied")
	}
	return nil
}

// A kill that fails on any delivery, final or not, is held: renewed at the broker and retried here
// until it applies (then acknowledged), until its tenant is purged (then acknowledged), or until the
// consumer stops (then left unacknowledged for another replica). It is never dead-lettered while held.
func TestAHeldKillIsRetriedUntilAppliedPurgedOrStopped(t *testing.T) {
	body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k", Tenant: "acme", ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now().UTC()})
	require.NoError(t, err)
	subject := messaging.ScopedSubject("test", "acme", streams.AgentActuationKills)
	for _, tc := range []struct {
		name      string
		delivery  int
		failures  int64
		purged    bool
		stop      bool
		wantAcked bool
	}{
		{name: "applies on a retry", delivery: 1, failures: 3, wantAcked: true},
		{name: "final delivery applies on a retry", delivery: messaging.MaxDeliver, failures: 3, wantAcked: true},
		{name: "tenant purged while held", delivery: 2, failures: -1, purged: true, wantAcked: true},
		{name: "consumer stops while held", delivery: messaging.MaxDeliver, failures: -1, stop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kills := &flakyKills{purged: tc.purged}
			kills.failures.Store(tc.failures)
			feed := model.NewKillFeed(0, nil)
			dead := &recordingDeadWriter{}
			c := NewAgentKillConsumer(&core.Microservice{FunctionalArea: "command-delivery"}, nil, kills, feed, testDeadSink(dead))
			c.holdBeat, c.holdRetryMin, c.holdRetryMax = 10*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ack := &progressKillAck{}
			done := make(chan struct{})
			go func() {
				defer close(done)
				c.handle(ctx, messaging.NewConsumedMessage(subject, body, tc.delivery, nil, ack))
				c.wg.Wait() // the hold runs beside the read loop
			}()
			if tc.stop {
				require.Eventually(t, func() bool { return kills.calls.Load() >= 3 && ack.beats.Load() >= 2 }, 5*time.Second, 5*time.Millisecond)
				cancel()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the held kill was never settled")
			}
			require.GreaterOrEqual(t, ack.beats.Load(), int64(1), "the hold renews the ack-wait at once")
			if tc.wantAcked {
				require.EqualValues(t, 1, ack.acks.Load())
			} else {
				require.Zero(t, ack.acks.Load(), "a stopping consumer leaves the held kill for another replica")
			}
			require.False(t, feed.Latched(), "a held kill is not lost, so the feed is not latched")
			require.Empty(t, dead.msgs, "a held kill is not dead-lettered")
		})
	}
}

type tenantKills struct {
	failing string
	calls   atomic.Int64
}

func (k *tenantKills) ApplyKillEvent(ctx context.Context, ev actiongate.KillEvent) error {
	if ev.Tenant == k.failing {
		k.calls.Add(1)
		return errors.New("kill cannot be applied")
	}
	return nil
}

// A held kill does not stop the read loop: the next kill, for another tenant, is applied and
// acknowledged at once by the same replica while the first is still held.
func TestAHeldKillDoesNotStallTheNextKill(t *testing.T) {
	kills := &tenantKills{failing: "acme"}
	c := NewAgentKillConsumer(&core.Microservice{FunctionalArea: "command-delivery"}, nil, kills, model.NewKillFeed(0, nil), nil)
	c.holdBeat, c.holdRetryMin, c.holdRetryMax = 10*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	msgFor := func(tenant string, ack *progressKillAck) messaging.Message {
		body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k-" + tenant, Tenant: tenant, ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now().UTC()})
		require.NoError(t, err)
		return messaging.NewConsumedMessage(messaging.ScopedSubject("test", tenant, streams.AgentActuationKills), body, 1, nil, ack)
	}
	held, next := &progressKillAck{}, &progressKillAck{}
	first := msgFor("acme", held)
	returned := make(chan struct{})
	go func() {
		c.handle(ctx, first)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("the read loop stopped on a held kill")
	}
	require.Eventually(t, func() bool { return held.beats.Load() >= 2 && kills.calls.Load() >= 2 },
		2*time.Second, 5*time.Millisecond, "the first kill must be renewed and retried after handle returns")
	c.handle(ctx, msgFor("other", next))
	require.Eventually(t, func() bool { return next.acks.Load() == 1 }, 2*time.Second, 5*time.Millisecond, "the next kill applied while the first was held")
	require.Zero(t, held.acks.Load())
	cancel()
	c.wg.Wait()
	require.Zero(t, held.acks.Load(), "a stopping consumer leaves the held kill unacknowledged")
}

// Bind a v1.16 reader before publishing. Only the new replica pulls, so we
// deterministically exercise the case where it owns the delivery. The legacy
// poller only beats on idle, leaving the previous vote intact until its TTL.
func TestAKillHeldByANewReplicaFencesAnOldReplica(t *testing.T) {
	host, port := startKillBroker(t)
	instance := fmt.Sprintf("killmix%d", time.Now().UnixNano())
	store := realApi(t)
	require.NoError(t, store.RDB.Database.AutoMigrate(&model.AgentActuationFence{}, &model.AgentProposal{}))
	ctx := core.WithTenant(context.Background(), "acme")
	require.NoError(t, store.RDB.DB(ctx).Create(withOriginClass(&model.AgentActuationFence{Enabled: true, Epoch: 1, UpdatedAt: time.Now().UTC()})).Error)
	agentCmd := &model.Command{TokenReference: rdb.TokenReference{Token: "agent-cmd"}, DeviceToken: "dev-1", Name: "reboot",
		Status: model.CommandQueued.String(), QueuedTime: time.Now().UTC(),
		ProposalToken: sql.NullString{String: "proposal-1", Valid: true}, CauseKind: sql.NullString{String: model.CauseKindProposal, Valid: true}}
	require.NoError(t, store.RDB.DB(ctx).Create(withOriginClass(agentCmd)).Error)

	kills := &switchedKills{api: store}
	kills.failing.Store(true)
	holder := startKillReplica(t, "new", instance, host, port, store.RDB, kills)
	require.Eventually(t, func() bool { return holder.feed.Fresh(time.Now()) }, 15*time.Second, 50*time.Millisecond)
	old := killManager(t, instance, host, port)
	reader, err := old.NewReader(streams.AgentActuationKills)
	require.NoError(t, err)
	now := time.Now()
	feed := model.NewKillFeed(0, func() time.Time { return now })
	legacy := model.NewApi(store.RDB)
	legacy.KillFeed = feed
	poll := func() bool {
		pending, unacked, err := reader.(interface {
			Backlog(context.Context) (uint64, uint64, error)
		}).Backlog(t.Context())
		require.NoError(t, err)
		if pending == 0 && unacked == 0 {
			feed.Beat(now)
		}
		return feed.Fresh(now)
	}
	require.True(t, poll(), "the bound legacy reader starts caught up")
	control := *agentCmd
	control.ID = 0
	control.Token = "positive-control"
	control.ProposalToken.String = "proposal-control"
	require.NoError(t, store.RDB.DB(ctx).Create(&control).Error)
	_, won, err := legacy.MarkSent(ctx, control.ID)
	require.NoError(t, err)
	require.True(t, won, "the legacy replica can dispatch before the kill")

	body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k1", Tenant: "acme", ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now().UTC()})
	require.NoError(t, err)
	js, err := holder.nmgr.Conn().JetStream()
	require.NoError(t, err)
	_, err = js.Publish(messaging.ScopedSubject(instance, "acme", streams.AgentActuationKills), body, nats.MsgId("k1"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return kills.calls.Load() >= 1 }, 15*time.Second, 20*time.Millisecond, "the new replica took the kill")

	now = now.Add(30*time.Second - time.Nanosecond)
	require.True(t, poll(), "v1.16 retains its previous heartbeat for 30 seconds")
	now = now.Add(time.Nanosecond)
	require.False(t, poll(), "backlog prevented a new heartbeat")
	// Across the whole redelivery window and past it, the legacy reader never votes fresh.
	require.Never(t, poll, killExhausted, 50*time.Millisecond, "the old reader saw the durable idle while the kill was held")
	require.False(t, poll(), "the old reader must still see outstanding work after exhaustion")
	_, won, err = legacy.MarkSent(ctx, agentCmd.ID)
	require.NoError(t, err)
	require.False(t, won)
	kills.failing.Store(false)
	require.Eventually(t, func() bool { return holder.feed.Fresh(time.Now()) }, 10*time.Second, 50*time.Millisecond)
	require.True(t, poll(), "legacy votes resume after application")
	var after model.Command
	require.NoError(t, store.RDB.DB(ctx).First(&after, agentCmd.ID).Error)
	require.Equal(t, model.CommandCancelled.String(), after.Status)
}

type pausedIdlePoll struct {
	messaging.MessageReader
	started chan struct{}
	resume  chan struct{}
}

func (r pausedIdlePoll) Backlog(context.Context) (uint64, uint64, error) {
	close(r.started)
	<-r.resume
	return 0, 0, nil
}

func TestKnownKillInvalidatesEvenAnOverlappingIdlePoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader := pausedIdlePoll{started: make(chan struct{}), resume: make(chan struct{})}
		kills := &flakyKills{}
		kills.failures.Store(-1)
		feed := model.NewKillFeed(0, nil)
		feed.Beat(feed.Now())
		c := &AgentKillConsumer{Reader: reader, Api: kills, Feed: feed, holdRetryMin: 10 * time.Millisecond}
		go c.poll(t.Context())
		<-reader.started
		body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k", Tenant: "acme", Cause: actiongate.KillCauseTenantDisabled, At: time.Now()})
		require.NoError(t, err)
		ack := &progressKillAck{}
		c.handle(t.Context(), messaging.NewConsumedMessage(messaging.ScopedSubject("test", "acme", streams.AgentActuationKills), body, messaging.MaxDeliver, nil, ack))
		synctest.Wait()
		require.EqualValues(t, 1, kills.calls.Load())
		require.False(t, feed.Fresh(feed.Now()), "no broker probe was needed")
		c.Reader = &killPollReader{err: errors.New("broker down")}
		c.poll(t.Context())
		require.False(t, feed.Fresh(feed.Now()))
		c.Reader = &killPollReader{}
		c.poll(t.Context())
		require.False(t, feed.Fresh(feed.Now()), "even an empty durable cannot clear a local failure")
		kills.failures.Store(0)
		time.Sleep(20 * time.Millisecond)
		c.wg.Wait()
		require.EqualValues(t, 1, ack.acks.Load())
		close(reader.resume)
		synctest.Wait()
		require.False(t, feed.Fresh(feed.Now()), "an idle result from before the delivery cannot restore freshness")
		c.poll(t.Context())
		require.True(t, feed.Fresh(feed.Now()))
	})
}

func TestEvictedKillSurvivesHolderShutdown(t *testing.T) {
	host, port := startKillBroker(t)
	const instance = "killevicted"
	store := realApi(t)
	require.NoError(t, store.RDB.Database.AutoMigrate(&model.AgentActuationFence{}, &model.AgentProposal{}))
	ctx := core.WithTenant(t.Context(), "acme")
	require.NoError(t, store.RDB.DB(ctx).Create(withOriginClass(&model.AgentActuationFence{Enabled: true, Epoch: 1, UpdatedAt: time.Now().UTC()})).Error)
	kills := &switchedKills{api: store}
	kills.failing.Store(true)
	holder := startKillReplica(t, "holder", instance, host, port, store.RDB, kills)
	require.Eventually(t, func() bool { return holder.feed.Fresh(time.Now()) }, 10*time.Second, 20*time.Millisecond)

	ev := actiongate.KillEvent{EventID: "one", Tenant: "acme", ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now()}
	body, err := actiongate.EncodeKillEvent(ev)
	require.NoError(t, err)
	js, err := holder.nmgr.Conn().JetStream()
	require.NoError(t, err)
	ack, err := js.Publish(messaging.ScopedSubject(instance, ev.Tenant, streams.AgentActuationKills), body)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return kills.calls.Load() >= 2 }, 10*time.Second, 20*time.Millisecond)
	// Remove the retained message as DiscardOld would, then lose the holder.
	require.NoError(t, js.DeleteMsg(ack.Stream, ack.Sequence))
	require.NoError(t, holder.consumer.Stop(t.Context()))
	holder.nmgr.Conn().Close()
	survivor := &switchedKills{api: store}
	survivor.failing.Store(true)
	r := startKillReplica(t, "survivor", instance, host, port, store.RDB, survivor)
	require.Eventually(t, func() bool { return survivor.calls.Load() > 0 || r.feed.Fresh(time.Now()) }, 10*time.Second, 20*time.Millisecond)
	require.Positive(t, survivor.calls.Load(), "the replacement found the kill outside the stream")
	require.False(t, r.feed.Fresh(time.Now()))

	// A late completion for an older generation cannot clear a replacement.
	old, err := r.consumer.pending.LeaderGet(messaging.TenantKVKey(ev.Tenant))
	require.NoError(t, err)
	newer := ev
	newer.EventID, newer.ActuationGeneration = "two", 5
	next, err := actiongate.EncodeKillEvent(newer)
	require.NoError(t, err)
	rev, covered := r.consumer.remember(newer, next)
	require.True(t, covered)
	require.Greater(t, rev, old.Revision())
	r.consumer.forget(ev, old.Revision())
	rev, covered = r.consumer.remember(ev, body)
	require.Zero(t, rev, "a superseded generation owns no revision to remove")
	require.True(t, covered, "but the newer record covers it")
	survivor.failing.Store(false)
	require.Eventually(t, func() bool { return r.feed.Fresh(time.Now()) }, 10*time.Second, 20*time.Millisecond)
	var fence model.AgentActuationFence
	require.NoError(t, store.RDB.DB(ctx).First(&fence).Error)
	require.False(t, fence.Enabled)
	require.Equal(t, 5, fence.KilledAtGeneration)
}

// firstBlockedKill blocks its first application until released, then fails.
type firstBlockedKill struct {
	started chan struct{}
	release chan struct{}
	calls   atomic.Int64
}

func (k *firstBlockedKill) ApplyKillEvent(ctx context.Context, ev actiongate.KillEvent) error {
	if k.calls.Add(1) == 1 {
		close(k.started)
		<-k.release
	}
	return errors.New("kill cannot be applied")
}

// The stream can evict a kill while its first application is still running.
// The pending record must already exist then, or a crash leaves nothing for a
// replacement to replay. The negative control is recording only after a failure.
func TestAKillIsRecordedBeforeItsFirstApplication(t *testing.T) {
	host, port := startKillBroker(t)
	const instance = "killrecordfirst"
	store := realApi(t)
	kills := &firstBlockedKill{started: make(chan struct{}), release: make(chan struct{})}
	r := startKillReplica(t, "holder", instance, host, port, store.RDB, kills)
	defer close(kills.release)
	require.Eventually(t, func() bool { return r.feed.Fresh(time.Now()) }, 10*time.Second, 20*time.Millisecond)

	ev := actiongate.KillEvent{EventID: "first", Tenant: "acme", ActuationGeneration: 3, Cause: actiongate.KillCauseTenantDisabled, At: time.Now()}
	body, err := actiongate.EncodeKillEvent(ev)
	require.NoError(t, err)
	js, err := r.nmgr.Conn().JetStream()
	require.NoError(t, err)
	_, err = js.Publish(messaging.ScopedSubject(instance, ev.Tenant, streams.AgentActuationKills), body)
	require.NoError(t, err)
	select {
	case <-kills.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the kill was never applied")
	}
	entry, err := r.consumer.pending.LeaderGet(messaging.TenantKVKey(ev.Tenant))
	require.NoError(t, err, "the kill is recorded while its first application runs")
	recorded, err := actiongate.DecodeKillEvent(entry.Value())
	require.NoError(t, err)
	require.Equal(t, ev.ActuationGeneration, recorded.ActuationGeneration)
}

// A final delivery that fails is latched only when nothing recorded it. A
// recorded kill keeps every upgraded feed stale until a replica applies it,
// and a latch would fence this process past that recovery until restart.
func TestARecordedKillIsNotLatchedOnItsFinalDelivery(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		t.Run(fmt.Sprintf("recorded=%t", recorded), func(t *testing.T) {
			feed := model.NewKillFeed(0, nil)
			dead := &recordingDeadWriter{}
			c := NewAgentKillConsumer(&core.Microservice{FunctionalArea: "command-delivery"}, nil, &killAPI{}, feed, testDeadSink(dead))
			subject := messaging.ScopedSubject("test", "acme", streams.AgentActuationKills)
			final := &killAck{}
			msg := messaging.NewConsumedMessage(subject, []byte("{}"), messaging.MaxDeliver, nil, final).
				WithOrigin(messaging.Origin{Suffix: streams.AgentActuationKills, Stream: "s", Consumer: "c", Seq: 7})
			c.unheld(context.Background(), msg, "acme", errors.New("database away"), recorded)
			require.Equal(t, !recorded, feed.Latched())
			require.Len(t, dead.msgs, 1, "the final failure is dead-lettered either way")
			require.Equal(t, 1, final.calls)
		})
	}
}
