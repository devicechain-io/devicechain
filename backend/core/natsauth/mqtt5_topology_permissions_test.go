// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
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
	target.Subject = messaging.MQTT5QueueAppendSubject(mqtt5TestInstance, target.Lane, "acme")
	for _, payload := range []string{"one", "two"} {
		ack, err := listenerJS.Publish(target.Subject, []byte(payload), nats.ExpectStream(target.Stream))
		require.NoError(t, err)
		require.Equal(t, target.Stream, ack.Stream)
	}
	retry := messaging.MQTT5RetryStream(mqtt5TestInstance, gen)
	retrySubject := messaging.MQTT5RetrySubject(mqtt5TestInstance, gen, "acme", "receipt")
	_, err = listenerJS.Publish(retrySubject, []byte("receipt"), nats.ExpectStream(retry))
	require.NoError(t, err)
	receipt, err := listenerJS.GetLastMsg(retry, retrySubject)
	require.NoError(t, err)
	require.Equal(t, "receipt", string(receipt.Data))
	worker.refused(t, "worker", retrySubject, []byte("forged receipt"))
	worker.refused(t, "worker", "$JS.API.STREAM.MSG.GET."+retry, []byte("{}"))
	durable := messaging.MQTT5QueueDurable(mqtt5TestInstance, gen, messaging.MQTT5LaneEvents)
	sub, err := workerJS.PullSubscribe("", durable, nats.Bind(target.Stream, durable))
	require.NoError(t, err)
	msgs, err := sub.Fetch(1, nats.MaxWait(2*time.Second))
	require.NoError(t, err)
	require.NoError(t, msgs[0].AckSync())
	bucket := messaging.MQTT5WorkerBucket(mqtt5TestInstance, gen)
	heartbeat := messaging.KvStreamName(bucket)
	ownKey := messaging.MQTT5WorkerHeartbeatSubject(mqtt5TestInstance, gen, "worker-1")
	otherKey := messaging.MQTT5WorkerHeartbeatSubject(mqtt5TestInstance, gen, "worker-2")
	for _, key := range []string{otherKey, ownKey} {
		_, err = workerJS.Publish(key, []byte("serve"))
		require.NoError(t, err, "the worker writes its heartbeat")
	}
	beat, err := listenerJS.GetLastMsg(heartbeat, ownKey, nats.DirectGet())
	require.NoError(t, err, "the listener reads heartbeats")
	require.Equal(t, "serve", string(beat.Data))

	// 🔴 THE WORKER CANNOT REMOVE HEARTBEATS. Its write grant is one-token keys under "workers."
	// and nothing else of the bucket: a key outside it is refused on permission.
	for _, outside := range []string{"$KV." + bucket + ".worker-1", "$KV." + bucket + ".workers.a.b", "$KV." + bucket + ".listener"} {
		worker.refused(t, "worker", outside, []byte("serve"))
	}
	// A key-value purge is a PUBLISH to an allowed key with a rollup header, which no subject
	// grant can see; "Nats-Rollup: all" would remove every worker's value. The bucket refuses
	// rollups, so the broker answers with an error and stores nothing.
	for _, rollup := range []string{"all", "sub"} {
		purge := nats.NewMsg(ownKey)
		purge.Header.Set("KV-Operation", "PURGE")
		purge.Header.Set("Nats-Rollup", rollup)
		_, err := workerJS.PublishMsg(purge)
		require.ErrorContains(t, err, "rollup not permitted", "a rollup %s purge through the worker's heartbeat grant", rollup)
	}
	held, err := listenerJS.StreamInfo(heartbeat)
	require.NoError(t, err)
	require.EqualValues(t, 2, held.State.Msgs, "both workers' heartbeats survive the purge attempts")
	survivor, err := listenerJS.GetLastMsg(heartbeat, otherKey, nats.DirectGet())
	require.NoError(t, err)
	require.Equal(t, "serve", string(survivor.Data))
	require.Empty(t, survivor.Header.Get("KV-Operation"), "another worker's heartbeat was turned into a purge marker")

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
		{api + "STREAM.PURGE." + heartbeat, mustJSON(t, map[string]any{"filter": otherKey})},
		{api + "STREAM.MSG.DELETE." + heartbeat, mustJSON(t, map[string]any{"seq": 1})},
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
	// Asked of the broker itself, not over a login: the hook's own login may not even ask about a
	// stream outside the named topology, so its refusal would pass whether or not the stream exists.
	require.True(t, brokerHasStream(t, srv, target.Stream), "the probe cannot see the topology it reconciled")
	require.False(t, brokerHasStream(t, srv, "mqtt5_own"), "a runtime login created a stream of its own")
}

// brokerHasStream reports whether any account on the broker holds a stream of this name.
func brokerHasStream(t *testing.T, srv *natsserver.Server, name string) bool {
	t.Helper()
	jsz, err := srv.Jsz(&natsserver.JSzOptions{Accounts: true, Streams: true})
	require.NoError(t, err)
	for _, acc := range jsz.AccountDetails {
		for _, st := range acc.Streams {
			if st.Name == name {
				return true
			}
		}
	}
	return false
}
