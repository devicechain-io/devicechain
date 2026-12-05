// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

type quotaCaptureWriter struct {
	messaging.OrderedWriter
	settled chan error
}

func (w quotaCaptureWriter) Publish(ctx context.Context, msg messaging.Message, done func(error)) {
	w.OrderedWriter.Publish(ctx, msg, func(err error) {
		done(err)
		w.settled <- err
	})
}

func TestMqttAndGatewayCaptureSpendOnlyAtThePublishBoundary(t *testing.T) {
	const tenant, device, source = "acme", "sensor-001", "capture"
	for _, route := range []struct{ name, subject string }{
		{"device", messaging.DeviceEventsSubject(testInstance, tenant, device)},
		{"gateway", messaging.GatewayDeviceSubject(testInstance, tenant, "gw-1", device, messaging.SegmentEvents)},
	} {
		t.Run(route.name, func(t *testing.T) {
			nc, port, _ := startGatewayWithStore(t)
			u, err := url.Parse(nc.ConnectedUrl())
			require.NoError(t, err)
			natsPort, err := strconv.Atoi(u.Port())
			require.NoError(t, err)
			js, err := nc.JetStream()
			require.NoError(t, err)
			ms := &core.Microservice{InstanceId: testInstance, FunctionalArea: "event-sources", Readiness: core.NewReadinessGate()}
			ms.UseMetricsRegistry(prometheus.NewRegistry())
			ms.Readiness.MarkReadyWithoutAuthSurface()
			ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{
				Hostname: u.Hostname(), Port: uint32(natsPort), StreamMaxMsgs: 10,
			}
			manager := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*messaging.NatsManager) error { return nil })
			require.NoError(t, manager.Initialize(t.Context()))
			require.NoError(t, manager.Start(t.Context()))
			t.Cleanup(func() { _ = manager.Stop(context.Background()) })
			writer, err := NewInboundWriter(manager, 4)
			require.NoError(t, err)
			t.Cleanup(writer.Close)
			outcomes := make(chan error, 8)
			decodeFailures := make(chan error, 4)
			var spent atomic.Int64
			src := NewGatewayJetStreamSource(ms, source, NewJsonDecoder(nil), func(string, []byte) {},
				func(id, tenant string, e *model.UnresolvedEvent, payload interface{}, dedup string) (context.Context, messaging.Message, bool) {
					ctx, msg, ok := benchInboundMessage(id, tenant, e, payload, dedup)
					return ctx, msg.WithLiveReadingDebit(e.LiveReadingCredit), ok
				},
				func(_, _ string, _ []byte, err error) error { decodeFailures <- err; return nil },
				nil, admitAllReadings, nil)
			src.UseLiveReadingCredits(func(t, s string, n int) error {
				if t != tenant || s != source {
					return messaging.ErrLiveReadingCredit
				}
				spent.Add(int64(n))
				return nil
			}, nil)
			require.NoError(t, src.Initialize(t.Context()))
			src.SetReader(captureReader(t, nc, "quota-consumer"))
			src.SetWriter(quotaCaptureWriter{OrderedWriter: writer, settled: outcomes})
			require.NoError(t, src.Start(t.Context()))
			t.Cleanup(func() { _ = src.Stop(context.Background()) })

			stream := messaging.StreamName(testInstance, streams.InboundEvents)
			_, err = js.AddConsumer(stream, &nats.ConsumerConfig{
				Durable:   messaging.ReaderDurableName(testInstance, "device-management", streams.InboundEvents),
				AckPolicy: nats.AckExplicitPolicy,
			})
			require.NoError(t, err)
			opts := mqtt.NewClientOptions().AddBroker(fmt.Sprintf("tcp://127.0.0.1:%d", port)).
				SetClientID("quota-device").SetAutoReconnect(false)
			device := mqtt.NewClient(opts)
			connect := device.Connect()
			require.True(t, connect.WaitTimeout(10*time.Second))
			require.NoError(t, connect.Error())
			t.Cleanup(func() { device.Disconnect(100) })
			topic := messaging.SubjectToMqttTopic(route.subject)
			publish := func(body string) {
				t.Helper()
				token := device.Publish(topic, 1, false, []byte(body))
				require.True(t, token.WaitTimeout(10*time.Second))
				require.NoError(t, token.Error())
			}
			wait := func(out <-chan error) error {
				t.Helper()
				select {
				case err := <-out:
					return err
				case <-time.After(20 * time.Second):
					t.Fatal("capture publish did not settle")
					return nil
				}
			}
			publish("{")
			require.Error(t, wait(decodeFailures))
			publish(measurementWith(credentialBodies["all three"]))
			require.ErrorIs(t, wait(decodeFailures), model.ErrCredentialInMqttBody)
			require.Zero(t, spent.Load())

			for range 9 {
				_, err := js.Publish(messaging.ScopedSubject(testInstance, tenant, streams.InboundEvents), []byte("held"))
				require.NoError(t, err)
			}
			manager.MeasureBackpressureForTesting(t, streams.InboundEvents)
			publish(measurementWith(""))
			require.ErrorIs(t, wait(outcomes), messaging.ErrStreamBackpressure)
			require.Zero(t, spent.Load())

			require.NoError(t, js.PurgeStream(stream))
			info, err := js.StreamInfo(stream)
			require.NoError(t, err)
			info.Config.NoAck = true
			_, err = js.UpdateStream(&info.Config)
			require.NoError(t, err)
			manager.MeasureBackpressureForTesting(t, streams.InboundEvents)
			require.NoError(t, manager.Backpressure(streams.InboundEvents))
			publish(measurementWith(""))
			require.Error(t, wait(outcomes))
			require.EqualValues(t, 1, spent.Load(), "the ambiguous capture publish spends a shared credit")
			info, err = js.StreamInfo(stream)
			require.NoError(t, err)
			require.EqualValues(t, 1, info.State.Msgs)
		})
	}
}
