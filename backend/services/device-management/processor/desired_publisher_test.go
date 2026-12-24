// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func desiredRevision() *model.DeviceConfigurationRevision {
	const doc = `{"mode":"on"}`
	return &model.DeviceConfigurationRevision{Revision: 1, Document: doc, Digest: model.ConfigurationDigest([]byte(doc))}
}

func TestDesiredPublishClassificationAndFailureCounter(t *testing.T) {
	writer := &msgtest.MockMessageWriter{}
	failures := prometheus.NewCounter(prometheus.CounterOpts{Name: "desired_failures"})
	p := NewDesiredConfigurationWriter(writer, failures)
	ctx := core.WithTenant(t.Context(), gateTenant)
	bad := desiredRevision()
	bad.Document = "changed"
	require.Equal(t, model.DesiredNotSent, p.PublishDesiredConfiguration(ctx, "dev", bad))
	require.Empty(t, writer.Devices)
	require.Equal(t, 1.0, testutil.ToFloat64(failures))

	for _, err := range []error{context.Canceled, context.DeadlineExceeded, nats.ErrTimeout, nats.ErrConnectionClosed} {
		writer.On("WriteToDevice").Return(err).Once()
		result := p.PublishDesiredConfiguration(ctx, "dev", desiredRevision())
		require.Equal(t, model.DesiredPublishUnknown, result)
	}
	require.Equal(t, 5.0, testutil.ToFloat64(failures))
	writer.AssertExpectations(t)
}

func desiredConn(t *testing.T, writer messaging.MessageWriter) *nats.Conn {
	t.Helper()
	require.Eventually(t, func() bool { return messaging.DeviceConnForTesting(t, writer) != nil }, 5*time.Second, time.Millisecond)
	return messaging.DeviceConnForTesting(t, writer)
}

// NATS counts published requests but PINGs are protocol traffic. Observe
// those separately at the server and calibrate with an explicit flush.
type desiredWireLog struct {
	pings atomic.Int64
}

func (l *desiredWireLog) Tracef(format string, args ...any) {
	if strings.Contains(fmt.Sprintf(format, args...), "PING") {
		l.pings.Add(1)
	}
}
func (*desiredWireLog) Noticef(string, ...any) {}
func (*desiredWireLog) Warnf(string, ...any)   {}
func (*desiredWireLog) Fatalf(string, ...any)  {}
func (*desiredWireLog) Errorf(string, ...any)  {}
func (*desiredWireLog) Debugf(string, ...any)  {}

// isolatedDesiredWriter is a writer on its own connection to the broker. The
// started manager runs a stream-metrics sampler whose StreamInfo requests share
// its connection and would move an exact message count at any moment. This
// manager is only initialised, so nothing but the test writes on its connection.
func isolatedDesiredWriter(t *testing.T, srv *natsserver.Server) (*nats.Conn, messaging.MessageWriter) {
	t.Helper()
	u, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: "gate", FunctionalArea: "device-management",
		Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{
		Hostname: u.Hostname(), Port: uint32(port)}
	manager := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(),
		func(*messaging.NatsManager) error { return nil })
	require.NoError(t, manager.Initialize(t.Context()))
	t.Cleanup(func() { _ = manager.Stop(context.Background()) })
	writer, err := manager.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	return desiredConn(t, writer), writer
}

func TestDesiredPublishOffNoExtraRPCOrFlush(t *testing.T) {
	wire := &desiredWireLog{}
	_, srv := startGateNatsServer(t, wire)
	conn, writer := isolatedDesiredWriter(t, srv)
	failures := prometheus.NewCounter(prometheus.CounterOpts{Name: "desired_failures"})
	p := NewDesiredConfigurationWriter(writer, failures)
	require.NoError(t, conn.FlushTimeout(5*time.Second))
	baseline := wire.pings.Load()
	require.Positive(t, baseline)
	before := conn.Stats().OutMsgs
	ctx := core.WithTenant(t.Context(), gateTenant)
	require.Equal(t, model.DesiredSentAndFlushed, p.PublishDesiredConfiguration(ctx, "dev", desiredRevision()))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	result := p.PublishDesiredConfiguration(cancelled, "dev", desiredRevision())
	require.Equal(t, model.DesiredPublishUnknown, result)
	require.Equal(t, 0.0, testutil.ToFloat64(failures), "cancellation did not fail the acknowledged write")
	expired, stop := context.WithTimeout(ctx, 0)
	defer stop()
	require.Equal(t, model.DesiredNotSent, p.PublishDesiredConfiguration(expired, "dev", desiredRevision()))
	require.Equal(t, 1.0, testutil.ToFloat64(failures), "writer deadline still counted")
	require.EqualValues(t, 2, conn.Stats().OutMsgs-before, "only the two original publishes")
	require.Equal(t, baseline, wire.pings.Load(), "no flush on either path")
}

// A write with no PubAck is unknown, while an expired deadline before a request is a refusal.
func TestDesiredPublishDistinguishesLostAckFromRefusal(t *testing.T) {
	manager, _ := startGateNats(t)
	writer, err := manager.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	failures := prometheus.NewCounter(prometheus.CounterOpts{Name: "desired_failures"})
	p := NewDesiredConfigurationWriter(writer, failures)
	conn := desiredConn(t, writer)
	main := manager.Conn()
	js, err := main.JetStream()
	require.NoError(t, err)
	require.NoError(t, js.DeleteStream(messaging.StreamName("gate", streams.DeviceDesired)))
	sub, err := main.SubscribeSync(messaging.StreamSubject("gate", streams.DeviceDesired))
	require.NoError(t, err)
	require.NoError(t, messaging.ConfirmSubscribed(main))
	expired, stop := context.WithTimeout(core.WithTenant(t.Context(), gateTenant), 250*time.Millisecond)
	defer stop()
	result := p.PublishDesiredConfiguration(expired, "dev", desiredRevision())
	require.Equal(t, 1.0, testutil.ToFloat64(failures), "the writer timed out waiting for a PubAck")
	require.Equal(t, model.DesiredPublishUnknown, result)

	_, err = sub.NextMsg(time.Second)
	require.NoError(t, err)
	sent := conn.Stats().OutMsgs
	result = p.PublishDesiredConfiguration(expired, "dev", desiredRevision())
	require.Equal(t, model.DesiredNotSent, result)
	require.Equal(t, sent, conn.Stats().OutMsgs)
	require.Equal(t, 2.0, testutil.ToFloat64(failures))
}

// Replace the socket while the writer is still establishing its deadline.
// This cancellation cannot stop the request or turn its PubAck into success.
type reconnectOnDeadline struct {
	context.Context
	once      sync.Once
	reconnect func()
}

func (c *reconnectOnDeadline) Deadline() (time.Time, bool) {
	c.once.Do(c.reconnect)
	return c.Context.Deadline()
}

func TestDesiredPublishAfterReconnectBeforeRequest(t *testing.T) {
	manager, _ := startGateNats(t)
	writer, err := manager.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	conn := desiredConn(t, writer)
	p := NewDesiredConfigurationWriter(writer, nil)
	old := messaging.DevicePublishBarrier(writer)
	ctx, cancel := context.WithCancel(core.WithTenant(t.Context(), gateTenant))
	defer cancel()
	sent := conn.Stats().OutMsgs
	write := &reconnectOnDeadline{Context: ctx, reconnect: func() {
		cancel()
		require.NoError(t, conn.ForceReconnect())
		require.Eventually(t, func() bool { return conn.IsConnected() && old.Unprovable() }, 10*time.Second, time.Millisecond)
	}}
	result := p.PublishDesiredConfiguration(write, "dev", desiredRevision())
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.EqualValues(t, 1, conn.Stats().OutMsgs-sent)
	require.Equal(t, model.DesiredPublishUnknown, result)
}
