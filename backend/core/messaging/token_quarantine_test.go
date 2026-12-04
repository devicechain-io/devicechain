// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestTokenReuseDrainKeepsTheDeviceCut(t *testing.T) {
	b := startGuardBroker(t)
	manager := failClosedManager(t, b.nc, b.js, guardInstance, true)
	_, err := b.js.AddStream(guardStoreConfig(nats.DiscardNew, guardCap, 1))
	require.NoError(t, err)
	events := fcDurable(t, guardInstance, MqttFailClosedEvents)
	require.NoError(t, guardAddDurable(b.js, events.Name, events.Filter, 1))
	pull, err := b.js.PullSubscribe("", events.Name, nats.Bind(MqttMessageStore, events.Name))
	require.NoError(t, err)
	old := mqttMsgsSubjectPrefix + GatewayEventsSubject(guardInstance, guardTenant, "gateway", "child")
	other := mqttMsgsSubjectPrefix + GatewayEventsSubject(guardInstance, "other-tenant", "gateway", "child")
	_, err = b.js.Publish(other, []byte("other tenant"))
	require.NoError(t, err)
	_, err = b.js.Publish(old, []byte("before deletion"))
	require.NoError(t, err)
	seq, epoch, err := manager.TokenReuseMQTTBarrier(context.Background())
	require.NoError(t, err)
	require.NotZero(t, seq)
	_, err = b.js.Publish(old, []byte("between sweeps"))
	require.NoError(t, err)
	seq, epoch, err = manager.TokenReuseMQTTBarrier(context.Background())
	require.NoError(t, err)
	drained := func() (bool, error) {
		return manager.TokenReuseMQTTDrained(context.Background(), guardTenant, "child", seq, epoch)
	}
	done, err := drained()
	require.NoError(t, err)
	require.False(t, done)
	messages, err := pull.Fetch(3, nats.MaxWait(time.Second))
	require.NoError(t, err)
	require.Len(t, messages, 3)
	require.Equal(t, "before deletion", string(messages[1].Data))
	require.NoError(t, messages[1].AckSync())
	done, err = drained()
	require.NoError(t, err)
	require.False(t, done, "a gateway publish past the first cut is still queued")
	require.Equal(t, "between sweeps", string(messages[2].Data))
	require.NoError(t, messages[2].AckSync())
	require.Eventually(t, func() bool {
		done, err := drained()
		return err == nil && done
	}, time.Second, 20*time.Millisecond)
}

func TestTokenReuseReadsLiveMaxAgeAndCountsTheSplitRetry(t *testing.T) {
	b := startGuardBroker(t)
	manager := failClosedManager(t, b.nc, b.js, guardInstance, false)
	ages := map[string]time.Duration{
		streams.DeviceEventsCapture: time.Hour,
		streams.InboundEvents:       3 * time.Hour,
		streams.IntegrationUplinks:  4 * time.Hour,
		streams.DeviceReports:       8 * time.Hour,
	}
	for suffix, age := range ages {
		name := StreamName(guardInstance, suffix)
		_, err := b.js.AddStream(&nats.StreamConfig{Name: name, Subjects: []string{suffix}, MaxAge: age})
		require.NoError(t, err)
	}
	bound, err := manager.TokenReuseWindow(context.Background(), guardTenant)
	require.NoError(t, err)
	require.Equal(t, 9*time.Hour, bound)
	info, err := b.js.StreamInfo(StreamName(guardInstance, streams.InboundEvents))
	require.NoError(t, err)
	info.Config.MaxAge = 5 * time.Hour
	_, err = b.js.UpdateStream(&info.Config)
	require.NoError(t, err)
	bound, err = manager.TokenReuseWindow(context.Background(), guardTenant)
	require.NoError(t, err)
	require.Equal(t, 11*time.Hour, bound)
}

// A stage drains when every declared reader has acknowledged through the cut; a message
// appended after the cut does not hold it, a stream with no reader proves nothing, and a cut on a
// stream that was since replaced must be taken again.
func TestTokenReuseStageDrainsAtTheReadersAckFloor(t *testing.T) {
	b := startGuardBroker(t)
	manager := failClosedManager(t, b.nc, b.js, guardInstance, false)
	capture := StreamName(guardInstance, streams.DeviceEventsCapture)
	_, err := b.js.AddStream(&nats.StreamConfig{Name: capture, Subjects: []string{"capture.>"}, MaxAge: time.Hour})
	require.NoError(t, err)
	_, err = b.js.Publish("capture.a", []byte("queued before deletion"))
	require.NoError(t, err)
	_, err = b.js.Publish("capture.b", []byte("also queued"))
	require.NoError(t, err)

	cut, err := manager.TokenReuseStageCut(context.Background(), 0)
	require.NoError(t, err)
	require.Equal(t, uint64(2), cut[capture].LastSeq)
	drained, err := manager.TokenReuseStageDrained(context.Background(), cut)
	require.NoError(t, err)
	require.False(t, drained, "no reader has read the stream: nothing is proved")

	durable := DurableName(guardInstance, "event-sources", streams.DeviceEventsCapture)
	require.Contains(t, DeclaredDurables(guardInstance, streams.DeviceEventsCapture, streams.ReadersOf(streams.DeviceEventsCapture)[0]), durable)
	_, err = b.js.AddConsumer(capture, &nats.ConsumerConfig{Durable: durable, AckPolicy: nats.AckExplicitPolicy})
	require.NoError(t, err)
	pull, err := b.js.PullSubscribe("", durable, nats.Bind(capture, durable))
	require.NoError(t, err)
	_, err = b.js.Publish("capture.c", []byte("after the cut"))
	require.NoError(t, err)
	messages, err := pull.Fetch(3, nats.MaxWait(time.Second))
	require.NoError(t, err)
	require.Len(t, messages, 3)
	require.NoError(t, messages[0].AckSync())
	drained, err = manager.TokenReuseStageDrained(context.Background(), cut)
	require.NoError(t, err)
	require.False(t, drained, "the second queued message is not acknowledged")
	require.NoError(t, messages[1].AckSync())
	require.Eventually(t, func() bool {
		drained, err := manager.TokenReuseStageDrained(context.Background(), cut)
		return err == nil && drained
	}, 2*time.Second, 20*time.Millisecond, "a message appended after the cut must not hold the stage")

	require.NoError(t, b.js.DeleteStream(capture))
	_, err = b.js.AddStream(&nats.StreamConfig{Name: capture, Subjects: []string{"capture.>"}, MaxAge: time.Hour})
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		_, err = b.js.Publish("capture.a", []byte("new stream"))
		require.NoError(t, err)
	}
	_, err = manager.TokenReuseStageDrained(context.Background(), cut)
	require.ErrorIs(t, err, ErrTokenReuseCutReplaced)
}

// A reader whose durable does not exist is passed over beside one that does: device reports are
// read by device-management and by the opt-in update-management.
func TestTokenReuseStagePassesOverAnUndeployedReader(t *testing.T) {
	b := startGuardBroker(t)
	manager := failClosedManager(t, b.nc, b.js, guardInstance, false)
	for _, suffix := range TokenReuseDrainStages[1] {
		_, err := b.js.AddStream(&nats.StreamConfig{Name: StreamName(guardInstance, suffix), Subjects: []string{suffix + ".>"}, MaxAge: time.Hour})
		require.NoError(t, err)
		_, err = b.js.Publish(suffix+".x", []byte("queued"))
		require.NoError(t, err)
	}
	cut, err := manager.TokenReuseStageCut(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, cut, 2)
	for _, suffix := range TokenReuseDrainStages[1] {
		name, durable := StreamName(guardInstance, suffix), DurableName(guardInstance, "device-management", suffix)
		_, err = b.js.AddConsumer(name, &nats.ConsumerConfig{Durable: durable, AckPolicy: nats.AckExplicitPolicy})
		require.NoError(t, err)
		pull, err := b.js.PullSubscribe("", durable, nats.Bind(name, durable))
		require.NoError(t, err)
		messages, err := pull.Fetch(1, nats.MaxWait(time.Second))
		require.NoError(t, err)
		require.NoError(t, messages[0].AckSync())
	}
	require.Eventually(t, func() bool {
		drained, err := manager.TokenReuseStageDrained(context.Background(), cut)
		return err == nil && drained
	}, 2*time.Second, 20*time.Millisecond)
}
