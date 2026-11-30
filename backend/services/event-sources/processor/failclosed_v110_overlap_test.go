// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// A ROLLING UPGRADE ONTO THE FAIL-CLOSED STORE, WITH THE REAL v1.10 READER ON THE OLD SIDE.
//
// The other fail-closed tests run every "old pod" on the CURRENT reader and watch, or infer an
// active reader from metadata, so a v1.10 reader that no longer started or forwarded against a
// store the current build owns would pass them all. Here the old pod reads the store with the
// frozen reader of failclosed_v110_frozen_test.go (its own connection, its own mark detection,
// the release's v1.10 release SHA pinned there) beside a current pod with the setting on, and:
//
//  1. publishes before and during the overlap;
//  2. suspends the current pod's store reader and requires the OLD reader to forward;
//  3. restarts the old pod against the store the current pod owns, with an acknowledged message
//     waiting, and requires the restarted old reader to start and forward it;
//  4. leaves a backlog (both readers off), stops the current pod, and lets the old pod's
//     (current) pass release the store: the backlog and the durables must survive the release;
//  5. resumes ONLY the frozen reader: it drains the backlog, every forward is published before
//     it is acknowledged, nothing stays pending, and the current pass then removes the durables
//     and the marks and puts the store back to discard-old.
//
// The old pod's manager (its watch's take-over, release and finish) is the current build's, as a
// v1.10 flag-off pod's would have been of its own: only the reader and the mark detection are the
// frozen part, which is what a rolling upgrade has to keep compatible.

// v110Record is what the old pod's reader and writer did, by the device's alternate id.
type v110Record struct {
	mu         sync.Mutex
	published  map[string]bool
	handedOut  map[string]string // id -> dedup id the frozen reader gave it
	acked      map[string]bool
	violations []string
	// dedups is every dedup id the frozen reader gave an id, one per hand-out.
	dedups map[string][]string
	// lose names ids whose every inbound-events PubAck the writer reports lost, after the
	// publish really landed; lost counts those reports.
	lose map[string]bool
	lost map[string]int
}

func newV110Record() *v110Record {
	return &v110Record{published: map[string]bool{}, handedOut: map[string]string{}, acked: map[string]bool{},
		dedups: map[string][]string{}, lose: map[string]bool{}, lost: map[string]int{}}
}

func v110AltID(body []byte) string {
	var b struct {
		AltID string `json:"altId"`
	}
	_ = json.Unmarshal(body, &b)
	return b.AltID
}

func (r *v110Record) handOut(body []byte, dedup string) {
	id := v110AltID(body)
	r.mu.Lock()
	r.handedOut[id] = dedup
	r.dedups[id] = append(r.dedups[id], dedup)
	r.mu.Unlock()
}

// ack runs just before the frozen reader's acknowledgement reaches the broker.
func (r *v110Record) ack(body []byte, _ string) {
	id := v110AltID(body)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.published[id] {
		r.violations = append(r.violations, id)
	}
	r.acked[id] = true
}

func (r *v110Record) publishedOK(id string) {
	r.mu.Lock()
	r.published[id] = true
	r.mu.Unlock()
}

// forwardedAll reports whether every id was handed out with a dedup id and acknowledged.
func (r *v110Record) forwardedAll(ids []string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if !r.acked[id] || r.handedOut[id] == "" {
			return false
		}
	}
	return true
}

// losing reports whether this publish of id is to have its PubAck reported lost, and counts it.
func (r *v110Record) losing(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lose[id] {
		r.lost[id]++
	}
	return r.lose[id]
}

func (r *v110Record) lostCount(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lost[id]
}

func (r *v110Record) dedupsOf(id string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.dedups[id]...)
}

func (r *v110Record) ackedBeforePublish() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.violations...)
}

// v110Writer notes each inbound-events PubAck before it reaches the source, which acks after.
type v110Writer struct {
	messaging.OrderedWriter
	rec *v110Record
}

func (w v110Writer) Publish(ctx context.Context, msg messaging.Message, done func(error)) {
	id := string(msg.Value)
	if w.rec.losing(id) {
		w.OrderedWriter.Publish(ctx, msg, func(err error) {
			if err == nil {
				err = errors.New("the PubAck was lost")
			}
			done(err)
		})
		return
	}
	w.OrderedWriter.Publish(ctx, msg, func(err error) {
		if err == nil {
			w.rec.publishedOK(id)
		}
		done(err)
	})
}

// v110Pod is an event-sources pod with the setting OFF whose store source reads with the frozen
// v1.10 reader. The pod's own manager (capture path, watch pass) is the current one.
type v110Pod struct {
	t    *testing.T
	pod  *e2ePod
	rec  *v110Record
	nc   *nats.Conn
	view *frozenStoreView

	mu     sync.Mutex
	reader *frozenReader
	src    *GatewayJetStreamSource
	watch  *frozenWatch
}

func startV110Pod(t *testing.T, serverURL, name string, clock func() time.Time, rec *v110Record) *v110Pod {
	t.Helper()
	pod := startE2EPodWith(t, serverURL, name, false, clock, nil, e2ePodOpts{frozenStore: true})
	nc, err := nats.Connect(serverURL)
	require.NoError(t, err)
	js, err := nc.JetStream()
	require.NoError(t, err)
	f := &v110Pod{t: t, pod: pod, rec: rec, nc: nc, view: &frozenStoreView{js: js, instance: e2eInstance}}
	t.Cleanup(f.stop)
	// Start-up: a pod with the setting off reads the store when it is marked for the instance.
	if f.view.marked() {
		f.startReader(js)
	}
	f.startWatch(js)
	return f
}

func (f *v110Pod) startWatch(js nats.JetStreamContext) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watch = startFrozenWatch(f.view, 200*time.Millisecond, func() { f.startReader(js) })
}

func (f *v110Pod) startReader(js nats.JetStreamContext) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reader != nil {
		return
	}
	r := newFrozenReader(js, f.view, e2eInstance)
	r.onAck, r.onHandOut = f.rec.ack, f.rec.handOut
	w, err := NewInboundWriter(f.pod.nmgr, 64)
	require.NoError(f.t, err)
	src := e2eSource(f.t, "gw-"+f.pod.name+"-v110")
	src.UseMessageStore()
	require.NoError(f.t, src.Initialize(context.Background()))
	src.SetReader(r)
	src.SetWriter(v110Writer{OrderedWriter: w, rec: f.rec})
	require.NoError(f.t, src.Start(context.Background()))
	f.reader, f.src = r, src
}

func (f *v110Pod) reading() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reader != nil
}

// pause stops the pod's watch and its frozen reader: nothing of this pod reads the store.
func (f *v110Pod) pause() {
	f.mu.Lock()
	w := f.watch
	f.watch = nil
	f.mu.Unlock()
	w.Stop()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reader == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = f.src.Stop(ctx)
	f.reader.Close()
	f.reader, f.src = nil, nil
}

// resume starts the frozen watch again; it starts the reader when it sees the store marked.
func (f *v110Pod) resume() {
	js, err := f.nc.JetStream()
	require.NoError(f.t, err)
	f.startWatch(js)
}

func (f *v110Pod) stop() {
	if f.nc == nil {
		return
	}
	f.pause()
	f.pod.stop()
	f.nc.Close()
	f.nc = nil
}

func TestAV110ReaderOverlapsTheCurrentFailClosedPod(t *testing.T) {
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true,
		StoreDir: dctest.JetStreamStoreDir(t), ServerName: "fce2e", NoLog: true, NoSigs: true,
		MQTT: natsserver.MQTTOpts{Host: "127.0.0.1", Port: -1}})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(15*time.Second))
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	mqttURL := fmt.Sprintf("tcp://127.0.0.1:%d", dctest.MQTTPort(t, srv))

	var clockMu sync.Mutex
	var skew time.Duration
	clock := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return time.Now().Add(skew) }
	advance := func(d time.Duration) { clockMu.Lock(); skew += d; clockMu.Unlock() }

	// The frozen names are what the current build still creates: a drift here is the overlap's
	// first break, before any message moves.
	var events messaging.MqttFailClosedDurable
	for _, d := range messaging.MqttFailClosedDurables(e2eInstance) {
		if d.Kind == messaging.MqttFailClosedEvents {
			events = d
		}
	}
	require.Equal(t, frozenEventsDurable(e2eInstance), events.Name, "the events durable was renamed since "+frozenV110Release)
	require.Empty(t, events.Filter, "the events durable gained a broker filter since "+frozenV110Release)
	fw, also := frozenEventsForwards(e2eInstance)
	require.Equal(t, fw, events.Forwards)
	require.Equal(t, also, events.AlsoForwards)

	acked := map[string]bool{}
	dev := connectE2EDevice(t, mqttURL)
	publish := func(prefix string, n int) []string {
		ids := e2eIds(prefix, n)
		dev.publishAcked(ids...)
		for _, id := range ids {
			acked[id] = true
		}
		return ids
	}
	await := func(what string) { awaitInbound(t, js, acked, 30*time.Second, what) }
	forwarded := func(rec *v110Record, ids []string, what string) {
		require.Eventuallyf(t, func() bool { return rec.forwardedAll(ids) }, 30*time.Second, 50*time.Millisecond,
			"%s: the v1.10 reader did not forward every id with a dedup id", what)
	}

	// 1. The current pod holds the store; publishes before and during the overlap arrive.
	podA := startE2EPod(t, srv.ClientURL(), "A-on", true, clock, nil)
	podA.startStore()
	require.Eventually(t, func() bool { return podA.nmgr.MqttStoreSkipsDirectCopiesForTesting(t) },
		30*time.Second, 50*time.Millisecond, "the from marks were never recorded")
	publish("pre", 5)
	await("before the overlap")

	rec1 := newV110Record()
	old1 := startV110Pod(t, srv.ClientURL(), "O1-v110", clock, rec1)
	require.True(t, old1.pod.nmgr.MqttMessageStoreMarked(), "the old pod did not see the store held")
	require.True(t, old1.reading(), "the v1.10 start-up did not start its store reader on a marked store")
	publish("during", 5)
	await("during the overlap")

	// 2. With the current reader off, only the old one can forward.
	podA.stopStore()
	only := publish("only-old", 5)
	await("with the current reader suspended")
	forwarded(rec1, only, "the old reader alone")
	podA.startStore()

	// 3. The old pod restarts against the store the current pod owns; a message waits for it.
	old1.stop()
	podA.stopStore()
	waiting := publish("restart", 5)
	rec2 := newV110Record()
	old2 := startV110Pod(t, srv.ClientURL(), "O2-v110", clock, rec2)
	require.True(t, old2.pod.nmgr.MqttMessageStoreMarked(), "the restarted old pod did not see the store held")
	require.True(t, old2.reading(), "the restarted v1.10 pod did not start its store reader")
	await("after the old pod restarted")
	forwarded(rec2, waiting, "the restarted old reader")
	podA.startStore()

	// 4. Release with a backlog: nothing reads, the holder goes, the old pod's pass releases.
	old2.pause()
	podA.stopStore()
	backlog := publish("backlog", 6)
	time.Sleep(time.Second)
	for _, id := range backlog {
		require.Zerof(t, inboundCounts(t, js)[id], "%s was forwarded with every reader off", id)
	}
	podA.stop()
	advance(2 * time.Minute)
	require.Eventually(t, func() bool {
		si, err := js.StreamInfo(messaging.MqttMessageStore)
		if err != nil {
			return false
		}
		md := si.Config.Metadata
		return md["io.devicechain.mqtt-fail-closed.owner"] == "" && md["io.devicechain.mqtt-fail-closed.released"] == e2eInstance
	}, 15*time.Second, 50*time.Millisecond, "the pod with the setting off never released the store")
	ci, err := js.ConsumerInfo(messaging.MqttMessageStore, events.Name)
	require.NoError(t, err, "the release removed the events durable while a backlog was left")
	require.GreaterOrEqual(t, int(ci.NumPending)+ci.NumAckPending, len(backlog), "the release dropped part of the backlog")

	// 5. Only the frozen reader resumes: it drains, in order, and the current pass cleans up.
	old2.resume()
	await("after the old reader drained the backlog")
	forwarded(rec2, backlog, "the old reader draining the backlog")
	require.Empty(t, rec2.ackedBeforePublish(), "the v1.10 reader acknowledged a message before its inbound-events PubAck")
	require.Eventually(t, func() bool {
		ci, err := js.ConsumerInfo(messaging.MqttMessageStore, events.Name)
		return err == nil && ci.NumPending == 0 && ci.NumAckPending == 0
	}, 30*time.Second, 50*time.Millisecond, "the durable still has messages pending or unacknowledged")
	advance(2 * time.Minute)
	require.Eventually(t, func() bool {
		for n := range js.ConsumerNames(messaging.MqttMessageStore) {
			if n == events.Name {
				return false
			}
		}
		si, err := js.StreamInfo(messaging.MqttMessageStore)
		if err != nil {
			return false
		}
		md := si.Config.Metadata
		return si.Config.Discard == nats.DiscardOld && md["io.devicechain.mqtt-fail-closed.owner"] == "" &&
			md["io.devicechain.mqtt-fail-closed.released"] == ""
	}, 15*time.Second, 50*time.Millisecond, "the current pass never removed the drained durables and marks")
	time.Sleep(500 * time.Millisecond)
	publish("final", 3)
	await("after the store was released")

	// Exactly the PUBACKed set, each once.
	time.Sleep(time.Second)
	got := inboundCounts(t, js)
	for id, n := range got {
		require.Truef(t, acked[id], "inbound-events holds %q, which was never PUBACKed", id)
		require.Equalf(t, 1, n, "%q reached inbound-events %d times", id, n)
	}
	require.Len(t, got, len(acked))
}

// currentDedups records the dedup id of each message the current pod's store source publishes to
// inbound-events, and whether that publish was PubAcked.
type currentDedups struct {
	messaging.OrderedWriter
	mu        sync.Mutex
	dedups    map[string][]string
	published map[string]bool
}

func (w *currentDedups) Publish(ctx context.Context, msg messaging.Message, done func(error)) {
	id := string(msg.Value)
	w.mu.Lock()
	w.dedups[id] = append(w.dedups[id], msg.DedupID)
	w.mu.Unlock()
	w.OrderedWriter.Publish(ctx, msg, func(err error) {
		if err == nil {
			w.mu.Lock()
			w.published[id] = true
			w.mu.Unlock()
		}
		done(err)
	})
}

func (w *currentDedups) of(id string) ([]string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.dedups[id]...), w.published[id]
}

// A REDELIVERY THAT CROSSES THE VERSION LINE IS ONE EVENT.
//
// The v1.10 reader forwards a store message to inbound-events, but the PubAck never reaches its
// source, so the message stays unacknowledged. The v1.10 pod goes (as it does in a rollout), the
// store redelivers the SAME sequence, and the current reader forwards it again. Inbound-events
// suppresses the second publish only if both readers named it with the same dedup id: the two
// builds compute that id independently (the frozen copy of the v1.10 helper and store view beside
// the current ones), so a drift in its format, in the epoch it is built from or in the tenant it
// is keyed on passes every same-version redelivery test and lands this one event twice.
func TestAV110RedeliveryReachesTheCurrentReaderUnderTheSameDedupID(t *testing.T) {
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true,
		StoreDir: dctest.JetStreamStoreDir(t), ServerName: "fce2e", NoLog: true, NoSigs: true,
		MQTT: natsserver.MQTTOpts{Host: "127.0.0.1", Port: -1}})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(15*time.Second))
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	mqttURL := fmt.Sprintf("tcp://127.0.0.1:%d", dctest.MQTTPort(t, srv))

	cur := &currentDedups{dedups: map[string][]string{}, published: map[string]bool{}}
	podA := startE2EPod(t, srv.ClientURL(), "A-on", true, time.Now, func(w messaging.OrderedWriter) messaging.OrderedWriter {
		cur.OrderedWriter = w
		return cur
	})
	podA.startStore()
	require.Eventually(t, func() bool { return podA.nmgr.MqttStoreSkipsDirectCopiesForTesting(t) },
		30*time.Second, 50*time.Millisecond, "the from marks were never recorded")
	// Only the v1.10 reader reads while the message is first delivered.
	podA.stopStore()

	const id = "crossver-000"
	rec := newV110Record()
	rec.lose[id] = true
	old := startV110Pod(t, srv.ClientURL(), "O-v110", time.Now, rec)
	require.True(t, old.reading(), "the v1.10 start-up did not start its store reader on a marked store")
	dev := connectE2EDevice(t, mqttURL)
	dev.publishAcked(id)
	// The v1.10 publish landed; its PubAck was reported lost, so the store copy is unacknowledged.
	awaitInbound(t, js, map[string]bool{id: true}, 30*time.Second, "the v1.10 forward")
	require.Eventually(t, func() bool { return rec.lostCount(id) > 0 }, 30*time.Second, 50*time.Millisecond,
		"the v1.10 writer never reported the lost PubAck")
	old.stop()
	frozen := rec.dedupsOf(id)
	require.NotEmpty(t, frozen, "the v1.10 reader handed the message out with no record")
	require.NotEmpty(t, frozen[0], "the v1.10 reader named no dedup id")
	for _, d := range frozen {
		require.Equal(t, frozen[0], d, "the v1.10 reader named one store sequence with two dedup ids")
	}
	_, publishedBefore := cur.of(id)
	require.False(t, publishedBefore, "the current reader forwarded the message while it was suspended")

	// The current reader takes the redelivery of the same store sequence once its ack wait ends.
	podA.startStore()
	require.Eventually(t, func() bool {
		_, published := cur.of(id)
		return published
	}, 30*time.Second, 50*time.Millisecond, "the current reader never forwarded the redelivered message")
	current, _ := cur.of(id)
	for _, d := range current {
		require.Equal(t, frozen[0], d, "the current reader named the redelivery with another dedup id than v1.10 did")
	}
	require.Eventually(t, func() bool {
		ci, err := js.ConsumerInfo(messaging.MqttMessageStore, frozenEventsDurable(e2eInstance))
		return err == nil && ci.NumPending == 0 && ci.NumAckPending == 0
	}, 30*time.Second, 50*time.Millisecond, "the redelivered message was never acknowledged")
	time.Sleep(time.Second)
	require.Equal(t, map[string]int{id: 1}, inboundCounts(t, js), "inbound-events must hold the event exactly once")
}
