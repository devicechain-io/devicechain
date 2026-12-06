// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging/internal/capturegap"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

const (
	captureGapReadTimeout = 2 * time.Second
	captureGapPoll        = time.Second
	captureGapBurstPoll   = 250 * time.Millisecond
	captureGapRetry       = 5 * time.Second
)

type captureGapReport struct {
	last, positive, outcome, unestimated capturegap.Result
	status                               string
	coveredAt                            time.Time
}

type captureGapMetrics struct {
	stream string
	gaps   prometheus.Counter
	// unestimatedTotal counts incidents that ended without an estimate when
	// they are recorded, so an alert sees each one whenever it began.
	unestimatedTotal prometheus.Counter
	enabled          prometheus.Gauge
	required         prometheus.Gauge
	report           atomic.Pointer[captureGapReport]
	total            float64
	// unestimated is the tracker's unestimated-incident count this process has
	// already added to unestimatedTotal.
	unestimated uint64
}

func newCaptureGapMetrics(ms *core.Microservice) *captureGapMetrics {
	if ms.FunctionalArea != "event-sources" {
		return nil
	}
	g := &captureGapMetrics{
		gaps: ms.NewCounter("mqtt_capture_gap_estimated_total",
			"Estimated MQTT capture sequence shortfall around capture leadership changes in fail-open mode."),
		unestimatedTotal: ms.NewCounter("mqtt_capture_gap_unestimated_total",
			"MQTT capture incidents that ended without an estimate, counted when recorded; the loss of each is unknown and may be large."),
		enabled: ms.NewGauge("mqtt_capture_accounting_enabled",
			"1 when fail-open MQTT capture accounting has a comparable sample interval, 0 otherwise."),
		required: ms.NewGauge("mqtt_capture_gap_coverage_required",
			"1 when fail-open MQTT capture accounting is required on a clustered broker."),
	}
	if !ms.InstanceConfiguration.Infrastructure.Nats.MqttFailClosed {
		g.stream = StreamName(ms.InstanceId, streams.DeviceEventsCapture)
	}
	g.report.Store(&captureGapReport{status: "unavailable"})
	g.registerIncidentMetrics(ms)
	return g
}

type captureGapCollector struct {
	report *atomic.Pointer[captureGapReport]
	desc   map[string]*prometheus.Desc
}

func (g *captureGapMetrics) registerIncidentMetrics(ms *core.Microservice) {
	reg := ms.MetricsRegisterer()
	if reg == nil {
		return
	}
	c := captureGapCollector{
		report: &g.report,
		desc:   make(map[string]*prometheus.Desc),
	}
	add := func(name, help string, labels ...string) {
		c.desc[name] = prometheus.NewDesc(prometheus.BuildFQName(core.METRICS_NAMESPACE, ms.MetricsSubsystem(),
			name), help, labels, nil)
	}
	add("mqtt_capture_gap_coverage_status", "Status of the fail-open MQTT capture sampler.", "status")
	add("mqtt_capture_gap_coverage_timestamp_seconds", "Time of the last comparable MQTT capture checkpoint with advisory coverage.")
	add("mqtt_capture_gap_incident_coverage_status", "Coverage status of the latest MQTT capture incident or interruption.", "status")
	add("mqtt_capture_gap_incident_sequences", "Estimated sequence shortfall and timing bounds for the latest covered incident.", "bound")
	add("mqtt_capture_gap_incident_timestamp_seconds", "Event time of the latest covered MQTT capture incident.")
	add("mqtt_capture_gap_low_precision", "1 when the latest covered incident's timing half-width exceeds 10% of its midpoint.")
	add("mqtt_capture_gap_last_positive_lower", "Conservative sequence shortfall of the latest positive MQTT capture incident.")
	add("mqtt_capture_gap_last_positive_timestamp_seconds", "Event time of the latest positive conservative MQTT capture gap.")
	add("mqtt_capture_gap_unestimated_timestamp_seconds",
		"Event time of the latest MQTT capture incident that ended without an estimate; its loss is unknown and may be large.", "reason")
	add("mqtt_capture_gap_unestimated_observed_sequences",
		"Sequence deficit observed across the latest unestimated MQTT capture incident; neither a lower nor an upper bound.")
	reg.MustRegister(c)
}

func (c captureGapCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range c.desc {
		ch <- desc
	}
}

func (c captureGapCollector) Collect(ch chan<- prometheus.Metric) {
	report := c.report.Load()
	emit := func(name string, value float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(c.desc[name], prometheus.GaugeValue, value, labels...)
	}
	emit("mqtt_capture_gap_coverage_status", 1, report.status)
	emit("mqtt_capture_gap_coverage_timestamp_seconds", captureGapTimestamp(report.coveredAt))
	if !report.outcome.At.IsZero() {
		status := report.outcome.Reason
		if status == "" {
			status = "covered"
		}
		emit("mqtt_capture_gap_incident_coverage_status", 1, status)
	}
	emit("mqtt_capture_gap_last_positive_lower", report.positive.Lower)
	emit("mqtt_capture_gap_last_positive_timestamp_seconds", captureGapTimestamp(report.positive.At))
	emit("mqtt_capture_gap_incident_timestamp_seconds", captureGapTimestamp(report.last.At))
	if u := report.unestimated; !u.At.IsZero() {
		emit("mqtt_capture_gap_unestimated_timestamp_seconds", captureGapTimestamp(u.At), u.Reason)
		if u.ObservedKnown {
			emit("mqtt_capture_gap_unestimated_observed_sequences", u.Observed)
		}
	}
	emit("mqtt_capture_gap_low_precision", boolGauge(report.last.LowPrecision()))
	if !report.last.At.IsZero() {
		emit("mqtt_capture_gap_incident_sequences", report.last.Lower, "lower")
		emit("mqtt_capture_gap_incident_sequences", report.last.Estimate, "estimate")
		emit("mqtt_capture_gap_incident_sequences", report.last.Upper, "upper")
		emit("mqtt_capture_gap_incident_sequences", report.last.Width, "width")
	}
}

func captureGapTimestamp(at time.Time) float64 {
	if at.IsZero() {
		return 0
	}
	return float64(at.UnixMilli()) / 1000
}

func (g *captureGapMetrics) publish(tracker *capturegap.Tracker, comparable bool, status string) {
	g.enabled.Set(boolGauge(comparable))
	if tracker.Total > g.total {
		g.gaps.Add(tracker.Total - g.total)
		g.total = tracker.Total
	}
	if tracker.UnestimatedCount > g.unestimated {
		g.unestimatedTotal.Add(float64(tracker.UnestimatedCount - g.unestimated))
		g.unestimated = tracker.UnestimatedCount
	}
	coveredAt := g.report.Load().coveredAt
	if status == "covered" {
		coveredAt = tracker.LastRead.At
	}
	g.report.Store(&captureGapReport{
		last: tracker.LastCovered, positive: tracker.LastPositive, outcome: tracker.Last, status: status,
		unestimated: tracker.LastUnestimated, coveredAt: coveredAt,
	})
}

func (g *captureGapMetrics) publishCheckpoint(state *captureGapState, comparable bool, status string) error {
	g.publish(&state.record.Tracker, comparable, status)
	if g.total > state.record.LastPublishedTotal || g.unestimated > state.record.LastPublishedUnestimated {
		state.record.LastPublishedTotal = max(state.record.LastPublishedTotal, g.total)
		state.record.LastPublishedUnestimated = max(state.record.LastPublishedUnestimated, g.unestimated)
		return state.save()
	}
	return nil
}

func (g *captureGapMetrics) run(ctx context.Context, nmgr *NatsManager) {
	for ctx.Err() == nil {
		clustered := nmgr.brokerIsClustered()
		if nmgr.nc != nil && nmgr.nc.IsConnected() {
			g.required.Set(boolGauge(clustered))
		}
		if clustered {
			if err := g.takeTerm(ctx, nmgr); err != nil && !errors.Is(err, ErrLeaseHeld) && ctx.Err() == nil {
				log.Debug().Err(err).Str("stream", g.stream).Msg("MQTT capture accounting sampler unavailable")
			}
		}
		g.enabled.Set(0)
		latest := *g.report.Load()
		latest.status = "unavailable"
		g.report.Store(&latest)
		select {
		case <-ctx.Done():
			return
		case <-time.After(captureGapRetry):
		}
	}
}

// resume seeds this process's counters from a claimed checkpoint. A committed
// checkpoint may have outlived the reply to its writer. Only increments that
// reached the publication watermark can seed a counter.
func (g *captureGapMetrics) resume(record *captureGapRecord) {
	if record.Tracker.Total < g.total {
		g.total = record.LastPublishedTotal
	}
	g.total = max(g.total, record.LastPublishedTotal)
	if record.Tracker.UnestimatedCount < g.unestimated {
		g.unestimated = record.LastPublishedUnestimated
	}
	g.unestimated = max(g.unestimated, record.LastPublishedUnestimated)
}

func (g *captureGapMetrics) takeTerm(ctx context.Context, nmgr *NatsManager) error {
	leases, err := nmgr.NewDistributedLease(DefaultLeaseTTL)
	if err != nil {
		return err
	}
	leaseStream := KvStreamName(LeaseBucketName(nmgr.Microservice.InstanceId))
	leaseInfo, err := nmgr.js.StreamInfo(leaseStream, nats.Context(ctx))
	if err != nil {
		return err
	}
	lease, err := leases.Acquire("mqtt-capture-gap:" + g.stream)
	if err != nil {
		return err
	}
	defer func() { _ = lease.Release() }()

	term, stop := context.WithCancel(ctx)
	defer stop()
	holder, err := lease.WatchHolder(term)
	if err != nil {
		return err
	}
	go func() {
		_ = lease.KeepAlive(term, DefaultLeaseTTL/3)
		stop()
	}()
	go func() {
		select {
		case <-holder.Lost():
			stop()
		case <-term.Done():
		}
	}()
	bucket, _ := kv.Lookup(kv.BucketMqttCaptureGap)
	store, err := nmgr.KeyValueStore(kv.BucketMqttCaptureGap, MqttCaptureGapBucketName(nmgr.Microservice.InstanceId), bucket.TTL)
	if err != nil {
		return err
	}
	if !holder.Held() || term.Err() != nil {
		return ErrNotHolder
	}
	state, err := claimCaptureGapState(store, MqttCaptureGapCheckpointKey(nmgr.Microservice.InstanceId), leaseInfo.Created, lease.Epoch())
	if err != nil {
		return err
	}
	g.resume(&state.record)
	if err := g.publishCheckpoint(state, false, "waiting"); err != nil {
		return err
	}
	return g.sampleTerm(term, nmgr, holder, state)
}

type captureGapElection struct {
	ID       string    `json:"id"`
	Leader   string    `json:"leader"`
	EventAt  time.Time `json:"timestamp"`
	Received time.Time `json:"-"`
}

func (g *captureGapMetrics) sampleTerm(ctx context.Context, nmgr *NatsManager, holder *Holder, state *captureGapState) error {
	elections := make(chan captureGapElection, 16)
	var dropped atomic.Bool
	sub, err := SubscribeSynced(nmgr.nc, StreamLeaderElectedSubject(g.stream), func(msg *nats.Msg) {
		var election captureGapElection
		if json.Unmarshal(msg.Data, &election) != nil || election.ID == "" || election.Leader == "" || election.EventAt.IsZero() {
			return
		}
		election.Received = time.Now()
		select {
		case elections <- election:
		default:
			dropped.Store(true)
		}
	})
	if err != nil {
		log.Debug().Err(err).Str("stream", g.stream).Msg("MQTT capture leader advisories unavailable")
	} else {
		defer func() { _ = sub.Unsubscribe() }()
	}
	tracker := &state.record.Tracker
	reconnects := nmgr.nc.Stats().Reconnects
	timer := time.NewTimer(0)
	defer timer.Stop()
	burst := 0
	elect := func(election captureGapElection) {
		if tracker.Election(election.ID, election.Leader, election.EventAt, election.Received) {
			burst = 3
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case election := <-elections:
			elect(election)
		case <-timer.C:
		}
		if !holder.Held() {
			return ErrNotHolder
		}
		snapshot, reason := readCaptureGap(ctx, nmgr.js, g.stream)
		log.Trace().Str("stream", g.stream).Time("started", snapshot.Started).Time("finished", snapshot.At).
			Time("capture_generation", snapshot.CaptureGeneration).Time("mqtt_generation", snapshot.MQTTGeneration).
			Str("capture_leader", snapshot.CaptureLeader).Str("mqtt_leader", snapshot.MQTTLeader).
			Uint64("capture", snapshot.CaptureSeq).Uint64("mqtt_before", snapshot.MQTTBefore).
			Uint64("mqtt_after", snapshot.MQTTAfter).Str("rejection", reason).Msg("MQTT capture accounting bracket")
		for len(elections) > 0 {
			elect(<-elections)
		}
		nowReconnects := nmgr.nc.Stats().Reconnects
		if nowReconnects != reconnects || dropped.Swap(false) {
			tracker.Interrupted(snapshot.Started)
			reconnects = nowReconnects
		}
		pending := tracker.Incident != nil
		comparable, status := applyCaptureGapRead(tracker, snapshot, reason)
		if !pending && tracker.Incident != nil {
			burst = 3
		}
		if err != nil && comparable {
			status = "advisory_unavailable"
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !holder.Held() {
			return ErrNotHolder
		}
		if err := state.save(); err != nil {
			return err
		}
		if err := g.publishCheckpoint(state, comparable, status); err != nil {
			return err
		}

		delay := captureGapPoll
		if burst > 0 {
			burst--
			delay = captureGapBurstPoll
		}
		timer.Reset(delay)
	}
}

func applyCaptureGapRead(t *capturegap.Tracker, sample capturegap.Snapshot, reason string) (bool, string) {
	previous := t.Last
	switch reason {
	case "":
		comparable := t.Observe(sample)
		switch {
		case t.Last != previous && t.Last.Reason != "":
			return false, t.Last.Reason
		case t.Incident != nil:
			return false, "settling"
		case comparable:
			return true, "covered"
		default:
			return false, "waiting"
		}
	case capturegap.ModeChanged, capturegap.GenerationChanged, capturegap.SequenceRegressed:
		t.Invalidate(sample.Started, reason)
	default:
		t.Reject(sample.Started)
	}
	if t.Last != previous && t.Last.Reason != "" {
		return false, t.Last.Reason
	}
	return false, reason
}

func readCaptureGap(ctx context.Context, js nats.JetStreamContext, stream string) (sample capturegap.Snapshot, reason string) {
	sample.Started = time.Now()
	defer func() { sample.At = time.Now() }()
	bracket, cancel := context.WithTimeout(ctx, captureGapReadTimeout)
	defer cancel()
	before, err := js.StreamInfo(MqttMessageStore, nats.Context(bracket))
	if err != nil || !captureGapMqttStore(before) {
		return sample, "mqtt_before_unavailable"
	}
	sample.MQTTGeneration, sample.MQTTLeader, sample.MQTTBefore = before.Created, leaderOfStream(before), before.State.LastSeq
	if !captureGapMqttEligible(before) {
		return sample, capturegap.ModeChanged
	}
	capture, err := js.StreamInfo(stream, nats.Context(bracket))
	if err != nil || capture == nil || capture.Cluster == nil || capture.Created.IsZero() {
		return sample, "capture_unavailable"
	}
	sample.CaptureGeneration, sample.CaptureLeader, sample.CaptureSeq = capture.Created, leaderOfStream(capture), capture.State.LastSeq
	after, err := js.StreamInfo(MqttMessageStore, nats.Context(bracket))
	if err != nil || bracket.Err() != nil || !captureGapMqttStore(after) {
		return sample, "mqtt_after_unavailable"
	}
	sample.MQTTAfter, sample.MQTTLastAt = after.State.LastSeq, after.State.LastTime
	if !captureGapMqttEligible(after) {
		return sample, capturegap.ModeChanged
	}
	if !after.Created.Equal(before.Created) {
		return sample, capturegap.GenerationChanged
	}
	if leaderOfStream(after) != leaderOfStream(before) {
		return sample, "mqtt_leader_changed"
	}
	if after.State.LastSeq < before.State.LastSeq {
		return sample, capturegap.SequenceRegressed
	}
	return sample, ""
}

func captureGapMqttStore(info *nats.StreamInfo) bool {
	return info != nil && !info.Created.IsZero() && (info.Cluster == nil || leaderOfStream(info) != "")
}

func captureGapMqttEligible(info *nats.StreamInfo) bool {
	// Fail-open pods can see a store that is still held by fail-closed pods
	// or is draining their platform durables during a rolling change.
	return info.Config.Discard == nats.DiscardOld &&
		info.Config.Metadata[mqttFailClosedOwnerKey] == "" &&
		info.Config.Metadata[mqttFailClosedReleasedKey] == ""
}
