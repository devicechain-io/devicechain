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

// startKillReplica builds one command-delivery replica's kill consumer exactly as main does: its own
// broker connection and process-local feed, bound to the durable every replica of the area shares.
func startKillReplica(t *testing.T, name, instance, host string, port uint32, store *rdb.RdbManager, kills KillEventAPI) *killReplica {
	return startKillReplicaBuild(t, name, instance, host, port, store, kills, false)
}

// oldBuildReader hands out messages that cannot be held, so a consumer over it judges failed kills
// exactly as the build before holds did: unacknowledged until the final delivery, then latched,
// dead-lettered and settled.
type oldBuildReader struct{ messaging.MessageReader }

type ackOnly struct{ m messaging.Message }

func (a ackOnly) Ack() error { return a.m.Ack() }

func (r oldBuildReader) ReadMessage(ctx context.Context) (messaging.Message, error) {
	m, err := r.MessageReader.ReadMessage(ctx)
	if err != nil {
		return m, err
	}
	return messaging.NewConsumedMessage(m.Subject, m.Value, m.NumDelivered, m.Headers, ackOnly{m}), nil
}

func (r oldBuildReader) Backlog(ctx context.Context) (uint64, uint64, error) {
	return r.MessageReader.(interface {
		Backlog(context.Context) (uint64, uint64, error)
	}).Backlog(ctx)
}

func startKillReplicaBuild(t *testing.T, name, instance, host string, port uint32, store *rdb.RdbManager, kills KillEventAPI, oldBuild bool) *killReplica {
	t.Helper()
	ms := &core.Microservice{InstanceId: instance, FunctionalArea: "command-delivery"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ms.InstanceConfiguration.Infrastructure.Nats = config.NatsConfiguration{Hostname: host, Port: port}
	nmgr := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*messaging.NatsManager) error { return nil })
	nmgr.SetAckWaitForTesting(t, killReplicaAckWait)
	require.NoError(t, nmgr.Initialize(context.Background()))
	require.NoError(t, nmgr.Start(context.Background()))
	feed := model.NewKillFeed(killReplicaFeedTTL, nil)
	api := model.NewApi(store)
	api.KillFeed = feed
	c := NewAgentKillConsumer(ms, nil, kills, feed, nil)
	c.holdBeat, c.holdRetryMin, c.holdRetryMax = killReplicaAckWait/3, 50*time.Millisecond, time.Second
	c.attemptTimeout = killReplicaAckWait / 2
	c.BindReader = func() (messaging.MessageReader, error) {
		r, err := nmgr.NewReader(streams.AgentActuationKills)
		if err != nil || !oldBuild {
			return r, err
		}
		return oldBuildReader{r}, nil
	}
	require.NoError(t, c.Initialize(context.Background()))
	require.NoError(t, c.Start(context.Background()))
	t.Cleanup(func() {
		_ = c.Stop(context.Background())
		if conn := nmgr.Conn(); conn != nil && !conn.IsClosed() {
			conn.Close()
		}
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
				c := &AgentKillConsumer{Api: kills, holdBeat: time.Second, holdRetryMin: time.Second, attemptTimeout: timeout}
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

func TestFullKillHoldsLeaveNonFinalKillUnacknowledged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kills := &flakyKills{}
		kills.failures.Store(-1)
		c := &AgentKillConsumer{Api: kills, Feed: model.NewKillFeed(0, nil)}
		for range maxKillHolds {
			c.holdSlots() <- struct{}{}
		}
		body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k", Tenant: "acme", ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now()})
		require.NoError(t, err)
		ack := &progressKillAck{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			c.handle(ctx, messaging.NewConsumedMessage(messaging.ScopedSubject("test", "acme", streams.AgentActuationKills), body, 1, nil, ack))
		}()
		synctest.Wait()
		select {
		case <-returned:
		default:
			t.Fatal("full hold capacity stalled the consumer")
		}
		require.EqualValues(t, 1, kills.calls.Load())
		require.Zero(t, ack.beats.Load())
		require.Zero(t, ack.acks.Load())
		require.False(t, c.Feed.Latched())
	})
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
	require.EqualValues(t, 1, next.acks.Load(), "the next kill applied while the first was held")
	require.Zero(t, held.acks.Load())
	cancel()
	c.wg.Wait()
	require.Zero(t, held.acks.Load(), "a stopping consumer leaves the held kill unacknowledged")
}

// A rolling upgrade: a replica of this build holds the kill, and a replica of the older build (no
// holds) joins the same durable. The older replica reads the held kill as unacknowledged, as it
// reads any kill in redelivery, so it stays fenced too: a holder protects readers of either build.
// The converse (an older replica takes the final delivery and settles it) behaves as before this
// change; the guarantee covers only kills a replica of this build holds.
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
	body, err := actiongate.EncodeKillEvent(actiongate.KillEvent{EventID: "k1", Tenant: "acme", ActuationGeneration: 4, Cause: actiongate.KillCauseTenantDisabled, At: time.Now().UTC()})
	require.NoError(t, err)
	js, err := holder.nmgr.Conn().JetStream()
	require.NoError(t, err)
	_, err = js.Publish(messaging.ScopedSubject(instance, "acme", streams.AgentActuationKills), body, nats.MsgId("k1"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return kills.calls.Load() >= 1 }, 15*time.Second, 20*time.Millisecond, "the new replica took the kill")

	old := startKillReplicaBuild(t, "old", instance, host, port, store.RDB, kills, true)
	time.Sleep(killExhausted)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range []*killReplica{holder, old} {
			require.False(t, r.feed.Fresh(time.Now()), "replica %s vouched for the kill feed while a kill stood unapplied", r.name)
		}
		time.Sleep(100 * time.Millisecond)
	}
	_, won, err := old.api.MarkSent(ctx, agentCmd.ID)
	require.NoError(t, err)
	require.False(t, won, "the older replica dispatched an agent command past a held kill")
	require.False(t, old.feed.Latched(), "the older replica never saw the kill: it was held, not redelivered")
}
