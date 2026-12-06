// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
)

// mqtt5Probe is a connection that records the broker's permission refusals.
type mqtt5Probe struct {
	nc     *nats.Conn
	denied chan string
}

func mqtt5ProbeDial(t *testing.T, url, user, principal string) *mqtt5Probe {
	t.Helper()
	p := &mqtt5Probe{denied: make(chan string, 64)}
	nc, err := nats.Connect(url, nats.UserInfo(user, user), nats.CustomInboxPrefix(messaging.InboxPrefix(principal)),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			if err != nil && strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
				p.denied <- err.Error()
			}
		}))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	p.nc = nc
	return p
}

// refused requires the broker to refuse subject on PERMISSION: no reply came back (an allowed
// management request always gets one, an error reply included) and the broker named the subject
// in a permissions violation. The second half is what keeps a misspelled subject, which would
// also get no reply, from passing as a refusal.
func (p *mqtt5Probe) refused(t *testing.T, who, subject string, payload []byte) {
	t.Helper()
	reply, err := p.nc.Request(subject, payload, 500*time.Millisecond)
	if err == nil {
		t.Fatalf("%s: the broker ANSWERED %s (%s); the runtime login can reach a topology management service", who, subject, reply.Data)
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case msg := <-p.denied:
			if strings.Contains(msg, subject) {
				return
			}
		case <-deadline:
			t.Fatalf("%s: %s got no reply but no permissions violation either (%v): not a proven refusal", who, subject, err)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// 🔴 THE QUEUES ARE THE HOOK'S. On the pinned broker, with the generated grants and the exact
// service exports: the hook's own reconcile runs through MQTT5_OPS and creates the generation, the
// listener can append and the worker can pull, ACK and write a heartbeat — and neither runtime login
// can create, update, delete, purge, snapshot or restore a queue or the heartbeat bucket, delete or
// recreate a reader, or create a stream of its own. The hook's login cannot delete, purge, snapshot
// or restore either: teardown is a later, serialized phase with its own grant.
func TestMQTT5RuntimeLoginsCannotShapeTheTopology(t *testing.T) {
	const gen = "1"
	users, err := ServiceUsers(mqtt5TestInstance)
	require.NoError(t, err)
	exports, err := AddMQTT5PreviewPermissions(mqtt5TestInstance, gen, users)
	require.NoError(t, err)
	srv := mqtt5TestBroker(t, users, exports)
	url := srv.ClientURL()

	ops := mqtt5ProbeDial(t, url, MQTT5OpsUser, mqtt5Ops)
	opsJS, err := ops.nc.JetStream(nats.APIPrefix(MQTT5OpsAPIPrefix), nats.MaxWait(2*time.Second))
	require.NoError(t, err)
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}
	for range 2 {
		require.NoError(t, messaging.ReconcileMQTT5Topology(t.Context(), opsJS, mqtt5TestInstance, gen, limits,
			func(string, string, string) {}), "the hook's reconcile through the MQTT5_OPS exports")
	}

	listener := mqtt5ProbeDial(t, url, MQTT5PreviewListenerUser, mqtt5Listener)
	worker := mqtt5ProbeDial(t, url, MQTT5PreviewWorkerUser, mqtt5Worker)
	listenerJS, err := listener.nc.JetStream(nats.MaxWait(2 * time.Second))
	require.NoError(t, err)
	workerJS, err := worker.nc.JetStream(nats.MaxWait(2 * time.Second))
	require.NoError(t, err)

	// What each runtime login is for still works, so a refusal below is not a dead connection.
	target, ok := messaging.MQTT5QueueFor(mqtt5TestInstance, gen, messaging.DeviceEventsSubject(mqtt5TestInstance, "acme", "s"), false)
	require.True(t, ok)
	for _, payload := range []string{"one", "two"} {
		ack, err := listenerJS.Publish(target.Subject, []byte(payload), nats.ExpectStream(target.Stream))
		require.NoError(t, err)
		require.Equal(t, target.Stream, ack.Stream)
	}
	durable := messaging.MQTT5QueueDurable(mqtt5TestInstance, gen, messaging.MQTT5LaneEvents)
	sub, err := workerJS.PullSubscribe("", durable, nats.Bind(target.Stream, durable))
	require.NoError(t, err)
	msgs, err := sub.Fetch(1, nats.MaxWait(2*time.Second))
	require.NoError(t, err)
	require.NoError(t, msgs[0].AckSync())
	bucket := messaging.MQTT5WorkerBucket(mqtt5TestInstance, gen)
	heartbeat := messaging.KvStreamName(bucket)
	_, err = workerJS.Publish("$KV."+bucket+".worker-1", []byte("serve"))
	require.NoError(t, err, "the worker writes its heartbeat")
	beat, err := listenerJS.GetLastMsg(heartbeat, "$KV."+bucket+".worker-1", nats.DirectGet())
	require.NoError(t, err, "the listener reads heartbeats")
	require.Equal(t, "serve", string(beat.Data))

	queueInfo, err := opsJS.StreamInfo(target.Stream)
	require.NoError(t, err)
	readerInfo, err := opsJS.ConsumerInfo(target.Stream, durable)
	require.NoError(t, err)
	bucketInfo, err := opsJS.StreamInfo(heartbeat)
	require.NoError(t, err)

	queueCfg := mustJSON(t, queueInfo.Config)
	readerCfg := mustJSON(t, map[string]any{"stream_name": target.Stream, "config": readerInfo.Config})
	own := mustJSON(t, nats.StreamConfig{Name: "mqtt5_own", Subjects: []string{"$DC.inst.mqtt5q.events.>"}})
	api := "$JS.API."
	forbidden := []struct {
		subject string
		payload []byte
	}{
		{api + "STREAM.CREATE." + target.Stream, queueCfg},
		{api + "STREAM.CREATE.mqtt5_own", own},
		{api + "STREAM.UPDATE." + target.Stream, queueCfg},
		{api + "STREAM.DELETE." + target.Stream, nil},
		{api + "STREAM.PURGE." + target.Stream, nil},
		{api + "STREAM.MSG.DELETE." + target.Stream, mustJSON(t, map[string]any{"seq": 2})},
		{api + "STREAM.SNAPSHOT." + target.Stream, mustJSON(t, map[string]any{"deliver_subject": "_INBOX.snap"})},
		{api + "STREAM.RESTORE." + target.Stream, mustJSON(t, map[string]any{"config": queueInfo.Config})},
		{api + "CONSUMER.DELETE." + target.Stream + "." + durable, nil},
		{api + "CONSUMER.CREATE." + target.Stream + "." + durable, readerCfg},
		{api + "CONSUMER.DURABLE.CREATE." + target.Stream + "." + durable, readerCfg},
		{api + "CONSUMER.CREATE." + target.Stream, readerCfg},
		{api + "STREAM.UPDATE." + heartbeat, mustJSON(t, bucketInfo.Config)},
		{api + "STREAM.DELETE." + heartbeat, nil},
		{api + "STREAM.PURGE." + heartbeat, nil},
	}
	for _, login := range []struct {
		name  string
		probe *mqtt5Probe
	}{{"listener", listener}, {"worker", worker}} {
		for _, f := range forbidden {
			login.probe.refused(t, login.name, f.subject, f.payload)
		}
	}
	for _, f := range forbidden {
		if strings.Contains(f.subject, "DELETE") || strings.Contains(f.subject, "PURGE") ||
			strings.Contains(f.subject, "SNAPSHOT") || strings.Contains(f.subject, "RESTORE") {
			ops.refused(t, "hook", MQTT5OpsAPIPrefix+"."+strings.TrimPrefix(f.subject, api), f.payload)
		}
	}

	after, err := opsJS.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.True(t, after.Created.Equal(queueInfo.Created), "the queue was replaced")
	require.Equal(t, queueInfo.State.Msgs, after.State.Msgs)
	require.Equal(t, queueInfo.State.LastSeq, after.State.LastSeq)
	reader, err := opsJS.ConsumerInfo(target.Stream, durable)
	require.NoError(t, err)
	require.True(t, reader.Created.Equal(readerInfo.Created), "the reader was recreated")
	bucketAfter, err := opsJS.StreamInfo(heartbeat)
	require.NoError(t, err)
	require.True(t, bucketAfter.Created.Equal(bucketInfo.Created))
	_, err = opsJS.StreamInfo("mqtt5_own")
	require.Error(t, err, "a runtime login created a stream of its own")
}
