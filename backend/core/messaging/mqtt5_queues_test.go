// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"fmt"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

const (
	queueInstance   = "inst-q"
	queueGeneration = "1"
)

func queueBroker(t *testing.T) (*nats.Conn, nats.JetStreamContext) {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true,
		StoreDir: dctest.JetStreamStoreDir(t)})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := testJetStream(nc)
	require.NoError(t, err)
	return nc, js
}

var testQueueLimits = MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}

func TestMQTT5QueueDeliveryIDUsesDurableRecordIdentity(t *testing.T) {
	id := MQTT5QueueDeliveryID("acme", "1", MQTT5LaneEvents, 12)
	require.NotEmpty(t, id)
	require.Equal(t, id, MQTT5QueueDeliveryID("acme", "1", MQTT5LaneEvents, 12))
	require.NotEqual(t, id, MQTT5QueueDeliveryID("other", "1", MQTT5LaneEvents, 12))
	require.NotEqual(t, id, MQTT5QueueDeliveryID("acme", "2", MQTT5LaneEvents, 12))
	require.NotEqual(t, id, MQTT5QueueDeliveryID("acme", "1", MQTT5LaneReports, 12))
	require.NotEqual(t, id, MQTT5QueueDeliveryID("acme", "1", MQTT5LaneEvents, 13))
	require.Empty(t, MQTT5QueueDeliveryID("acme", "1", MQTT5LaneEvents, 0))
	require.Empty(t, MQTT5QueueDeliveryID("acme", "01", MQTT5LaneEvents, 12))
	require.Empty(t, MQTT5QueueDeliveryID("acme", "1", MQTT5LaneCount, 12))
	require.Empty(t, MQTT5QueueDeliveryID("", "1", MQTT5LaneEvents, 12))
}

// provisionQueues runs the hook's reconcile, as the broker-admin Job does.
func provisionQueues(t *testing.T, js nats.JetStreamContext, limits MQTT5QueueLimits) {
	t.Helper()
	require.NoError(t, ReconcileMQTT5Topology(t.Context(), js, queueInstance, queueGeneration, limits, func(string, string, string) {}))
}

func queueTarget(t *testing.T, subject string) MQTT5QueueTarget {
	t.Helper()
	target, ok := MQTT5QueueFor(queueInstance, queueGeneration, subject, true)
	require.True(t, ok, subject)
	return target
}

func TestMQTT5QueueSubjectsMapEveryEnabledRouteReversibly(t *testing.T) {
	i, g := queueInstance, queueGeneration
	cases := []struct {
		subject string
		lane    MQTT5Lane
	}{
		{DeviceEventsSubject(i, "acme", "sensor-1"), MQTT5LaneEvents},
		{GatewayDeviceSubject(i, "acme", "gw-1", "child-1", SegmentEvents), MQTT5LaneEvents},
		{DeviceUplinkSubject(i, "acme", "sensor-1"), MQTT5LaneRawUplinks},
		{DeviceScopedSubject(i, "acme", SubjectCommandResponses, "sensor-1"), MQTT5LaneResponses},
		{DeviceScopedSubject(i, "acme", SubjectDeviceReports, "sensor-1"), MQTT5LaneReports},
	}
	for _, c := range cases {
		target, ok := MQTT5QueueFor(i, g, c.subject, true)
		require.Truef(t, ok, "%s has a queue", c.subject)
		require.Equal(t, c.lane, target.Lane, c.subject)
		require.Equal(t, MQTT5QueueStream(i, g, c.lane), target.Stream)
		require.True(t, natsSubjectMatches(MQTT5QueueRoot(i, c.lane), target.Subject), "the lane's stream captures it")
		require.True(t, natsSubjectMatches(MQTT5QueueTenantFilter(i, c.lane, "acme"), target.Subject), "a tenant purge reaches it")
		require.False(t, natsSubjectMatches(MQTT5QueueTenantFilter(i, c.lane, "other"), target.Subject))
		matched := false
		for _, p := range MQTT5QueuePublishSubjects(i, c.lane) {
			matched = matched || natsSubjectMatches(p, target.Subject)
		}
		require.True(t, matched, "the listener's queue grant for the lane admits it")
		original, ok := MQTT5QueueOriginal(i, c.lane, target.Subject)
		require.True(t, ok)
		require.Equal(t, c.subject, original)
		require.GreaterOrEqual(t, len(c.subject), MQTT5QueueMinPublishSubject(i, c.lane))
	}
	_, ok := MQTT5QueueFor(i, g, DeviceUplinkSubject(i, "acme", "sensor-1"), false)
	require.False(t, ok, "raw uplinks are refused while they are off")
	_, ok = MQTT5QueueFor(i, g, DeviceEventsSubject("other", "acme", "sensor-1"), true)
	require.False(t, ok, "another instance's subject")
	_, ok = MQTT5QueueFor(i, g, DeviceScopedSubject(i, "acme", SubjectDeviceCommands, "sensor-1"), true)
	require.False(t, ok, "a downlink route is not an uplink")
	require.NotEqual(t, MQTT5QueueStream(i, "1", MQTT5LaneEvents), MQTT5QueueStream(i, "2", MQTT5LaneEvents),
		"a new activation generation never reuses a queue name")
	for _, bad := range []string{"", "0", "01", "-1", "1.0", "x"} {
		require.Error(t, CheckMQTT5Generation(bad), bad)
	}
}

// natsSubjectMatches is a test-only NATS matcher supporting "*" and a trailing ">".
func natsSubjectMatches(pattern, subject string) bool {
	if len(pattern) > 1 && pattern[len(pattern)-1] == '>' {
		prefix := pattern[:len(pattern)-1]
		return len(subject) > len(prefix) && subject[:len(prefix)] == prefix
	}
	return storeSubjectMatches(pattern, subject)
}

// appendQueue publishes as the listener does: expecting the lane's stream.
func appendQueue(t *testing.T, js nats.JetStreamContext, target MQTT5QueueTarget, payload string) *nats.PubAck {
	t.Helper()
	ack, err := js.PublishMsg(&nats.Msg{Subject: target.Subject, Data: []byte(payload)}, nats.ExpectStream(target.Stream))
	require.NoError(t, err)
	require.Equal(t, target.Stream, ack.Stream)
	require.NotZero(t, ack.Sequence)
	return ack
}

func readerFetch(t *testing.T, js nats.JetStreamContext, lane MQTT5Lane, n int) []*nats.Msg {
	t.Helper()
	durable := MQTT5QueueDurable(queueInstance, queueGeneration, lane)
	sub, err := js.PullSubscribe("", durable, nats.Bind(MQTT5QueueStream(queueInstance, queueGeneration, lane), durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	var got []*nats.Msg
	deadline := time.Now().Add(5 * time.Second)
	for len(got) < n && time.Now().Before(deadline) {
		msgs, err := sub.Fetch(n-len(got), nats.MaxWait(time.Second))
		if err != nil && err != nats.ErrTimeout {
			require.NoError(t, err)
		}
		got = append(got, msgs...)
	}
	return got
}

// recreateReader stands in for the operator resolving a reader incident: the hook never does it.
func recreateReader(t *testing.T, js nats.JetStreamContext, lane MQTT5Lane) {
	t.Helper()
	_, err := js.AddConsumer(MQTT5QueueStream(queueInstance, queueGeneration, lane),
		MQTT5QueueReaderConfig(queueInstance, queueGeneration, lane))
	require.NoError(t, err)
}

// 🔴 THE r4 SCENARIO. A record the listener would have PUBACKed (a matching PubAck from the
// lane's queue) survives deletion of the ONLY reader — with records unread AND records fetched
// but not ACKed — and a reader created afterwards recovers every one of them, in order.
func TestMQTT5QueueRetainsAcceptedRecordsThroughDeletionOfItsOnlyReader(t *testing.T) {
	_, js := queueBroker(t)
	provisionQueues(t, js, testQueueLimits)
	target := queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "sensor-1"))
	const n = 6
	for k := range n {
		appendQueue(t, js, target, fmt.Sprintf("m%d", k))
	}
	inFlight := readerFetch(t, js, MQTT5LaneEvents, 2) // fetched, never ACKed
	require.Len(t, inFlight, 2)

	require.NoError(t, js.DeleteConsumer(target.Stream, MQTT5QueueDurable(queueInstance, queueGeneration, MQTT5LaneEvents)))
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, n, info.State.Msgs, "deleting the only reader removed accepted records")

	recreateReader(t, js, MQTT5LaneEvents)
	got := readerFetch(t, js, MQTT5LaneEvents, n)
	require.Len(t, got, n, "a reader created afterwards recovers every retained record")
	for k, m := range got {
		require.Equal(t, fmt.Sprintf("m%d", k), string(m.Data))
		original, ok := MQTT5QueueOriginal(queueInstance, MQTT5LaneEvents, m.Subject)
		require.True(t, ok)
		require.Equal(t, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), original)
		require.NoError(t, m.AckSync())
	}
	info, err = js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs, "the reader's ACK is what reclaims a record")
}

// 🔴 NEGATIVE CONTROL for the test above: the same steps against an InterestPolicy stream — the
// shape of the gateway store the Preview used to PUBACK from — lose the record. Without this, the
// retention test could pass on a broker that simply never cleans up.
func TestInterestStoreLosesARecordWhenItsOnlyReaderIsDeleted(t *testing.T) {
	_, js := queueBroker(t)
	cfg := MQTT5QueueConfig(queueInstance, queueGeneration, MQTT5LaneEvents, testQueueLimits)
	cfg.Retention = nats.InterestPolicy
	_, err := js.AddStream(cfg)
	require.NoError(t, err)
	reader := MQTT5QueueReaderConfig(queueInstance, queueGeneration, MQTT5LaneEvents)
	_, err = js.AddConsumer(cfg.Name, reader)
	require.NoError(t, err)
	target := queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "sensor-1"))
	appendQueue(t, js, target, "acknowledged")
	info, err := js.StreamInfo(cfg.Name)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs, "premise: the append was stored and PubAcked")

	require.NoError(t, js.DeleteConsumer(cfg.Name, reader.Durable))
	require.Eventually(t, func() bool {
		info, err := js.StreamInfo(cfg.Name)
		return err == nil && info.State.Msgs == 0
	}, 5*time.Second, 20*time.Millisecond, "an interest stream drops the last-interest record")
}

func TestMQTT5QueueRefusesWhenFullAndKeepsTheAcceptedPrefix(t *testing.T) {
	_, js := queueBroker(t)
	provisionQueues(t, js, MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 3, Replicas: 1})
	target := queueTarget(t, DeviceScopedSubject(queueInstance, "acme", SubjectDeviceReports, "sensor-1"))
	for k := range 3 {
		appendQueue(t, js, target, fmt.Sprintf("r%d", k))
	}
	_, err := js.PublishMsg(&nats.Msg{Subject: target.Subject, Data: []byte("over")}, nats.ExpectStream(target.Stream))
	require.Error(t, err, "a full queue must refuse, never evict")
	require.ErrorContains(t, err, "maximum messages")
	got := readerFetch(t, js, MQTT5LaneReports, 3)
	require.Len(t, got, 3)
	for k, m := range got {
		require.Equal(t, fmt.Sprintf("r%d", k), string(m.Data), "the accepted prefix survives the refusal")
	}

	_, js2 := queueBroker(t)
	provisionQueues(t, js2, MQTT5QueueLimits{MaxBytes: 4 << 10, MaxMsgs: 100, Replicas: 1})
	appendQueue(t, js2, target, "small")
	_, err = js2.PublishMsg(&nats.Msg{Subject: target.Subject, Data: make([]byte, 8<<10)}, nats.ExpectStream(target.Stream))
	require.ErrorContains(t, err, "maximum bytes")
}

// The broker enforces the one-reader shape: a work queue refuses a second unfiltered reader and a
// reader that would skip retained records.
func TestMQTT5QueueRefusesOverlappingAndDeliverNewReaders(t *testing.T) {
	_, js := queueBroker(t)
	provisionQueues(t, js, testQueueLimits)
	stream := MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneEvents)
	second := MQTT5QueueReaderConfig(queueInstance, queueGeneration, MQTT5LaneEvents)
	second.Durable = "overlapping"
	_, err := js.AddConsumer(stream, second)
	require.Error(t, err, "an overlapping reader on a work queue")
	require.NoError(t, js.DeleteConsumer(stream, MQTT5QueueDurable(queueInstance, queueGeneration, MQTT5LaneEvents)))
	late := MQTT5QueueReaderConfig(queueInstance, queueGeneration, MQTT5LaneEvents)
	late.DeliverPolicy = nats.DeliverNewPolicy
	_, err = js.AddConsumer(stream, late)
	require.Error(t, err, "a reader that skips retained records on a work queue")
}

// A queue present before the hook runs (a first activation interrupted partway) that does not hold
// the contract is refused, never adopted or converted.
func TestMQTT5TopologyRefusesEveryDriftThatCouldDiscardAnAcceptedRecord(t *testing.T) {
	drifts := map[string]func(*nats.StreamConfig){
		"interest retention": func(c *nats.StreamConfig) { c.Retention = nats.InterestPolicy },
		"limits retention":   func(c *nats.StreamConfig) { c.Retention = nats.LimitsPolicy },
		"memory storage":     func(c *nats.StreamConfig) { c.Storage = nats.MemoryStorage },
		"discard old":        func(c *nats.StreamConfig) { c.Discard, c.DiscardNewPerSubject = nats.DiscardOld, false },
		"record age":         func(c *nats.StreamConfig) { c.MaxAge = time.Hour },
		"per-subject cap":    func(c *nats.StreamConfig) { c.MaxMsgsPerSubject = 5 },
		"message TTL":        func(c *nats.StreamConfig) { c.AllowMsgTTL = true },
		"rollups":            func(c *nats.StreamConfig) { c.AllowRollup = true },
		"deletes":            func(c *nats.StreamConfig) { c.DenyDelete = false },
		"unbounded bytes":    func(c *nats.StreamConfig) { c.MaxBytes = -1 },
		"unbounded messages": func(c *nats.StreamConfig) { c.MaxMsgs = -1 },
		"foreign owner": func(c *nats.StreamConfig) {
			c.Metadata = map[string]string{mqtt5QueueOwnerKey: "other", mqtt5QueueGenerationKey: queueGeneration}
		},
		"other generation": func(c *nats.StreamConfig) {
			c.Metadata = map[string]string{mqtt5QueueOwnerKey: queueInstance, mqtt5QueueGenerationKey: "2"}
		},
		"extra subject": func(c *nats.StreamConfig) {
			c.Subjects = append(c.Subjects, "$DC."+queueInstance+".elsewhere.>")
		},
	}
	for name, drift := range drifts {
		t.Run(name, func(t *testing.T) {
			_, js := queueBroker(t)
			cfg := MQTT5QueueConfig(queueInstance, queueGeneration, MQTT5LaneResponses, testQueueLimits)
			drift(cfg)
			_, err := js.AddStream(cfg)
			require.NoError(t, err)
			before, err := js.StreamInfo(cfg.Name)
			require.NoError(t, err)
			err = ReconcileMQTT5Topology(t.Context(), js, queueInstance, queueGeneration, testQueueLimits, func(string, string, string) {})
			require.ErrorIs(t, err, errMQTT5Queue)
			after, err := js.StreamInfo(cfg.Name)
			require.NoError(t, err)
			require.Equal(t, before.Config, after.Config, "the drifted queue is left as it is")
			_, err = js.StreamInfo(KvStreamName(MQTT5WorkerBucket(queueInstance, queueGeneration)))
			require.ErrorIs(t, err, nats.ErrStreamNotFound, "a refused generation is not completed")
		})
	}
}

func TestMQTT5TopologyRequiresBothCaps(t *testing.T) {
	_, js := queueBroker(t)
	for _, limits := range []MQTT5QueueLimits{{MaxBytes: 1 << 20}, {MaxMsgs: 10}} {
		require.ErrorIs(t, ReconcileMQTT5Topology(t.Context(), js, queueInstance, queueGeneration, limits,
			func(string, string, string) {}), errMQTT5Queue)
	}
}

// A reader that is not the contract's (headers only, filtered, a replica count of its own that
// would not follow its queue's) is refused and left alone: the
// redesign drops "replace a drifted reader", since a replacement under the same name is exactly
// what let a stale ACK land on a new incarnation.
func TestMQTT5TopologyRefusesADriftedReaderWithoutReplacingIt(t *testing.T) {
	for name, drift := range map[string]func(*nats.ConsumerConfig){
		"headers only":    func(c *nats.ConsumerConfig) { c.HeadersOnly = true },
		"pinned replicas": func(c *nats.ConsumerConfig) { c.Replicas = 1 },
		// The broker deletes an idle durable after its inactivity threshold: a quiet night would
		// remove the lane's only reader.
		"inactivity threshold": func(c *nats.ConsumerConfig) { c.InactiveThreshold = time.Hour },
		"filtered": func(c *nats.ConsumerConfig) {
			c.FilterSubject = MQTT5QueueTenantFilter(queueInstance, MQTT5LaneReports, "other")
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, js := queueBroker(t)
			lane := MQTT5LaneReports
			cfg := MQTT5QueueConfig(queueInstance, queueGeneration, lane, testQueueLimits)
			_, err := js.AddStream(cfg)
			require.NoError(t, err)
			reader := MQTT5QueueReaderConfig(queueInstance, queueGeneration, lane)
			drift(reader)
			created, err := js.AddConsumer(cfg.Name, reader)
			require.NoError(t, err)
			err = ReconcileMQTT5Topology(t.Context(), js, queueInstance, queueGeneration, testQueueLimits, func(string, string, string) {})
			require.ErrorIs(t, err, errMQTT5Queue)
			ci, err := js.ConsumerInfo(cfg.Name, reader.Durable)
			require.NoError(t, err)
			require.True(t, ci.Created.Equal(created.Created), "the drifted reader was not replaced")
		})
	}
}

// Admission is what a listener checks before it issues a QoS 1 PUBACK. Each case is a queue the
// provisioner never builds that would still hold records, but could lose or refuse one the
// device was told is stored.
func TestMQTT5QueueAdmissionRefusesUnacknowledgedOrSizeCappedQueues(t *testing.T) {
	sealed := func() nats.StreamConfig {
		cfg := *MQTT5QueueConfig(queueInstance, queueGeneration, MQTT5LaneEvents, testQueueLimits)
		cfg.Metadata = map[string]string{mqtt5QueueOwnerKey: queueInstance, mqtt5QueueGenerationKey: queueGeneration,
			mqtt5QueueSealKey: mqtt5SealSealed}
		return cfg
	}
	base := sealed()
	require.NoError(t, CheckMQTT5QueueAdmission(queueInstance, queueGeneration, MQTT5LaneEvents, base))
	for name, drift := range map[string]func(*nats.StreamConfig){
		"no publish acknowledgement": func(c *nats.StreamConfig) { c.NoAck = true },
		"record size cap":            func(c *nats.StreamConfig) { c.MaxMsgSize = 1024 },
		"unsealed":                   func(c *nats.StreamConfig) { delete(c.Metadata, mqtt5QueueSealKey) },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := sealed()
			drift(&cfg)
			require.ErrorIs(t, CheckMQTT5QueueAdmission(queueInstance, queueGeneration, MQTT5LaneEvents, cfg), errMQTT5Queue)
		})
	}
}
