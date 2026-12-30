// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	dctest "github.com/devicechain-io/dc-microservice/test"
)

// drainCluster is a three-node cluster whose routes can be silenced, carrying a fail-closed
// store and its durables at three replicas.
type drainCluster struct {
	t       *testing.T
	servers []*natsserver.Server
	opts    []*natsserver.Options
	faults  *dctest.RouteFaults
	nc      *nats.Conn
	js      nats.JetStreamContext
}

func startDrainCluster(t *testing.T) *drainCluster {
	t.Helper()
	opts := make([]*natsserver.Options, 3)
	servers, faults := dctest.StartJetStreamClusterConfigured(t, 3, func(i int, o *natsserver.Options) { opts[i] = o })
	nc, err := nats.Connect(servers[0].ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream(nats.MaxWait(10 * time.Second))
	require.NoError(t, err)
	return &drainCluster{t: t, servers: servers, opts: opts, faults: faults, nc: nc, js: js}
}

// stepDownTo moves the leader named by the API subject to the server preferred, and reports
// whether the broker confirmed the move.
func (dc *drainCluster) stepDownTo(subject, preferred string) bool {
	body, _ := json.Marshal(map[string]any{"placement": map[string]any{"preferred": preferred}})
	msg, err := dc.nc.Request(subject, body, 5*time.Second)
	if err != nil {
		return false
	}
	var resp struct {
		Error   *jsAPIError `json:"error"`
		Success bool        `json:"success"`
	}
	return json.Unmarshal(msg.Data, &resp) == nil && resp.Error == nil && resp.Success
}

func (dc *drainCluster) streamLeader() string {
	si, err := dc.js.StreamInfo(MqttMessageStore)
	if err != nil || si.Cluster == nil {
		return ""
	}
	return si.Cluster.Leader
}

func (dc *drainCluster) consumerLeader(name string) string {
	ci, err := dc.js.ConsumerInfo(MqttMessageStore, name)
	if err != nil || ci.Cluster == nil {
		return ""
	}
	return ci.Cluster.Leader
}

// keepOff moves the stream's and every platform durable's leader off server s, onto server
// keep. s must not be the meta leader: a meta step-down needs the system account.
func (dc *drainCluster) keepOff(s, keep int) {
	dc.t.Helper()
	off, on := dc.servers[s].Name(), dc.servers[keep].Name()
	require.Eventually(dc.t, func() bool {
		if l := dc.metaLeader(); l == off || l == "" {
			return false
		}
		if l := dc.streamLeader(); l == off || l == "" {
			dc.stepDownTo("$JS.API.STREAM.LEADER.STEPDOWN."+MqttMessageStore, on)
			return false
		}
		for _, d := range MqttFailClosedDurables(guardInstance) {
			if l := dc.consumerLeader(d.Name); l == off || l == "" {
				dc.stepDownTo("$JS.API.CONSUMER.LEADER.STEPDOWN."+MqttMessageStore+"."+d.Name, on)
				return false
			}
		}
		return true
	}, 60*time.Second, 250*time.Millisecond, "no leader could be moved off %s", off)
}

// quietServer picks the server to silence: not the one the test's client is connected to, and
// not the meta leader. keep is the other one.
func (dc *drainCluster) quietServer() (s, keep int) {
	dc.t.Helper()
	var meta string
	require.Eventually(dc.t, func() bool { meta = dc.metaLeader(); return meta != "" }, 30*time.Second, 100*time.Millisecond)
	if dc.servers[2].Name() == meta {
		return 1, 2
	}
	return 2, 1
}

func (dc *drainCluster) metaLeader() string {
	for _, s := range dc.servers {
		if s.JetStreamIsLeader() {
			return s.Name()
		}
	}
	return ""
}

// publish stores n events, asynchronously, and returns the store sequences the broker
// acknowledged: what the gateway's PUBACK to a device reports.
//
// Every one of the n is stored, or the test stops: the tests build their backlogs from n, and
// a publish dropped on the way is a premise that failed, not a smaller backlog. A publish the
// client refused (its in-flight window stayed full past the stall wait, which a slow runner
// reaches) and one the broker answered with an error were not stored, so both are sent again;
// one that got no answer at all may have been, so it is not, and the test stops naming it.
func (dc *drainCluster) publish(from, n int) map[uint64]bool {
	dc.t.Helper()
	acked := map[uint64]bool{}
	type inflight struct {
		f    nats.PubAckFuture
		subj string
		data []byte
	}
	failures := map[string]int{}
	var retry []inflight
	// Below the client's in-flight cap (4,000 by default), so a batch does not by itself make
	// PublishAsync wait.
	futures := make([]inflight, 0, 2048)
	flush := func() {
		select {
		case <-dc.js.PublishAsyncComplete():
		case <-time.After(60 * time.Second):
		}
		unanswered := 0
		for _, p := range futures {
			select {
			case pa := <-p.f.Ok():
				acked[pa.Sequence] = true
			case err := <-p.f.Err():
				failures[err.Error()]++
				retry = append(retry, p)
			default:
				unanswered++
			}
		}
		futures = futures[:0]
		require.Zero(dc.t, unanswered, "publishes the broker never answered (they may be stored, so they "+
			"are not sent again); failures so far: %v", failures)
	}
	send := func(subj string, data []byte) {
		var f nats.PubAckFuture
		var err error
		for try := 0; try < 10; try++ {
			if f, err = dc.js.PublishAsync(subj, data); err == nil {
				break
			}
			failures[err.Error()]++
			flush()
		}
		require.NoError(dc.t, err, "publishing %s; failures so far: %v", subj, failures)
		futures = append(futures, inflight{f: f, subj: subj, data: data})
		if len(futures) == cap(futures) {
			flush()
		}
	}
	for i := 0; i < n; i++ {
		send(fmt.Sprintf("%s%s.%s.devices.d%d.events", mqttMsgsSubjectPrefix, guardInstance, guardTenant, (from+i)%500),
			[]byte(fmt.Sprintf("m%d", from+i)))
	}
	flush()
	for round := 0; len(retry) > 0 && round < 5; round++ {
		again := retry
		retry = nil
		for _, p := range again {
			send(p.subj, p.data)
		}
		flush()
	}
	require.Empty(dc.t, retry, "publishes still refused after retries; failures: %v", failures)
	if len(failures) > 0 {
		dc.t.Logf("publish: sent again after %v", failures)
	}
	return acked
}

// manager is a fail-closed manager over the cluster at three replicas, its store bound well
// above the backlogs these tests build, reading the broker through js.
func (dc *drainCluster) manager(on bool, js nats.JetStreamContext, clock *fcClock) *NatsManager {
	dc.t.Helper()
	m := failClosedManager(dc.t, dc.nc, js, guardInstance, on)
	n := &m.Microservice.InstanceConfiguration.Infrastructure.Nats
	n.StreamReplicas = 3
	n.StreamMaxBytes = 1 << 30
	n.StreamMaxBytesCold = 1 << 30
	m.mqttClock = clock.now
	require.Eventually(dc.t, m.brokerIsClustered, 10*time.Second, 50*time.Millisecond, "premise: the manager sees a cluster")
	return m
}

// moveLeaders moves the store's leader and the events durable's leader, each confirmed.
func (dc *drainCluster) moveLeaders(durable string) {
	dc.t.Helper()
	for _, subj := range []string{
		"$JS.API.STREAM.LEADER.STEPDOWN." + MqttMessageStore,
		"$JS.API.CONSUMER.LEADER.STEPDOWN." + MqttMessageStore + "." + durable,
	} {
		require.Eventuallyf(dc.t, func() bool {
			msg, err := dc.nc.Request(subj, nil, 5*time.Second)
			return err == nil && !strings.Contains(string(msg.Data), `"error"`)
		}, 60*time.Second, 250*time.Millisecond, "%s was never confirmed", subj)
	}
}

// awaitSettled waits until the store and every platform durable have a leader and every
// replica current, which a pass needs to write the release and to finish.
func (dc *drainCluster) awaitSettled() {
	dc.t.Helper()
	require.Eventually(dc.t, func() bool {
		si, err := dc.js.StreamInfo(MqttMessageStore)
		if err != nil || unsettledGroup(si.Cluster, 3, true) != "" {
			return false
		}
		for _, d := range MqttFailClosedDurables(guardInstance) {
			ci, err := dc.js.ConsumerInfo(MqttMessageStore, d.Name)
			if err != nil || unsettledGroup(ci.Cluster, 3, true) != "" {
				return false
			}
		}
		return true
	}, 2*time.Minute, 250*time.Millisecond, "the cluster never settled")
}

// drainWatchPass waits for one actual watch pass. Even after awaitSettled, the
// replicated locks bucket can still report the previous pass's key as taken.
// Like the watch, don't count a skipped pass: it neither writes nor samples
// the gauges. Allow the same lock lifetime as startup, and surface every error
// and the first non-skipped result, even if it made no progress.
func drainWatchPass(t *testing.T, mgr *NatsManager, m *MqttFailClosedMetrics) mqttFailClosedReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), mqttFailClosedLockWait)
	defer cancel()
	for {
		rep, err := mgr.checkMqttFailClosed(ctx, m)
		// No answer from the broker is not a look at the store either. The watch asks again.
		if !errors.Is(err, nats.ErrNoStreamResponse) {
			require.NoError(t, err)
			if rep.standing != mqttStandingSkipped {
				return rep
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("the drain watch never acquired the lock")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Hold the lock for the first attempt, then free it as the next one starts.
// A single check returns nil error but has not made the requested pass.
func TestDrainWatchPassDoesNotCountASkippedCheck(t *testing.T) {
	f := newFcFleet(t)
	f.start("on", true, 0)
	off := f.start("off", false, 0).nmgr
	f.clock.advance(mqttFailClosedLeaseTTL)
	kv, err := off.mqttFailClosedLockBucket()
	require.NoError(t, err)
	key := kvKey(mqttFailClosedLockName)
	rev, err := kv.Create(key, []byte("another pod"))
	require.NoError(t, err)
	attempts := 0
	off.mqttPassHook = func(point string) {
		if point == "decided" {
			attempts++
			if attempts == 2 {
				require.NoError(t, kv.Delete(key, nats.LastRevision(rev)))
			}
		}
	}
	rep := drainWatchPass(t, off, nil)
	require.True(t, rep.released, "a skipped check did not release the store")
	require.Equal(t, 2, attempts)
}

// falseZeroJS answers ConsumerInfo for one durable with what a consumer leader whose copy of
// the store is behind answers (nats-server 2.15, consumer.checkNumPending): nothing pending and
// nothing awaiting an ack, with its real ack floor and delivered position. That answer is read
// from the server's code; neither three nats-server processes (the zeros an earlier chaos run
// printed were timed-out ConsumerInfo requests) nor the in-process cluster opened the window
// on its own (step-downs every 5 s under 8k/s with a reader behind; a server
// restarted into a 400k backlog with the durable's leader moved onto it as it caught up; a
// killed consumer leader: the count stayed right in each), so the window is put in here, at
// the one boundary that reads it, while everything else is the real replicated store going
// through real leader moves and a real restart.
type falseZeroJS struct {
	nats.JetStreamContext
	durable string
	armed   atomic.Bool
}

func (j *falseZeroJS) ConsumerInfo(stream, name string, opts ...nats.JSOpt) (*nats.ConsumerInfo, error) {
	ci, err := j.JetStreamContext.ConsumerInfo(stream, name, opts...)
	if err == nil && stream == MqttMessageStore && name == j.durable && j.armed.Load() {
		cp := *ci
		cp.NumPending, cp.NumAckPending = 0, 0
		return &cp, nil
	}
	return ci, err
}

// drainReader reads one durable and records the store sequence of every message it acked.
//
// An AckSync that returns an error has an UNKNOWN outcome, not a failed one: on a replicated
// durable the reply is sent only once the ack has been applied, so a durable that loses quorum
// for a moment (a leader move, a restarted server catching up) can apply the ack after the
// request has timed out. That message is acked and is never delivered again, so a reader that
// only counts an ack it saw confirmed waits for it forever. The reader keeps such a delivery
// and acks it again on every pass until a reply comes: an ack of a message that is already
// acked is applied and answered like any other.
type drainReader struct {
	sub  *nats.Subscription
	read map[uint64]bool
	// unconfirmed is every delivery whose ack has not been answered yet, by stream sequence.
	unconfirmed map[uint64]*nats.Msg
	// ack acks one delivery and waits for the reply; (*nats.Msg).AckSync outside a test of
	// the reader itself.
	ack func(*nats.Msg) error
	// forgetUnconfirmed is the reader before the fix, for the control: a delivery whose ack
	// went unanswered is dropped rather than acked again.
	forgetUnconfirmed bool
	// maxRetries, when positive, is a reader that acks an unanswered delivery again that many
	// times and then drops it, for the control of a reader whose retry is bounded.
	maxRetries int
	retries    map[uint64]int
}

func newDrainReader(t *testing.T, js nats.JetStreamContext, d MqttFailClosedDurable) *drainReader {
	t.Helper()
	return newDrainReaderOn(t, js, MqttMessageStore, d.Name, d.Filter)
}

func newDrainReaderOn(t *testing.T, js nats.JetStreamContext, stream, durable, filter string) *drainReader {
	t.Helper()
	sub, err := js.PullSubscribe(filter, durable, nats.Bind(stream, durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	return &drainReader{sub: sub, read: map[uint64]bool{}, unconfirmed: map[uint64]*nats.Msg{}, retries: map[uint64]int{},
		ack: func(m *nats.Msg) error { return m.AckSync() }}
}

// readN acks up to n more messages, waiting at most within.
func (r *drainReader) readN(n int, within time.Duration) {
	deadline := time.Now().Add(within)
	got := 0
	confirm := func(seq uint64, m *nats.Msg) {
		if r.read[seq] {
			delete(r.unconfirmed, seq)
			return
		}
		_, retrying := r.unconfirmed[seq]
		if r.ack(m) != nil {
			if retrying {
				r.retries[seq]++
			}
			if !r.forgetUnconfirmed && (r.maxRetries == 0 || r.retries[seq] < r.maxRetries) {
				r.unconfirmed[seq] = m
			} else {
				delete(r.unconfirmed, seq)
			}
			return
		}
		delete(r.unconfirmed, seq)
		r.read[seq] = true
		got++
	}
	for got < n && time.Now().Before(deadline) {
		for seq, m := range r.unconfirmed {
			confirm(seq, m)
		}
		if got >= n {
			return
		}
		msgs, _ := r.sub.Fetch(min(256, n-got), nats.MaxWait(time.Second))
		for _, m := range msgs {
			md, err := m.Metadata()
			if err != nil {
				continue
			}
			if r.read[md.Sequence.Stream] {
				_ = r.ack(m) // a redelivery of what is already read: nothing to count
				continue
			}
			confirm(md.Sequence.Stream, m)
		}
	}
}

// readAll acks until every acknowledged sequence has been read, waiting at most within.
func (r *drainReader) readAll(acked map[uint64]bool, within time.Duration) {
	deadline := time.Now().Add(within)
	for r.unread(acked) > 0 && time.Now().Before(deadline) {
		r.readN(r.unread(acked), time.Until(deadline))
	}
}

func (r *drainReader) unread(acked map[uint64]bool) int {
	n := 0
	for seq := range acked {
		if !r.read[seq] {
			n++
		}
	}
	return n
}

// A delivery whose ack was applied but whose reply never came is counted as read. The ack of
// sequence 2 reaches the server (it is applied: the durable's ack floor passes it and it is
// never delivered again) and the reader is told it failed, which is what a replicated durable
// that applies an ack after its request timed out does. The control is the reader before the
// fix, which drops that delivery: it reads everything else, waits out the ack wait, and still
// counts one message unread, because nothing will ever deliver it again. That is the one
// message TestAFinishNeverTrustsAZeroPendingCountOverABacklog once failed on under -race.
//
// The reply can be lost more than once in a row (a leader that stays unavailable across
// several of the reader's passes), so the delivery must stay unconfirmed, and be acked again,
// until a reply finally comes, and be counted exactly once when it does: a reader that retried
// only once would strand it on the second timeout.
//
// GUARD: kills a drain reader that counts a message read only on an ack reply it saw, or that
// gives up on an unanswered delivery after a bounded number of retries.
func TestADrainReaderCountsAnAckWhoseReplyWasLost(t *testing.T) {
	for _, tc := range []struct {
		name     string
		preFix   bool
		timeouts int
		// retries bounds the reader's retries of an unanswered delivery; 0 is unbounded.
		retries int
	}{
		{"control: the unanswered delivery is dropped", true, 1, 0},
		{"the unanswered delivery is acked again", false, 1, 0},
		{"control: several consecutive timeouts, the delivery is dropped", true, 3, 0},
		{"control: several consecutive timeouts, a reader that retries only once", false, 3, 1},
		{"several consecutive timeouts, the delivery is acked until a reply comes", false, 3, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := startEmbeddedServer(t)
			nc, err := nats.Connect(srv.ClientURL())
			require.NoError(t, err)
			t.Cleanup(nc.Close)
			js, err := nc.JetStream(nats.MaxWait(5 * time.Second))
			require.NoError(t, err)
			const stream, durable, subject = "drainreader", "drainreader-d", "drainreader.x"
			_, err = js.AddStream(&nats.StreamConfig{Name: stream, Subjects: []string{subject}})
			require.NoError(t, err)
			const ackWait = time.Second
			_, err = js.AddConsumer(stream, &nats.ConsumerConfig{Durable: durable,
				AckPolicy: nats.AckExplicitPolicy, AckWait: ackWait})
			require.NoError(t, err)
			acked := map[uint64]bool{}
			for i := 0; i < 3; i++ {
				pa, err := js.Publish(subject, []byte{byte(i)})
				require.NoError(t, err)
				acked[pa.Sequence] = true
			}

			r := newDrainReaderOn(t, js, stream, durable, subject)
			r.forgetUnconfirmed = tc.preFix
			r.maxRetries = tc.retries
			control := tc.preFix || tc.retries > 0
			lost, replied, attempts := 0, 0, 0
			r.ack = func(m *nats.Msg) error {
				md, err := m.Metadata()
				if err == nil && md.Sequence.Stream == 2 {
					attempts++
					// Between the first lost reply and the answer the sequence is
					// unconfirmed: never read, held for another ack.
					if lost > 0 && !control {
						require.False(t, r.read[2], "a sequence whose ack was never answered was counted read")
						require.Contains(t, r.unconfirmed, uint64(2), "the unanswered delivery was dropped before a reply came")
					}
				}
				if err == nil && md.Sequence.Stream == 2 && lost < tc.timeouts {
					lost++
					// The ack goes to the server and is applied there, as AckSync would send it,
					// but the client never learns: AckSync after a timeout leaves the message
					// unmarked, so this does too.
					if _, err := nc.Request(m.Reply, nil, 5*time.Second); err != nil {
						return err
					}
					return nats.ErrTimeout
				}
				if err == nil && md.Sequence.Stream == 2 {
					replied++
				}
				return m.AckSync()
			}
			r.readAll(acked, 2*ackWait+time.Second+time.Duration(tc.timeouts)*2*time.Second)
			wantLost := tc.timeouts
			if tc.preFix {
				wantLost = 1 // the reader before the fix never asks again
			} else if tc.retries > 0 {
				wantLost = 1 + tc.retries // the first ack, then its bounded retries
			}
			require.Equal(t, wantLost, lost, "premise: the replies to the first acks of one delivery were lost")
			ci, err := js.ConsumerInfo(stream, durable)
			require.NoError(t, err)
			require.EqualValues(t, 3, ci.AckFloor.Stream, "premise: every ack, the unanswered one too, was applied")
			require.Zero(t, ci.NumAckPending, "premise: nothing is left to redeliver")

			if control {
				require.Equal(t, 1, r.unread(acked),
					"control: the reader before the fix counts an applied ack whose reply was lost as unread, forever")
				return
			}
			require.Zero(t, r.unread(acked), "a delivery whose ack reply was lost was never counted read")
			require.Equal(t, 1, replied, "the delivery is counted on exactly one answered ack")
			require.Equal(t, tc.timeouts+1, attempts, "the delivery is acked again on every pass until a reply comes, and no more")
			require.Empty(t, r.unconfirmed, "an answered delivery is no longer held")
			require.Len(t, r.read, 3, "every message was counted read exactly once")
		})
	}
}

// preFixDrained is the rule the finish decided "drained" by before it read the store: nothing
// pending and nothing awaiting an ack, or acked past the cut.
func preFixDrained(ci *nats.ConsumerInfo, drainTo uint64) bool {
	empty := ci.NumPending == 0 && ci.NumAckPending == 0
	return empty || ci.AckFloor.Stream >= drainTo
}

// 🔴 A RELEASED STORE'S DURABLES ARE NOT REMOVED ON A ZERO PENDING COUNT THE STORE CONTRADICTS.
// A replicated store holds a backlog its events durable has not been handed (40k of 60k
// acknowledged by the store, which is what a device's PUBACK reports), a server is restarted
// into the backlog, and the store's leader and the durable's leader both move. The store is
// released and its grace runs out while the durable's leader reports what a leader with a copy
// that is behind reports: 0 pending, 0 awaiting an ack.
//
// The control applies the rule the finish used to apply to that answer, and does what the
// finish then did: it deletes the durables, and with no consumer left interest retention
// removes the store copies, so every PUBACKed message not yet read is gone. With the fix the
// finish reads the store, sees the backlog below the cut, and keeps the durables (and the
// backlog gauge is withdrawn rather than reading 0); once the reader has read everything it
// finishes, with the count still lying, and nothing PUBACKed was lost.
//
// GUARD: kills a finish that decides "drained" from the durable's pending count.
func TestAFinishNeverTrustsAZeroPendingCountOverABacklog(t *testing.T) {
	for _, tc := range []struct {
		name   string
		preFix bool
	}{
		{"control: the pending count decides", true},
		{"the store decides", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fastMqttStoreLookup(t)
			dc := startDrainCluster(t)
			clock := newFcClock()
			on := dc.manager(true, dc.js, clock)
			_, err := on.ReconcileMqttFailClosed(context.Background())
			require.NoError(t, err)
			ev := fcDurable(t, guardInstance, MqttFailClosedEvents)
			r := newDrainReader(t, dc.js, ev)

			const published, readFirst = 60_000, 20_000
			acked := dc.publish(0, published)
			require.Len(t, acked, published, "premise: every publish was stored")
			r.readN(readFirst, 2*time.Minute)
			require.Len(t, r.read, readFirst, "premise: the reader read part of the backlog")

			// Real faults while the backlog is there: a server restarted into it, and both
			// leaders moved.
			s, keep := dc.quietServer()
			dc.keepOff(s, keep)
			_, err = dc.faults.Restart(s, dc.opts[s])
			require.NoError(t, err)
			dc.moveLeaders(ev.Name)
			dc.awaitSettled()

			fz := &falseZeroJS{JetStreamContext: dc.js, durable: ev.Name}
			off := dc.manager(false, fz, clock)
			clock.advance(mqttFailClosedLeaseTTL)
			rep := drainWatchPass(t, off, nil)
			require.True(t, rep.released, "premise: the store was released")
			clock.advance(mqttFailClosedReleaseGrace)

			fz.armed.Store(true)
			real, err := dc.js.ConsumerInfo(MqttMessageStore, ev.Name)
			require.NoError(t, err)
			require.EqualValues(t, published-readFirst, real.NumPending, "premise: the backlog is real")
			lied, err := fz.ConsumerInfo(MqttMessageStore, ev.Name)
			require.NoError(t, err)
			require.Zero(t, lied.NumPending, "premise: the durable's leader reports nothing pending")

			// The first pass after the grace records the cut, which the control needs.
			m := fcMetrics(guardInstance)
			rep = drainWatchPass(t, off, m)
			si, err := dc.js.StreamInfo(MqttMessageStore)
			require.NoError(t, err)
			cut, ok := si.Config.Metadata[mqttFailClosedDrainToKey]
			require.Truef(t, ok, "premise: the pass recorded the drain cut (report: %+v)", rep)
			drainTo, err := strconv.ParseUint(cut, 10, 64)
			require.NoError(t, err)

			if tc.preFix {
				require.False(t, rep.finished, "premise: the fixed finish refused; the control is the old rule alone")
				for _, d := range MqttFailClosedDurables(guardInstance) {
					ci, err := fz.ConsumerInfo(MqttMessageStore, d.Name)
					require.NoError(t, err)
					require.Truef(t, preFixDrained(ci, drainTo), "control: the old rule takes %s for drained", d.Name)
				}
				for _, d := range MqttFailClosedDurables(guardInstance) {
					require.NoError(t, dc.js.DeleteConsumer(MqttMessageStore, d.Name))
				}
				require.Eventually(t, func() bool {
					si, err := dc.js.StreamInfo(MqttMessageStore)
					return err == nil && si.State.Msgs == 0
				}, 60*time.Second, 250*time.Millisecond, "control: with no consumer left, the store removes its copies")
				lost := r.unread(acked)
				t.Logf("control: the old rule removed the durables over a backlog it was told was empty; %d of %d "+
					"PUBACKed messages were never read and are no longer in the store", lost, published)
				require.Equal(t, published-readFirst, lost, "control: every PUBACKed message not yet read is lost")
				return
			}

			for i := 0; i < 5; i++ {
				require.Falsef(t, rep.finished, "pass %d removed the durables over a backlog of %d", i, published-readFirst)
				for _, d := range MqttFailClosedDurables(guardInstance) {
					_, err := dc.js.ConsumerInfo(MqttMessageStore, d.Name)
					require.NoErrorf(t, err, "pass %d: the durable %s stays", i, d.Name)
				}
				rep = drainWatchPass(t, off, m)
			}
			require.False(t, rep.finished)
			// The gauge: the events durable's backlog is withdrawn, not exported as the 0 its
			// leader reports; the other two, which really hold nothing, read 0.
			require.Equal(t, len(MqttFailClosedDurables(guardInstance))-1, testutil.CollectAndCount(m.durablePending),
				"the events durable's backlog was exported from a count the store contradicts")
			for _, d := range MqttFailClosedDurables(guardInstance) {
				if d.Kind != MqttFailClosedEvents {
					require.Zero(t, testutil.ToFloat64(m.durablePending.WithLabelValues(d.Name)))
				}
			}

			r.readAll(acked, 3*time.Minute)
			require.Zero(t, r.unread(acked), "the reader read the whole backlog")
			for i := 0; i < 60 && !rep.finished; i++ {
				time.Sleep(500 * time.Millisecond)
				rep, err = off.checkMqttFailClosed(context.Background(), m)
				require.NoError(t, err)
			}
			require.True(t, rep.finished, "a drained store was never finished: the count kept lying, and the store "+
				"should have been enough")
			t.Logf("%d PUBACKed, 0 lost; the finish waited out a backlog of %d its durable's leader reported as empty",
				published, published-readFirst)
		})
	}
}

// A drained store is not finished while one of its replicas is down, and is once it is back.
// The finish takes the store's answer only from a cluster that can stand behind it: a leader,
// every replica online and current. Here the reader has read everything, so the store itself
// says "drained", and a follower is shut down: no pass finishes. The control is the same
// store once the follower is restarted and has caught up, which finishes.
//
// GUARD: kills a finish that removes the durables while the store is missing a replica.
func TestAFinishWaitsForEveryReplicaOfTheStore(t *testing.T) {
	fastMqttStoreLookup(t)
	dc := startDrainCluster(t)
	clock := newFcClock()
	on := dc.manager(true, dc.js, clock)
	_, err := on.ReconcileMqttFailClosed(context.Background())
	require.NoError(t, err)
	ev := fcDurable(t, guardInstance, MqttFailClosedEvents)
	r := newDrainReader(t, dc.js, ev)
	acked := dc.publish(0, 5_000)
	r.readAll(acked, time.Minute)
	require.Zero(t, r.unread(acked), "premise: everything was read")

	s, keep := dc.quietServer()
	dc.keepOff(s, keep)
	off := dc.manager(false, dc.js, clock)
	clock.advance(mqttFailClosedLeaseTTL)
	rep, err := off.checkMqttFailClosed(context.Background(), nil)
	require.NoError(t, err)
	require.True(t, rep.released, "premise: the store was released")
	clock.advance(mqttFailClosedReleaseGrace)

	dc.servers[s].Shutdown()
	require.Eventually(t, func() bool {
		si, err := dc.js.StreamInfo(MqttMessageStore)
		return err == nil && unsettledGroup(si.Cluster, 3, true) != ""
	}, 60*time.Second, 250*time.Millisecond, "premise: the store reports the replica gone")
	for i := 0; i < 3; i++ {
		rep = drainWatchPass(t, off, nil)
		require.Falsef(t, rep.finished, "pass %d finished the release with a replica of the store down", i)
	}

	_, err = dc.faults.Restart(s, dc.opts[s])
	require.NoError(t, err)
	for i := 0; i < 120 && !rep.finished; i++ {
		time.Sleep(500 * time.Millisecond)
		rep = drainWatchPass(t, off, nil)
	}
	require.True(t, rep.finished, "control: with every replica back, the drained store finishes")
}

// A released REPLICATED store finishes while devices keep publishing into it. Under steady
// traffic a follower is often an entry or two behind for an instant, and a finish that wants
// every replica current must not be starved by that (the single-server version is
// TestAReleasedStoreFinishesUnderSteadyLoad).
//
// GUARD: kills a settle check that never passes under load on a cluster.
func TestAReleasedReplicatedStoreFinishesUnderSteadyLoad(t *testing.T) {
	fastMqttStoreLookup(t)
	dc := startDrainCluster(t)
	clock := newFcClock()
	on := dc.manager(true, dc.js, clock)
	_, err := on.ReconcileMqttFailClosed(context.Background())
	require.NoError(t, err)
	off := dc.manager(false, dc.js, clock)
	clock.advance(mqttFailClosedLeaseTTL)
	rep, err := off.checkMqttFailClosed(context.Background(), nil)
	require.NoError(t, err)
	require.True(t, rep.released)
	clock.advance(mqttFailClosedReleaseGrace)

	ev := fcDurable(t, guardInstance, MqttFailClosedEvents)
	sub, err := dc.js.PullSubscribe(ev.Filter, ev.Name, nats.Bind(MqttMessageStore, ev.Name))
	require.NoError(t, err)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var read, published atomic.Int64
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			msgs, _ := sub.Fetch(256, nats.MaxWait(200*time.Millisecond))
			for _, m := range msgs {
				_ = m.Ack()
				read.Add(1)
			}
		}
	}()
	go func() {
		defer wg.Done()
		pnc, err := nats.Connect(dc.servers[0].ClientURL())
		if err != nil {
			return
		}
		defer pnc.Close()
		pjs, err := pnc.JetStream(nats.PublishAsyncMaxPending(512))
		if err != nil {
			return
		}
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			for j := 0; j < 20; j++ { // ~2,000/s
				i++
				subj := fmt.Sprintf("%s%s.%s.devices.d%d.events", mqttMsgsSubjectPrefix, guardInstance, guardTenant, i%200)
				if _, err := pjs.PublishAsync(subj, []byte("x")); err == nil {
					published.Add(1)
				}
			}
		}
	}()
	defer func() { close(stop); wg.Wait(); _ = sub.Unsubscribe() }()
	require.Eventually(t, func() bool { return published.Load() > 10_000 }, time.Minute, 100*time.Millisecond,
		"premise: the traffic is steady before the first pass")

	for i := 0; i < 60 && !rep.finished; i++ {
		time.Sleep(500 * time.Millisecond)
		rep, err = off.checkMqttFailClosed(context.Background(), nil)
		require.NoError(t, err)
	}
	t.Logf("published %d, read %d during the check", published.Load(), read.Load())
	require.True(t, rep.finished, "a released replicated store under steady traffic never finished")
}

// A durable that has acked everything up to the drain cut is drained whatever the replicas
// are doing: the ack floor a lagging leader reports can only be LOWER than the truth, so a
// floor at or past the cut needs no settled cluster. Asked after the settled check, as it was,
// a replica that never comes back held the durable forever. The store scan for a durable whose
// floor is still below the cut keeps needing a settled cluster.
//
// GUARD: kills a verdict that checks the cluster before the ack floor, and one that drops the
// settled check from the store scan.
func TestADurableAckedPastTheCutIsDrainedWithAReplicaDown(t *testing.T) {
	fastMqttStoreLookup(t)
	dc := startDrainCluster(t)
	clock := newFcClock()
	on := dc.manager(true, dc.js, clock)
	_, err := on.ReconcileMqttFailClosed(context.Background())
	require.NoError(t, err)
	ev := fcDurable(t, guardInstance, MqttFailClosedEvents)
	r := newDrainReader(t, dc.js, ev)
	acked := dc.publish(0, 3_000)

	s, keep := dc.quietServer()
	dc.keepOff(s, keep)
	off := dc.manager(false, dc.js, clock)
	clock.advance(mqttFailClosedLeaseTTL)
	rep, err := off.checkMqttFailClosed(context.Background(), nil)
	require.NoError(t, err)
	require.True(t, rep.released, "premise: the store was released")
	clock.advance(mqttFailClosedReleaseGrace)
	// The first pass after the grace records the cut; nothing has been read, so it does not finish.
	rep, err = off.checkMqttFailClosed(context.Background(), nil)
	require.NoError(t, err)
	require.False(t, rep.finished, "premise: nothing was read, so the release cannot finish")
	si, err := dc.js.StreamInfo(MqttMessageStore)
	require.NoError(t, err)
	cut := off.marksOf(si).drainTo
	require.NotZero(t, cut, "premise: the drain cut was recorded")

	r.readAll(acked, time.Minute)
	require.Zero(t, r.unread(acked), "premise: everything was read")
	dc.servers[s].Shutdown()
	require.Eventually(t, func() bool {
		si, err := dc.js.StreamInfo(MqttMessageStore)
		return err == nil && unsettledGroup(si.Cluster, 3, true) != ""
	}, 60*time.Second, 250*time.Millisecond, "premise: the store reports the replica gone")

	require.Eventually(t, func() bool {
		v, absent, err := off.mqttDurableDrained(context.Background(), ev, cut)
		return err == nil && !absent && v.drained
	}, 30*time.Second, 250*time.Millisecond, "a durable acked past the cut was held by a replica that is down")

	// The control: a durable whose floor is still below the cut falls to the store scan, which
	// still wants every replica.
	for _, d := range MqttFailClosedDurables(guardInstance) {
		ci, err := dc.js.ConsumerInfo(MqttMessageStore, d.Name)
		require.NoError(t, err)
		if ci.AckFloor.Stream >= cut {
			continue
		}
		v, _, err := off.mqttDurableDrained(context.Background(), d, cut)
		require.NoError(t, err)
		require.Truef(t, v.unsettled && !v.drained, "the %s durable's store scan ran with a replica down: %+v", d.Kind, v)
	}
}
