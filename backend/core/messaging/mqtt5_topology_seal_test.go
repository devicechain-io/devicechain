// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// faultJS records the topology writes the hook makes, in order, and fails the one a test names:
// an interrupted hook run, at exactly the step the test is about.
type faultJS struct {
	nats.JetStreamContext
	calls  []string
	failOn string
}

var errPlantedFault = errors.New("planted fault")

func (f *faultJS) write(call string) error {
	f.calls = append(f.calls, call)
	if f.failOn != "" && call == f.failOn {
		return errPlantedFault
	}
	return nil
}

func (f *faultJS) AddStream(cfg *nats.StreamConfig, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	if err := f.write("create " + cfg.Name); err != nil {
		return nil, err
	}
	return f.JetStreamContext.AddStream(cfg, opts...)
}

func (f *faultJS) UpdateStream(cfg *nats.StreamConfig, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	call := "update " + cfg.Name
	if seal := cfg.Metadata[mqtt5QueueSealKey]; seal != "" {
		call += " " + seal
	}
	if err := f.write(call); err != nil {
		return nil, err
	}
	return f.JetStreamContext.UpdateStream(cfg, opts...)
}

func (f *faultJS) AddConsumer(stream string, cfg *nats.ConsumerConfig, opts ...nats.JSOpt) (*nats.ConsumerInfo, error) {
	if err := f.write("create " + cfg.Durable); err != nil {
		return nil, err
	}
	return f.JetStreamContext.AddConsumer(stream, cfg, opts...)
}

func reconcileThrough(t *testing.T, js nats.JetStreamContext) error {
	t.Helper()
	return ReconcileMQTT5Topology(t.Context(), js, queueInstance, queueGeneration, testQueueLimits, func(string, string, string) {})
}

func heartbeatBucketStream() string {
	return KvStreamName(MQTT5WorkerBucket(queueInstance, queueGeneration))
}

func requireNoBucket(t *testing.T, js nats.JetStreamContext, why string) {
	t.Helper()
	_, err := js.StreamInfo(heartbeatBucketStream())
	require.ErrorIs(t, err, nats.ErrStreamNotFound, why)
}

// 🔴 THE BUCKET IS CREATED LAST, AFTER EVERY QUEUE AND READER EXISTS AND EVERY QUEUE CARRIES THE
// "sealing" MARK, AND THE QUEUES ARE MARKED "sealed" ONLY AFTER IT. The order is the proof that
// lets a later run tell a completed generation from an interrupted one, so it is asserted call by
// call, and a run that fails before the bucket must leave no bucket behind.
func TestMQTT5TopologyCreatesTheBucketLastAndRecordsTheSealOnEveryQueue(t *testing.T) {
	_, js := queueBroker(t)
	f := &faultJS{JetStreamContext: js}
	require.NoError(t, reconcileThrough(t, f))

	bucketAt := slices.Index(f.calls, "create "+heartbeatBucketStream())
	require.Positive(t, bucketAt, "the bucket was created: %v", f.calls)
	for _, lane := range MQTT5Lanes() {
		stream := MQTT5QueueStream(queueInstance, queueGeneration, lane)
		for _, before := range []string{"create " + stream, "create " + MQTT5QueueDurable(queueInstance, queueGeneration, lane),
			"update " + stream + " " + mqtt5SealSealing} {
			at := slices.Index(f.calls, before)
			require.True(t, at >= 0 && at < bucketAt, "%q must precede the bucket: %v", before, f.calls)
		}
		at := slices.Index(f.calls, "update "+stream+" "+mqtt5SealSealed)
		require.Greater(t, at, bucketAt, "%s is marked sealed only after the bucket: %v", stream, f.calls)
		info, err := js.StreamInfo(stream)
		require.NoError(t, err)
		require.Equal(t, mqtt5SealSealed, info.Config.Metadata[mqtt5QueueSealKey])
	}

	// Every step before the bucket, interrupted: the generation is not completed.
	for _, lane := range MQTT5Lanes() {
		stream := MQTT5QueueStream(queueInstance, queueGeneration, lane)
		for _, step := range []string{"create " + stream, "create " + MQTT5QueueDurable(queueInstance, queueGeneration, lane),
			"update " + stream + " " + mqtt5SealSealing} {
			t.Run(step, func(t *testing.T) {
				_, js := queueBroker(t)
				require.ErrorIs(t, reconcileThrough(t, &faultJS{JetStreamContext: js, failOn: step}), errPlantedFault)
				requireNoBucket(t, js, "a run interrupted before its last step created the bucket")
			})
		}
	}
}

// 🔴 A LOST SEAL IS AN INCIDENT ONCE THE GENERATION COMPLETED, RECORDS OR NOT. The queues carry the
// "sealed" mark, so a run that finds them without the bucket knows a completed generation lost it,
// and re-creating the bucket would put a generation that may have lost data back in service.
func TestMQTT5TopologyTreatsALostSealAsAnIncidentWithOrWithoutRecords(t *testing.T) {
	cases := map[string]func(t *testing.T, js nats.JetStreamContext){
		// The generation never received an uplink: still completed, still an incident.
		"no records": func(t *testing.T, js nats.JetStreamContext) {},
		// The reviewer's case: the bucket AND the only queue that ever held a record are gone, and
		// every surviving queue has last sequence 0. History alone cannot see this one.
		"the only used queue lost with it": func(t *testing.T, js nats.JetStreamContext) {
			appendQueue(t, js, queueTarget(t, DeviceScopedSubject(queueInstance, "acme", SubjectDeviceReports, "s")), "accepted")
			require.NoError(t, js.DeleteStream(MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneReports)))
		},
		"records in a surviving queue": func(t *testing.T, js nats.JetStreamContext) {
			appendQueue(t, js, queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "s")), "accepted")
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			_, js := queueBroker(t)
			require.NoError(t, reconcileThrough(t, js))
			damage(t, js)
			require.NoError(t, js.DeleteStream(heartbeatBucketStream()))
			before := map[string]*nats.StreamInfo{}
			for _, lane := range MQTT5Lanes() {
				if info, err := js.StreamInfo(MQTT5QueueStream(queueInstance, queueGeneration, lane)); err == nil {
					before[info.Config.Name] = info
				}
			}
			for range 2 {
				f := &faultJS{JetStreamContext: js}
				err := reconcileThrough(t, f)
				require.ErrorIs(t, err, ErrMQTT5TopologyIncident)
				require.ErrorContains(t, err, MQTT5WorkerBucket(queueInstance, queueGeneration))
				require.Empty(t, f.calls, "an incident run wrote to the broker")
				requireNoBucket(t, js, "a lost seal was re-created")
			}
			for _, lane := range MQTT5Lanes() {
				stream := MQTT5QueueStream(queueInstance, queueGeneration, lane)
				info, err := js.StreamInfo(stream)
				if was, ok := before[stream]; ok {
					require.NoError(t, err)
					require.True(t, info.Created.Equal(was.Created))
					require.Equal(t, was.Config, info.Config)
				} else {
					require.ErrorIs(t, err, nats.ErrStreamNotFound, "a lost queue was re-created")
				}
			}
		})
	}
}

// A run interrupted AT the bucket (every queue and reader made and marked "sealing", the bucket
// not) completes on the next run: every queue is present and has never held a record, so nothing
// accepted can be hidden by finishing it. Lose a queue in between, and it is an incident instead,
// because the generation was one step from accepting and the lost queue cannot vouch for itself.
func TestMQTT5TopologyFinishesASealInterruptedAtTheBucketButNotOneThatLostAQueue(t *testing.T) {
	t.Run("all present", func(t *testing.T) {
		_, js := queueBroker(t)
		require.ErrorIs(t, reconcileThrough(t, &faultJS{JetStreamContext: js, failOn: "create " + heartbeatBucketStream()}), errPlantedFault)
		identity := topologyIdentity(t, js)
		var actions []topologyAction
		require.NoError(t, ReconcileMQTT5Topology(t.Context(), js, queueInstance, queueGeneration, testQueueLimits,
			func(kind, name, action string) { actions = append(actions, topologyAction{kind, name, action}) }))
		require.Contains(t, actions, topologyAction{"bucket", MQTT5WorkerBucket(queueInstance, queueGeneration), "created"})
		after := topologyIdentity(t, js)
		for lane, id := range identity {
			require.True(t, id.streamCreated.Equal(after[lane].streamCreated), "%s was replaced", lane)
			require.True(t, id.readerCreated.Equal(after[lane].readerCreated), "%s reader was replaced", lane)
		}
	})
	t.Run("a queue lost after sealing began", func(t *testing.T) {
		_, js := queueBroker(t)
		require.ErrorIs(t, reconcileThrough(t, &faultJS{JetStreamContext: js, failOn: "create " + heartbeatBucketStream()}), errPlantedFault)
		lost := MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneRawUplinks)
		require.NoError(t, js.DeleteStream(lost))
		f := &faultJS{JetStreamContext: js}
		err := reconcileThrough(t, f)
		require.ErrorIs(t, err, ErrMQTT5TopologyIncident)
		require.ErrorContains(t, err, lost)
		require.Empty(t, f.calls)
		requireNoBucket(t, js, "an incident completed the generation")
	})
	t.Run("a reader lost after sealing began", func(t *testing.T) {
		_, js := queueBroker(t)
		require.ErrorIs(t, reconcileThrough(t, &faultJS{JetStreamContext: js, failOn: "create " + heartbeatBucketStream()}), errPlantedFault)
		stream := MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneEvents)
		require.NoError(t, js.DeleteConsumer(stream, MQTT5QueueDurable(queueInstance, queueGeneration, MQTT5LaneEvents)))
		f := &faultJS{JetStreamContext: js}
		require.ErrorIs(t, reconcileThrough(t, f), ErrMQTT5TopologyIncident)
		require.Empty(t, f.calls)
	})
}

// A run interrupted after the bucket, before every queue was marked "sealed", finishes the marks on
// the next run and changes nothing else.
func TestMQTT5TopologyFinishesTheSealedMarksAfterTheBucket(t *testing.T) {
	_, js := queueBroker(t)
	last := MQTT5QueueStream(queueInstance, queueGeneration, MQTT5LaneRawUplinks)
	require.ErrorIs(t, reconcileThrough(t, &faultJS{JetStreamContext: js, failOn: "update " + last + " " + mqtt5SealSealed}), errPlantedFault)
	info, err := js.StreamInfo(last)
	require.NoError(t, err)
	require.Equal(t, mqtt5SealSealing, info.Config.Metadata[mqtt5QueueSealKey])
	f := &faultJS{JetStreamContext: js}
	require.NoError(t, reconcileThrough(t, f))
	require.Equal(t, []string{"update " + last + " " + mqtt5SealSealed}, f.calls)
	f = &faultJS{JetStreamContext: js}
	require.NoError(t, reconcileThrough(t, f))
	require.Empty(t, f.calls, "a sealed generation's re-run writes nothing")
}

// 🔴 THE BUCKET IS CHECKED FOR EVERYTHING THAT COULD STOP HEARTBEATS OR LET A RUNTIME LOGIN REMOVE
// THEM: a retention that drops values, an unbounded or smaller byte cap, a message cap (one key per
// worker), rollups or purges, per-subject discard, single-value deletes. Each is refused and left as
// it is.
func TestMQTT5TopologyRefusesHeartbeatBucketDrift(t *testing.T) {
	drifts := map[string]func(*nats.StreamConfig){
		"message size cap":       func(c *nats.StreamConfig) { c.MaxMsgSize = 16 },
		"per-message TTL":        func(c *nats.StreamConfig) { c.AllowMsgTTL = true },
		"delete-marker TTL":      func(c *nats.StreamConfig) { c.AllowMsgTTL, c.SubjectDeleteMarkerTTL = true, time.Second },
		"interest retention":     func(c *nats.StreamConfig) { c.Retention = nats.InterestPolicy },
		"work queue retention":   func(c *nats.StreamConfig) { c.Retention = nats.WorkQueuePolicy },
		"unbounded bytes":        func(c *nats.StreamConfig) { c.MaxBytes = -1 },
		"smaller byte cap":       func(c *nats.StreamConfig) { c.MaxBytes = 4096 },
		"message cap":            func(c *nats.StreamConfig) { c.MaxMsgs = 3 },
		"rollups":                func(c *nats.StreamConfig) { c.AllowRollup, c.DenyPurge = true, false },
		"purges":                 func(c *nats.StreamConfig) { c.DenyPurge = false },
		"deletes":                func(c *nats.StreamConfig) { c.DenyDelete = false },
		"discard new per key":    func(c *nats.StreamConfig) { c.DiscardNewPerSubject = true },
		"no direct reads":        func(c *nats.StreamConfig) { c.AllowDirect = false },
		"two values per key":     func(c *nats.StreamConfig) { c.MaxMsgsPerSubject = 2 },
		"heartbeats never end":   func(c *nats.StreamConfig) { c.MaxAge = time.Hour },
		"captures more subjects": func(c *nats.StreamConfig) { c.Subjects = append(c.Subjects, "$KV.elsewhere.>") },
	}
	for name, drift := range drifts {
		t.Run(name, func(t *testing.T) {
			_, js := queueBroker(t)
			require.NoError(t, reconcileThrough(t, js))
			require.NoError(t, js.DeleteStream(heartbeatBucketStream()))
			cfg := MQTT5WorkerBucketConfig(queueInstance, queueGeneration, 1)
			drift(cfg)
			_, err := js.AddStream(cfg)
			require.NoError(t, err)
			before, err := js.StreamInfo(cfg.Name)
			require.NoError(t, err)
			f := &faultJS{JetStreamContext: js}
			err = reconcileThrough(t, f)
			require.ErrorIs(t, err, errMQTT5Queue)
			require.True(t, strings.Contains(err.Error(), MQTT5WorkerBucket(queueInstance, queueGeneration)), err.Error())
			require.Empty(t, f.calls)
			after, err := js.StreamInfo(cfg.Name)
			require.NoError(t, err)
			require.Equal(t, before.Config, after.Config, "the drifted bucket is left as it is")
		})
	}
}
