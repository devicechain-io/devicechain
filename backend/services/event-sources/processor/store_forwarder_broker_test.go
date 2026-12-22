// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/storehold/holdtest"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// A device's QoS 1 command response, with the fail-closed store in force, reaches the
// command-responses stream's consumer ONCE, and it is the copy the store holds: the direct copy
// the broker put in the stream is skipped by the consumer (core does that for every reader of
// a direct stream), and the forwarder publishes the store copy there in its place, under the
// store's dedup id and without the gateway's header.
//
// GUARD: kills a forwarder that does not forward (the consumer would read nothing: the direct
// copy is skipped), one that forwards to the wrong subject (the device would not be the
// responder), and a consumer that reads both copies.
func TestACommandResponseReachesItsConsumerOnceFromTheStore(t *testing.T) {
	forwardsOnceFromTheStore(t, streams.CommandResponses, messaging.MqttFailClosedResponses, "command-delivery", "dev-1", `{"commandToken":"c1"}`)
}

// The same for a device report, on both topics a replaced device's unit may use. The consumer
// decides from the message whether the outgoing unit can have sent it, so the copy must say when
// the store accepted the publish, and a subject that names the unit must be forwarded at all.
func TestADeviceReportReachesItsConsumerOnceFromTheStore(t *testing.T) {
	for _, segment := range []string{"dev-1", "dev-1~42"} {
		t.Run(segment, func(t *testing.T) {
			msg := forwardsOnceFromTheStore(t, streams.DeviceReports, messaging.MqttFailClosedReports, "device-management", segment, `{"v":1}`)
			accepted, ok := messaging.DevicePublishedAt(msg)
			require.True(t, ok, "headers %v", msg.Headers)
			require.True(t, accepted.Before(msg.AppendTime), "accepted %v, forwarded %v", accepted, msg.AppendTime)
			require.WithinDuration(t, msg.AppendTime, accepted, time.Minute)
		})
	}
}

func forwardsOnceFromTheStore(t *testing.T, suffix string, kind messaging.MqttFailClosedKind, area, segment, body string) messaging.Message {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true,
		StoreDir: dctest.JetStreamStoreDir(t), NoLog: true, NoSigs: true,
		MQTT: natsserver.MQTTOpts{Host: "127.0.0.1", Port: -1}})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(15*time.Second))
	t.Cleanup(srv.Shutdown)
	mqttPort := dctest.MQTTPort(t, srv)
	u, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)

	manager := func(area string, oncreate func(*messaging.NatsManager) error) *messaging.NatsManager {
		ms := &core.Microservice{InstanceId: e2eInstance, FunctionalArea: area, Readiness: core.NewReadinessGate()}
		ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: u.Hostname(),
			Port: uint32(port), MqttFailClosed: true}
		ms.InstanceConfiguration.ApplyDefaults()
		ms.Readiness.MarkReadyWithoutAuthSurface()
		n := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), oncreate)
		n.RecordMaxDeliveries(func(*messaging.NatsManager) (messaging.MaxDeliveryFunc, error) {
			return func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
				return messaging.MaxDeliveryLettered, nil
			}, nil
		})
		require.NoError(t, n.Initialize(context.Background()))
		require.NoError(t, n.Start(context.Background()))
		t.Cleanup(func() { _ = n.Stop(context.Background()) })
		return n
	}
	var writer messaging.MessageWriter
	// The from marks are recorded on the pass after the one that creates the durables, once
	// they have settled (0 here); until then the consumer would read the direct copy as well.
	messaging.SetMqttFailClosedFromSettleForTesting(t, 0)
	es := manager("event-sources", func(n *messaging.NatsManager) error {
		for i := 0; i < 2; i++ {
			if _, err := n.ReconcileMqttFailClosed(context.Background()); err != nil {
				return err
			}
		}
		w, err := n.NewWriter(suffix)
		writer = w
		return err
	})
	var responses messaging.MessageReader
	manager(area, func(n *messaging.NatsManager) error {
		r, err := n.NewReader(suffix)
		responses = r
		return err
	})

	r, err := es.NewMqttMessageStoreReader(kind)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	f := NewStoreForwarder(nil, suffix, r, writer)
	f.Start()
	t.Cleanup(func() { f.Stop(context.Background()) })

	clientID, err := messaging.DeviceClientID(e2eInstance, e2eTenant, "dev-1")
	require.NoError(t, err)
	c := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(fmt.Sprintf("tcp://127.0.0.1:%d", mqttPort)).
		SetClientID(clientID).SetConnectTimeout(5 * time.Second))
	tok := c.Connect()
	require.True(t, tok.WaitTimeout(10*time.Second))
	require.NoError(t, tok.Error())
	t.Cleanup(func() { c.Disconnect(100) })
	pub := c.Publish(fmt.Sprintf("%s/%s/%s/%s", e2eInstance, e2eTenant, suffix, segment), 1, false, body)
	require.True(t, pub.WaitTimeout(10*time.Second))
	require.NoError(t, pub.Error())

	read := func(d time.Duration) (messaging.Message, error) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		return responses.ReadMessage(ctx)
	}
	msg, err := read(15 * time.Second)
	require.NoError(t, err, "the publish never reached its consumer")
	require.Equal(t, body, string(msg.Value))
	device, ok := messaging.ParseDeviceFromScopedSubject(msg.Subject, suffix)
	require.True(t, ok)
	require.Equal(t, segment, device, "the responder is the device the broker authorized")
	_, gateway := msg.Headers["Nmqtt-Pub"]
	require.False(t, gateway, "the consumer read the direct copy, not the store's")
	require.True(t, strings.HasPrefix(msg.Headers[nats.MsgIdHdr], e2eTenant+".m"), "no store dedup id: %v", msg.Headers)
	require.NoError(t, msg.Ack())
	_, err = read(2 * time.Second)
	require.ErrorIs(t, err, io.EOF, "the consumer read the publish twice")
	return msg
}

type reportBroker struct {
	nc                 *nats.Conn
	js                 nats.JetStreamContext
	mqttPort           int
	proxy              *dctest.TCPProxy
	es                 *messaging.NatsManager
	reports, responses messaging.MessageWriter
}

func startReportBroker(t *testing.T, ackWait time.Duration, stallDial bool, deny ...string) reportBroker {
	t.Helper()
	nc, mqttPort, _ := startGatewayWithStore(t, &natsserver.User{Username: "admin"},
		&natsserver.User{Username: "event-sources", Password: "test", Permissions: &natsserver.Permissions{
			Publish: &natsserver.SubjectPermission{Allow: []string{">"}, Deny: deny},
		}})
	js, err := nc.JetStream()
	require.NoError(t, err)
	peer, err := url.Parse(nc.ConnectedUrl())
	require.NoError(t, err)
	port, err := strconv.Atoi(peer.Port())
	require.NoError(t, err)
	proxy := dctest.StartTCPProxy(t, peer.Host)
	if stallDial {
		proxy.Drop()
	}
	ms := &core.Microservice{InstanceId: e2eInstance, FunctionalArea: "event-sources", Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: peer.Hostname(), Port: uint32(port), MqttFailClosed: true, StreamMaxBytes: e2eHot, StreamMaxBytesCold: e2eHot}
	ms.InstanceConfiguration.Infrastructure.Nats.Auth.User = "event-sources"
	ms.InstanceConfiguration.Infrastructure.Nats.Auth.Password = "test"
	ms.InstanceConfiguration.ApplyDefaults()
	ms.Readiness.MarkReadyWithoutAuthSurface()
	messaging.SetMqttFailClosedFromSettleForTesting(t, 0)
	var reports, responses messaging.MessageWriter
	es := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(n *messaging.NatsManager) error {
		for range 2 {
			if _, err := n.ReconcileMqttFailClosed(t.Context()); err != nil {
				return err
			}
		}
		var err error
		reports, err = n.NewWriter(streams.DeviceReports)
		if err != nil {
			return err
		}
		responses, err = n.NewWriter(streams.CommandResponses)
		if err != nil {
			return err
		}
		_, err = n.NewWriter(streams.InboundEvents)
		return err
	})
	es.RecordMaxDeliveries(func(*messaging.NatsManager) (messaging.MaxDeliveryFunc, error) {
		return func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
			return messaging.MaxDeliveryLettered, nil
		}, nil
	})
	es.SetAckWaitForTesting(t, ackWait)
	require.NoError(t, es.Initialize(t.Context()))
	t.Cleanup(func() { _ = es.Stop(context.Background()) })
	_, proxyPort, err := net.SplitHostPort(proxy.Addr())
	require.NoError(t, err)
	port, err = strconv.Atoi(proxyPort)
	require.NoError(t, err)
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(port)
	started := make(chan error, 1)
	go func() { started <- es.Start(t.Context()) }()
	select {
	case err := <-started:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("a stalled report dial blocked startup")
	}
	return reportBroker{nc, js, mqttPort, proxy, es, reports, responses}
}

// Only the report socket traverses the proxy. A second subscriber actively
// tries to take redeliveries: without progress acks the server would give
// the report to it even while the first forwarder was waiting.
func TestReportSurvivesDeviceLinkOutage(t *testing.T) {
	const ackWait = 450 * time.Millisecond
	b := startReportBroker(t, ackWait, true)
	es, js, proxy := b.es, b.js, b.proxy
	start := func(kind messaging.MqttFailClosedKind, suffix string, w messaging.MessageWriter) *messaging.MqttStoreReader {
		r, err := es.NewMqttMessageStoreReader(kind)
		require.NoError(t, err)
		t.Cleanup(r.Close)
		f := NewStoreForwarder(nil, suffix, r, w)
		f.progressEvery = ackWait / 3
		f.Start()
		t.Cleanup(func() { f.Stop(context.Background()) })
		return r
	}
	events, err := es.NewMqttMessageStoreReader(messaging.MqttFailClosedEvents)
	require.NoError(t, err)
	t.Cleanup(events.Close)
	r := start(messaging.MqttFailClosedReports, streams.DeviceReports, b.reports)
	responseReader := start(messaging.MqttFailClosedResponses, streams.CommandResponses, b.responses)
	dev := connectE2EDevice(t, fmt.Sprintf("tcp://127.0.0.1:%d", b.mqttPort))
	publish := func(suffix, body string) {
		tok := dev.c.Publish(fmt.Sprintf("%s/%s/%s/dev-1", e2eInstance, e2eTenant, suffix), 1, false, body)
		require.True(t, tok.WaitTimeout(5*time.Second))
		require.NoError(t, tok.Error())
	}
	publish(streams.DeviceReports, "inventory")
	require.Eventually(t, func() bool {
		ci, err := js.ConsumerInfo(messaging.MqttMessageStore, r.Durable())
		return err == nil && ci.NumAckPending == 1
	}, 3*time.Second, 10*time.Millisecond)
	ci, err := js.ConsumerInfo(messaging.MqttMessageStore, r.Durable())
	require.NoError(t, err)
	require.Equal(t, ackWait, ci.Config.AckWait)
	require.Equal(t, 5, ci.Config.MaxDeliver)
	other, err := js.PullSubscribe(ci.Config.FilterSubject, r.Durable(), nats.Bind(messaging.MqttMessageStore, r.Durable()))
	require.NoError(t, err)
	defer other.Unsubscribe()
	publish(streams.CommandResponses, "result")
	dev.publishAcked("during-outage")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	event, err := events.ReadMessage(ctx)
	require.NoError(t, err)
	require.Contains(t, string(event.Value), "during-outage")
	require.NoError(t, event.Ack())
	require.Eventually(t, func() bool {
		info, err := js.ConsumerInfo(messaging.MqttMessageStore, responseReader.Durable())
		return err == nil && info.AckFloor.Consumer == 1
	}, 3*time.Second, 10*time.Millisecond)
	_, err = other.Fetch(1, nats.MaxWait(6*ackWait))
	require.ErrorIs(t, err, nats.ErrTimeout, "report redelivered during the outage")
	ci, err = js.ConsumerInfo(messaging.MqttMessageStore, r.Durable())
	require.NoError(t, err)
	require.Equal(t, 1, ci.NumAckPending)
	require.EqualValues(t, 1, ci.Delivered.Consumer)
	require.NoError(t, es.Microservice.Live())
	proxy.Release()
	proxy.Sever()
	require.Eventually(t, func() bool {
		info, err := js.ConsumerInfo(messaging.MqttMessageStore, r.Durable())
		return err == nil && info.AckFloor.Consumer == 1 && info.NumAckPending == 0 && info.Delivered.Consumer == 1
	}, 10*time.Second, 20*time.Millisecond)
	for suffix, want := range map[string]string{streams.DeviceReports: "inventory", streams.CommandResponses: "result"} {
		stream := messaging.StreamName(e2eInstance, suffix)
		subject := messaging.DeviceScopedSubject(e2eInstance, e2eTenant, suffix, "dev-1")
		msg, err := js.GetLastMsg(stream, subject)
		require.NoError(t, err)
		require.Equal(t, want, string(msg.Data))
		require.NotEmpty(t, msg.Header.Get(nats.MsgIdHdr), "missing forwarded copy")
	}
}

type observedReports struct {
	*messaging.MqttStoreReader
	waits, checks atomic.Int32
}

func (r *observedReports) WaitForReportLink(ctx context.Context) error {
	r.waits.Add(1)
	return r.MqttStoreReader.WaitForReportLink(ctx)
}

func (r *observedReports) ReportPresent(ctx context.Context, msg messaging.Message) (bool, error) {
	r.checks.Add(1)
	return r.MqttStoreReader.ReportPresent(ctx, msg)
}

type reportWriter struct {
	messaging.MessageWriter
	before func()
}

func (w reportWriter) WriteToDevice(ctx context.Context, device string, msgs ...messaging.Message) error {
	w.before()
	return w.MessageWriter.WriteToDevice(ctx, device, msgs...)
}

const reportAckWait = 600 * time.Millisecond

type reportDelivery struct {
	reportBroker
	reader    *observedReports
	forwarder *StoreForwarder
	stream    string
	done      chan struct{}
	acked     atomic.Bool
	msg       messaging.Message
}

func fetchReport(t *testing.T, outage bool) *reportDelivery {
	t.Helper()
	return fetchFrom(t, startReportBroker(t, reportAckWait, false), outage)
}

func fetchFrom(t *testing.T, b reportBroker, outage bool) *reportDelivery {
	t.Helper()
	r, err := b.es.NewMqttMessageStoreReader(messaging.MqttFailClosedReports)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, r.WaitForReportLink(ctx))
	if outage {
		b.proxy.Drop()
		b.proxy.Sever()
		require.Eventually(t, func() bool {
			probe, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
			defer cancel()
			return r.WaitForReportLink(probe) != nil
		}, time.Second, time.Millisecond)
	}
	dev := connectE2EDevice(t, fmt.Sprintf("tcp://127.0.0.1:%d", b.mqttPort))
	tok := dev.c.Publish(fmt.Sprintf("%s/%s/%s/dev-1", e2eInstance, e2eTenant, streams.DeviceReports), 1, false, "inventory")
	require.True(t, tok.WaitTimeout(5*time.Second))
	require.NoError(t, tok.Error())
	msg, err := r.ReadMessage(ctx)
	require.NoError(t, err)
	require.NotZero(t, msg.StreamSeq)
	reader := &observedReports{MqttStoreReader: r}
	f := NewStoreForwarder(nil, streams.DeviceReports, reader, b.reports)
	f.ReportDrops = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "reports_dropped"}, []string{"reason"})
	f.progressEvery = reportAckWait / 3
	d := &reportDelivery{reportBroker: b, reader: reader, forwarder: f,
		stream: messaging.StreamName(e2eInstance, streams.DeviceReports), done: make(chan struct{})}
	d.msg = msg.WithAckCallback(func() { d.acked.Store(true) })
	go func() {
		defer close(d.done)
		f.forward(t.Context(), d.msg)
	}()
	t.Cleanup(func() { <-d.done })
	if outage {
		require.Eventually(t, func() bool { return reader.waits.Load() > 0 }, 3*time.Second, time.Millisecond, "report never held")
	}
	return d
}

func (d *reportDelivery) reconnect() {
	d.proxy.Release()
	d.proxy.Sever()
}

func (d *reportDelivery) finished(t *testing.T) {
	t.Helper()
	select {
	case <-d.done:
	case <-time.After(10 * time.Second):
		t.Fatal("forwarder did not settle the report")
	}
}

func (d *reportDelivery) settled(t *testing.T) {
	t.Helper()
	d.finished(t)
	require.True(t, d.acked.Load(), "forwarder did not acknowledge its delivery")
	require.Eventually(t, func() bool {
		ci, err := d.js.ConsumerInfo(messaging.MqttMessageStore, d.reader.Durable())
		return err == nil && ci.NumAckPending == 0 && ci.Delivered.Consumer == 1
	}, 2*time.Second, 10*time.Millisecond)
}

func (d *reportDelivery) forwardedOnce(t *testing.T) {
	t.Helper()
	d.settled(t)
	info, err := d.js.StreamInfo(d.stream)
	require.NoError(t, err)
	require.EqualValues(t, 2, info.State.Msgs, "one MQTT direct copy and exactly one forward")
	msg, err := d.js.GetMsg(d.stream, info.State.LastSeq)
	require.NoError(t, err)
	require.Equal(t, "inventory", string(msg.Data))
	require.NotEmpty(t, msg.Header.Get(nats.MsgIdHdr))
	require.Zero(t, testutil.ToFloat64(d.forwarder.ReportDrops.WithLabelValues(ReportSourceGone)))
}

func TestHeldReportPurgedBeforeReconnect(t *testing.T) {
	d := fetchReport(t, true)
	result, err := messaging.PurgeTenant(t.Context(), d.nc, e2eInstance, e2eTenant, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.PerStream[messaging.MqttMessageStore])
	require.EqualValues(t, 1, result.PerStream[d.stream])
	d.reconnect()
	d.finished(t)
	info, err := d.js.StreamInfo(d.stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs, "a purged report was republished")
	require.False(t, d.acked.Load())
	require.Equal(t, 1.0, testutil.ToFloat64(d.forwarder.ReportDrops.WithLabelValues(ReportSourceGone)))
}

func TestHeldReportForwardedOnce(t *testing.T) {
	d := fetchReport(t, true)
	d.reconnect()
	d.forwardedOnce(t)
	require.Positive(t, d.reader.checks.Load())
}

func TestHeldReportLookupError(t *testing.T) {
	const denied = "$JS.API.STREAM.MSG.GET.$MQTT_msgs"
	b := startReportBroker(t, reportAckWait, false, denied)
	refused := make(chan error, 1)
	b.es.Conn().SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
		if strings.Contains(err.Error(), denied) {
			select {
			case refused <- err:
			default:
			}
		}
	})
	d := fetchFrom(t, b, true)
	d.reconnect()
	select {
	case err := <-refused:
		require.Contains(t, strings.ToLower(err.Error()), "permissions violation")
	case <-time.After(8 * time.Second):
		t.Fatal("broker never refused the event-sources store lookup")
	}
	d.finished(t)
	require.False(t, d.acked.Load(), "a denied lookup acknowledged the report")
	info, err := d.js.StreamInfo(d.stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs, "lookup denied but a forward was stored")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	retry, err := d.reader.ReadMessage(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, retry.NumDelivered)
	require.Equal(t, d.msg.StreamSeq, retry.StreamSeq)
}

func TestConnectedReportSkipsLookup(t *testing.T) {
	d := fetchReport(t, false)
	d.forwardedOnce(t)
	require.Zero(t, d.reader.checks.Load(), "connected report made a store lookup")
}

func TestHeldReportRecheckedAfterPublishFailure(t *testing.T) {
	b := startReportBroker(t, reportAckWait, false)
	require.Eventually(t, func() bool { return messaging.DeviceConnForTesting(t, b.reports) != nil }, 3*time.Second, time.Millisecond)
	conn := messaging.DeviceConnForTesting(t, b.reports)
	var attempts atomic.Int32
	cut := make(chan struct{})
	b.reports = reportWriter{b.reports, func() {
		if attempts.Add(1) == 2 {
			// The first recovered request loses its link BEFORE enqueue.
			b.proxy.Drop()
			b.proxy.Sever()
			for conn.IsConnected() && t.Context().Err() == nil {
				time.Sleep(time.Millisecond)
			}
			close(cut)
		}
	}}
	d := fetchFrom(t, b, true)
	d.reconnect()
	select {
	case <-cut:
	case <-time.After(8 * time.Second):
		t.Fatal("second outage never started")
	}
	// Purge and reconnect independently of any further source lookup.
	_, err := messaging.PurgeTenant(t.Context(), d.nc, e2eInstance, e2eTenant, nil)
	require.NoError(t, err)
	d.reconnect()
	d.finished(t)
	info, err := d.js.StreamInfo(d.stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs, "forwarded a purged report after the second reconnect")
	require.False(t, d.acked.Load())
}

func TestHeldReportRecreatedStore(t *testing.T) {
	d := fetchReport(t, true)
	const store = messaging.MqttMessageStore
	ci, err := d.js.ConsumerInfo(store, d.reader.Durable())
	require.NoError(t, err)
	old, err := d.js.GetMsg(store, d.msg.StreamSeq)
	require.NoError(t, err)
	require.NoError(t, d.js.DeleteStream(store))
	_, err = d.js.AddStream(&nats.StreamConfig{Name: store, Subjects: []string{"$MQTT.msgs.>"}, FirstSeq: old.Sequence})
	require.NoError(t, err)
	_, err = d.js.AddConsumer(store, &ci.Config)
	require.NoError(t, err)
	sub, err := d.js.PullSubscribe(ci.Config.FilterSubject, d.reader.Durable(), nats.Bind(store, d.reader.Durable()))
	require.NoError(t, err)
	defer sub.Unsubscribe()
	ack, err := d.js.Publish(old.Subject, []byte("replacement"))
	require.NoError(t, err)
	require.Equal(t, old.Sequence, ack.Sequence)
	_, err = sub.Fetch(1, nats.MaxWait(time.Second))
	require.NoError(t, err)
	d.reconnect()
	d.finished(t)
	require.False(t, d.acked.Load(), "old delivery ACK could settle a reused sequence")
	require.NoError(t, d.es.Conn().Flush())
	again, err := sub.Fetch(1, nats.MaxWait(3*reportAckWait))
	require.NoError(t, err, "replacement was not redelivered")
	require.Equal(t, "replacement", string(again[0].Data))
	info, err := d.js.StreamInfo(d.stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs, "old report forwarded from a recreated store")
}

func TestHeldReportLostPubAck(t *testing.T) {
	b := startReportBroker(t, reportAckWait, false)
	stream := messaging.StreamName(e2eInstance, streams.DeviceReports)
	si, err := b.js.StreamInfo(stream)
	require.NoError(t, err)
	// Shorten the real duplicate window so recovery comes after it.
	si.Config.Duplicates = 100 * time.Millisecond
	_, err = b.js.UpdateStream(&si.Config)
	require.NoError(t, err)
	var attempts atomic.Int32
	b.reports = reportWriter{b.reports, func() {
		if attempts.Add(1) == 2 {
			b.proxy.DropReplies()
		}
	}}
	d := fetchFrom(t, b, true)
	d.reconnect()
	require.Eventually(t, func() bool {
		info, e := d.js.StreamInfo(stream)
		return e == nil && info.State.Msgs == 2
	}, 8*time.Second, 5*time.Millisecond, "broker never committed the forward")
	d.proxy.Drop()
	d.proxy.Sever()
	time.Sleep(2 * si.Config.Duplicates) // sleep-ok: keep the link down beyond the real broker dedup window
	d.reconnect()
	d.finished(t)
	after, err := d.js.StreamInfo(stream)
	require.NoError(t, err)
	require.EqualValues(t, 2, after.State.Msgs, "lost PubAck appended another forward after dedup expiry")
	require.False(t, d.acked.Load(), "lost PubAck was treated as success")
	require.EqualValues(t, 2, attempts.Load(), "ambiguous publish retried inline after dedup expiry")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	retry, err := d.reader.ReadMessage(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, retry.NumDelivered)
	require.Equal(t, d.msg.DedupID, retry.DedupID)
	require.NotEmpty(t, retry.DedupID)
}

func TestRejectedHeldReportReleasesReader(t *testing.T) {
	b := startReportBroker(t, reportAckWait, false)
	// Reject the forward at JetStream, then allow subsequent reports.
	d := fetchFrom(t, b, true)
	si, err := b.js.StreamInfo(d.stream)
	require.NoError(t, err)
	cfg := si.Config
	cfg.MaxMsgSize = 1
	_, err = b.js.UpdateStream(&cfg)
	require.NoError(t, err)
	d.reconnect()
	d.finished(t)
	require.False(t, d.acked.Load())
	require.True(t, time.Now().Before(d.forwarder.failUntil), "rejected report bypassed counted backoff")
	_, err = b.js.UpdateStream(&si.Config)
	require.NoError(t, err)
	// The next delivery is not pinned behind the rejected one.
	_, err = b.js.Publish("$MQTT.msgs."+d.msg.Subject, []byte("next"))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	next, err := d.reader.ReadMessage(ctx)
	require.NoError(t, err)
	require.Equal(t, "next", string(next.Value))
	time.Sleep(time.Until(d.forwarder.failUntil)) // sleep-ok: no publish is permitted during the counted backoff
	d.forwarder.forward(ctx, next)
	last, err := d.js.GetLastMsg(d.stream, d.msg.Subject)
	require.NoError(t, err)
	require.Equal(t, "next", string(last.Data))
}

// Drop the link immediately after delivery. The store remains unreachable
// a little longer, even while fresh reports can go through.
type recoveringReportReader struct {
	messaging.MessageReader
	in          chan messaging.Message
	link, store time.Time
	secondCheck func(context.Context) (bool, error)
}

func (r *recoveringReportReader) ReadMessage(ctx context.Context) (messaging.Message, error) {
	select {
	case msg := <-r.in:
		return msg, nil
	case <-ctx.Done():
		return messaging.Message{}, ctx.Err()
	}
}

func (r *recoveringReportReader) WaitForReportLink(ctx context.Context) error {
	select {
	case <-time.After(time.Until(r.link)):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *recoveringReportReader) ReportPresent(ctx context.Context, msg messaging.Message) (bool, error) {
	if r.secondCheck != nil && string(msg.Value) == "second" {
		return r.secondCheck(ctx)
	}
	if time.Now().Before(r.store) {
		return false, context.DeadlineExceeded
	}
	return true, nil
}

type recoveringReportWriter struct {
	messaging.MessageWriter
	reader *recoveringReportReader
	sent   chan string
}

func (w *recoveringReportWriter) WriteToDevice(_ context.Context, _ string, msgs ...messaging.Message) error {
	if time.Now().Before(w.reader.link) {
		return messaging.ErrDevicePublishUnavailable
	}
	w.sent <- string(msgs[0].Value)
	return nil
}

func TestFinalReportSurvivesDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &recoveringReportReader{in: make(chan messaging.Message, 2),
			link: time.Now().Add(45 * time.Second), store: time.Now().Add(50 * time.Second)}
		w := &recoveringReportWriter{reader: r, sent: make(chan string, 4)}
		f := NewStoreForwarder(nil, streams.DeviceReports, r, w)
		subject := messaging.DeviceScopedSubject(e2eInstance, e2eTenant, streams.DeviceReports, "dev-1")
		cfg := messaging.MqttFailClosedConsumerConfig(messaging.MqttFailClosedDurable{Kind: messaging.MqttFailClosedReports}, 1)
		last, ack := holdtest.Msg(subject, []byte("last"), cfg.MaxDeliver)
		r.in <- last
		f.Start()
		defer f.Stop(context.Background())
		time.Sleep(46 * time.Second)
		fresh, next := holdtest.Msg(subject, []byte("fresh"), 1)
		r.in <- fresh
		synctest.Wait()
		require.EqualValues(t, 1, next.Acked.Load(), "source lookup pinned the connected reader")
		require.Zero(t, ack.Progress.Load())
		require.Zero(t, ack.Acked.Load())
		require.Len(t, w.sent, 1, "forwarded before source proof")
		require.Equal(t, "fresh", <-w.sent)
		time.Sleep(messaging.AckWait)
		synctest.Wait()
		require.Len(t, w.sent, 1, "final report must be forwarded exactly once after recovery")
		require.Equal(t, "last", <-w.sent)
		require.EqualValues(t, 1, ack.Acked.Load())
	})
}

func TestOverlappingFinalReportsReleaseReader(t *testing.T) {
	for _, lookup := range []string{"timeout", "present", "purged"} {
		t.Run(lookup, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &recoveringReportReader{in: make(chan messaging.Message, 3),
					link: time.Now().Add(time.Second), store: time.Now().Add(time.Minute)}
				checks := 0
				r.secondCheck = func(ctx context.Context) (bool, error) {
					checks++
					if lookup == "timeout" {
						<-ctx.Done()
						return false, ctx.Err()
					}
					return lookup == "present", nil
				}
				w := &recoveringReportWriter{reader: r, sent: make(chan string, 4)}
				f := NewStoreForwarder(nil, streams.DeviceReports, r, w)
				subject := messaging.DeviceScopedSubject(e2eInstance, e2eTenant, streams.DeviceReports, "dev-1")
				first, a := holdtest.Msg(subject, []byte("first"), messaging.MaxDeliver)
				second, b := holdtest.Msg(subject, []byte("second"), messaging.MaxDeliver)
				fresh, c := holdtest.Msg(subject, []byte("fresh"), 1)
				r.in <- first
				f.Start()
				defer f.Stop(context.Background())
				time.Sleep(time.Second) // sleep-ok: reconnect while the first lookup keeps failing
				synctest.Wait()
				require.NotNil(t, f.finalDone)
				r.link = time.Now().Add(2 * time.Second)
				r.in <- second
				r.in <- fresh
				if lookup == "timeout" {
					// The reconnect and lookup share five seconds, then
					// the reader pauses for two before fetching again.
					time.Sleep(7*time.Second - time.Millisecond)
					synctest.Wait()
					require.Zero(t, c.Acked.Load(), "skipped the bounded attempt or failure pause")
					time.Sleep(time.Millisecond)
				} else {
					time.Sleep(2 * time.Second)
				}
				synctest.Wait()
				require.EqualValues(t, 1, c.Acked.Load(), "third report blocked behind the first final report's failed lookup")
				require.Zero(t, a.Acked.Load())
				if lookup == "present" {
					require.Equal(t, 2, checks, "check before sending and before acknowledging")
					require.EqualValues(t, 1, b.Acked.Load())
					require.Equal(t, "second", <-w.sent)
				} else {
					require.Equal(t, 1, checks)
					require.Zero(t, b.Acked.Load())
				}
				require.Len(t, w.sent, 1)
				require.Equal(t, "fresh", <-w.sent)
				time.Sleep(time.Minute) // sleep-ok: the first source recovers
				synctest.Wait()
				require.EqualValues(t, 1, a.Acked.Load())
				require.Len(t, w.sent, 1, "only the first report may be held for recovery")
				require.Equal(t, "first", <-w.sent)
			})
		})
	}
}

// Fetch can hand over a message after Stop has cancelled the loop.
type lateReportReader struct {
	recoveringReportReader
	msg messaging.Message
}

func (r *lateReportReader) ReadMessage(ctx context.Context) (messaging.Message, error) {
	<-ctx.Done()
	return r.msg, nil
}

func TestLastDeliveryHandedOverDuringShutdown(t *testing.T) {
	for _, tc := range []struct {
		name, suffix string
		down         bool
	}{
		{"response", streams.CommandResponses, false},
		{"report", streams.DeviceReports, false},
		{"report with the link down", streams.DeviceReports, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				msg, ack := holdtest.Msg(messaging.DeviceScopedSubject(e2eInstance, e2eTenant, tc.suffix, "dev-1"),
					[]byte("last"), messaging.MaxDeliver)
				r := &lateReportReader{msg: msg}
				if tc.down {
					r.link = time.Now().Add(time.Hour)
				}
				w := &recoveringReportWriter{reader: &r.recoveringReportReader, sent: make(chan string, 2)}
				f := NewStoreForwarder(nil, tc.suffix, r, w)
				f.Start()
				synctest.Wait()
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				f.Stop(ctx)
				require.NoError(t, ctx.Err(), "Stop ran out its deadline")
				if tc.down {
					require.Zero(t, time.Since(start), "shutdown waited for a link that is down")
					require.Empty(t, w.sent)
					require.Zero(t, ack.Acked.Load())
					return
				}
				require.Len(t, w.sent, 1, "shutdown skipped a last delivery")
				require.EqualValues(t, 1, ack.Acked.Load())
			})
		})
	}
}

// The link is back and the source check is in flight when shutdown begins.
func TestFinalReportRecoveredDuringShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &recoveringReportReader{in: make(chan messaging.Message, 1), link: time.Now().Add(time.Second)}
		r.secondCheck = func(ctx context.Context) (bool, error) {
			select {
			case <-time.After(2 * time.Second):
				return true, nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		w := &recoveringReportWriter{reader: r, sent: make(chan string, 2)}
		f := NewStoreForwarder(nil, streams.DeviceReports, r, w)
		msg, ack := holdtest.Msg(messaging.DeviceScopedSubject(e2eInstance, e2eTenant, streams.DeviceReports, "dev-1"),
			[]byte("second"), messaging.MaxDeliver)
		r.in <- msg
		f.Start()
		time.Sleep(2 * time.Second) // sleep-ok: synctest clock, one second into the source check
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		f.Stop(ctx)
		require.NoError(t, ctx.Err(), "Stop ran out its deadline")
		require.Len(t, w.sent, 1, "shutdown abandoned a last delivery with the link up")
		require.EqualValues(t, 1, ack.Acked.Load())
	})
}

// The stream has the report, but the lookup that permits its ack fails.
func TestPublishedReportRetriesLookupBeforeAck(t *testing.T) {
	const failing = 15 * time.Second
	for _, tc := range []struct {
		name    string
		recover time.Duration
		present bool
		acked   int32
		took    time.Duration
	}{
		{"recovers", failing, true, 1, failing},
		{"purged", failing, false, 0, failing},
		{"never recovers", 2 * messaging.AckWait, true, 0, messaging.AckWait},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &recoveringReportReader{link: time.Now().Add(time.Second)}
				w := &recoveringReportWriter{reader: r, sent: make(chan string, 4)}
				r.secondCheck = func(context.Context) (bool, error) {
					switch {
					case len(w.sent) == 0:
						return true, nil
					case time.Since(r.link) < tc.recover:
						return false, context.DeadlineExceeded
					}
					return tc.present, nil
				}
				f := NewStoreForwarder(nil, streams.DeviceReports, r, w)
				msg, ack := holdtest.Msg(messaging.DeviceScopedSubject(e2eInstance, e2eTenant, streams.DeviceReports, "dev-1"),
					[]byte("second"), 1)
				start := time.Now()
				f.forward(t.Context(), msg)
				require.Len(t, w.sent, 1, "published again")
				require.Equal(t, tc.acked, ack.Acked.Load())
				require.InDelta(t, tc.took.Seconds(), time.Since(start).Seconds(), 1.5)
			})
		})
	}
}
