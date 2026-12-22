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
	p.track = true
	ctx := core.WithTenant(t.Context(), gateTenant)
	bad := desiredRevision()
	bad.Document = "changed"
	require.Equal(t, model.DesiredNotSent, p.PublishDesiredConfiguration(ctx, "dev", bad).Outcome)
	require.Empty(t, writer.Devices)
	require.Equal(t, 1.0, testutil.ToFloat64(failures))

	for _, err := range []error{context.Canceled, context.DeadlineExceeded, nats.ErrTimeout, nats.ErrConnectionClosed} {
		writer.On("WriteToDevice").Return(err).Once()
		result := p.PublishDesiredConfiguration(ctx, "dev", desiredRevision())
		require.Equal(t, model.DesiredPublishUnknown, result.Outcome)
		require.True(t, result.Barrier.Unprovable(), "a writer with no known connection cannot prove exit")
	}
	require.Equal(t, 5.0, testutil.ToFloat64(failures))
	writer.AssertExpectations(t)
}

// The real writer asks for its deadline inside WriteToDevice. Replace the
// socket at that point, before the caller can observe the write's result.
type reconnectOnDeadline struct {
	context.Context
	once      sync.Once
	reconnect func()
}

func (c *reconnectOnDeadline) Deadline() (time.Time, bool) {
	c.once.Do(c.reconnect)
	return c.Context.Deadline()
}

func TestDesiredBarrierCapturedBeforePublish(t *testing.T) {
	manager, _ := startGateNats(t)
	writer, err := manager.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	p := NewDesiredConfigurationWriter(writer, nil)
	p.track = true
	conn := manager.Conn()
	ctx, cancel := context.WithCancel(core.WithTenant(t.Context(), gateTenant))
	defer cancel()
	before := messaging.DevicePublishBarrier(writer)
	write := &reconnectOnDeadline{Context: ctx, reconnect: func() {
		cancel()
		require.NoError(t, conn.ForceReconnect())
		require.Eventually(t, func() bool { return conn.IsConnected() && before.Unprovable() }, 10*time.Second, time.Millisecond)
	}}
	result := p.PublishDesiredConfiguration(write, "dev", desiredRevision())
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Equal(t, model.DesiredPublishUnknown, result.Outcome)
	require.True(t, before == result.Barrier, "the returning socket did not own the original attempt")
	probe, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	require.True(t, messaging.DevicePublishBarrier(writer).Clear(probe))
	require.False(t, result.Barrier.Clear(probe))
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
	return manager.Conn(), writer
}

func TestDesiredPublishOffNoExtraRPCOrFlush(t *testing.T) {
	wire := &desiredWireLog{}
	_, srv := startGateNatsServer(t, wire)
	conn, writer := isolatedDesiredWriter(t, srv)
	failures := prometheus.NewCounter(prometheus.CounterOpts{Name: "desired_failures"})
	p := NewDesiredConfigurationWriter(writer, failures)
	require.False(t, p.track)
	require.NoError(t, conn.FlushTimeout(5*time.Second))
	baseline := wire.pings.Load()
	require.Positive(t, baseline)
	before := conn.Stats().OutMsgs
	ctx := core.WithTenant(t.Context(), gateTenant)
	require.Equal(t, model.DesiredSentAndFlushed, p.PublishDesiredConfiguration(ctx, "dev", desiredRevision()).Outcome)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	result := p.PublishDesiredConfiguration(cancelled, "dev", desiredRevision())
	require.Equal(t, model.DesiredPublishUnknown, result.Outcome)
	require.Zero(t, result.Barrier)
	require.Equal(t, 0.0, testutil.ToFloat64(failures), "cancellation did not fail the acknowledged write")
	expired, stop := context.WithTimeout(ctx, 0)
	defer stop()
	require.Equal(t, model.DesiredPublishUnknown, p.PublishDesiredConfiguration(expired, "dev", desiredRevision()).Outcome)
	require.Equal(t, 1.0, testutil.ToFloat64(failures), "writer deadline still counted")
	require.EqualValues(t, 2, conn.Stats().OutMsgs-before, "only the two original publishes")
	require.Equal(t, baseline, wire.pings.Load(), "no flush on either path")
}

// A write the real writer refuses is unknown, and the socket captured before
// it stays on the result: dropping it would let settlement treat the failed
// write as one no connection could still send.
func TestDesiredBarrierSurvivesRealWriterFailure(t *testing.T) {
	manager, _ := startGateNats(t)
	writer, err := manager.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	failures := prometheus.NewCounter(prometheus.CounterOpts{Name: "desired_failures"})
	p := NewDesiredConfigurationWriter(writer, failures)
	p.track = true
	before := messaging.DevicePublishBarrier(writer)
	require.False(t, before.Unprovable(), "a live connection owns its barrier")
	expired, stop := context.WithTimeout(core.WithTenant(t.Context(), gateTenant), 0)
	defer stop()
	result := p.PublishDesiredConfiguration(expired, "dev", desiredRevision())
	require.Equal(t, 1.0, testutil.ToFloat64(failures), "the writer itself refused the publish")
	require.Equal(t, model.DesiredPublishUnknown, result.Outcome)
	require.True(t, before == result.Barrier, "the failed write kept the barrier captured before it")
}
