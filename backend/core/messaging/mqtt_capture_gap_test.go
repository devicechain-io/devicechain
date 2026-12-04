// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging/internal/capturegap"
	"github.com/devicechain-io/dc-microservice/streams"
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
	require.EqualValues(t, 486, testutil.ToFloat64(g.gaps))
	require.EqualValues(t, 486, g.report.Load().positive.Lower)
	require.EqualValues(t, 1, testutil.ToFloat64(g.enabled))

	js.mqtt.Config.Metadata = map[string]string{mqttFailClosedOwnerKey: ms.InstanceId}
	sample(8)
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
	old.record.Tracker.Total = incident.Estimate
	kv.lostAck = true
	require.ErrorIs(t, old.save(), context.DeadlineExceeded)

	current, err := claimCaptureGapState(&kv, "capture", now, 2)
	require.NoError(t, err)
	require.True(t, current.record.Tracker.CoveredThrough.Equal(now))
	require.EqualValues(t, 486, current.record.Tracker.Total)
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
	require.EqualValues(t, 486, testutil.ToFloat64(g.gaps), "recovered result is exposed once")
}

func TestMqttCaptureGapSamplerResumesOpenIncident(t *testing.T) {
	var kv captureGapTestKV
	now := time.Now()
	generation := now.Add(-time.Hour)
	owner, err := claimCaptureGapState(&kv, "capture", generation, 1)
	require.NoError(t, err)
	tracker := &owner.record.Tracker
	pre := capturegap.Snapshot{
		At: now.Add(-6 * time.Second), Started: now.Add(-7 * time.Second),
		CaptureGeneration: generation, MQTTGeneration: generation,
		CaptureLeader: "old", CaptureSeq: 600, MQTTBefore: 1000, MQTTAfter: 1000,
	}
	tracker.Observe(pre)
	electedAt := now.Add(-3 * time.Second)
	require.True(t, tracker.Election("election", "new", electedAt, electedAt))
	tracker.Reject(now.Add(-2 * time.Second))
	require.NoError(t, owner.save())

	successor, err := claimCaptureGapState(&kv, "capture", generation, 2)
	require.NoError(t, err)
	tracker = &successor.record.Tracker
	post := pre
	post.CaptureLeader = "new"
	for i := 0; i < 3; i++ {
		post.Started = now.Add(time.Duration(i+1) * time.Second)
		post.At = post.Started.Add(time.Millisecond)
		post.CaptureSeq = uint64(2164 + 1000*i)
		post.MQTTBefore, post.MQTTAfter = uint64(3050+1000*i), uint64(3050+1000*i)
		require.Equal(t, i == 2, tracker.Observe(post))
	}
	require.NoError(t, successor.save())
	require.EqualValues(t, 486, tracker.LastPositive.Lower)
	require.True(t, tracker.LastPositive.At.Equal(electedAt))
	require.ErrorIs(t, owner.save(), nats.ErrKeyRevisionMismatch)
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
