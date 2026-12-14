// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
)

var decisionReasons = map[control.Outcome][]control.Reason{
	control.OutcomeAdmitted:       {control.ReasonNone},
	control.OutcomeManualOverHold: {control.ReasonNone},
	control.OutcomeWouldRefuse:    {control.ReasonControlHold, control.ReasonControlClaim, control.ReasonPreconditionFailed},
	control.OutcomeUnknown: {
		control.ReasonClaimStoreUnavailable, control.ReasonTimeout, control.ReasonUnresolvedScope,
		control.ReasonUnsupportedProtocol, control.ReasonInvalidEvidence, control.ReasonGenerationRaced, control.ReasonBudgetExhausted,
		control.ReasonVerdictExpired, control.ReasonWriteBoundaryUnverified, control.ReasonReaderPanic,
	},
	control.OutcomeWouldDefer: {control.ReasonVerdictExpired, control.ReasonFloorStale, control.ReasonFloorUninitialized,
		control.ReasonObservationMissing, control.ReasonObservationStale, control.ReasonEffectBudgetFull,
		control.ReasonInterlockInvalid, control.ReasonBudgetUnavailable},
	control.OutcomeNoEvidence: {control.ReasonNone},
}

type metrics struct {
	stage      Stage
	decisions  *prometheus.CounterVec
	duration   *prometheus.HistogramVec
	dropped    *prometheus.CounterVec
	modeErrors *prometheus.CounterVec
	unexpected *prometheus.CounterVec
}

func newMetrics(ms *core.Microservice, stage Stage) *metrics {
	if ms == nil {
		return nil
	}
	m := &metrics{
		stage: stage,
		decisions: ms.NewCounterVec("control_admission_decisions_total", "Raw control admission decisions by stage and reason.",
			[]string{"stage", "result", "reason"}),
		duration: ms.NewHistogramVec("control_admission_duration_seconds", "Time spent obtaining control admission evidence.",
			[]string{"stage"}, prometheus.DefBuckets),
		dropped: ms.NewCounterVec("control_admission_audit_dropped_total", "Control admission journal records lost by stage and reason.",
			[]string{"stage", "reason"}),
		modeErrors: ms.NewCounterVec("control_admission_mode_read_errors_total", "Unavailable or invalid tenant control admission policies.",
			[]string{"stage"}),
		unexpected: ms.NewCounterVec("control_admission_unexpected_enforcement_total", "Control admission actions other than CONTINUE.",
			[]string{"stage"}),
	}
	stages := []Stage{stage}
	if stage == StageCommandEnqueue {
		stages = append(stages, StageCommandDispatch, StageCampaignFiring)
	}
	for _, stage := range stages {
		for result, reasons := range decisionReasons {
			for _, reason := range reasons {
				m.decisions.WithLabelValues(string(stage), string(result), string(reason))
			}
		}
		for _, reason := range []string{"queue_full", "write_failed", "shutdown", "expired", "erased", "retention_limit"} {
			m.dropped.WithLabelValues(string(stage), reason)
		}
		m.duration.WithLabelValues(string(stage))
		m.modeErrors.WithLabelValues(string(stage))
		m.unexpected.WithLabelValues(string(stage))
	}
	return m
}

func (m *metrics) record(row Row) {
	if m == nil {
		return
	}
	result, reason := row.Decision.Result, row.Decision.Reason
	for _, allowed := range decisionReasons[result] {
		if reason == allowed {
			m.decisions.WithLabelValues(string(row.Stage), string(result), string(reason)).Inc()
			m.duration.WithLabelValues(string(row.Stage)).Observe(row.Duration.Seconds())
			return
		}
	}
}

func (m *metrics) drop(stage Stage, reason string) {
	m.drops(stage, reason, 1)
}

func (m *metrics) drops(stage Stage, reason string, count int) {
	if m != nil {
		m.dropped.WithLabelValues(string(stage), reason).Add(float64(count))
	}
}

func (m *metrics) modeError(stage Stage) {
	if m != nil {
		m.modeErrors.WithLabelValues(string(stage)).Inc()
	}
}

func (m *metrics) action(stage Stage, action control.Action) {
	if m != nil && action != control.ActionContinue {
		m.unexpected.WithLabelValues(string(stage)).Inc()
	}
}

// resolveActionAt is the build gate the boundary consults. Only a test replaces it, to see the
// effect instant the boundary forwards while the real gate stays closed.
var resolveActionAt = control.ResolveActionAt

// Boundary handles writers without a decision-time policy observation.
func (j *Journal) Boundary(stage Stage, decision control.Decision) control.Action {
	row := Row{Stage: stage, Decision: decision}
	return j.BoundaryFor(&row, control.Activation{}, control.PolicyStamp{})
}

// BoundaryFor captures the policy and action together before the audit handoff.
// The raw decision remains unchanged even if its policy stamp is stale.
func (j *Journal) BoundaryFor(row *Row, active control.Activation, evidence control.PolicyStamp) control.Action {
	if evidence.Tenant != row.TenantId {
		evidence = control.PolicyStamp{}
	}
	// The effect instant is the capture's; a row not yet stamped is being decided now.
	at := row.CapturedAt
	if at.IsZero() {
		at = time.Now()
	}
	resolved := resolveActionAt(active, evidence, row.Decision, at)
	row.Mode, row.Action = resolved.Mode, resolved.Action
	row.capturePolicy(active)
	j.RecordBoundaryAction(row.Stage, row.Action)
	return row.Action
}

// RecordBoundaryAction observes the adapter output independently of the journal sink.
func (j *Journal) RecordBoundaryAction(stage Stage, action control.Action) {
	if j != nil {
		j.metrics.action(stage, action)
	}
}

func (j *Journal) Drop(stage Stage, reason string) {
	if j != nil {
		j.metrics.drop(stage, reason)
	}
}
