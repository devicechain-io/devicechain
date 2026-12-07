// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging/internal/capturegap"
	"github.com/devicechain-io/dc-microservice/streams"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

type captureGapTestJS struct {
	nats.JetStreamContext
	capture, mqtt *nats.StreamInfo
	captureErr    error
	calls         []string
}

func (js *captureGapTestJS) StreamInfo(name string, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	js.calls = append(js.calls, name)
	if name == MqttMessageStore {
		return js.mqtt, nil
	}
	return js.capture, js.captureErr
}

func TestMqttCaptureGapSamplerUsesOnlyFailOpen(t *testing.T) {
	for _, failClosed := range []bool{false, true} {
		name := "fail-open"
		if failClosed {
			name = "fail-closed"
		}
		t.Run(name, func(t *testing.T) {
			ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
			ms.InstanceConfiguration.Infrastructure.Nats.MqttFailClosed = failClosed
			reg := prometheus.NewRegistry()
			ms.UseMetricsRegistry(reg)
			g := newCaptureGapMetrics(ms)
			const gaps = "devicechain_eventsources_mqtt_capture_gap_estimated_total"
			const enabled = "devicechain_eventsources_mqtt_capture_accounting_enabled"
			require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP devicechain_eventsources_mqtt_capture_gap_estimated_total Estimated MQTT capture sequence shortfall around capture leadership changes in fail-open mode.
# TYPE devicechain_eventsources_mqtt_capture_gap_estimated_total counter
devicechain_eventsources_mqtt_capture_gap_estimated_total 0
# HELP devicechain_eventsources_mqtt_capture_accounting_enabled 1 when fail-open MQTT capture accounting has a comparable sample interval, 0 otherwise.
# TYPE devicechain_eventsources_mqtt_capture_accounting_enabled gauge
devicechain_eventsources_mqtt_capture_accounting_enabled 0
`), gaps, enabled))
			if failClosed {
				require.Empty(t, g.stream)
			} else {
				require.Equal(t, StreamName(ms.InstanceId, streams.DeviceEventsCapture), g.stream)
			}
		})
	}
}

func TestMqttCaptureGapRetainsPreElectionCheckpointOnReadFailure(t *testing.T) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	g := newCaptureGapMetrics(ms)
	epoch := time.Unix(1000, 0)
	js := &captureGapTestJS{
		capture: &nats.StreamInfo{Created: epoch, Cluster: &nats.ClusterInfo{Leader: "old"}},
		mqtt:    &nats.StreamInfo{Created: epoch, Cluster: &nats.ClusterInfo{Leader: "mqtt"}},
	}
	var tracker capturegap.Tracker
	sample := func(second int64) {
		snapshot, reason := readCaptureGap(context.Background(), js, g.stream)
		snapshot.At = epoch.Add(time.Duration(second) * time.Second)
		snapshot.Started = snapshot.At.Add(-time.Millisecond)
		comparable, status := applyCaptureGapRead(&tracker, snapshot, reason)
		g.publish(&tracker, comparable, status)
	}
	sample(1)
	require.Equal(t, []string{MqttMessageStore, g.stream, MqttMessageStore}, js.calls)
	js.captureErr = errors.New("capture election in progress")
	sample(4)
	require.Zero(t, testutil.ToFloat64(g.enabled))
	require.Equal(t, "capture_unavailable", g.report.Load().status)
	js.captureErr = nil
	js.capture.Cluster.Leader = "new"
	js.mqtt.Cluster.Leader = "new-mqtt"
	for i := int64(0); i < 3; i++ {
		js.capture.State.LastSeq = uint64(1514 + 1000*i)
		js.mqtt.State.LastSeq = uint64(2000 + 1000*i)
		sample(5 + i)
	}
	require.EqualValues(t, 486, g.report.Load().last.Lower, "the settled estimate is shown at once")
	require.Zero(t, testutil.ToFloat64(g.gaps), "and counted once it stops narrowing")
	for i := int64(3); i <= 3+int64(capturegap.RefineWindow/time.Second); i++ {
		js.capture.State.LastSeq = uint64(1514 + 1000*i)
		js.mqtt.State.LastSeq = uint64(2000 + 1000*i)
		sample(5 + i)
	}
	require.EqualValues(t, 486, testutil.ToFloat64(g.gaps))
	require.EqualValues(t, 486, g.report.Load().positive.Lower)
	require.EqualValues(t, 1, testutil.ToFloat64(g.enabled))

	js.mqtt.Config.Metadata = map[string]string{mqttFailClosedOwnerKey: ms.InstanceId}
	sample(9 + int64(capturegap.RefineWindow/time.Second))
	require.Zero(t, testutil.ToFloat64(g.enabled))
	require.Equal(t, capturegap.ModeChanged, g.report.Load().status)
	require.Empty(t, tracker.History)
	require.EqualValues(t, 486, testutil.ToFloat64(g.gaps))
}

type captureGapTestKV struct {
	nats.KeyValue
	revision uint64
	value    []byte
	lostAck  bool
}

type captureGapTestEntry struct {
	nats.KeyValueEntry
	revision uint64
	value    []byte
}

func (e captureGapTestEntry) Revision() uint64 { return e.revision }
func (e captureGapTestEntry) Value() []byte    { return e.value }
func (kv *captureGapTestKV) Get(string) (nats.KeyValueEntry, error) {
	if kv.revision == 0 {
		return nil, nats.ErrKeyNotFound
	}
	return captureGapTestEntry{revision: kv.revision, value: kv.value}, nil
}

func (kv *captureGapTestKV) Create(key string, v []byte) (uint64, error) {
	return kv.Update(key, v, 0)
}

func (kv *captureGapTestKV) Update(key string, v []byte, revision uint64) (uint64, error) {
	if kv.revision != revision {
		return 0, nats.ErrKeyRevisionMismatch
	}
	return kv.Put(key, v)
}

func (kv *captureGapTestKV) Put(_ string, v []byte) (uint64, error) {
	kv.revision++
	kv.value = v
	if kv.lostAck {
		kv.lostAck = false
		return 0, context.DeadlineExceeded
	}
	return kv.revision, nil
}

func TestMqttCaptureGapCommitFencesStaleSampler(t *testing.T) {
	var kv captureGapTestKV
	now := time.Now()
	old, err := claimCaptureGapState(&kv, "capture", now, 1)
	require.NoError(t, err)

	incident := capturegap.Result{At: now, Lower: 374, Estimate: 486, Upper: 598, Width: 224}
	old.record.Tracker.LastCovered, old.record.Tracker.LastPositive = incident, incident
	old.record.Tracker.CoveredThrough = now
	old.record.Tracker.Total = incident.Lower
	kv.lostAck = true
	require.ErrorIs(t, old.save(), context.DeadlineExceeded)

	current, err := claimCaptureGapState(&kv, "capture", now, 2)
	require.NoError(t, err)
	require.True(t, current.record.Tracker.CoveredThrough.Equal(now))
	require.EqualValues(t, 374, current.record.Tracker.Total)
	require.EqualValues(t, 374, current.record.Tracker.LastPositive.Lower)
	require.ErrorIs(t, old.save(), nats.ErrKeyRevisionMismatch)
	_, err = claimCaptureGapState(&kv, "capture", now, 1)
	require.ErrorIs(t, err, ErrStaleEpoch)

	reg := prometheus.NewRegistry()
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
	ms.UseMetricsRegistry(reg)
	g := newCaptureGapMetrics(ms)
	g.publish(&current.record.Tracker, false, "waiting")
	g.publish(&current.record.Tracker, true, "covered")
	require.EqualValues(t, 374, testutil.ToFloat64(g.gaps), "recovered result is exposed once")
}

func TestMqttCaptureGapSamplerResumesOpenIncident(t *testing.T) {
	owner, broker := newJetStreamToggleManager(t)
	standby := newManagerOn(t, broker)
	owner.Microservice.FunctionalArea = "event-sources"
	standby.Microservice.FunctionalArea = "event-sources"
	const ttl = 3 * time.Second
	partition := "mqtt-capture-gap:" + StreamName("test", streams.DeviceEventsCapture)
	first, err := owner.NewDistributedLease(ttl)
	require.NoError(t, err)
	second, err := standby.NewDistributedLease(ttl)
	require.NoError(t, err)
	generation, err := owner.js.StreamInfo(KvStreamName(LeaseBucketName("test")))
	require.NoError(t, err)
	lease, err := first.Acquire(partition)
	require.NoError(t, err)
	var current *Lease
	bucket := captureGapTestBucket(t, owner)
	key := MqttCaptureGapCheckpointKey("test")
	state, err := claimCaptureGapState(bucket, key, generation.Created, lease.Epoch())
	require.NoError(t, err)
	now := time.Now()
	electedAt := now.Add(-18 * time.Second)
	pre := capturegap.Snapshot{
		Started: electedAt.Add(-4 * time.Second), At: electedAt.Add(-3 * time.Second),
		CaptureGeneration: generation.Created, MQTTGeneration: generation.Created,
		CaptureLeader: "old", CaptureSeq: 600, MQTTBefore: 1000, MQTTAfter: 1000,
	}
	state.record.Tracker.Observe(pre)
	require.True(t, state.record.Tracker.Election("election", "new", electedAt, electedAt))
	state.record.Tracker.Reject(electedAt.Add(5 * time.Second))
	require.NoError(t, state.save())
	_, err = second.Acquire(partition)
	require.ErrorIs(t, err, ErrLeaseHeld)
	require.Less(t, time.Since(electedAt), 20*time.Second)
	owner.nc.Close()
	require.Eventually(t, func() bool {
		current, err = second.Acquire(partition)
		return err == nil
	}, 5*time.Second, 25*time.Millisecond, "successor must wait for broker lease expiry")
	t.Cleanup(func() { _ = current.Release() })
	require.False(t, current.HandoverClean())
	require.Greater(t, time.Since(electedAt), 20*time.Second)

	successor, err := claimCaptureGapState(captureGapTestBucket(t, standby), key, generation.Created, current.Epoch())
	require.NoError(t, err)
	tracker := &successor.record.Tracker
	require.NotNil(t, tracker.Incident)
	post := pre
	post.CaptureLeader = "new"
	for i := range 3 {
		post.Started = time.Now().Add(time.Duration(i) * time.Second)
		post.At = post.Started.Add(time.Millisecond)
		post.CaptureSeq = uint64(2164 + 1000*i)
		post.MQTTBefore, post.MQTTAfter = uint64(3050+1000*i), uint64(3050+1000*i)
		require.Equal(t, i == 2, tracker.Observe(post))
	}
	require.NoError(t, successor.save())
	entry, err := successor.kv.Get(key)
	require.NoError(t, err)
	var committed captureGapRecord
	require.NoError(t, json.Unmarshal(entry.Value(), &committed))
	require.NotNil(t, committed.Tracker.Refining, "the resumed incident settles and narrows")
	require.EqualValues(t, 486, committed.Tracker.LastCovered.Lower)
	require.True(t, committed.Tracker.LastCovered.At.Equal(electedAt))
}

func captureGapTestBucket(t *testing.T, nmgr *NatsManager) nats.KeyValue {
	t.Helper()
	bucket, err := nmgr.KeyValueStore(kv.BucketMqttCaptureGap, MqttCaptureGapBucketName(nmgr.Microservice.InstanceId), 0)
	require.NoError(t, err)
	return bucket
}

type captureGapAdvisoryTestJS struct {
	nats.JetStreamContext
	stream string
	before time.Time
	mqtt   atomic.Uint64
}

func (js *captureGapAdvisoryTestJS) StreamInfo(name string, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	switch name {
	case MqttMessageStore:
		return &nats.StreamInfo{Created: js.before, Cluster: &nats.ClusterInfo{Leader: "nats-0"},
			State: nats.StreamState{LastSeq: js.mqtt.Load()}}, nil
	case js.stream:
		return &nats.StreamInfo{Created: js.before, Cluster: &nats.ClusterInfo{Leader: "nats-0"},
			State: nats.StreamState{LastSeq: 600}}, nil
	default:
		return js.JetStreamContext.StreamInfo(name, opts...)
	}
}

func TestMqttCaptureGapSameLeaderBrokerAdvisory(t *testing.T) {
	window := capturegap.RefineWindow
	capturegap.RefineWindow = 2 * time.Second
	t.Cleanup(func() { capturegap.RefineWindow = window })
	nmgr, _ := newJetStreamToggleManager(t)
	nmgr.Microservice.FunctionalArea = "event-sources"
	nmgr.Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	g := newCaptureGapMetrics(nmgr.Microservice)
	js := &captureGapAdvisoryTestJS{JetStreamContext: nmgr.js, stream: g.stream, before: time.Now().Add(-time.Hour)}
	js.mqtt.Store(1000)
	nmgr.js = js
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.takeTerm(ctx, nmgr) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(5 * time.Second):
			t.Error("sampler did not stop")
		}
	})
	started := time.Now()
	require.Eventually(t, func() bool {
		return g.report.Load().status == "covered" && time.Since(started) >= 3*time.Second
	}, 5*time.Second, 10*time.Millisecond)
	// The broker publishes this wire type. The sampled leader name is unchanged.
	js.mqtt.Store(1010)
	data, err := json.Marshal(natsserver.JSStreamLeaderElectedAdvisory{
		TypedEvent: natsserver.TypedEvent{
			Type: natsserver.JSStreamLeaderElectedAdvisoryType, ID: "nats-election-1", Time: time.Now().UTC(),
		},
		Stream: g.stream, Leader: "nats-0",
	})
	require.NoError(t, err)
	require.NoError(t, nmgr.nc.Publish(StreamLeaderElectedSubject(g.stream), data))
	require.Eventually(t, func() bool {
		return g.report.Load().positive.Lower == 10
	}, 5*time.Second, 10*time.Millisecond, "the sampler must see the election between same-leader brackets")
	require.EqualValues(t, 10, testutil.ToFloat64(g.gaps))
}

type captureGapLostAckKV struct {
	nats.KeyValue
}

func (store captureGapLostAckKV) Update(key string, value []byte, revision uint64) (uint64, error) {
	if _, err := store.KeyValue.Update(key, value, revision); err != nil {
		return 0, err
	}
	return 0, context.DeadlineExceeded
}

func TestMqttCaptureGapRecoversLostAckOnTermStartup(t *testing.T) {
	owner, broker := newJetStreamToggleManager(t)
	owner.Microservice.FunctionalArea = "event-sources"
	standby := newManagerOn(t, broker)
	standby.Microservice.FunctionalArea = "event-sources"
	standby.Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	g := newCaptureGapMetrics(standby.Microservice)
	leases, err := owner.NewDistributedLease(DefaultLeaseTTL)
	require.NoError(t, err)
	lease, err := leases.Acquire("mqtt-capture-gap:" + g.stream)
	require.NoError(t, err)
	info, err := owner.js.StreamInfo(KvStreamName(LeaseBucketName("test")))
	require.NoError(t, err)
	store := captureGapTestBucket(t, owner)
	state, err := claimCaptureGapState(store, MqttCaptureGapCheckpointKey("test"), info.Created, lease.Epoch())
	require.NoError(t, err)
	result := capturegap.Result{At: time.Now(), Lower: 10, Estimate: 15, Upper: 20, Width: 10}
	state.record.Tracker.LastCovered = result
	state.record.Tracker.LastPositive = result
	state.record.Tracker.Total = result.Lower
	state.kv = captureGapLostAckKV{store}
	require.ErrorIs(t, state.save(), context.DeadlineExceeded)
	require.NoError(t, lease.Release())

	runOnce := func(nmgr *NatsManager, metrics *captureGapMetrics, want float64) {
		t.Helper()
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		done := make(chan error, 1)
		go func() { done <- metrics.takeTerm(ctx, nmgr) }()
		require.Eventually(t, func() bool {
			return metrics.report.Load().positive.Lower == 10
		}, 5*time.Second, 10*time.Millisecond)
		stop()
		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(5 * time.Second):
			t.Fatal("sampler did not stop")
		}
		require.EqualValues(t, want, testutil.ToFloat64(metrics.gaps))
	}
	runOnce(standby, g, 10)
	owner.Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	runOnce(owner, newCaptureGapMetrics(owner.Microservice), 0)
}

func TestMqttCaptureGapSamplerHasOneLeasePerAccountStream(t *testing.T) {
	owner, broker := newJetStreamToggleManager(t)
	standby := newManagerOn(t, broker)
	owner.Microservice.FunctionalArea = "event-sources"
	standby.Microservice.FunctionalArea = "event-sources"
	g1 := newCaptureGapMetrics(owner.Microservice)
	g2 := newCaptureGapMetrics(standby.Microservice)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- g1.takeTerm(ctx, owner) }()
	require.Eventually(t, func() bool {
		return g1.report.Load().status == "mqtt_before_unavailable"
	}, 5*time.Second, 10*time.Millisecond, "the owner took the lease and started sampling")

	probe, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	require.ErrorIs(t, g2.takeTerm(probe, standby), ErrLeaseHeld)
	require.Zero(t, testutil.ToFloat64(g2.gaps))

	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("sampler did not release on cancellation")
	}
}

func TestMqttCaptureGapCoverageHeartbeatRequiresAdvisoriesAndComparableRead(t *testing.T) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	g := newCaptureGapMetrics(ms)
	const heartbeat = "devicechain_eventsources_mqtt_capture_gap_coverage_timestamp_seconds"
	check := func(want float64) {
		t.Helper()
		families, err := reg.Gather()
		require.NoError(t, err)
		for _, family := range families {
			if family.GetName() == heartbeat {
				require.Len(t, family.Metric, 1)
				require.Equal(t, want, family.Metric[0].GetGauge().GetValue())
				return
			}
		}
		t.Fatalf("missing %s", heartbeat)
	}
	tracker := capturegap.Tracker{LastRead: capturegap.Snapshot{At: time.Unix(1000, 0)}}
	check(0)
	g.publish(&tracker, true, "covered")
	check(1000)
	tracker.LastRead.At = time.Unix(1001, 0)
	g.publish(&tracker, true, "advisory_unavailable")
	check(1000)
	g.publish(&tracker, false, "capture_unavailable")
	check(1000)
}

// An incident that ended without an estimate is exported as such, with the
// deficit it saw when there is one; nothing is exported before the first.
func TestMqttCaptureGapUnestimatedIncidentIsExported(t *testing.T) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	g := newCaptureGapMetrics(ms)
	const (
		stamp    = "devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds"
		observed = "devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences"
		gaps     = "devicechain_eventsources_mqtt_capture_gap_estimated_total"
	)
	var tracker capturegap.Tracker
	g.publish(&tracker, true, "covered")
	count, err := testutil.GatherAndCount(reg, stamp, observed)
	require.NoError(t, err)
	require.Zero(t, count)

	at := time.Unix(1796532455, 500_000_000)
	tracker.Last = capturegap.Result{At: at, Reason: capturegap.RecoveryTimeout}
	tracker.LastUnestimated = capturegap.Result{
		At: at, Reason: capturegap.RecoveryTimeout, Observed: 118746, ObservedKnown: true,
	}
	g.publish(&tracker, false, capturegap.RecoveryTimeout)
	require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP devicechain_eventsources_mqtt_capture_gap_estimated_total Estimated MQTT capture sequence shortfall around capture leadership changes in fail-open mode.
# TYPE devicechain_eventsources_mqtt_capture_gap_estimated_total counter
devicechain_eventsources_mqtt_capture_gap_estimated_total 0
# HELP devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences Sequence deficit observed across the latest unestimated MQTT capture incident; neither a lower nor an upper bound.
# TYPE devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences gauge
devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences 118746
# HELP devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds Event time of the latest MQTT capture incident that ended without an estimate; its loss is unknown and may be large.
# TYPE devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds gauge
devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds{reason="recovery_timeout"} 1.7965324555e+09
`), stamp, observed, gaps))

	tracker.LastUnestimated.ObservedKnown = false
	g.publish(&tracker, false, capturegap.RecoveryTimeout)
	count, err = testutil.GatherAndCount(reg, stamp, observed)
	require.NoError(t, err)
	require.Equal(t, 1, count, "an unknown deficit is absent, never zero")
}

// r41: a leader change that settles at zero, after which capture stops storing
// for five seconds while keeping its new leader. The sampler's own read path
// must end the incident without an estimate and count it for the alert, never
// add zero to the estimated total and call the incident covered.
func TestMqttCaptureGapDeficitGrowthAfterSettlingIsExported(t *testing.T) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	g := newCaptureGapMetrics(ms)
	const (
		stamp       = "devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds"
		unestimated = "devicechain_eventsources_mqtt_capture_gap_unestimated_total"
		gaps        = "devicechain_eventsources_mqtt_capture_gap_estimated_total"
	)
	epoch := time.Unix(1796581627, 0)
	read := func(at time.Duration, leader string) capturegap.Snapshot {
		mqtt := uint64(at / time.Millisecond) // 1,000 a second
		lost := uint64(0)
		if stop := 12 * time.Second; at > stop {
			lost = uint64(min(at-stop, 5*time.Second) / time.Millisecond)
		}
		return capturegap.Snapshot{
			Started: epoch.Add(at), At: epoch.Add(at + 30*time.Millisecond),
			CaptureGeneration: epoch, MQTTGeneration: epoch,
			CaptureLeader: leader, MQTTLeader: "mqtt",
			CaptureSeq: mqtt - 100 - lost, MQTTBefore: mqtt, MQTTAfter: mqtt + 30,
		}
	}
	var tracker capturegap.Tracker
	statuses := map[string]bool{}
	for at := time.Second; at < 80*time.Second; at += 500 * time.Millisecond {
		leader := "dc-nats-2"
		if at >= 6*time.Second {
			leader = "dc-nats-0"
		}
		if at == 6*time.Second {
			require.True(t, tracker.Election("r41", leader, epoch.Add(at), epoch.Add(at)))
		}
		comparable, status := applyCaptureGapRead(&tracker, read(at, leader), "")
		statuses[status] = true
		g.publish(&tracker, comparable, status)
	}
	require.True(t, statuses[capturegap.DeficitGrew], "the read that ends it reports why: %v", statuses)
	require.Nil(t, tracker.Refining)
	require.EqualValues(t, 1, testutil.ToFloat64(g.unestimatedTotal))
	require.Zero(t, testutil.ToFloat64(g.gaps))
	count, err := testutil.GatherAndCount(reg, gaps, unestimated)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds Event time of the latest MQTT capture incident that ended without an estimate; its loss is unknown and may be large.
# TYPE devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds gauge
devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds{reason="deficit_grew"} 1.796581633e+09
`), stamp))

	// The checkpoint carries the narrowing state across a handover.
	var mid capturegap.Tracker
	for at := time.Second; at < 15*time.Second; at += 500 * time.Millisecond {
		leader := "dc-nats-2"
		if at >= 6*time.Second {
			leader = "dc-nats-0"
		}
		applyCaptureGapRead(&mid, read(at, leader), "")
	}
	require.NotNil(t, mid.Refining)
	require.False(t, mid.Refining.Above.IsZero())
	payload, err := json.Marshal(captureGapRecord{Tracker: mid})
	require.NoError(t, err)
	var back captureGapRecord
	require.NoError(t, json.Unmarshal(payload, &back))
	require.True(t, mid.Refining.Above.Equal(back.Tracker.Refining.Above), "%v vs %v", mid.Refining.Above, back.Tracker.Refining.Above)
	require.Equal(t, mid.Refining.Seen, back.Tracker.Refining.Seen)
}

// Each unestimated incident is counted once, when it is recorded, by whichever
// sampler records it; a successor exports what a lost reply kept its
// predecessor from exporting, and nothing it already had.
func TestMqttCaptureGapUnestimatedIncidentsAreCounted(t *testing.T) {
	const total = "devicechain_eventsources_mqtt_capture_gap_unestimated_total"
	newMetrics := func() (*captureGapMetrics, *prometheus.Registry) {
		ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
		reg := prometheus.NewRegistry()
		ms.UseMetricsRegistry(reg)
		return newCaptureGapMetrics(ms), reg
	}
	g, reg := newMetrics()
	count, err := testutil.GatherAndCount(reg, total)
	require.NoError(t, err)
	require.Equal(t, 1, count, "the series exists at zero before the first incident")

	var store captureGapTestKV
	state, err := claimCaptureGapState(&store, "capture", time.Unix(1000, 0), 1)
	require.NoError(t, err)
	g.resume(&state.record)
	tracker := &state.record.Tracker
	require.NoError(t, g.publishCheckpoint(state, false, "waiting"))
	require.Zero(t, testutil.ToFloat64(g.unestimatedTotal))
	tracker.UnestimatedCount = 1
	require.NoError(t, g.publishCheckpoint(state, false, capturegap.RecoveryTimeout))
	require.NoError(t, g.publishCheckpoint(state, false, "covered"))
	require.EqualValues(t, 1, testutil.ToFloat64(g.unestimatedTotal))
	require.EqualValues(t, 1, state.record.LastPublishedUnestimated)

	// A second incident is recorded and committed, but the reply is lost and
	// the term ends before it is exported.
	tracker.UnestimatedCount = 2
	successor, _ := newMetrics()
	successor.resume(&state.record)
	successor.publish(tracker, false, "waiting")
	require.EqualValues(t, 1, testutil.ToFloat64(successor.unestimatedTotal))

}

// When ONLY the unestimated-incident count advances, the publication watermark
// still reaches the KV store, so a successor that claims the next epoch from the
// committed bytes does not export the same incident a second time.
func TestMqttCaptureGapUnestimatedWatermarkSurvivesHandover(t *testing.T) {
	newMetrics := func() *captureGapMetrics {
		ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		return newCaptureGapMetrics(ms)
	}
	var store captureGapTestKV
	generation := time.Unix(1000, 0)
	state, err := claimCaptureGapState(&store, "capture", generation, 1)
	require.NoError(t, err)
	g := newMetrics()
	g.resume(&state.record)
	require.NoError(t, g.publishCheckpoint(state, false, "waiting"))

	// The incident is committed with the tracker before it is exported.
	at := time.Unix(1796532455, 0)
	state.record.Tracker.Last = capturegap.Result{At: at, Reason: capturegap.RecoveryTimeout}
	state.record.Tracker.LastUnestimated = state.record.Tracker.Last
	state.record.Tracker.UnestimatedCount = 1
	require.NoError(t, state.save())
	require.NoError(t, g.publishCheckpoint(state, false, capturegap.RecoveryTimeout))
	require.EqualValues(t, 1, testutil.ToFloat64(g.unestimatedTotal))
	require.Zero(t, state.record.Tracker.Total, "only the unestimated count advanced")

	successor, err := claimCaptureGapState(&store, "capture", generation, 2)
	require.NoError(t, err)
	require.EqualValues(t, 1, successor.record.Tracker.UnestimatedCount)
	require.EqualValues(t, 1, successor.record.LastPublishedUnestimated, "the watermark was not committed")
	next := newMetrics()
	next.resume(&successor.record)
	require.NoError(t, next.publishCheckpoint(successor, false, "waiting"))
	require.Zero(t, testutil.ToFloat64(next.unestimatedTotal), "the successor counted its predecessor's incident again")
}

// The idle proof needs when the MQTT store last stored anything, as of the
// bracket's closing read.
func TestMqttCaptureGapReadCarriesMqttLastStoredTime(t *testing.T) {
	epoch := time.Unix(1000, 0)
	js := &captureGapTestJS{
		capture: &nats.StreamInfo{Created: epoch, Cluster: &nats.ClusterInfo{Leader: "capture"}},
		mqtt:    &nats.StreamInfo{Created: epoch, Cluster: &nats.ClusterInfo{Leader: "mqtt"}},
	}
	js.mqtt.State.LastSeq, js.mqtt.State.LastTime = 42, epoch.Add(-time.Minute)
	snapshot, reason := readCaptureGap(context.Background(), js, "capture")
	require.Empty(t, reason)
	require.True(t, snapshot.MQTTLastAt.Equal(epoch.Add(-time.Minute)))
	require.EqualValues(t, 42, snapshot.MQTTAfter)
}
