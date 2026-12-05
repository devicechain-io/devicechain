// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package adapter

import (
	"context"
	"net/url"
	"strconv"
	"testing"
	"time"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestLwm2mMappedMeasurementsSpendOnlyAtThePublishBoundary(t *testing.T) {
	const instance = "inst-1"
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, NoLog: true, NoSigs: true,
		StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second))
	t.Cleanup(srv.Shutdown)
	url, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	port, err := strconv.Atoi(url.Port())
	require.NoError(t, err)
	start := func(area string) *messaging.NatsManager {
		t.Helper()
		ms := &core.Microservice{InstanceId: instance, FunctionalArea: area, Readiness: core.NewReadinessGate()}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		ms.Readiness.MarkReadyWithoutAuthSurface()
		ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{
			Hostname: url.Hostname(), Port: uint32(port), StreamMaxMsgs: 10,
		}
		manager := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*messaging.NatsManager) error { return nil })
		require.NoError(t, manager.Initialize(t.Context()))
		require.NoError(t, manager.Start(t.Context()))
		t.Cleanup(func() { _ = manager.Stop(context.Background()) })
		return manager
	}
	resolver := start("device-management")
	_, err = resolver.NewReader(streams.InboundEvents)
	require.NoError(t, err)
	manager := start("lwm2m-ingest")
	writer, err := manager.NewWriter(streams.InboundEvents)
	require.NoError(t, err)

	var spent, refusals int
	hold := false
	emitter := NewEmitter(writer, fixedNow, "lw", true).WithLiveReadingCredits(func(tenant, scope string, n int) bool {
		require.Equal(t, "acme", tenant)
		require.Equal(t, "lwm2m", scope)
		if hold {
			refusals++
			if refusals <= 3 {
				return false
			}
		}
		spent += n
		return true
	})
	hit := &fakeGraphQL{responder: func(string, map[string]any) (any, error) { return lookupHit("dev-1"), nil }}
	ingest := NewIngester(NewRegistrar(hit, "registry", "lw-", func(tenant string) bool { return tenant != "acme" }), emitter, IngestMetrics{})
	policy := IngestPolicy{Source: "lwm2m"}
	samples := []Sample{{Name: "t", Value: 1, Time: fixedNowMs}}
	require.NoError(t, ingest.Ingest(t.Context(), "other", policy, "ep-1", samples))
	require.NoError(t, ingest.Ingest(t.Context(), "acme", policy, "ep-1", []Sample{{Name: "too-old", Value: 1, Time: 1}}))
	require.Zero(t, spent)

	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	stream := messaging.StreamName(instance, streams.InboundEvents)
	subject := messaging.ScopedSubject(instance, "acme", streams.InboundEvents)
	for range 9 {
		_, err := js.Publish(subject, []byte("held"))
		require.NoError(t, err)
	}
	manager.MeasureBackpressureForTesting(t, streams.InboundEvents)
	require.ErrorIs(t, ingest.Ingest(t.Context(), "acme", policy, "ep-1", samples), messaging.ErrStreamBackpressure)
	require.Zero(t, spent)

	require.NoError(t, js.PurgeStream(stream))
	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	info.Config.NoAck = true
	_, err = js.UpdateStream(&info.Config)
	require.NoError(t, err)
	manager.MeasureBackpressureForTesting(t, streams.InboundEvents)
	require.NoError(t, manager.Backpressure(streams.InboundEvents))
	hold = true
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	require.Error(t, ingest.Ingest(ctx, "acme", policy, "ep-1", samples))
	require.GreaterOrEqual(t, refusals, 4, "keep the same measurement through credit backpressure")
	require.Equal(t, 1, spent, "the acknowledged boundary was crossed even though the PubAck was lost")
	info, err = js.StreamInfo(stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)
}
