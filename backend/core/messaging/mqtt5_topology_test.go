// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type topologyAction struct{ kind, name, action string }

func reconcileTopology(t *testing.T, js nats.JetStreamContext) ([]topologyAction, error) {
	t.Helper()
	var actions []topologyAction
	err := ReconcileMQTT5Topology(t.Context(), js, queueInstance, queueGeneration, testQueueLimits,
		func(kind, name, action string) { actions = append(actions, topologyAction{kind, name, action}) })
	return actions, err
}

type laneIdentity struct {
	streamCreated, readerCreated time.Time
	lastSeq, msgs                uint64
	ackFloor                     uint64
}

func topologyIdentity(t *testing.T, js nats.JetStreamContext) map[MQTT5Lane]laneIdentity {
	t.Helper()
	out := map[MQTT5Lane]laneIdentity{}
	for _, lane := range MQTT5Lanes() {
		stream := MQTT5QueueStream(queueInstance, queueGeneration, lane)
		info, err := js.StreamInfo(stream)
		require.NoError(t, err)
		ci, err := js.ConsumerInfo(stream, MQTT5QueueDurable(queueInstance, queueGeneration, lane))
		require.NoError(t, err)
		out[lane] = laneIdentity{info.Created, ci.Created, info.State.LastSeq, info.State.Msgs, ci.AckFloor.Stream}
	}
	return out
}

// 🔴 A HOOK RE-RUN CHANGES NOTHING THAT IDENTIFIES A QUEUE OR WHAT IT HOLDS: the same stream and
// reader incarnations (Created), the same sequences, the same held and in-flight records. Every
// upgrade runs the hook, so anything less would be an upgrade that disturbs accepted uplinks.
func TestMQTT5TopologyRerunLeavesIdentitySequencesAndHeldRecordsUnchanged(t *testing.T) {
	_, js := queueBroker(t)
	first, err := reconcileTopology(t, js)
	require.NoError(t, err)
	created, sealed := 0, 0
	for _, a := range first {
		switch {
		case a.action == "created":
			created++
		case a.action == "sealed" && a.kind == "stream":
			sealed++
		default:
			t.Fatalf("a first run %s %s %s", a.action, a.kind, a.name)
		}
	}
	require.Equal(t, 2*int(MQTT5LaneCount)+2, created, "four queues, four readers, retry stream and heartbeat bucket")
	require.Equal(t, int(MQTT5LaneCount), sealed, "every queue carries the completed generation's seal")

	for _, lane := range MQTT5Lanes() {
		for _, subject := range []string{
			DeviceEventsSubject(queueInstance, "acme", "s"),
			DeviceScopedSubject(queueInstance, "acme", SubjectCommandResponses, "s"),
			DeviceScopedSubject(queueInstance, "acme", SubjectDeviceReports, "s"),
			DeviceUplinkSubject(queueInstance, "acme", "s"),
		} {
			if target := queueTarget(t, subject); target.Lane == lane {
				for k := range 3 {
					appendQueue(t, js, target, fmt.Sprintf("%s-%d", lane, k))
				}
			}
		}
	}
	inFlight := readerFetch(t, js, MQTT5LaneEvents, 2)
	require.Len(t, inFlight, 2)
	require.NoError(t, inFlight[0].AckSync())
	before := topologyIdentity(t, js)

	for range 2 {
		again, err := reconcileTopology(t, js)
		require.NoError(t, err)
		for _, a := range again {
			require.Equal(t, "unchanged", a.action, "%s %s", a.kind, a.name)
		}
	}
	require.Equal(t, before, topologyIdentity(t, js), "a re-run changed a queue's identity, sequence or contents")
	require.NoError(t, inFlight[1].Nak(), "the in-flight delivery is still the reader's to settle")
	rest := readerFetch(t, js, MQTT5LaneEvents, 2)
	require.Len(t, rest, 2, "the unacknowledged and the unread record are still there")
	require.Equal(t, "events-1", string(rest[0].Data))
	require.Equal(t, "events-2", string(rest[1].Data))
}

func TestMQTT5TopologyUpgradesEmptyStagedQueuesInPlace(t *testing.T) {
	_, js := queueBroker(t)
	for _, lane := range MQTT5Lanes() {
		cfg := MQTT5QueueConfig(queueInstance, queueGeneration, lane, testQueueLimits)
		cfg.DiscardNewPerSubject, cfg.MaxMsgsPerSubject = false, -1 // v1.15 staged queue
		cfg.Metadata[mqtt5QueueSealKey] = mqtt5SealSealed
		_, err := js.AddStream(cfg)
		require.NoError(t, err)
		_, err = js.AddConsumer(cfg.Name, MQTT5QueueReaderConfig(queueInstance, queueGeneration, lane))
		require.NoError(t, err)
	}
	_, err := js.AddStream(MQTT5WorkerBucketConfig(queueInstance, queueGeneration, 1))
	require.NoError(t, err)
	before := topologyIdentity(t, js)
	_, err = reconcileTopology(t, js)
	require.NoError(t, err)
	require.Equal(t, before, topologyIdentity(t, js))
	for _, lane := range MQTT5Lanes() {
		info, err := js.StreamInfo(MQTT5QueueStream(queueInstance, queueGeneration, lane))
		require.NoError(t, err)
		require.NoError(t, CheckMQTT5QueueAdmission(queueInstance, queueGeneration, lane, info.Config))
	}
}

// 🔴 A MISSING QUEUE OR READER OF A COMPLETED GENERATION IS AN INCIDENT, NEVER A RE-CREATION.
// Each case deletes one piece behind the hook's back (as an operator or a broker fault would) and
// requires the next run to name it, fail, and leave it missing.
func TestMQTT5TopologyReportsAMissingQueueOrReaderAsAnIncidentAndRecreatesNothing(t *testing.T) {
	cases := map[string]struct {
		remove func(t *testing.T, js nats.JetStreamContext)
		check  func(t *testing.T, js nats.JetStreamContext)
		name   string
	}{
		"queue": {
			remove: func(t *testing.T, js nats.JetStreamContext) {
				require.NoError(t, js.DeleteStream(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneReports)))
			},
			check: func(t *testing.T, js nats.JetStreamContext) {
				_, err := js.StreamInfo(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneReports))
				require.ErrorIs(t, err, nats.ErrStreamNotFound, "the hook recreated a missing queue")
			},
			name: MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneReports),
		},
		"reader": {
			remove: func(t *testing.T, js nats.JetStreamContext) {
				require.NoError(t, js.DeleteConsumer(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneResponses),
					MQTT5QueueDurable(queueInstance, queueGeneration, MQTT5LaneResponses)))
			},
			check: func(t *testing.T, js nats.JetStreamContext) {
				_, err := js.ConsumerInfo(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneResponses),
					MQTT5QueueDurable(queueInstance, queueGeneration, MQTT5LaneResponses))
				require.ErrorIs(t, err, nats.ErrConsumerNotFound, "the hook recreated a missing reader")
			},
			name: MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneResponses) + "/" +
				MQTT5QueueDurable(queueInstance, queueGeneration, MQTT5LaneResponses),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, js := queueBroker(t)
			_, err := reconcileTopology(t, js)
			require.NoError(t, err)
			appendQueue(t, js, queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "s")), "held")
			c.remove(t, js)
			for range 2 {
				actions, err := reconcileTopology(t, js)
				require.ErrorIs(t, err, ErrMQTT5TopologyIncident)
				require.ErrorContains(t, err, c.name)
				require.Contains(t, actions, topologyAction{map[string]string{"queue": "queue", "reader": "reader"}[name], c.name, "incident"})
				for _, a := range actions {
					require.Equal(t, "incident", a.action, "an incident run changed %s %s", a.kind, a.name)
				}
				c.check(t, js)
			}
			info, err := js.StreamInfo(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneEvents))
			require.NoError(t, err)
			require.EqualValues(t, 1, info.State.Msgs, "the other lanes' records are untouched")
		})
	}
}

// The bucket marks a completed generation. Lost together with a queue that has held records, it
// is still an incident: the queue's history says the generation was completed.
func TestMQTT5TopologyTreatsALostBucketBesideAUsedQueueAsAnIncident(t *testing.T) {
	_, js := queueBroker(t)
	_, err := reconcileTopology(t, js)
	require.NoError(t, err)
	target := queueTarget(t, DeviceScopedSubject(queueInstance, "acme", SubjectDeviceReports, "s"))
	appendQueue(t, js, target, "accepted")
	require.NoError(t, js.DeleteKeyValue(MQTT5WorkerBucket(queueInstance, queueGeneration)))
	require.NoError(t, js.DeleteStream(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneEvents)))

	_, err = reconcileTopology(t, js)
	require.ErrorIs(t, err, ErrMQTT5TopologyIncident)
	_, err = js.StreamInfo(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneEvents))
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
	_, err = js.StreamInfo(KvStreamName(MQTT5WorkerBucket(queueInstance, queueGeneration)))
	require.ErrorIs(t, err, nats.ErrStreamNotFound)
}

// The sequence check on its own. A completed reconcile seals every queue, so the lost-bucket test
// above is decided by the seal before the queue's history is read. Here the queues were never
// sealed: only a record one of them has held says the generation was in use, and that alone must
// stop the bucket being recreated.
func TestMQTT5TopologyTreatsAnUnsealedQueueThatHeldARecordAsAnIncident(t *testing.T) {
	_, js := queueBroker(t)
	for _, lane := range MQTT5Lanes() {
		_, err := js.AddStream(MQTT5QueueConfig(queueInstance, queueGeneration, lane, testQueueLimits))
		require.NoError(t, err)
	}
	target := queueTarget(t, DeviceScopedSubject(queueInstance, "acme", SubjectDeviceReports, "s"))
	appendQueue(t, js, target, "accepted")
	for _, lane := range MQTT5Lanes() {
		info, err := js.StreamInfo(MQTT5QueueStream(queueInstance, queueGeneration, lane))
		require.NoError(t, err)
		require.Empty(t, info.Config.Metadata[mqtt5QueueSealKey], "the premise: no queue is sealed")
	}

	_, err := reconcileTopology(t, js)
	require.ErrorIs(t, err, ErrMQTT5TopologyIncident)
	require.ErrorContains(t, err, target.Stream+" (has held 1 records)")
	_, err = js.StreamInfo(KvStreamName(MQTT5WorkerBucket(queueInstance, queueGeneration)))
	require.ErrorIs(t, err, nats.ErrStreamNotFound, "the bucket was recreated over a generation that was in use")
}

// A first activation interrupted partway (two queues made, nothing else) completes on the next run:
// the generation is not complete and no queue has held a record, so nothing accepted can be lost.
func TestMQTT5TopologyCompletesAnInterruptedFirstActivation(t *testing.T) {
	_, js := queueBroker(t)
	for _, lane := range []MQTT5Lane{MQTT5LaneEvents, MQTT5LaneRawUplinks} {
		_, err := js.AddStream(MQTT5QueueConfig(queueInstance, queueGeneration, lane, testQueueLimits))
		require.NoError(t, err)
	}
	partial, err := js.StreamInfo(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneEvents))
	require.NoError(t, err)
	actions, err := reconcileTopology(t, js)
	require.NoError(t, err)
	require.Contains(t, actions, topologyAction{"stream", MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneEvents), "unchanged"})
	require.Contains(t, actions, topologyAction{"bucket", MQTT5WorkerBucket(queueInstance, queueGeneration), "created"})
	identity := topologyIdentity(t, js)
	require.True(t, identity[MQTT5LaneEvents].streamCreated.Equal(partial.Created), "the partial queue was kept, not replaced")
}
