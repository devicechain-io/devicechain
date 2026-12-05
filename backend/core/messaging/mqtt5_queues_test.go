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

const queueInstance = "inst-q"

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
	js, err := nc.JetStream()
	require.NoError(t, err)
	return nc, js
}

var testQueueLimits = MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}

func TestMQTT5QueueTenantPurgeLeavesOtherTenantsIntact(t *testing.T) {
	nc, js := queueBroker(t)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
	for _, lane := range MQTT5Lanes() {
		for _, tenant := range []string{"acme", "acme-other"} {
			_, err := js.Publish(MQTT5QueueTenantFilter(queueInstance, lane, tenant)[:len(MQTT5QueueTenantFilter(queueInstance, lane, tenant))-1]+"record", []byte(tenant))
			require.NoError(t, err)
		}
	}

	result, err := PurgeTenant(t.Context(), nc, queueInstance, "acme", nil)
	require.NoError(t, err)
	require.EqualValues(t, MQTT5LaneCount, result.Messages)
	for _, lane := range MQTT5Lanes() {
		stream := MQTT5QueueStream(queueInstance, lane)
		require.EqualValues(t, 1, result.PerStream[stream])
		info, err := js.StreamInfo(stream)
		require.NoError(t, err)
		require.EqualValues(t, 1, info.State.Msgs)
		record, err := js.GetMsg(stream, info.State.FirstSeq)
		require.NoError(t, err)
		require.Equal(t, "acme-other", string(record.Data))
	}
}

func TestMQTT5QueueSubjectsMapEveryEnabledRouteReversibly(t *testing.T) {
	i := queueInstance
	cases := []struct {
		subject string
		lane    MQTT5Lane
	}{
		{DeviceEventsSubject(i, "acme", "sensor-1"), MQTT5LaneEvents},
		{GatewayDeviceSubject(i, "acme", "gw-1", "child-1", SegmentEvents), MQTT5LaneEvents},
		{DeviceUplinkSubject(i, "acme", "sensor-1"), MQTT5LaneEvents},
		{DeviceScopedSubject(i, "acme", SubjectCommandResponses, "sensor-1"), MQTT5LaneResponses},
		{DeviceScopedSubject(i, "acme", SubjectDeviceReports, "sensor-1"), MQTT5LaneReports},
	}
	for _, c := range cases {
		target, ok := MQTT5QueueFor(i, c.subject, true)
		require.Truef(t, ok, "%s has a queue", c.subject)
		require.Equal(t, c.lane, target.Lane, c.subject)
		require.Equal(t, MQTT5QueueStream(i, c.lane), target.Stream)
		require.True(t, natsSubjectMatches(MQTT5QueueRoot(i, c.lane), target.Subject), "the lane's stream captures it")
		require.True(t, natsSubjectMatches(MQTT5QueueTenantFilter(i, c.lane, "acme"), target.Subject), "a tenant purge reaches it")
		require.False(t, natsSubjectMatches(MQTT5QueueTenantFilter(i, c.lane, "other"), target.Subject))
		matched := false
		for _, p := range MQTT5QueuePublishSubjects(i, true) {
			matched = matched || natsSubjectMatches(p, target.Subject)
		}
		require.True(t, matched, "the listener's queue grant admits it")
		original, ok := MQTT5QueueOriginal(i, c.lane, target.Subject)
		require.True(t, ok)
		require.Equal(t, c.subject, original)
		require.GreaterOrEqual(t, len(c.subject), MQTT5QueueMinPublishSubject(i, c.lane, true))
	}
	_, ok := MQTT5QueueFor(i, DeviceUplinkSubject(i, "acme", "sensor-1"), false)
	require.False(t, ok, "raw uplinks are refused while they are off")
	_, ok = MQTT5QueueFor(i, DeviceEventsSubject("other", "acme", "sensor-1"), true)
	require.False(t, ok, "another instance's subject")
	_, ok = MQTT5QueueFor(i, DeviceScopedSubject(i, "acme", SubjectDeviceCommands, "sensor-1"), true)
	require.False(t, ok, "a downlink route is not an uplink")
	for _, p := range MQTT5QueuePublishSubjects(i, true) {
		require.True(t, natsSubjectMatches(MQTT5QueueAllSubjects(i), p))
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
	durable := queueReaderName(t, js, lane)
	sub, err := js.PullSubscribe("", durable, nats.Bind(MQTT5QueueStream(queueInstance, lane), durable))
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

func queueReaderName(t *testing.T, js nats.JetStreamContext, lane MQTT5Lane) string {
	t.Helper()
	info, err := js.StreamInfo(MQTT5QueueStream(queueInstance, lane))
	require.NoError(t, err)
	return MQTT5QueueDurable(queueInstance, lane, info.Created)
}

// 🔴 THE r4 SCENARIO. A record the listener would have PUBACKed (a matching PubAck from the
// lane's queue) survives deletion of the ONLY reader — with records unread AND records fetched
// but not ACKed — and a recreated reader recovers every one of them, in order.
func TestMQTT5QueueRetainsAcceptedRecordsThroughDeletionOfItsOnlyReader(t *testing.T) {
	_, js := queueBroker(t)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
	target, ok := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), false)
	require.True(t, ok)
	const n = 6
	for k := range n {
		appendQueue(t, js, target, fmt.Sprintf("m%d", k))
	}
	inFlight := readerFetch(t, js, MQTT5LaneEvents, 2) // fetched, never ACKed
	require.Len(t, inFlight, 2)

	require.NoError(t, js.DeleteConsumer(target.Stream, queueReaderName(t, js, MQTT5LaneEvents)))
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, n, info.State.Msgs, "deleting the only reader removed accepted records")

	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits), "the reader is recreated")
	got := readerFetch(t, js, MQTT5LaneEvents, n)
	require.Len(t, got, n, "a recreated reader recovers every retained record")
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
	cfg := MQTT5QueueConfig(queueInstance, MQTT5LaneEvents, testQueueLimits)
	cfg.Retention = nats.InterestPolicy
	_, err := js.AddStream(cfg)
	require.NoError(t, err)
	reader := MQTT5QueueReaderConfig(queueInstance, MQTT5LaneEvents, 1)
	_, err = js.AddConsumer(cfg.Name, reader)
	require.NoError(t, err)
	target, _ := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), false)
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
	limits := MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 3, Replicas: 1}
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, limits))
	target, _ := MQTT5QueueFor(queueInstance, DeviceScopedSubject(queueInstance, "acme", SubjectDeviceReports, "sensor-1"), false)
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

	bytes := MQTT5QueueLimits{MaxBytes: 4 << 10, MaxMsgs: 100, Replicas: 1}
	_, js2 := queueBroker(t)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js2, queueInstance, bytes))
	appendQueue(t, js2, target, "small")
	_, err = js2.PublishMsg(&nats.Msg{Subject: target.Subject, Data: make([]byte, 8<<10)}, nats.ExpectStream(target.Stream))
	require.ErrorContains(t, err, "maximum bytes")
}

// The broker enforces the one-reader shape: a work queue refuses a second unfiltered reader and a
// reader that would skip retained records.
func TestMQTT5QueueRefusesOverlappingAndDeliverNewReaders(t *testing.T) {
	_, js := queueBroker(t)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
	stream := MQTT5QueueStream(queueInstance, MQTT5LaneEvents)
	second := MQTT5QueueReaderConfig(queueInstance, MQTT5LaneEvents, 1)
	second.Durable = "overlapping"
	_, err := js.AddConsumer(stream, second)
	require.Error(t, err, "an overlapping reader on a work queue")
	require.NoError(t, js.DeleteConsumer(stream, queueReaderName(t, js, MQTT5LaneEvents)))
	late := MQTT5QueueReaderConfig(queueInstance, MQTT5LaneEvents, 1)
	late.DeliverPolicy = nats.DeliverNewPolicy
	_, err = js.AddConsumer(stream, late)
	require.Error(t, err, "a reader that skips retained records on a work queue")
}

func TestReadMQTT5QueuesRefusesEveryDriftThatCouldDiscardAnAcceptedRecord(t *testing.T) {
	drifts := map[string]func(*nats.StreamConfig){
		"interest retention": func(c *nats.StreamConfig) { c.Retention = nats.InterestPolicy },
		"limits retention":   func(c *nats.StreamConfig) { c.Retention = nats.LimitsPolicy },
		"memory storage":     func(c *nats.StreamConfig) { c.Storage = nats.MemoryStorage },
		"discard old":        func(c *nats.StreamConfig) { c.Discard = nats.DiscardOld },
		"record age":         func(c *nats.StreamConfig) { c.MaxAge = time.Hour },
		"per-subject cap":    func(c *nats.StreamConfig) { c.MaxMsgsPerSubject = 5 },
		"message TTL":        func(c *nats.StreamConfig) { c.AllowMsgTTL = true },
		"rollups":            func(c *nats.StreamConfig) { c.AllowRollup = true },
		"deletes":            func(c *nats.StreamConfig) { c.DenyDelete = false },
		"unbounded bytes":    func(c *nats.StreamConfig) { c.MaxBytes = -1 },
		"unbounded messages": func(c *nats.StreamConfig) { c.MaxMsgs = -1 },
		"foreign owner":      func(c *nats.StreamConfig) { c.Metadata = map[string]string{mqtt5QueueOwnerKey: "other"} },
		"extra subject": func(c *nats.StreamConfig) {
			c.Subjects = append(c.Subjects, "$DC."+queueInstance+".elsewhere.>")
		},
	}
	for name, drift := range drifts {
		t.Run(name, func(t *testing.T) {
			_, js := queueBroker(t)
			require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
			_, err := ReadMQTT5Queues(t.Context(), js, queueInstance, false)
			require.NoError(t, err, "premise: the provisioned queues conform")
			stream := MQTT5QueueStream(queueInstance, MQTT5LaneResponses)
			require.NoError(t, js.DeleteStream(stream))
			cfg := MQTT5QueueConfig(queueInstance, MQTT5LaneResponses, testQueueLimits)
			drift(cfg)
			_, err = js.AddStream(cfg)
			require.NoError(t, err)
			_, err = ReadMQTT5Queues(t.Context(), js, queueInstance, false)
			require.ErrorIs(t, err, errMQTT5Queue)
			require.ErrorIs(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits), errMQTT5Queue,
				"the provisioner never adopts or converts a drifted queue")
		})
	}
	t.Run("missing queue", func(t *testing.T) {
		_, js := queueBroker(t)
		require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
		require.NoError(t, js.DeleteStream(MQTT5QueueStream(queueInstance, MQTT5LaneReports)))
		_, err := ReadMQTT5Queues(t.Context(), js, queueInstance, false)
		require.ErrorIs(t, err, nats.ErrStreamNotFound)
	})
}

func TestReadMQTT5QueuesSamplesFreeCapacityPerLane(t *testing.T) {
	_, js := queueBroker(t)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, MQTT5QueueLimits{MaxBytes: 64 << 10, MaxMsgs: 10, Replicas: 1}))
	target, _ := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), false)
	for range 4 {
		appendQueue(t, js, target, "x")
	}
	q, err := ReadMQTT5Queues(t.Context(), js, queueInstance, false)
	require.NoError(t, err)
	events := q.Lanes[MQTT5LaneEvents]
	require.EqualValues(t, 6, events.Messages)
	require.Less(t, events.Bytes, int64(64<<10))
	require.EqualValues(t, 10, q.Lanes[MQTT5LaneReports].Messages, "lanes are separate queues")
	require.Equal(t, MQTT5QueueStream(queueInstance, MQTT5LaneEvents), events.Stream)
	require.Positive(t, events.MinPublishLen)
}

func TestEnsureMQTT5QueuesReplacesADriftedReaderWithoutLosingRecords(t *testing.T) {
	_, js := queueBroker(t)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
	stream := MQTT5QueueStream(queueInstance, MQTT5LaneEvents)
	durable := queueReaderName(t, js, MQTT5LaneEvents)
	target, _ := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), false)
	appendQueue(t, js, target, "before drift")
	require.NoError(t, js.DeleteConsumer(stream, durable))
	drifted := MQTT5QueueReaderConfig(queueInstance, MQTT5LaneEvents, 1)
	drifted.FilterSubject = MQTT5QueueTenantFilter(queueInstance, MQTT5LaneEvents, "other")
	_, err := js.AddConsumer(stream, drifted)
	require.NoError(t, err)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
	ci, err := js.ConsumerInfo(stream, durable)
	require.NoError(t, err)
	require.Empty(t, ci.Config.FilterSubject, "the drifted reader was replaced")
	got := readerFetch(t, js, MQTT5LaneEvents, 1)
	require.Len(t, got, 1)
	require.Equal(t, "before drift", string(got[0].Data))
}

func TestEnsureMQTT5QueuesRequiresBothCaps(t *testing.T) {
	_, js := queueBroker(t)
	for _, limits := range []MQTT5QueueLimits{{MaxBytes: 1 << 20}, {MaxMsgs: 10}} {
		require.ErrorIs(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, limits), errMQTT5Queue)
	}
}

func TestMQTT5QueueRefusesHeadersOnlyReaders(t *testing.T) {
	_, js := queueBroker(t)
	lane := MQTT5LaneReports
	cfg := MQTT5QueueConfig(queueInstance, lane, testQueueLimits)
	info, err := js.AddStream(cfg)
	require.NoError(t, err)
	reader := MQTT5QueueReaderConfig(queueInstance, lane, 1, info.Created)
	reader.HeadersOnly = true
	_, err = js.AddConsumer(cfg.Name, reader)
	require.NoError(t, err)
	_, _, err = CheckMQTT5QueueReader(t.Context(), js, queueInstance, lane)
	require.ErrorIs(t, err, errMQTT5Queue)
	_, err = EnsureMQTT5Queue(t.Context(), js, queueInstance, lane, testQueueLimits)
	require.ErrorIs(t, err, errMQTT5Queue)
}

func TestReplacementMQTT5QueueHasADifferentACKAddress(t *testing.T) {
	_, js := queueBroker(t)
	lane := MQTT5LaneEvents
	target, ok := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor"), false)
	require.True(t, ok)
	_, err := EnsureMQTT5Queue(t.Context(), js, queueInstance, lane, testQueueLimits)
	require.NoError(t, err)
	first := appendQueue(t, js, target, "old")
	old := readerFetch(t, js, lane, 1)
	require.Len(t, old, 1)
	require.NoError(t, js.DeleteStream(target.Stream))
	_, err = EnsureMQTT5Queue(t.Context(), js, queueInstance, lane, testQueueLimits)
	require.NoError(t, err)
	second := appendQueue(t, js, target, "replacement")
	require.Equal(t, first.Sequence, second.Sequence)
	replacement := readerFetch(t, js, lane, 1)
	require.Len(t, replacement, 1)
	a, err := old[0].Metadata()
	require.NoError(t, err)
	b, err := replacement[0].Metadata()
	require.NoError(t, err)
	require.NotEqual(t, a.Consumer, b.Consumer)
}
