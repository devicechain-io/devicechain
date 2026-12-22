// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
)

// Shutdown can begin before the forward of a last delivery, or during its PubAck.
func TestStoreReportPublishSurvivesShutdown(t *testing.T) {
	m, w, _, _ := publisherBehindProxy(t, "event-sources", streams.DeviceReports)
	m.device.js = &latencyJetStream{latency: 2 * time.Second}
	for name, after := range map[string]time.Duration{"before": 0, "during": time.Second} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(orderedCtx())
				if after == 0 {
					cancel()
				} else {
					time.AfterFunc(after, cancel)
				}
				msg := Message{Value: []byte("inventory")}.WithOrigin(Origin{Stream: MqttMessageStore})
				require.NoError(t, w.WriteToDevice(ctx, "pump", msg), "shutdown abandoned a report the broker accepted")
			})
		})
	}
}

// The clock runs from the first report that waited, across later waits, and
// never without one.
func TestReportLinkNeverConnectedReachesOutageLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := &deviceLink{ready: make(chan struct{}), stop: make(chan struct{})}
		m := &NatsManager{Microservice: &core.Microservice{FunctionalArea: "event-sources"},
			outage: outagePolicy{limit: time.Hour}, device: link}
		r := &MqttStoreReader{&natsReader{nmgr: m}}
		wait := func(d time.Duration) {
			ctx, cancel := context.WithTimeout(t.Context(), d)
			defer cancel()
			require.ErrorIs(t, r.WaitForReportLink(ctx), context.DeadlineExceeded, "the report must stay held")
		}
		time.Sleep(3 * time.Hour) // sleep-ok: synctest clock, no report is waiting
		require.NoError(t, m.Microservice.Live())
		for range 179 {
			wait(20 * time.Second)
		}
		require.NoError(t, m.Microservice.Live(), "not live before the outage limit")
		wait(20 * time.Second)
		require.ErrorContains(t, m.Microservice.Live(), "device connection was never established")
	})
}

// The main connection works and the second one is refused from the start.
func TestReportLinkRefusedFirstDialMarksNotLive(t *testing.T) {
	srv := startEmbeddedServer(t)
	ms := testMicroservice(t, srv, "event-sources")
	m := NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), nil)
	m.outage = outagePolicy{limit: 300 * time.Millisecond}
	require.NoError(t, m.Initialize(t.Context()))
	t.Cleanup(func() { _ = m.ExecuteTerminate(context.Background()) })
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(closed.Addr().(*net.TCPAddr).Port)
	require.NoError(t, closed.Close())
	_, err = m.NewWriter(streams.DeviceReports)
	require.NoError(t, err, "startup must not wait for the device connection")
	require.Eventually(t, m.device.dialFailed.Load, 5*time.Second, time.Millisecond)
	require.NoError(t, ms.Live())
	r := &MqttStoreReader{&natsReader{nmgr: m}}
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		require.Error(t, r.WaitForReportLink(ctx))
		return ms.Live() != nil
	}, 5*time.Second, time.Millisecond)
	require.ErrorContains(t, ms.Live(), "device connection was never established")
	require.True(t, m.nc.IsConnected())
}
