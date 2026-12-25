// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/react"
	"github.com/devicechain-io/dc-event-processing/internal/rulehealth"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
)

// DetectMetrics are the Slice-2 observability gauges/counters for the DETECT
// checkpoint loop (ADR-051 observability thread). They are emitted from the
// component that OWNS the state — the single-writer loop — because the operations
// surface (Slice 8) can only render what was instrumented here. Cardinality is
// bounded (no per-tenant labels) per the ADR-023 G.3 lesson.
//
// Every recorder method is nil-safe: a processor built without a Microservice (unit
// tests) leaves metrics nil and the loop runs unmeasured rather than panicking on a
// global-registry double-registration.
//
// Consumer lag (the #1 falling-behind signal) is NOT derivable at the dashboard from
// the series this loop emits — the stream-metrics sampler exposes stream message COUNT,
// not the last sequence, so there is no last-seq to subtract applied_stream_seq from.
// It is first-classed instead as the consumerPending/consumerAckPending gauges below,
// read from the resolved-events durable's broker-reported backlog.
type DetectMetrics struct {
	groups *groupMetricSet
	// tickPass and ruleStatFlushPass file the loop's tick arm and the rule-health interval
	// flush on the shared maintenance-pass series (duration, outcome, last success).
	tickPass            *core.PeriodicTaskMetrics
	ruleStatFlushPass   *core.PeriodicTaskMetrics
	checkpointsTotal    prometheus.Counter
	eventsAppliedTotal  prometheus.Counter
	appliedStreamSeq    prometheus.Gauge
	checkpointSeconds   prometheus.Gauge
	checkpointSpacing   prometheus.Gauge
	snapshotBytes       prometheus.Gauge
	watermarkLagSeconds prometheus.Gauge
	restoreSeconds      prometheus.Gauge
	// shards is detect_shards: K, how many ways the live engine's keyed state is split.
	shards prometheus.Gauge
	// shard is the concurrent engine's own series (shard_metrics.go).
	shard      *shardMetrics
	isLeader   prometheus.Gauge
	detectLive prometheus.Gauge

	// loopHeartbeat is the unix time of the last pass of the single-writer loop. Every other
	// gauge the DETECT alerts read is sampled ON that loop, so a loop hung inside a call freezes
	// all of them at their last value and looks healthy; this one is the gauge that goes stale.
	loopHeartbeat prometheus.Gauge
	// checkpointFailures counts scheduled checkpoints that did not commit, by stage (the fixed
	// checkpointStage* enum): publish, serialize, save. A deadline expiring inside a call counts
	// against the stage that was running.
	checkpointFailures *prometheus.CounterVec
	// factPersistRetries counts retries of a fact projection write that failed (persistBeforeAck).
	factPersistRetries prometheus.Counter

	// Slice-8 consumer-lag gauges (ADR-051 observability thread; the operations board's #1
	// "falling behind" signal). These exist because the derived-at-the-dashboard alternative does
	// not work: the stream-metrics sampler exposes stream message COUNT, not the last sequence, so
	// there is no last-seq to subtract applied_stream_seq from. The resolved-events durable's
	// broker-reported backlog is first-classed here instead — which is why this loop pays for a
	// Backlog probe rather than leaving the arithmetic to a dashboard that cannot do it.
	// consumerPending is UNDELIVERED work waiting on the consumer
	// (the primary lag signal); consumerAckPending is DELIVERED-BUT-UNACKED (in-flight, and a
	// peer's during a rolling-update overlap). Sampled on the single-writer ticker at the
	// checkpoint cadence off the same Backlog probe idle-advance uses (safe to call concurrently
	// with the read loop). Bounded cardinality (no labels).
	consumerPending    prometheus.Gauge
	consumerAckPending prometheus.Gauge

	// Slice-4 fan-out / derived-event gauges (ADR-051 observability thread). Cardinality is
	// bounded: no per-tenant labels (the ADR-023 G.3 lesson) — the per-tenant state budget is
	// an ADR-023 governance concern (slice 6), where the label set is budgeted. The one
	// labelled series is rejected-detection reason, a fixed two-value enum.
	rulesActive       prometheus.Gauge
	fanoutEventsTotal prometheus.Counter
	fanoutEvalErrors  prometheus.Counter
	// ruleStatWriteFailures counts rule-health batch transactions that failed through the
	// store's fault and were discarded. No labels: the worker swallows the error by design, so
	// this is the only aggregate signal of a broken projection write (a per-tenant or per-rule
	// label would be unbounded). A refusal by the erasure fence is not counted here.
	ruleStatWriteFailures prometheus.Counter
	lateSamplesTotal      prometheus.Counter
	// duplicateSkippedTotal counts events (a legacy message or an envelope member) skipped because
	// an event with the same identity was already applied inside the guard's window.
	duplicateSkippedTotal prometheus.Counter
	// The duplicate guard's priming at a term build: how long it took, how many events it read,
	// and how often the stream no longer reached back the whole retention.
	guardPrimeSeconds      prometheus.Gauge
	guardPrimeEventsTotal  prometheus.Counter
	guardPrimePartialTotal prometheus.Counter
	derivedPublished       prometheus.Counter
	derivedRejected        *prometheus.CounterVec
	windowedMetrics        *prometheus.CounterVec
	windowedDropped        *prometheus.CounterVec
	windowedPending        prometheus.Gauge

	// Slice-4c idle-advance counters (ADR-051 observability thread). Bounded cardinality
	// (no labels). idleAdvancesTotal counts wall-clock idle advances that PRODUCED at least one
	// detection; idleDetectionsTotal counts the detections those advances produced — a
	// silent-series signal (absence/duration/session firing off the clock, not off an event)
	// distinct from event-driven detections, so the operator can tell "device went quiet"
	// firings from "device reported a bad value" firings.
	idleAdvancesTotal   prometheus.Counter
	idleDetectionsTotal prometheus.Counter

	// Slice-4 hardening: absence detections dropped at publish because the device left the rule's
	// scope after the timer was armed (deleted / re-typed / version superseded) — the stale-timer
	// membership gate (dropSupersededDetections). Bounded cardinality (no labels). A persistently rising
	// value signals stale wheel timers surviving a rolling-update overlap (pre-Slice-6).
	staleAbsenceDropped prometheus.Counter

	// supersededFrontierDropped counts non-absence FRONTIER-triggered detections (Duration/Session
	// hold/gap timers, Aggregate pane closes) dropped at publish because their profile version is no
	// longer the device's ACTIVE version (ADR-057 D6). Starvation silences a superseded version's
	// event-driven kinds but not its watermark-fired timers/panes, which would otherwise contribute a
	// false edge under the stable contributor id. Bounded cardinality (no labels).
	supersededFrontierDropped prometheus.Counter

	// Slice-6c per-tenant state-budget gauges (ADR-023 amendment). Bounded cardinality — NO
	// per-tenant labels (the G.3 DoS lesson): liveKeys/retainedSamples are AGGREGATE totals across
	// all tenants, and the three "over budget" gauges are COUNTS of tenants breaching each ceiling,
	// not a per-tenant series. The offending tenant is found via the loop's warn log, not a metric
	// label. Recomputed each checkpoint on the single-writer loop.
	//
	// liveKeys and retainedSamples measure DIFFERENT nouns and are both required: liveKeys counts
	// state ENTRIES (key cardinality), retainedSamples counts the per-sample records a window-shaped
	// rule holds. A long-window rule on one busy series moves the second and leaves the first flat,
	// which is exactly the overrun that used to be invisible.
	liveKeys                        prometheus.Gauge
	retainedSamples                 prometheus.Gauge
	pendingTimers                   prometheus.Gauge
	fallFloors                      prometheus.Gauge
	tenantsOverKeyedStateBudget     prometheus.Gauge
	tenantsOverRuleBudget           prometheus.Gauge
	tenantsOverLiveKeyBudget        prometheus.Gauge
	tenantsOverRetainedSampleBudget prometheus.Gauge

	// The fact reconcile against device-management (fact_reconcile.go). factRepairs counts
	// projection rows actually repaired — a write that applied, never an attempt — by projection;
	// factFailures counts reconcile attempts that did not complete, by projection (plus "tenants",
	// the tenant listing). Bounded cardinality: the label is the fixed reconcileProjection enum,
	// never a tenant.
	factRepairs  *prometheus.CounterVec
	factFailures *prometheus.CounterVec

	// The live loop's gap fill (live_gap.go). gapFills counts fills by outcome and gapSequences
	// counts the sequences inside them by outcome; the label sets are the fixed gapFill* and
	// gapSeq* enums, never a tenant. gapSequences{applied} above zero means a delivery was lost
	// on the way to this loop and the fill recovered it.
	gapFills     *prometheus.CounterVec
	gapSequences *prometheus.CounterVec

	// loopSeconds is detect_loop_seconds_total: where the live loop's wall time goes, one counter
	// per phase (loop_phases.go), already resolved from the label so the loop never looks one up.
	// checkpointDuration is the distribution behind the last-value checkpointSeconds gauge.
	loopSeconds        [numLoopPhases]prometheus.Counter
	checkpointDuration prometheus.Observer
	// checkpointSerialize and checkpointSave split each committed checkpoint's
	// checkpointDuration into the engine serialization and the store's commit, the two costs
	// a slow save phase can come from. The combined distribution is kept as it was.
	checkpointSerialize prometheus.Observer
	checkpointSave      prometheus.Observer

	// derivedPublishAck is the wait a checkpoint's publish phase is made of, per detection: the
	// broker's acknowledgement of the derived event (positive outcomes only).
	// detect_loop_seconds_total{phase="publish"} is these plus the loop's own work. No labels.
	derivedPublishAck prometheus.Observer

	// The publish phase's own accounting (derived_publish.go). None is labelled beyond the closed
	// outcome enum: no tenant, rule, series or lane.
	publishOutstanding      prometheus.Gauge
	publishOutstandingBytes prometheus.Gauge
	publishWindowFull       prometheus.Counter
	publishPass             prometheus.Observer
	publishFailures         *prometheus.CounterVec
	publishFailuresBy       map[string]prometheus.Counter
	publishStale            prometheus.Counter
	publishLaneWaits        prometheus.Counter

	// The rule-health accumulator (internal/rulehealth). Its writes run on its own worker, so
	// none of this is loop time: ruleStatWrite is one tenant batch transaction (the erasure-fence
	// read and the upsert), whatever its outcome. Every count is of fire UPDATES (detections)
	// unless it says batch; the one label is the closed DropReason enum.
	ruleStatWrite         prometheus.Observer
	ruleStatAdmitted      prometheus.Counter
	ruleStatCoalesced     prometheus.Counter
	ruleStatWritten       prometheus.Counter
	ruleStatDiscarded     *prometheus.CounterVec
	ruleStatDiscardedBy   map[rulehealth.DropReason]prometheus.Counter
	ruleStatContended     prometheus.Counter
	ruleStatPendingKeys   prometheus.Gauge
	ruleStatPendingBytes  prometheus.Gauge
	ruleStatOldestPending prometheus.Gauge
	ruleStatBatchRows     prometheus.Observer
	ruleStatBatchUpdates  prometheus.Observer
}

// waitBuckets are the bucket bounds of the per-detection wait distributions: from a loopback
// broker or database (tens of microseconds) to a stalled one at a checkpoint's deadline.
var waitBuckets = []float64{0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 10}

// NewDetectMetrics registers the checkpoint-loop metrics under the service's
// Prometheus namespace/subsystem.
//
// Initialize owns this set and passes it to processors built on each NATS start.
// Repeated calls for the same service return the same set, without registering
// collectors again. Group workers must use ForGroup to isolate their gauges and
// shard sampling cursors while sharing process counters and distributions.
func NewDetectMetrics(ms *core.Microservice) *DetectMetrics {
	detectMetricsCache.Lock()
	defer detectMetricsCache.Unlock()
	if m := detectMetricsCache.byService[ms]; m != nil {
		return m
	}
	m := newDetectMetrics(ms)
	detectMetricsCache.byService[ms] = m
	return m
}

func newDetectMetrics(ms *core.Microservice) *DetectMetrics {
	m := &DetectMetrics{
		tickPass:            ms.NewPeriodicTaskMetrics("detect_tick"),
		ruleStatFlushPass:   ms.NewPeriodicTaskMetrics("rule_health_flush"),
		checkpointsTotal:    ms.NewCounter("detect_checkpoints_total", "Committed DETECT snapshot checkpoints."),
		eventsAppliedTotal:  ms.NewCounter("detect_events_applied_total", "Resolved events fed into the DETECT engine."),
		appliedStreamSeq:    ms.NewGauge("detect_applied_stream_seq", "Highest JetStream stream sequence captured in the committed snapshot."),
		checkpointSeconds:   ms.NewGauge("detect_checkpoint_seconds", "Wall-clock cost of the last snapshot commit."),
		checkpointSpacing:   ms.NewGauge("detect_checkpoint_min_spacing_seconds", "Minimum spacing between count-triggered DETECT checkpoints, based on the last committed snapshot cost."),
		snapshotBytes:       ms.NewGauge("detect_snapshot_bytes", "Serialized size of the last DETECT snapshot payload."),
		watermarkLagSeconds: ms.NewGauge("detect_watermark_lag_seconds", "Wall-clock time minus the engine watermark at the last checkpoint."),
		restoreSeconds:      ms.NewGauge("detect_restore_seconds", "Time to restore engine state from the snapshot store at startup."),
		shards:              ms.NewGauge("detect_shards", "How many ways the live detection engine's keyed state is split (the detectShards setting; 1 is the unsplit engine). Set when the engine is built or restored."),
		// Leadership (ADR-070). Two gauges rather than one, because the interesting
		// failure is a pod that HAS the partition and is not detecting on it: a term
		// build runs a snapshot restore, three view builds and a full replay, and a
		// single "am I the leader" series cannot tell that apart from a healthy leader.
		// isLeader goes up at ACQUIRE so a long build does not read as leaderless.
		isLeader:   ms.NewGauge("detect_is_leader", "1 while this replica holds the DETECT partition lease, from acquisition rather than from the end of the term build."),
		detectLive: ms.NewGauge("detect_live", "1 while this replica is consuming inside a held leadership term; 0 while standing by OR while building a term it has already acquired."),

		loopHeartbeat: ms.NewGauge("detect_loop_heartbeat_timestamp_seconds", "Unix time of the last pass of the DETECT single-writer loop, refreshed at least once per tick while a term is live. Stale while detect_is_leader and detect_live read 1 means the loop is hung inside a call."),
		checkpointFailures: ms.NewCounterVec("detect_checkpoint_failures_total",
			"Scheduled DETECT checkpoints that did not commit, by stage (publish, serialize, save). A checkpoint call that outlives its deadline counts against the stage it was stuck in. A stale-writer refusal is not counted here: that ends the process.",
			[]string{"stage"}),
		factPersistRetries: ms.NewCounter("detect_fact_persist_retries_total", "Retries of a fact projection write (rules, roster, attributes, deletions) that failed with a non-terminal error. The fact stays unacked and this consumer is blocked behind it until a retry commits."),

		consumerPending:    ms.NewGauge("detect_consumer_pending", "Undelivered messages waiting on the resolved-events durable consumer (the primary DETECT lag signal)."),
		consumerAckPending: ms.NewGauge("detect_consumer_ack_pending", "Delivered-but-unacked messages on the resolved-events durable consumer (in-flight work)."),

		rulesActive:            ms.NewGauge("detect_rules_active", "Rules loaded into the DETECT engine."),
		fanoutEventsTotal:      ms.NewCounter("detect_fanout_events_total", "Per-rule core events produced by the resolved-event fan-out."),
		fanoutEvalErrors:       ms.NewCounter("detect_fanout_eval_errors_total", "Leaf-predicate evaluation errors during fan-out (the sample is skipped for that rule, not fed as a non-match)."),
		ruleStatWriteFailures:  ms.NewCounter("detect_rule_stat_write_failures_total", "Rule-health fire counter batch writes (one tenant's transaction) that failed or timed out and were discarded, not retried. Detection is unaffected (the counters are written off the detection loop), but the console's rule-health counts fall short while this rises; the fires lost are in detect_rule_stat_updates_discarded_total with reason write_failed, and the cause is in the service log."),
		duplicateSkippedTotal:  ms.NewCounter("detect_duplicate_events_skipped_total", "Events DETECT skipped because an event with the same identity (tenant, device, type, occurred time, alternate id, payload) was already applied inside the recent window: a duplicate the resolved stream delivered under a second sequence, such as a republish across a rolling upgrade or a residual of envelope settlement. Each is an event that would otherwise have been applied twice. A sustained non-zero rate means something upstream is storing events twice."),
		guardPrimeSeconds:      ms.NewGauge("detect_guard_prime_seconds", "Wall-clock seconds the last term build spent reading the stream to prime the duplicate-event guard. Zero until a build primed one. It is the part of a leader change that grows with the event rate."),
		guardPrimeEventsTotal:  ms.NewCounter("detect_guard_prime_events_total", "Events read from the stream to prime the duplicate-event guard, summed over term builds."),
		guardPrimePartialTotal: ms.NewCounter("detect_guard_prime_partial_total", "Term builds whose priming found the stream no longer reaching back the guard's whole retention (the oldest message is newer than the retention before the restored position and is not the first ever written). A duplicate of an event older than that is applied twice. Non-zero means stream retention is shorter than the redelivery span."),
		lateSamplesTotal:       ms.NewCounter("detect_late_samples_total", "Samples that arrived too far behind the watermark to be used, counted once per rule that declined them: after their own trailing window had passed it (Repeating, SlidingAgg, Correlation), or, for a Duration rule, a matching reading more than the rule's hold behind it or a non-matching reading from inside the run of an alarm already raised, older than the raise. A reading that came too late for the calculated metrics with a time function is counted here once. A store-and-forward device uploading buffered readings is the usual cause; a sustained non-zero rate means those rules are evaluating less than the device sent."),
		derivedPublished:       ms.NewCounter("detect_derived_events_published_total", "Derived signal events published (ADR-037)."),
		derivedRejected:        ms.NewCounterVec("detect_derived_events_rejected_total", "Detections dropped before publish, by reason (bounded enum).", []string{"reason"}),
		windowedMetrics:        ms.NewCounterVec("detect_windowed_metrics_total", "Calculated metrics with a time function, once per metric and reading, by outcome: computed, or why there is no value (missing_input when a window is empty).", []string{"outcome"}),
		windowedDropped:        ms.NewCounterVec("detect_windowed_dropped_total", "Readings given no value for the calculated metrics with a time function, or whose computed values were not stored, because a limit per device or tenant was reached: held (readings waiting for earlier ones) or output (values waiting to be stored).", []string{"reason"}),
		windowedPending:        ms.NewGauge("detect_windowed_output_pending", "Computed values of calculated metrics with a time function that are waiting to be stored, as of the last checkpoint. It grows while resolved-events refuses them."),

		idleAdvancesTotal:   ms.NewCounter("detect_idle_advances_total", "Wall-clock idle advances that produced at least one detection."),
		idleDetectionsTotal: ms.NewCounter("detect_idle_detections_total", "Detections produced by wall-clock idle advance (absence/duration/session firing on silence)."),

		staleAbsenceDropped:       ms.NewCounter("detect_stale_absence_dropped_total", "Absence RAISES (and their paired clears) dropped at publish because the device left the rule's scope (deleted/disabled/re-typed/version superseded), plus republish handoff clears."),
		supersededFrontierDropped: ms.NewCounter("detect_superseded_frontier_dropped_total", "Non-absence frontier-triggered detections (Duration/Session/Aggregate) dropped at publish because their profile version is superseded (ADR-057 D6)."),

		liveKeys:                 ms.NewGauge("detect_live_keys", "Total live keyed window/timer state entries across all tenants (the per-tenant state-budget aggregate)."),
		tenantsOverRuleBudget:    ms.NewGauge("detect_tenants_over_rule_budget", "Tenants currently exceeding the per-tenant rule-count budget (ADR-023)."),
		tenantsOverLiveKeyBudget: ms.NewGauge("detect_tenants_over_live_key_budget", "Tenants currently exceeding the per-tenant live-key budget (ADR-023)."),

		// The retained-sample axis (ADR-051 slice 6c). detect_live_keys counts state ENTRIES, which
		// is flat in the samples a long window holds — a 30-day window on one series is one key. This
		// pair is what a long-window memory overrun actually moves.
		retainedSamples:                 ms.NewGauge("detect_retained_samples", "Total per-sample records retained by window-shaped rules across all tenants (repeating/sliding-aggregate windows and correlation members)."),
		pendingTimers:                   ms.NewGauge("detect_pending_timers", "Entries in the timer wheel's pending-deadline heap: one per key with an armed absence, session, duration or held-resolve timer (a deadline reset moves the key's entry)."),
		fallFloors:                      ms.NewGauge("detect_fall_floors", "Retained last-clear instants: one per rule and device that has cleared, kept without expiry (also across a descope) so a breach older than the clear is never latched. Not counted as live keys; detect_tenants_over_keyed_state_budget reports the tenants they take past the live-key budget."),
		tenantsOverKeyedStateBudget:     ms.NewGauge("detect_tenants_over_keyed_state_budget", "Tenants whose live keys plus retained last-clear instants (detect_fall_floors) exceed the per-tenant live-key budget. Never below detect_tenants_over_live_key_budget; the difference is tenants within the budget on live keys alone. Reported only: nothing is suppressed and no retained instant is dropped."),
		tenantsOverRetainedSampleBudget: ms.NewGauge("detect_tenants_over_retained_sample_budget", "Tenants currently exceeding the per-tenant retained-sample budget (ADR-023)."),

		factRepairs: ms.NewCounterVec("detect_fact_reconcile_repairs_total",
			"Projection rows the detection engine repaired from device-management because the notification for a change never arrived, by projection (rules, profile_active, roster, attributes). Each one is a change that had not reached detection until the reconcile found it.",
			[]string{"projection"}),
		factFailures: ms.NewCounterVec("detect_fact_reconcile_failures_total",
			"Reconcile attempts against device-management that did not complete, by projection (tenants, rules, roster, attributes). The projection is left exactly as it was — a failed read never deletes — and the next sweep retries.",
			[]string{"projection"}),
		gapFills: ms.NewCounterVec("detect_live_gap_fills_total",
			"Times live consumption met a message whose stream sequence was more than one past the engine's and read the missing range from the stream, by outcome: filled (the range was read and held messages), absent_only (the stream held none of it: purged or evicted), failed (an attempt to read the range did not complete; live consumption parks and the attempt repeats every tick, so a sustained outage counts every attempt, not once).",
			[]string{"outcome"}),
		gapSequences: ms.NewCounterVec("detect_live_gap_sequences_total",
			"Stream sequences inside live gap fills, by outcome: applied (a message the broker had counted as delivered that never reached the loop, now applied), absent (not in the stream: purged or evicted), skipped (read back unprocessable, and recorded as handled without applying anything). A non-zero applied rate means deliveries are being lost between the broker and this loop.",
			[]string{"outcome"}),
	}
	loopSeconds := ms.NewCounterVec("detect_loop_seconds_total",
		"Wall-clock seconds the live detection loop has spent in each phase, by phase: fetch_wait (idle, waiting for the next message or tick), decode, plan (rule fan-out), apply (the engine), publish (a checkpoint handing detections to the broker), save (a checkpoint committing the snapshot), ack, gapfill (reading missed sequences), control (rule and roster updates, purges, ticker housekeeping), parked (live messages switched off behind an uncommitted idle advance or an unreadable gap), probe (the ticker's broker backlog round trips). The phases partition the loop's time, so a phase's rate is its share of wall time and the non-wait phases summing to 1 means the loop is saturated.",
		[]string{"phase"})
	for i := range m.loopSeconds {
		m.loopSeconds[i] = loopSeconds.WithLabelValues(loopPhaseNames[i])
	}
	m.shard = newShardMetrics(ms)
	m.checkpointDuration = ms.NewHistogramVec("detect_checkpoint_duration_seconds",
		"Wall-clock cost of each committed snapshot (serialize plus store), as a distribution. detect_checkpoint_seconds keeps only the last one.",
		nil, checkpointBuckets).WithLabelValues()
	m.checkpointSerialize = ms.NewHistogramVec("detect_checkpoint_serialize_seconds",
		"Time each committed snapshot spent serializing the engine's state: the first part of detect_checkpoint_duration_seconds.",
		nil, checkpointBuckets).WithLabelValues()
	m.checkpointSave = ms.NewHistogramVec("detect_checkpoint_save_seconds",
		"Time each committed snapshot spent being written to the database: the second part of detect_checkpoint_duration_seconds.",
		nil, checkpointBuckets).WithLabelValues()
	m.derivedPublishAck = ms.NewHistogramVec("detect_derived_publish_ack_seconds",
		"Time each published derived event waited for the broker to acknowledge it, from the write to the acknowledgement. Positive outcomes only. It is not detection latency: a detection waits for its checkpoint before it is written.",
		nil, waitBuckets).WithLabelValues()
	m.publishOutstanding = ms.NewGauge("detect_derived_publish_outstanding",
		"Derived events sent and waiting for the broker's acknowledgement right now (bounded by derivedPublishing.maxInFlight). Zero between checkpoints.")
	m.publishOutstandingBytes = ms.NewGauge("detect_derived_publish_outstanding_bytes",
		"Payload bytes of those derived events (bounded by derivedPublishing.maxBufferedBytes, except that a single larger event is sent on its own).")
	m.publishWindowFull = ms.NewCounter("detect_derived_publish_window_full_seconds_total",
		"Seconds a checkpoint spent waiting for an acknowledgement while another detection was ready to send but the in-flight limit or byte budget had no room. With derivedPublishing.maxInFlight 1 that is nearly all of the publish wait.")
	m.publishPass = ms.NewHistogramVec("detect_derived_publish_pass_seconds",
		"Time each checkpoint spent publishing its buffered detections, from the first send to the last acknowledgement, whether or not every one succeeded. Detections wait in the buffer for their checkpoint before this starts, so it is not detection latency.",
		nil, checkpointBuckets).WithLabelValues()
	m.publishFailures = ms.NewCounterVec("detect_derived_publish_failures_total",
		"Derived-event publishes that did not get a positive acknowledgement, by outcome: unknown (a timeout: the event may have been stored) or failed (the broker refused it). Each defers its checkpoint and is retried with the same bytes and broker dedup id, so a stored one is not stored twice.",
		[]string{"outcome"})
	m.publishFailuresBy = make(map[string]prometheus.Counter, len(publishFailureOutcomes))
	for _, o := range publishFailureOutcomes {
		m.publishFailuresBy[o] = m.publishFailures.WithLabelValues(o)
	}
	m.publishStale = ms.NewCounter("detect_derived_publish_stale_outcomes_total",
		"Publish outcomes refused because they did not belong to a publish the current checkpoint was waiting for. Always zero unless something is wrong; a non-zero value is a bug to report.")
	m.publishLaneWaits = ms.NewCounter("detect_derived_publish_lane_waits_total",
		"Detections that waited for an earlier detection of the same device (or correlation anchor) to be acknowledged before they could be sent, with derivedPublishing.maxInFlight above 1. A high share of all published detections means a few busy series, which a wider window cannot overlap.")
	m.ruleStatWrite = ms.NewHistogramVec("detect_rule_stat_write_seconds",
		"Time each rule-health fire counter batch write (one tenant's transaction, including the tenant-deletion check it makes first) took on the background writer. It is not detection-loop time. Failed writes are included; they are also counted in detect_rule_stat_write_failures_total.",
		nil, waitBuckets).WithLabelValues()
	m.ruleStatAdmitted = ms.NewCounter("detect_rule_stat_updates_admitted_total",
		"Published detections admitted to the rule-health fire counters, to be written in the background.")
	m.ruleStatCoalesced = ms.NewCounter("detect_rule_stat_updates_coalesced_total",
		"Admitted rule-health fire updates that merged into a rule's pending count rather than adding a row to the next write.")
	m.ruleStatWritten = ms.NewCounter("detect_rule_stat_updates_written_total",
		"Rule-health fire updates committed to the database.")
	m.ruleStatDiscarded = ms.NewCounterVec("detect_rule_stat_updates_discarded_total",
		"Rule-health fire updates that will never be written, by reason: full (the pending budget was exhausted, so the update was refused at admission), overflow (the rule's pending count is at its ceiling), closed (admitted after the leadership term ended), write_failed (its batch failed or timed out and was not retried), purged (its tenant was deleted first), shutdown (still pending when the term ended). Detection is unaffected; the console's fire counts are short by this much.",
		[]string{"reason"})
	m.ruleStatDiscardedBy = make(map[rulehealth.DropReason]prometheus.Counter, len(rulehealth.DropReasons))
	for _, r := range rulehealth.DropReasons {
		m.ruleStatDiscardedBy[r] = m.ruleStatDiscarded.WithLabelValues(string(r))
	}
	m.ruleStatContended = ms.NewCounter("detect_rule_stat_admission_contended_total",
		"Rule-health admissions that found the accumulator busy (its background writer swapping or settling a batch) and waited for it. Each wait is bounded by a constant-time step, never by a database call.")
	m.ruleStatPendingKeys = ms.NewGauge("detect_rule_stat_pending_keys",
		"Distinct rules with fire updates not yet written, across the active, detached and in-flight sets (bounded by ruleHealth.maxPendingKeys).")
	m.ruleStatPendingBytes = ms.NewGauge("detect_rule_stat_pending_bytes",
		"Accounted memory of the pending rule-health updates, across the active, detached and in-flight sets (bounded by ruleHealth.maxPendingBytes).")
	m.ruleStatOldestPending = ms.NewGauge("detect_rule_stat_oldest_pending_seconds",
		"Age of the oldest rule-health update not yet written: how stale the console's fire counts may be. Normally under the flush interval plus one write.")
	m.ruleStatBatchRows = ms.NewHistogramVec("detect_rule_stat_batch_rows",
		"Distinct rule rows in each rule-health batch write.", nil, batchSizeBuckets).WithLabelValues()
	m.ruleStatBatchUpdates = ms.NewHistogramVec("detect_rule_stat_batch_updates",
		"Fire updates (published detections) carried by each rule-health batch write: how many single-row writes it stands in for.", nil, batchSizeBuckets).WithLabelValues()
	// Every label value exists from startup, so an alert on the rate sees a zero series rather
	// than no series on a healthy instance.
	for _, p := range repairProjections {
		m.factRepairs.WithLabelValues(string(p)).Add(0)
	}
	for _, p := range failureProjections {
		m.factFailures.WithLabelValues(string(p)).Add(0)
	}
	for _, o := range gapFillOutcomes {
		m.gapFills.WithLabelValues(o).Add(0)
	}
	for _, st := range checkpointStages {
		m.checkpointFailures.WithLabelValues(st).Add(0)
	}
	for _, o := range gapSeqOutcomes {
		m.gapSequences.WithLabelValues(o).Add(0)
	}
	m.groups = &groupMetricSet{ms: ms, legacy: m}
	return m
}

// batchSizeBuckets are the bucket bounds of the rule-health batch-size distributions.
var batchSizeBuckets = []float64{1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 4096, 16384, 65536}

// checkpointBuckets are the bucket bounds of the checkpoint distributions.
var checkpointBuckets = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// The checkpoint stages a failure is counted against. Fixed, so the label set is bounded.
const (
	checkpointStagePublish   = "publish"
	checkpointStageSerialize = "serialize"
	checkpointStageSave      = "save"
)

var checkpointStages = []string{checkpointStagePublish, checkpointStageSerialize, checkpointStageSave}

// recordCheckpointFailure counts one scheduled checkpoint that did not commit. Nil-safe.
func (m *DetectMetrics) recordCheckpointFailure(stage string) {
	if m == nil {
		return
	}
	m.checkpointFailures.WithLabelValues(stage).Inc()
}

// recordLoopHeartbeat stamps the loop's progress. Nil-safe.
func (m *DetectMetrics) recordLoopHeartbeat(now time.Time) {
	if m == nil {
		return
	}
	m.loopHeartbeat.Set(float64(now.Unix()))
}

// recordFactPersistRetry counts one retried fact projection write. Nil-safe.
func (m *DetectMetrics) recordFactPersistRetry() {
	if m == nil {
		return
	}
	m.factPersistRetries.Inc()
}

// recordRuleStatWriteFailure counts one dropped rule-health write. Nil-safe.
func (m *DetectMetrics) recordRuleStatWriteFailure() {
	if m == nil {
		return
	}
	m.ruleStatWriteFailures.Inc()
}

// recordGapFill counts one live gap fill by outcome. Nil-safe.
func (m *DetectMetrics) recordGapFill(outcome string) {
	if m == nil {
		return
	}
	m.gapFills.WithLabelValues(outcome).Inc()
}

// recordGapSequences counts n sequences of a live gap fill by outcome. Nil-safe.
func (m *DetectMetrics) recordGapSequences(outcome string, n uint64) {
	if m == nil || n == 0 {
		return
	}
	m.gapSequences.WithLabelValues(outcome).Add(float64(n))
}

// factRepaired counts n projection rows the fact reconcile actually repaired. Nil-safe.
func (m *DetectMetrics) factRepaired(p reconcileProjection, n int) {
	if m == nil || n == 0 {
		return
	}
	m.factRepairs.WithLabelValues(string(p)).Add(float64(n))
}

// factReconcileFailed counts one fact-reconcile attempt that did not complete. Nil-safe.
func (m *DetectMetrics) factReconcileFailed(p reconcileProjection) {
	if m == nil {
		return
	}
	m.factFailures.WithLabelValues(string(p)).Inc()
}

// recordStateBudget publishes the per-tenant state-budget gauges at a checkpoint (slice 6c): the
// aggregate live-key total and the counts of tenants over each ceiling. Nil-safe (unit-test loops
// run unmeasured).
func (m *DetectMetrics) recordStateBudget(s stateBudgetStats) {
	if m == nil {
		return
	}
	m.liveKeys.Set(float64(s.totalLiveKeys))
	m.retainedSamples.Set(float64(s.totalRetainedSamples))
	m.pendingTimers.Set(float64(s.totalPendingTimers))
	m.fallFloors.Set(float64(s.totalFallFloors))
	m.tenantsOverRuleBudget.Set(float64(s.tenantsOverRules))
	m.tenantsOverLiveKeyBudget.Set(float64(s.tenantsOverKeys))
	m.tenantsOverRetainedSampleBudget.Set(float64(s.tenantsOverSamples))
	m.tenantsOverKeyedStateBudget.Set(float64(s.tenantsOverKeyedState))
}

// recordStaleAbsenceDropped records one absence detection dropped by the publish-time membership gate.
func (m *DetectMetrics) recordStaleAbsenceDropped() {
	if m == nil {
		return
	}
	m.staleAbsenceDropped.Inc()
}

// recordSupersededFrontierDropped records one non-absence frontier detection dropped at publish
// because its profile version is superseded (ADR-057 D6).
func (m *DetectMetrics) recordSupersededFrontierDropped() {
	if m == nil {
		return
	}
	m.supersededFrontierDropped.Inc()
}

// ReactMetrics are the Slice-5 REACT-dispatcher observability counters (ADR-051 REACT stage). Like
// DetectMetrics they are bounded-cardinality: the one label is "action", a fixed small enum —
// sendCommand, raiseAlarm, clearAlarm (the structural falling-edge clear, ADR-057), and the two
// connector actions httpCall and publish (ADR-060), which reach RecordDispatched/RecordNotEnabled
// under their own rules.ActionType string. Never a tenant or rule value (the ADR-023 G.3 lesson).
// Every recorder is nil-safe so a dispatcher built
// without a Microservice (unit tests) runs unmeasured.
type ReactMetrics struct {
	// shedSummaryPass files each shed-summary window's flush (duration, outcome, last success).
	shedSummaryPass     *core.PeriodicTaskMetrics
	dispatched          *prometheus.CounterVec
	notEnabled          *prometheus.CounterVec
	connectorShed       *prometheus.CounterVec
	commandRefused      *prometheus.CounterVec
	permanentlyRejected *prometheus.CounterVec
	dropped             *prometheus.CounterVec
	// causeOmitted counts commands enqueued WITHOUT their cause, by reason (commandClient).
	causeOmitted  *prometheus.CounterVec
	orphan        prometheus.Counter
	poisonDropped prometheus.Counter
	// deadLettered counts events recorded as dead letters. A letter that could not be
	// written is counted by the dead-letter sink itself, on the dead_letter_lost_total every
	// producing service shares (deadletter.Producer).
	deadLettered prometheus.Counter
	// shedDeadLettered / shedUnlettered split every shed connector action on a Done dispatch
	// into the ones written as individual dead letters and the ones over the letter budget,
	// which are only summarised (see shedLetterer).
	shedDeadLettered *prometheus.CounterVec
	shedUnlettered   *prometheus.CounterVec
	// clockFallback counts the derived events REACT metered on a fallback clock because they
	// carried no usable trigger time (core.NewRateClockFallbacks).
	clockFallback func(core.MeteringClock)
	// workers is the configured dispatch concurrency (react.workers), and inFlight how many
	// derived events are between the reader handing them over and their disposition: queued in a
	// lane or being dispatched. inFlight pinned at workers with a growing derived-events backlog
	// says REACT is the bottleneck; inFlight at 1 with workers above 1 says the events all hash to
	// one device.
	workers  prometheus.Gauge
	inFlight prometheus.Gauge
	// dispatchLag is the derived event's age when its dispatch starts: broker append time to now.
	dispatchLag prometheus.Observer
}

// reactLagBuckets span a healthy dispatch (milliseconds) to the r19 failure (minutes behind).
var reactLagBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 150, 300, 600, 1200}

// NewReactMetrics registers the REACT counters under the service's Prometheus namespace. A nil
// Microservice (unit tests) yields nil metrics; every recorder is nil-safe, so the dispatcher runs
// unmeasured rather than panicking on a double-registration.
//
// 🔴 CALL IT FROM THE INITIALIZE PHASE, WHICH RUNS ONCE, AND PASS THE RESULT TO
// NewReactDispatcher. The dispatcher is built inside the NATS manager's oncreate callback
// — it has to be, because it holds a reader bound to the connection — and that callback
// runs on EVERY start. A counter built there is registered again whenever that callback
// is entered again — which any start retried after a failed one does — and MustRegister
// panics on the duplicate.
func NewReactMetrics(ms *core.Microservice) *ReactMetrics {
	if ms == nil {
		return nil
	}
	return &ReactMetrics{
		commandRefused:      ms.NewCounterVec("react_command_refused_total", "Command send attempts refused by source policy, by bounded reason and result (unwanted).", []string{"reason", "result"}),
		shedSummaryPass:     ms.NewPeriodicTaskMetrics("shed_summary"),
		dispatched:          ms.NewCounterVec("react_actions_dispatched_total", "REACT actions handed to their sink, by action type (includes idempotent replays).", []string{"action"}),
		notEnabled:          ms.NewCounterVec("react_actions_not_enabled_total", "REACT actions recognized but dropped because this deployment has no sink for them, by action type: sendCommand without command-delivery configured, or httpCall/publish without outbound connectors enabled. The alarm sink is always wired, so raiseAlarm/clearAlarm should never appear here.", []string{"action"}),
		connectorShed:       ms.NewCounterVec("react_connector_egress_shed_total", "Connector dispatch ATTEMPTS (httpCall/publish) shed at the source for being over the tenant's outbound egress quota (ADR-060 SD-3). Per-attempt: a sibling-failure redelivery may shed then later admit the same action, so this is not a count of permanently-dropped actions.", []string{"action"}),
		permanentlyRejected: ms.NewCounterVec("react_actions_permanently_rejected_total", "REACT actions DROPPED because the downstream service returned a typed rejection a retry cannot change, by action type: a sendCommand for a device that no longer exists, or a command outside the device's published vocabulary. These were previously retried to the redelivery cap and counted as poison, so a non-zero rate here is an authoring defect (a rule aimed at commands its devices cannot accept), not an infrastructure one.", []string{"action"}),
		dropped:             droppedPrecreated(ms.NewCounterVec("react_actions_dropped_total", "REACT actions skipped without being attempted, by reason. unknown_kind: the rule definition carried an action type this build cannot dispatch (a forged or hand-edited definition; unreachable through the supported authoring path), so a non-zero value is a defect to investigate, not load.", []string{"reason"})),
		causeOmitted:        causeOmittedPrecreated(ms.NewCounterVec("react_command_cause_omitted_total", "REACT commands accepted by command-delivery after being resent WITHOUT the record of why they were sent, by reason. peer_lacks_cause: command-delivery runs a build that does not accept a cause, which a rolling upgrade does briefly, so a sustained rate means an older command-delivery is still deployed. cause_invalid: command-delivery refused the cause REACT built, which is a defect. A resend can be answered with a command that already existed, so this counts accepted resends, not stored rows.", []string{"reason"})),
		orphan:              ms.NewCounter("react_events_orphaned_total", "Derived events whose rule was gone from the projection (nothing dispatched)."),
		poisonDropped:       ms.NewCounter("react_events_poison_dropped_total", "Derived events dropped after the redelivery cap (a persistently-failing dispatch). Now that such an event is dead-lettered (ADR-024), this counts the same events react_events_dead_lettered_total does — kept because it is what the ReactPoisonDropping alert has always fired on, and a metric an alert is built around is not renamed for tidiness."),
		deadLettered:        ms.NewCounter("react_events_dead_lettered_total", "Derived events written to the dead-letter stream after the redelivery cap, so their actions can be inspected rather than vanishing (ADR-024)."),
		shedDeadLettered:    precreated(ms.NewCounterVec("react_connector_shed_dead_lettered_total", "Actions refused at the source (httpCall/publish over the tenant's outbound rate, sendCommand for any react_command_refused_total reason) and recorded as an individual dead letter with reason shed, by action type.", []string{"action"})),
		shedUnlettered:      precreated(ms.NewCounterVec("react_connector_shed_unlettered_total", "Actions refused at the source (httpCall/publish/sendCommand) past the tenant's or the service's dead-letter budget, so counted and summarised in one letter per tenant per minute rather than recorded individually, by action type.", []string{"action"})),
		clockFallback:       core.NewRateClockFallbacks(ms),
		workers:             ms.NewGauge("react_workers", "How many derived events REACT may dispatch at once (react.workers). Events of one device are dispatched one after another, in stream order, except that an event left for redelivery is dispatched again after the events behind it."),
		inFlight:            ms.NewGauge("react_derived_in_flight", "Derived events REACT has taken from the stream and not yet finished with: waiting for their device's worker or being dispatched. Normally at most react_workers; more while deliveries wait past their ack deadline."),
		dispatchLag: ms.NewHistogramVec("react_dispatch_lag_seconds",
			"How far behind the derived-event stream REACT dispatches: each event's age, from the broker storing it to its dispatch starting. This is the wait a detection's actions (its alarm, its commands, its connector calls) spend on REACT.",
			nil, reactLagBuckets).WithLabelValues(),
	}
}

// setWorkers records the configured dispatch concurrency. Nil-safe.
func (m *ReactMetrics) setWorkers(n int) {
	if m == nil {
		return
	}
	m.workers.Set(float64(n))
}

// enterInFlight and leaveInFlight bracket one derived event from hand-over to disposition. Nil-safe.
func (m *ReactMetrics) enterInFlight() {
	if m == nil {
		return
	}
	m.inFlight.Inc()
}

func (m *ReactMetrics) leaveInFlight() {
	if m == nil {
		return
	}
	m.inFlight.Dec()
}

// observeDispatchLag records how old a derived event is as its dispatch starts. A message with no
// broker time (one built by hand) is not observed. Nil-safe.
func (m *ReactMetrics) observeDispatchLag(appended, now time.Time) {
	if m == nil || appended.IsZero() {
		return
	}
	m.dispatchLag.Observe(max(0, now.Sub(appended).Seconds()))
}

// recordShedSummaryPass files one shed-summary flush. Nil-safe.
func (m *ReactMetrics) recordShedSummaryPass(ctx context.Context, err error, started time.Time) {
	if m == nil {
		return
	}
	m.shedSummaryPass.RecordPass(ctx, err, started, "shed-summary")
}

// precreated creates the vec's children for both connector actions at 0, so an alert over the
// series has something to read before the first increment.
func precreated(v *prometheus.CounterVec) *prometheus.CounterVec {
	for _, a := range []string{string(rules.ActionHTTPCall), string(rules.ActionPublish)} {
		v.WithLabelValues(a)
	}
	return v
}

// droppedPrecreated creates the dropped vec's known reason at 0, so an alert over the series has
// something to read before the first increment.
func droppedPrecreated(v *prometheus.CounterVec) *prometheus.CounterVec {
	v.WithLabelValues(react.DropUnknownKind)
	v.WithLabelValues(react.DropInvalidAction)
	return v
}

// causeOmittedPrecreated creates every reason of the cause-omitted vec at 0.
func causeOmittedPrecreated(v *prometheus.CounterVec) *prometheus.CounterVec {
	v.WithLabelValues(CauseOmittedPeerLacksCause)
	v.WithLabelValues(CauseOmittedCauseInvalid)
	return v
}

// RecordCommandCauseOmitted records one command enqueued without its cause. Nil-safe; it is the
// commandClient's onCauseOmitted.
func (m *ReactMetrics) RecordCommandCauseOmitted(reason string) {
	if m == nil || m.causeOmitted == nil {
		return
	}
	m.causeOmitted.WithLabelValues(reason).Inc()
}

// recordShedDeadLettered records one shed connector action written as its own dead letter.
func (m *ReactMetrics) recordShedDeadLettered(action string) {
	if m == nil {
		return
	}
	m.shedDeadLettered.WithLabelValues(action).Inc()
}

// recordShedUnlettered records one shed connector action over the letter budget.
func (m *ReactMetrics) recordShedUnlettered(action string) {
	if m == nil {
		return
	}
	m.shedUnlettered.WithLabelValues(action).Inc()
}

// recordClockFallback records which clock one derived event was metered on; only a fallback
// counts.
func (m *ReactMetrics) recordClockFallback(c core.MeteringClock) {
	if m == nil || m.clockFallback == nil {
		return
	}
	m.clockFallback(c)
}

// RecordDispatched records one action successfully handed to its sink (react.Metrics).
func (m *ReactMetrics) RecordDispatched(action string) {
	if m == nil {
		return
	}
	m.dispatched.WithLabelValues(action).Inc()
}

// RecordNotEnabled records one recognized-but-inert action (react.Metrics).
func (m *ReactMetrics) RecordNotEnabled(action string) {
	if m == nil {
		return
	}
	m.notEnabled.WithLabelValues(action).Inc()
}

// RecordPermanentlyRejected records one action dropped on a typed downstream rejection that a
// retry cannot change (react.Metrics).
func (m *ReactMetrics) RecordPermanentlyRejected(action string) {
	if m == nil {
		return
	}
	m.permanentlyRejected.WithLabelValues(action).Inc()
}

// RecordDropped records one action skipped without being attempted, by reason (react.Metrics).
func (m *ReactMetrics) RecordDropped(reason string) {
	if m == nil || m.dropped == nil {
		return
	}
	m.dropped.WithLabelValues(reason).Inc()
}

// RecordConnectorShed records one connector action dropped at the source for being over the tenant's
// outbound egress quota (react.Metrics, ADR-060 SD-3).
func (m *ReactMetrics) RecordConnectorShed(action string) {
	if m == nil {
		return
	}
	m.connectorShed.WithLabelValues(action).Inc()
}

// RecordCommandRefused records policy refusals, not exhausted dispatches. The
// core vocabulary reserves result=dropped for giving up after failures.
func (m *ReactMetrics) RecordCommandRefused(reason string) {
	if m == nil {
		return
	}
	m.commandRefused.WithLabelValues(reason, core.ResultUnwanted).Inc()
}

// RecordOrphan records one derived event whose rule was gone (react.Metrics).
func (m *ReactMetrics) RecordOrphan() {
	if m == nil {
		return
	}
	m.orphan.Inc()
}

// recordPoisonDropped records one derived event dropped after exhausting the redelivery cap.
func (m *ReactMetrics) recordPoisonDropped() {
	if m == nil {
		return
	}
	m.poisonDropped.Inc()
}

// recordDeadLettered records one derived event written to the dead-letter stream.
func (m *ReactMetrics) recordDeadLettered() {
	if m == nil {
		return
	}
	m.deadLettered.Inc()
}

// setRulesActive publishes the loaded rule count (called once at startup wiring).
func (m *DetectMetrics) setRulesActive(n int) {
	if m == nil {
		return
	}
	m.rulesActive.Set(float64(n))
}

// RecordFanout records one message's fan-out breadth and any leaf-eval errors (runtime.Metrics).
func (m *DetectMetrics) RecordFanout(events, evalErrors int) {
	if m == nil {
		return
	}
	if events > 0 {
		m.fanoutEventsTotal.Add(float64(events))
	}
	if evalErrors > 0 {
		m.fanoutEvalErrors.Add(float64(evalErrors))
	}
}

// recordLateSamples records samples the engine declined as late (core.DrainLateSamples).
func (m *DetectMetrics) recordLateSamples(n uint64) {
	if m == nil || n == 0 {
		return
	}
	m.lateSamplesTotal.Add(float64(n))
}

// RecordDerivedPublished records one published derived event (runtime.Metrics).
func (m *DetectMetrics) RecordDerivedPublished() {
	if m == nil {
		return
	}
	m.derivedPublished.Inc()
}

// RecordDerivedPublishAck observes one derived event's broker acknowledgement wait (runtime.Metrics).
func (m *DetectMetrics) RecordDerivedPublishAck(wait time.Duration) {
	if m == nil {
		return
	}
	m.derivedPublishAck.Observe(wait.Seconds())
}

// setPublishOutstanding sets the in-flight publish gauges.
func (m *DetectMetrics) setPublishOutstanding(n int, bytes int64) {
	if m == nil {
		return
	}
	m.publishOutstanding.Set(float64(n))
	m.publishOutstandingBytes.Set(float64(bytes))
}

// recordPublishFailure counts one publish without a positive outcome, by outcome.
func (m *DetectMetrics) recordPublishFailure(outcome string) {
	if m == nil {
		return
	}
	if c, ok := m.publishFailuresBy[outcome]; ok {
		c.Inc()
	}
}

// recordPublishPass records one publish pass: its duration, the part of it spent with the window
// full, the detections that waited on their lane, and any refused outcomes.
func (m *DetectMetrics) recordPublishPass(took, windowFull time.Duration, laneWaits, stale int) {
	if m == nil {
		return
	}
	m.publishPass.Observe(took.Seconds())
	if windowFull > 0 {
		m.publishWindowFull.Add(windowFull.Seconds())
	}
	if laneWaits > 0 {
		m.publishLaneWaits.Add(float64(laneWaits))
	}
	if stale > 0 {
		m.publishStale.Add(float64(stale))
	}
}

// recordRuleStatWrite observes one rule-health write's duration (the benchmark baseline's
// single inline write; the accumulator's batches go through RuleStatBatch).
func (m *DetectMetrics) recordRuleStatWrite(d time.Duration) {
	if m == nil {
		return
	}
	m.ruleStatWrite.Observe(d.Seconds())
}

// RecordDerivedRejected records one detection dropped before publish, by reason (runtime.Metrics).
func (m *DetectMetrics) RecordDerivedRejected(reason runtime.RejectReason) {
	if m == nil {
		return
	}
	m.derivedRejected.WithLabelValues(string(reason)).Inc()
}

// Reasons of recordWindowedDropped.
const (
	droppedHeld   = "held"
	droppedOutput = "output"
)

// recordWindowedDropped counts readings a limit left without a windowed value.
func (m *DetectMetrics) recordWindowedDropped(reason string, n int) {
	if m == nil || n == 0 {
		return
	}
	m.windowedDropped.WithLabelValues(reason).Add(float64(n))
}

// recordWindowedPending records how many computed values wait to be stored.
func (m *DetectMetrics) recordWindowedPending(n int) {
	if m == nil {
		return
	}
	m.windowedPending.Set(float64(n))
}

// recordWindowedMetric counts one windowed calculated metric's outcome for one reading.
func (m *DetectMetrics) recordWindowedMetric(outcome string) {
	if m == nil {
		return
	}
	m.windowedMetrics.WithLabelValues(outcome).Inc()
}

// recordRestore records startup restore cost and the restored applied sequence.
func (m *DetectMetrics) recordRestore(seconds float64, appliedSeq uint64) {
	if m == nil {
		return
	}
	m.restoreSeconds.Set(seconds)
	m.appliedStreamSeq.Set(float64(appliedSeq))
}

// recordShards records the shard count the live engine was built with.
func (m *DetectMetrics) recordShards(k int) {
	if m == nil {
		return
	}
	m.shards.Set(float64(k))
}

// recordIdleAdvance records one wall-clock idle advance that fired dets detections.
func (m *DetectMetrics) recordIdleAdvance(dets int) {
	if m == nil {
		return
	}
	m.idleAdvancesTotal.Inc()
	m.idleDetectionsTotal.Add(float64(dets))
}

// recordGuardPrimed records one priming of the duplicate guard.
func (m *DetectMetrics) recordGuardPrimed(seconds float64, events int, partial bool) {
	if m == nil {
		return
	}
	m.guardPrimeSeconds.Set(seconds)
	m.guardPrimeEventsTotal.Add(float64(events))
	if partial {
		m.guardPrimePartialTotal.Inc()
	}
}

// recordDuplicateSkipped records one event skipped by the applied-event guard.
func (m *DetectMetrics) recordDuplicateSkipped() {
	if m == nil {
		return
	}
	m.duplicateSkippedTotal.Inc()
}

// recordApplied records one resolved event that advanced the engine.
func (m *DetectMetrics) recordApplied() {
	if m == nil {
		return
	}
	m.eventsAppliedTotal.Inc()
}

// recordConsumerLag publishes the resolved-events durable consumer's broker-reported backlog
// (undelivered + delivered-unacked). Nil-safe (unit-test loops run unmeasured).
func (m *DetectMetrics) recordConsumerLag(pending, ackPending uint64) {
	if m == nil {
		return
	}
	m.consumerPending.Set(float64(pending))
	m.consumerAckPending.Set(float64(ackPending))
}

// recordCheckpointMinSpacing records the spacing after a snapshot commits. Nil-safe.
func (m *DetectMetrics) recordCheckpointMinSpacing(spacing time.Duration) {
	if m != nil {
		m.checkpointSpacing.Set(spacing.Seconds())
	}
}

// recordCheckpoint records a committed snapshot's cost, size, position, and lag. serialize and
// save are the two parts of seconds: the engine's serialization and the store's commit.
func (m *DetectMetrics) recordCheckpoint(appliedSeq uint64, seconds float64, serialize, save time.Duration, bytes int, lagSeconds float64) {
	if m == nil {
		return
	}
	m.checkpointsTotal.Inc()
	m.appliedStreamSeq.Set(float64(appliedSeq))
	m.checkpointSeconds.Set(seconds)
	m.checkpointDuration.Observe(seconds)
	m.checkpointSerialize.Observe(serialize.Seconds())
	m.checkpointSave.Observe(save.Seconds())
	m.snapshotBytes.Set(float64(bytes))
	m.watermarkLagSeconds.Set(lagSeconds)
}

// fenceGeometryMetrics reports on the geofence ARCHIVE seam: resolving a fence-set manifest
// into evaluable geometry, and the compiled-geometry cache that makes that cheap.
//
// It is a type of its own rather than more fields on DetectMetrics, because every one of these
// is recorded by the fence-set client and none of them by the detection loop. Folding them into
// the loop's metrics would have meant handing the client a reference to the loop's internals to
// record a number the loop knows nothing about — and it is the loop's metrics that get read
// when someone asks "is DETECT keeping up", a question none of these answers.
type fenceGeometryMetrics struct {
	// fenceGeometryUnresolved counts MANIFEST ENTRIES whose geometry this service could not
	// obtain — the archive answered without it, or the read failed. Bounded cardinality (no
	// labels; the tenant and fence are in the accompanying error log).
	//
	// 🔴 IT IS THE PRICE OF SPLITTING GEOMETRY OUT OF THE FACT, AND IT IS THE ONLY THING THAT
	// MAKES THAT SPLIT SAFE TO SEE. When the fact carried the whole fence set, a set either
	// arrived or did not. Now a version's fences arrive as names and their bodies are fetched,
	// so a set can be assembled with a hole in it — and a hole is the one failure containment
	// cannot report for itself, because a fence that is simply MISSING reads as "no such
	// fence" rather than as an error. The engine closes that by installing such a fence with
	// its error attached, which turns the hole into a counted eval error; this counter is what
	// says WHICH cause, and it is the difference between "some rule is erroring" and "these
	// fences have no geometry".
	//
	// Non-zero means containment for the affected fences is reporting unresolvable rather than
	// answering, and it repairs on the next reconcile sweep if the cause was transient.
	fenceGeometryUnresolved prometheus.Counter

	// fenceGeometryHashMismatch counts geometry documents that did NOT hash to the content
	// address they were requested under. Bounded cardinality (no labels).
	//
	// 🔴 THIS SHOULD ALWAYS BE ZERO, AND A NON-ZERO VALUE IS NEVER BENIGN. An address IS the
	// SHA-256 of the document stored under it, so a mismatch means one of: device-management
	// served the wrong row, something re-encoded the document in transit (a jsonb reprint or a
	// convenience unmarshal/marshal would do it, and would make EVERY fence mismatch at once),
	// or the archive is corrupt. All three are bugs, none is a transient fault, and the
	// verification that produces this number is the only check standing between a wrong body
	// and a confidently wrong containment answer that no sweep would ever repair — a verified
	// cache entry outlives every version.
	fenceGeometryHashMismatch prometheus.Counter

	// fenceArchiveSkew counts archive reads that failed because device-management does not
	// serve the manifest doors — i.e. it is running a build from before manifest delivery.
	// Bounded cardinality (no labels).
	//
	// It exists because the two services roll as independent Deployments and this arc cut over
	// both at once, so an ordering window on upgrade, or a rollback of device-management
	// alone, leaves this service asking for doors that are not there. That is a version-skew
	// condition and it repairs itself when the peer rolls forward — but its symptom is
	// identical to "the archive is unreachable", and an operator who cannot tell those apart
	// will go looking at the network. Naming it is worth the few lines.
	fenceArchiveSkew prometheus.Counter

	// fenceGeometryCacheHits / fenceGeometryCacheMisses count lookups of the compiled-geometry
	// cache, keyed by (tenant, content address). Bounded cardinality (no labels).
	//
	// The ratio is the whole economic case for manifest delivery: a fence set's geometry is
	// re-fetched and re-compiled only for addresses that actually CHANGED, so editing one
	// fence of a hundred should show one miss and ninety-nine hits. A hit rate that collapses
	// means the cache is thrashing — see fenceGeometryCacheEvictions — and every fence edit is
	// paying the full cross-service read the design exists to avoid.
	fenceGeometryCacheHits   prometheus.Counter
	fenceGeometryCacheMisses prometheus.Counter

	// fenceGeometryCacheEvictions counts entries dropped to stay inside the cache's bound.
	// Bounded cardinality (no labels).
	fenceGeometryCacheEvictions prometheus.Counter

	// fenceGeometryCacheVertices reports how much of the cache's bound is in use.
	//
	// 🔴 THE BOUND IS COUNTED IN VERTICES, NOT ENTRIES, AND THE GAUGE MATCHES IT ON PURPOSE. A
	// three-vertex box and a five-hundred-vertex polygon are the same number of entries and
	// differ ~500x in what they cost to hold, so an entry count would be a bound whose meaning
	// changed with the mix — full at three tenants or thirty, depending on what they drew.
	fenceGeometryCacheVertices prometheus.Gauge
}

// newFenceGeometryMetrics registers the archive-seam metrics under the service's namespace.
func newFenceGeometryMetrics(ms *core.Microservice) *fenceGeometryMetrics {
	return &fenceGeometryMetrics{
		fenceGeometryUnresolved:     ms.NewCounter("detect_fence_geometry_unresolved_total", "Geofence manifest entries whose geometry could not be obtained from device-management's archive. Each one leaves that fence reporting unresolvable rather than answering, repaired by the next reconcile sweep if the cause was transient."),
		fenceGeometryHashMismatch:   ms.NewCounter("detect_fence_geometry_hash_mismatch_total", "Geofence geometry documents that did not hash to the content address they were requested under. Always a bug, never transient: the peer served the wrong row, something re-encoded the document in transit, or the archive is corrupt."),
		fenceArchiveSkew:            ms.NewCounter("detect_fence_archive_skew_total", "Geofence archive reads that failed because device-management does not serve the manifest doors — it is running a build from before manifest delivery. Repairs itself when that service rolls forward."),
		fenceGeometryCacheHits:      ms.NewCounter("detect_fence_geometry_cache_hits_total", "Compiled-geometry cache lookups served from cache, avoiding both a cross-service read and a recompile."),
		fenceGeometryCacheMisses:    ms.NewCounter("detect_fence_geometry_cache_misses_total", "Compiled-geometry cache lookups that had to fetch and compile the document."),
		fenceGeometryCacheEvictions: ms.NewCounter("detect_fence_geometry_cache_evictions_total", "Compiled-geometry cache entries dropped to stay inside the cache's vertex bound."),
		fenceGeometryCacheVertices:  ms.NewGauge("detect_fence_geometry_cache_vertices", "Total vertices held in the compiled-geometry cache — the quantity its bound is counted in."),
	}
}

// recordFenceGeometryUnresolved records n manifest entries whose geometry could not be
// obtained. Nil-safe.
func (m *fenceGeometryMetrics) recordFenceGeometryUnresolved(n int) {
	if m == nil || n <= 0 {
		return
	}
	m.fenceGeometryUnresolved.Add(float64(n))
}

// recordFenceGeometryHashMismatch records one document that did not hash to the address it was
// requested under. Nil-safe.
func (m *fenceGeometryMetrics) recordFenceGeometryHashMismatch() {
	if m == nil {
		return
	}
	m.fenceGeometryHashMismatch.Inc()
}

// recordFenceArchiveSkew records one archive read refused because the peer does not serve the
// manifest doors. Nil-safe.
func (m *fenceGeometryMetrics) recordFenceArchiveSkew() {
	if m == nil {
		return
	}
	m.fenceArchiveSkew.Inc()
}

// recordFenceGeometryCache records the outcome of a batch of cache lookups and the resulting
// occupancy. Nil-safe.
func (m *fenceGeometryMetrics) recordFenceGeometryCache(hits, misses, evictions int, vertices int64) {
	if m == nil {
		return
	}
	if hits > 0 {
		m.fenceGeometryCacheHits.Add(float64(hits))
	}
	if misses > 0 {
		m.fenceGeometryCacheMisses.Add(float64(misses))
	}
	if evictions > 0 {
		m.fenceGeometryCacheEvictions.Add(float64(evictions))
	}
	m.fenceGeometryCacheVertices.Set(float64(vertices))
}

// setLeader publishes whether this replica holds the DETECT partition lease. It is
// raised at ACQUIRE, not at the end of the term build: a build can take a snapshot
// restore plus a full replay, and a leaderless alert firing through all of it would
// be indistinguishable from a real outage.
func (m *DetectMetrics) setLeader(leader bool) { m.isLeader.Set(boolGauge(leader)) }

// setDetectLive publishes whether this replica is actually CONSUMING. Paired with
// setLeader it names the one state neither gauge can express alone — leader, but
// wedged in a term build — which is otherwise a silent stall on a pod whose every
// health signal is green. The chart's DetectLeaderIsNotConsuming rule is the pair's
// consumer, and it ANDs a checkpoint term so a long replay (which checkpoints as it
// goes) does not trip it.
func (m *DetectMetrics) setDetectLive(live bool) { m.detectLive.Set(boolGauge(live)) }

// clearTermGauges zeroes every gauge that only the leader's loop writes and that describes the
// term it is running, so a replica that has lost the partition stops reporting the last
// leader's numbers.
//
// 🔴 A GAUGE KEEPS ITS LAST VALUE FOR AS LONG AS THE PROCESS LIVES, and Prometheus keeps scraping
// a standby. Without this a former leader exports its final backlog, lag and state sizes for ever,
// and the board and the DetectConsumerBacklogHigh / DetectWatermarkLagHigh / DetectTenantOverStateBudget
// alerts all aggregate with a bare max() across replicas: the frozen reading out-votes the live
// leader's real one, so a page cannot clear and a board shows a backlog nobody has.
//
// It is cleared HERE, at the source, rather than by filtering every query on detect_live == 1,
// because the distinction being made is "this replica has no engine", which is a fact about the
// replica and not about one reader of it. A filter has to be remembered by each panel and each
// alert written afterwards; a gauge that reads zero when there is nothing to read cannot be
// aggregated wrongly. Zero is also safe for the aggregation (max, and sum for the state sizes):
// it can never win against a live leader's reading, and a leader is the only replica for which
// these numbers mean anything.
//
// Only the gauges the loop alone sets are cleared. rulesActive is not: every replica loads the
// rules, so a standby's count is a true reading of that standby.
func (m *DetectMetrics) clearTermGauges() {
	if m == nil {
		return
	}
	for _, g := range []prometheus.Gauge{
		m.consumerPending, m.consumerAckPending, m.watermarkLagSeconds,
		m.checkpointSeconds, m.snapshotBytes, m.restoreSeconds, m.appliedStreamSeq,
		m.liveKeys, m.retainedSamples, m.pendingTimers, m.fallFloors,
		m.tenantsOverRuleBudget, m.tenantsOverLiveKeyBudget, m.tenantsOverRetainedSampleBudget,
		m.tenantsOverKeyedStateBudget,
	} {
		g.Set(0)
	}
}

func boolGauge(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// errTickCheckpointNotCommitted is the tick arm's outcome when its interval checkpoint did
// not commit (failed, or deferred by the snapshot retry backoff). The checkpoint has already
// logged and counted its own cause on detect_checkpoint_failures_total; this only keeps the
// tick's pass series from reading complete over work that is not durable.
var errTickCheckpointNotCommitted = errors.New("the tick's interval checkpoint did not commit; " +
	"its messages stay unacked and the next tick retries")

// recordTickPass files one pass of the single-writer loop's tick arm (idle-advance, interval
// checkpoint, budget and lag sampling, rechecks, reconcile launches). Nil-safe.
//
// err is the arm's one failure: an interval checkpoint that did not commit. Otherwise the
// outcome is complete, or cancelled when shutdown caught the tick.
func (m *DetectMetrics) recordTickPass(ctx context.Context, err error, started time.Time) {
	if m == nil {
		return
	}
	m.tickPass.RecordPass(ctx, err, started, "detect-tick")
}

// RuleStatFlushPass files one interval flush of the rule-health accumulator.
func (m *DetectMetrics) RuleStatFlushPass(ctx context.Context, err error, started time.Time) {
	if m == nil {
		return
	}
	m.ruleStatFlushPass.RecordPass(ctx, err, started, "rule-health-flush")
}

// The rulehealth.Metrics implementation. Nil-safe, like every recorder here.
var _ rulehealth.Metrics = (*DetectMetrics)(nil)

// RuleStatAdmitted counts one admitted fire update.
func (m *DetectMetrics) RuleStatAdmitted(coalesced bool) {
	if m == nil {
		return
	}
	m.ruleStatAdmitted.Inc()
	if coalesced {
		m.ruleStatCoalesced.Inc()
	}
}

// RuleStatDiscarded counts updates fire updates that will never be written.
func (m *DetectMetrics) RuleStatDiscarded(reason rulehealth.DropReason, updates int64) {
	if m == nil || updates <= 0 {
		return
	}
	if c, ok := m.ruleStatDiscardedBy[reason]; ok {
		c.Add(float64(updates))
	}
}

// RuleStatContended counts one admission that waited for the accumulator's lock.
func (m *DetectMetrics) RuleStatContended() {
	if m == nil {
		return
	}
	m.ruleStatContended.Inc()
}

// RuleStatBatch observes one tenant batch write.
func (m *DetectMetrics) RuleStatBatch(rows int, updates int64, took time.Duration, failed bool) {
	if m == nil {
		return
	}
	m.ruleStatWrite.Observe(took.Seconds())
	m.ruleStatBatchRows.Observe(float64(rows))
	m.ruleStatBatchUpdates.Observe(float64(updates))
	if failed {
		m.ruleStatWriteFailures.Inc()
	}
}

// RuleStatWritten counts committed fire updates.
func (m *DetectMetrics) RuleStatWritten(updates int64) {
	if m == nil {
		return
	}
	m.ruleStatWritten.Add(float64(updates))
}

// RuleStatPending reports the pending set.
func (m *DetectMetrics) RuleStatPending(keys int, bytes int64, oldest time.Duration) {
	if m == nil {
		return
	}
	m.ruleStatPendingKeys.Set(float64(keys))
	m.ruleStatPendingBytes.Set(float64(bytes))
	m.ruleStatOldestPending.Set(oldest.Seconds())
}

// setTickInterval declares the cadence when the corresponding loop starts.
func (m *DetectMetrics) setTickInterval(interval time.Duration) {
	if m != nil {
		m.tickPass.SetInterval(interval)
	}
}

// setRuleStatFlushInterval declares the cadence when the corresponding loop starts.
func (m *DetectMetrics) setRuleStatFlushInterval(interval time.Duration) {
	if m != nil {
		m.ruleStatFlushPass.SetInterval(interval)
	}
}

// setShedSummaryInterval declares the cadence when the corresponding loop starts.
func (m *ReactMetrics) setShedSummaryInterval(interval time.Duration) {
	if m != nil {
		m.shedSummaryPass.SetInterval(interval)
	}
}
