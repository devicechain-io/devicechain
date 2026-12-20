// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func publishingBroker(t *testing.T, policy outagePolicy) (*outageBroker, *NatsManager) {
	t.Helper()
	b := &outageBroker{port: -1, dir: dctest.JetStreamStoreDir(t)}
	b.start(t)
	t.Cleanup(func() { b.srv.Shutdown() })
	m := authManager(t, b.srv, "outage", "", "")
	m.outage = policy
	m.RecordMaxDeliveries(recordNothing)
	require.NoError(t, m.Initialize(t.Context()))
	require.NoError(t, m.Start(t.Context()))
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	b.clients = append(b.clients, m.nc)
	return b, m
}

// The acknowledgement has already timed out when the broker returns.
// Check delivery on the original store, behind a fresh acknowledged write.
func TestTenSecondPublishOutage(t *testing.T) {
	require.GreaterOrEqual(t, publishHoldLimit, time.Hour)
	require.Less(t, publishHoldLimit, time.Hour+time.Minute)
	b, m := publishingBroker(t, outagePolicy{})
	w, err := m.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	ordered := newOrdered(t, m, 2)
	defer ordered.Close()
	b.down(t)
	until := time.After(10 * time.Second)
	results := make(chan error, 2)
	msg := Message{Value: []byte("during")}
	go func() { results <- w.WriteToDevice(orderedCtx(), "pump", msg) }()
	ordered.Publish(orderedCtx(), msg, func(err error) { results <- err })
	for range 2 {
		select {
		case err := <-results:
			require.ErrorIs(t, err, nats.ErrTimeout)
		case <-until:
			t.Fatal("publish did not time out during the outage")
		}
	}
	<-until
	require.Equal(t, http.StatusOK, healthz(m.Microservice))
	b.up(t)
	require.NoError(t, m.nc.ForceReconnect())
	waitFor(t, "recovery", m.nc.IsConnected)
	for _, subject := range []string{
		DeviceScopedSubject(m.Microservice.InstanceId, orderedTenant, streams.DeviceCommands, "pump"),
		ScopedSubject(m.Microservice.InstanceId, orderedTenant, streams.ResolvedEvents),
	} {
		ack, err := m.js.Publish(subject, []byte("after"))
		require.NoError(t, err)
		require.EqualValues(t, 2, ack.Sequence, subject)
		first, err := m.js.GetMsg(ack.Stream, 1)
		require.NoError(t, err)
		require.Equal(t, msg.Value, first.Data)
	}
}

const outageSubject = "test.acme.commands.pump"

func bufferPublish(t *testing.T, b *outageBroker, m *NatsManager) {
	t.Helper()
	_, err := m.js.AddStream(&nats.StreamConfig{Name: "OUTAGE", Subjects: []string{outageSubject}})
	require.NoError(t, err)
	b.down(t)
	for _, nc := range b.clients {
		require.NoError(t, nc.Publish(outageSubject, []byte("old")))
	}
}

func checkNoFlush(t *testing.T, b *outageBroker, m *NatsManager) {
	t.Helper()
	b.up(t)
	for _, nc := range b.clients {
		if !nc.IsClosed() {
			_ = nc.ForceReconnect()
		}
		waitFor(t, "terminal close or late flush", func() bool { return nc.IsClosed() || nc.IsConnected() })
		if nc.IsConnected() {
			require.NoError(t, nc.FlushTimeout(time.Second))
		}
	}
	fresh := newManagerOn(t, b)
	ack, err := fresh.js.Publish(outageSubject, []byte("fresh"))
	require.NoError(t, err)
	require.EqualValues(t, 1, ack.Sequence, "expired client flushed before its callback")
	waitFor(t, "permanent closure", func() bool { return healthz(m.Microservice) == http.StatusServiceUnavailable })
	require.ErrorContains(t, m.Microservice.Live(), "NATS outage limit reached")
}

func TestPublishOutageExpiresOffline(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{limit: 250 * time.Millisecond})
	bufferPublish(t, b, m)
	require.Eventually(t, m.nc.IsClosed, 3*time.Second, 5*time.Millisecond)
	checkNoFlush(t, b, m)
}

func TestPublishOutageWallStep(t *testing.T) {
	var step atomic.Int64
	b, m := publishingBroker(t, outagePolicy{wallStep: func() time.Duration { return time.Duration(step.Load()) }})
	bufferPublish(t, b, m)
	// Simulate resuming straight into the reconnect while the timer
	// goroutine is still descheduled. Only the write check can save us.
	watch := m.nc.Opts.CustomDialer.(*publisherWatch)
	watch.mu.Lock()
	watch.timer.Stop()
	watch.mu.Unlock()
	step.Store(int64(2 * time.Hour))
	checkNoFlush(t, b, m)
}

func TestPublishOutageWallRollback(t *testing.T) {
	var step atomic.Int64
	b, m := publishingBroker(t, outagePolicy{limit: 300 * time.Millisecond, wallStep: func() time.Duration { return time.Duration(step.Load()) }})
	bufferPublish(t, b, m)
	step.Store(-int64(time.Hour))
	require.Eventually(t, m.nc.IsClosed, 3*time.Second, 5*time.Millisecond)
	checkNoFlush(t, b, m)
}

func TestPublishOutageShutdown(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{limit: time.Second})
	bufferPublish(t, b, m)
	watch := m.nc.Opts.CustomDialer.(*publisherWatch)
	armed := func() bool {
		watch.mu.Lock()
		defer watch.mu.Unlock()
		return watch.timer != nil
	}
	require.True(t, armed())
	require.NoError(t, m.Stop(context.Background()))
	require.True(t, m.nc.IsClosed())
	waitFor(t, "shutdown callback", func() bool {
		watch.mu.Lock()
		defer watch.mu.Unlock()
		return watch.nc == nil
	})
	require.False(t, armed())
	require.NoError(t, m.Microservice.Live())
}

func TestPublishOutageRestartStillUsesStartupWait(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{limit: 300 * time.Millisecond})
	replacement := managerFor(t, b.srv)
	replacement.connectWait = 300 * time.Millisecond
	replacement.outage.limit = 20 * time.Millisecond
	b.down(t)
	require.Eventually(t, m.nc.IsClosed, 3*time.Second, 5*time.Millisecond)
	start := time.Now()
	require.ErrorIs(t, replacement.ExecuteInitialize(t.Context()), ErrBrokerUnreachable)
	require.GreaterOrEqual(t, time.Since(start), replacement.connectWait)
	require.NoError(t, replacement.Microservice.Live())
}

func TestPublishOutageIdentity(t *testing.T) {
	srv := startIdentityBroker(t)
	m := identityManager(t, srv, true, asPassword(idIdentityPassword))
	m.outage.limit = 300 * time.Millisecond
	require.NoError(t, m.ExecuteInitialize(t.Context()))
	defer m.ExecuteTerminate(context.Background())
	srv.Shutdown()
	srv.WaitForShutdown()
	require.Eventually(t, m.identity.nc.IsClosed, 3*time.Second, 5*time.Millisecond)
}

func TestPublishWindowExpiresWhileQueued(t *testing.T) {
	var step atomic.Int64
	b, m := publishingBroker(t, outagePolicy{wallStep: func() time.Duration { return time.Duration(step.Load()) }})
	w := newAsync(t, m, 1, false)
	defer w.Close()
	stub := stubPublishes(t, b.srv, m)
	done := make(chan error, 2)
	send := func() {
		w.Submit(orderedCtx(), []Message{{Value: []byte("queued")}}, func(err error) { done <- err })
	}
	send()
	require.Equal(t, 1, stub.waitSeen(1))
	send() // taken by the submitter, waiting behind the first PubAck
	step.Store(int64(2 * time.Hour))
	stub.answer(0)
	require.NoError(t, <-done)
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(2 * time.Second):
		t.Fatalf("expired submission reached the broker: %v", stub.payloads())
	}
	require.Equal(t, 1, stub.seen())
}
