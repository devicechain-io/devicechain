// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// This file is the DB-facing half of the ADR-057 alarm-object integrator (the pure reduction lives in
// alarm_contributor.go). It applies one DETECT+REACT edge — a rule's raise or resolve — to a device's
// (device, alarmKey) alarm by folding it into the row's contributor set and re-deriving the row's
// state + severity: the alarm is ACTIVE at the max tier over the rules currently raising it and CLEARS
// when the last one resolves. It REPLACES the retired measurement evaluator's level-triggered
// clear-on-unsatisfied semantics with edge-integration. The evaluator's own files (model/alarm_eval.go
// and processor/alarm_evaluator.go) were deleted at the 6d cutover — NOT api_alarm_eval.go, which
// survives and is live: it holds alarmByOriginatorKey, the single-live-alarm lookup this file's fold
// calls on every edge. So a rule-driven alarm is the same first-class Alarm object with the same
// ack/clear and the same alarm-events→notification flow (ADR-041/017).

// ApplyAlarmContributorEdge applies one rule's edge to the (device, alarmKey) alarm and persists the
// re-derived state. The consumer calls ApplyRaiseAlarmRequest with the full wire request.
// Stale decisions are ignored and a resolve wins a tie, so final contributor activity
// is order-independent. Transition history depends on the available predecessors. Severity is
// re-checked fail-closed even though the consumer validates, so no caller can drive a malformed tier
// into the row. The consumer resolves the token. Creation checks that same device ID under lock.
//
// CONTRIBUTOR STRANDING (D6): the contributor identity (the ruleID passed here) is the VERSION-FREE
// stable rule key, minted by the REACT dispatcher (stableContributorID) — NOT the versioned composed
// id. A routine profile republish rotates the versioned id but not the stable key, so one logical rule
// maps to ONE contributor across versions: the new version's edges update and clear the SAME
// contributor rather than forking (and stranding) a fresh one per version. This closes the primary
// stranding case. RESIDUALS (all bounded, and all the same family — a raised contributor whose logical
// rule stops producing edges until the NEXT full raise→resolve cycle re-derives it; strictly better
// than the pre-fix PERMANENT strand, and closed by the same future explicit-teardown Resolved):
//   - a rule DELETED outright, or a reused-id def change whose new body never matches, until the
//     condition next cycles (needs a Resolved on DETECT RemoveRule + a Publisher orphan-publish exception);
//   - a condition that ceases in the WINDOW between a profile republish and the new version's first own
//     raise: the old version's frontier resolve is correctly dropped by the supersession gate
//     (event-processing dropSupersededDetections), and the new version never raised so it emits no
//     resolve, so the alarm holds ACTIVE until the new version's next full cycle.
//
// OPERATOR CLEAR vs the reference count (slice-6 product call, inert while the gate is off): an operator
// ClearAlarm sets state=CLEARED without touching the contributor set, so the next edge for that key
// re-derives ACTIVE from the still-raising contributors and REACTIVATES — a manual clear of a
// still-breaching alarm is transient by design (pure reference counting: the condition still holds). A
// RESOLVE edge can therefore emit a RAISED reactivation; whether operator clear should instead tombstone
// the set is a slice-6 product call.
//
// requiresPosition is RaiseAlarmRequest.RequiresPosition. true: the contributing rule tests
// geofence containment, so the alarm is marked position-derived (Alarm.PositionDerived) by the
// same write that folds the edge, and stays so. false: it does not; a new alarm is classified
// false, an existing one keeps its verdict. nil: the producer predates the field, so the verdict is
// unknown; the alarm is unclassified (unless already marked) by the same write and then classified
// here (position_classify.go).
func (api *Api) ApplyAlarmContributorEdge(ctx context.Context, deviceId uint,
	alarmKey, metricKey, ruleID, edge, severity string, value *float64, occurredTime time.Time, requiresPosition *bool) error {
	return api.ApplyRaiseAlarmRequest(ctx, deviceId, &contract.RaiseAlarmRequest{
		AlarmKey: alarmKey, MetricKey: metricKey, RuleID: ruleID, Edge: edge, Value: value,
		OccurredTime: occurredTime, RequiresPosition: requiresPosition,
	}, severity)
}

// ApplyRaiseAlarmRequest folds the edge and any missing predecessors, oldest first.
func (api *Api) ApplyRaiseAlarmRequest(ctx context.Context, deviceId uint, req *contract.RaiseAlarmRequest, severity string) error {
	if req.AlarmKey == "" || req.RuleID == "" {
		return fmt.Errorf("alarm-edge requires a non-empty alarm key and rule id")
	}
	// Only an explicit resolved token is a falling edge; empty (legacy) or "raised" is a raise — the
	// same default as the wire contract, so an unstamped edge can never be mis-read as a clear.
	raised := req.Edge != AlarmEdgeResolved
	if raised && !AlarmSeverity(severity).Valid() {
		return fmt.Errorf("alarm-edge: invalid raise severity %q", severity)
	}
	// Retry the read-modify-write IN PROCESS on a CAS conflict so a lost race does not consume a
	// delivery attempt: re-reading picks up the winner's version, and the fold is idempotent +
	// order-independent so it converges. A persistent conflict past this cap still surfaces the
	// conflict error, which is left unacked to the consumer's redelivery cap as the outer backstop — but under
	// the realistic "one message per rule edge" volume a single in-process retry almost always wins.
	const maxCASAttempts = 5
	for attempt := 0; attempt < maxCASAttempts; {
		more, err := api.applyContributorEdgeOnce(ctx, deviceId, *req, severity)
		if errors.Is(err, errAlarmContributorConflict) {
			attempt++
			continue
		}
		if err != nil || !more {
			return err
		}
	}
	return errAlarmContributorConflict
}

// applyContributorEdgeOnce commits at most one transition under the CAS on
// the row used to choose it. more means a predecessor committed.
func (api *Api) applyContributorEdgeOnce(ctx context.Context, deviceId uint, req contract.RaiseAlarmRequest, severity string) (bool, error) {
	alarmKey, metricKey, ruleID := req.AlarmKey, req.MetricKey, req.RuleID
	value, requiresPosition, source := req.Value, req.RequiresPosition, req.DisplaySource
	raised, occurredTime := req.Edge != AlarmEdgeResolved, req.OccurredTime.UTC()
	existing, err := api.alarmByOriginatorKey(ctx, string(entity.TypeDevice), deviceId, alarmKey)
	if err != nil {
		return false, err
	}

	cs := contributorSet{}
	if existing != nil {
		if cs, err = decodeContributors(existing.Contributors); err != nil {
			return false, err
		}
	}
	previous, exists := cs[ruleID]
	// Only a resolve can vouch for its own raise. Use the emitted instant,
	// including a zero-length episode, and ignore impossible chronology.
	rise, fall := req.RaisedTime.UTC(), req.PreviousClearedTime.UTC()
	canRaise := !raised && !rise.IsZero() && !rise.After(occurredTime)
	if !canRaise {
		rise = occurredTime
	}
	missedFall := !fall.IsZero() && fall.Before(rise) && previous.Active && !previous.DecisionTs.After(fall) &&
		!cs.otherDecidedAfter(ruleID, fall)
	missedRise := canRaise && AlarmSeverity(severity).Valid() && (!exists || previous.DecisionTs.Before(rise))
	if missedRise && !exists {
		// The edge names its device by token only. A raise older than this device may belong to a
		// deleted one that had the same token, so it is not implied. A device whose readings are
		// dated before it was created loses only the repair: a late raise is then dropped as stale.
		created, err := api.deviceCreatedAt(ctx, deviceId)
		if err != nil {
			return false, err
		}
		missedRise = !rise.Before(created)
	}
	more := false
	switch {
	case missedFall:
		raised, occurredTime, more = false, fall, true
	case missedRise:
		raised, occurredTime, more = true, rise, true
	}
	if more {
		value, source = nil, nil
	}
	if !cs.apply(ruleID, raised, severity, occurredTime) {
		return false, nil // stale or duplicate edge: nothing changed, nothing to persist (idempotent)
	}
	// Carry provenance in the same CAS as the contributor and value. A legacy
	// raise clears the corresponding reference, and resolves retain it.
	current := cs[ruleID]
	current.DisplayRaise, current.DisplayValue = previous.DisplayRaise, previous.DisplayValue
	cs[ruleID] = current
	if raised || value != nil {
		for id, contributor := range cs {
			if raised {
				contributor.DisplayRaise = nil
			}
			if value != nil {
				contributor.DisplayValue = nil
			}
			cs[id] = contributor
		}
		current = cs[ruleID]
		if raised {
			current.DisplayRaise = source
			if value != nil {
				current.DisplayValue = source
			}
		}
		cs[ruleID] = current
	}
	newSeverity, anyActive := cs.activeSeverity()
	// A CLEARED (all-tombstone) set, or an active set of only unknown-rank contributors (corrupt JSON),
	// has no derivable tier. Stamp INDETERMINATE rather than an empty string so the row always carries a
	// valid AlarmSeverity for the `severity: String!` API and severity filters/badges.
	if newSeverity == "" {
		newSeverity = string(AlarmSeverityIndeterminate)
	}
	encoded, err := cs.encode()
	if err != nil {
		return false, err
	}

	// A raised edge carries the triggering reading; a resolve carries none. A nil value leaves the
	// row's last value NULL rather than writing a fabricated 0 (mirrors the evaluator's contract).
	var lastValue sql.NullFloat64
	if value != nil {
		lastValue = sql.NullFloat64{Float64: *value, Valid: true}
	}

	if existing == nil {
		err = api.createAlarmFromContributors(ctx, deviceId, alarmKey, metricKey,
			newSeverity, anyActive, lastValue, encoded, occurredTime, requiresPosition)
	} else {
		err = api.updateAlarmFromContributors(ctx, existing, newSeverity, anyActive, lastValue, encoded, occurredTime, requiresPosition)
	}
	return more, err
}

// deviceCreatedAt is when the device row was created, or zero if it is gone (creating the alarm
// then fails on the same missing row).
func (api *Api) deviceCreatedAt(ctx context.Context, deviceId uint) (time.Time, error) {
	var d Device
	err := api.RDB.DB(ctx).Select("created_at").Where("id = ?", deviceId).Limit(1).Find(&d).Error
	return d.CreatedAt, err
}

// createAlarmFromContributors persists a brand-new alarm row for a device that had none. The common
// case is anyActive (the first raise) → an ACTIVE row + a RAISED event. The rare case is a resolve
// without a recoverable raise (e.g. a legacy producer): the derived state is CLEARED, and the row
// is still created — as a tombstone-bearing CLEARED row — so the later, event-time-OLDER raise is
// rejected as stale rather than wrongly (re)raising the alarm. No event is emitted for that case: the
// alarm never became visibly active.
func (api *Api) createAlarmFromContributors(ctx context.Context, deviceId uint,
	alarmKey, metricKey, severity string, anyActive bool, lastValue sql.NullFloat64,
	contributors []byte, occurredTime time.Time, requiresPosition *bool) error {
	// The scope stamp (ADR-081): the device's owners NOW, at the alarm's first raise. Read
	// before the row exists so a failed read leaves no unstamped alarm behind — the edge
	// stays unacked and the redelivery stamps it. An unstamped alarm would be invisible to
	// the customer who owns the device, which fails closed but is still wrong.
	var anchors rdb.Anchors
	if err := rdb.ReadSnapshotDB(ctx, api.RDB.DB(ctx), rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		var err error
		anchors, err = api.deviceScopeAnchorsOnTx(tx, deviceId)
		return err
	}); err != nil {
		return err
	}
	created := &Alarm{
		ScopeAnchors:   anchors,
		TokenReference: rdb.TokenReference{Token: uuid.New().String()},
		OriginatorType: string(entity.TypeDevice),
		OriginatorId:   deviceId,
		AlarmKey:       alarmKey,
		MetricKey:      metricKey,
		Severity:       severity,
		// PostgreSQL timestamps have microsecond precision. Both cycle rows use
		// this canonical key, while contributor ordering retains full event time.
		RaisedTime:         occurredTime.UTC().Truncate(time.Microsecond),
		LastValue:          lastValue,
		Contributors:       contributors,
		ContributorVersion: 1,
	}
	// A verdict on the edge is the alarm's verdict; no verdict leaves it NULL, classified below.
	if requiresPosition != nil {
		verdict := *requiresPosition
		created.PositionDerived = &verdict
		decidedAt := created.ContributorVersion
		created.PositionClassifiedVersion = &decidedAt
	}
	if anyActive {
		created.State = string(AlarmStateActive)
	} else {
		created.State = string(AlarmStateCleared)
		created.ClearedTime = sql.NullTime{Time: occurredTime, Valid: true}
	}
	// A concurrent create loses the per-(originator, alarmKey) partial unique index → a duplicate-key
	// error → the consumer leaves it unacked and the redelivery folds into the winner's row. So a create race
	// self-heals; it is the fold-into-an-existing-row race that needs the version CAS below.
	var match *SuppressionMatch
	if anyActive {
		match = api.cycleStartSuppression(ctx, deviceId, alarmKey, severity, occurredTime)
	}
	var prepared *AlarmStateChangeEvent
	if anyActive {
		prepared = api.prepareAlarmEvent(ctx, created, AlarmEventRaised)
	}
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// DeleteDevice locks this row before cascading alarms. Either it sees
		// our committed alarm, or we find no device and queue nothing.
		if err := lockDeviceRow(tx, deviceId); err != nil {
			return err
		}
		if err := tx.Create(created).Error; err != nil {
			return err
		}
		if err := insertCycleSuppression(tx, created, match); err != nil {
			return err
		}
		if anyActive {
			event := newAlarmStateChangeEvent(created, AlarmEventRaised, "", occurredTime)
			copyAlarmEventPreparation(event, prepared)
			if match != nil {
				event.RaisedDuringSuppressionToken = match.WindowToken
			}
			if err := queueAlarmEventOnTx(ctx, tx, created, event); err != nil {
				return err
			}
			if api.afterAlarmEventEnqueueForTest != nil {
				return api.afterAlarmEventEnqueueForTest(tx)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if requiresPosition == nil {
		api.classifyAlarm(ctx, created.ID)
	}
	if anyActive {
		api.relayAlarmEvents(ctx)
	}
	return nil
}

// errAlarmContributorConflict is returned when the CAS write loses to a concurrent modification (a
// racing fold on another replica, or an operator ack/clear) — a RETRYABLE signal: the consumer leaves
// it unacked and the redelivery re-reads the moved row and re-folds. The fold (contributorSet.apply) is
// idempotent and order-independent, so the retry re-derives the correct state by construction.
var errAlarmContributorConflict = errors.New("alarm-edge: concurrent contributor modification, retry")

// updateAlarmFromContributors folds the re-derived state into an existing row under an OPTIMISTIC CAS
// on (state, contributor_version): the contributor set is an ACCUMULATOR, not the evaluator's
// self-healing scalar columns, so a lost write is permanent state divergence (an edge is delivered
// once and DETECT never re-emits it). The predicate therefore guards BOTH the state (a concurrent
// operator ack/clear) AND the version this fold read (a concurrent fold on another HA replica that
// shares the raise-alarm durable consumer). A RowsAffected 0 is a CONFLICT → errAlarmContributorConflict
// → retry (left unacked), NOT a silent drop. It handles the four transitions to {ACTIVE, CLEARED}: reactivate
// (CLEARED→ACTIVE, resets ack), escalate/de-escalate or value-update (ACTIVE→ACTIVE), clear
// (ACTIVE→CLEARED), and a tombstone-only contributor update that leaves the row CLEARED.
func (api *Api) updateAlarmFromContributors(ctx context.Context, existing *Alarm,
	severity string, anyActive bool, lastValue sql.NullFloat64, contributors []byte, occurredTime time.Time, requiresPosition *bool) error {
	prevState := existing.State
	prevSeverity := existing.Severity
	prevVersion := existing.ContributorVersion

	updates := map[string]interface{}{
		"contributors":        contributors,
		"contributor_version": prevVersion + 1,
	}
	// Sticky: a geofence contributor marks the alarm in the same CAS write that folds its edge, and
	// no edge ever unmarks it (Alarm.PositionDerived). An edge with no verdict (an older producer)
	// may add a contributor that tests a fence, so an alarm not already marked becomes
	// unclassified in the same write, and is classified after it.
	//
	// A classification is stamped with the contributor version it was decided at
	// (Alarm.PositionClassifiedVersion). A false verdict on the edge keeps a false that was
	// current for the set this fold read current for the set it writes: the stamp moves with the
	// version only if it equalled the version read. A stamp that was already behind (a replica
	// older than the column folded in between) stays behind, and the database withholds the
	// alarm until the classifier decides it again (trigger alarm_position_stale).
	alreadyMarked := existing.PositionDerived != nil && *existing.PositionDerived
	reclassify := requiresPosition == nil && !alreadyMarked
	switch {
	case requiresPosition != nil && *requiresPosition:
		updates["position_derived"] = true
		updates["position_classified_version"] = prevVersion + 1
	case reclassify:
		updates["position_derived"] = nil
	case requiresPosition != nil && !alreadyMarked:
		updates["position_classified_version"] = gorm.Expr(
			"CASE WHEN position_classified_version = ? THEN ? ELSE position_classified_version END", prevVersion, prevVersion+1)
	}
	// A value rides only on an edge that HAS one (a raise carrying a reading). When the edge carries
	// none (every resolve, and a silence-driven raise), keep the row's existing last value rather than
	// NULLing it — a resolve of one contributor must not erase a co-contributor's real reading.
	setLastValue := func() {
		if lastValue.Valid {
			updates["last_value"] = lastValue
		}
	}
	applyLastValue := func() {
		if lastValue.Valid {
			existing.LastValue = lastValue
		}
	}

	// mutate reflects the POST-transition fields onto the in-memory row just before the event is built
	// (a map-based Updates does not write them back), but only on a write that won the CAS.
	var etype AlarmEventType
	var mutate func()
	switch {
	case anyActive && prevState == string(AlarmStateCleared):
		// Reactivation: a fresh alarm cycle. Reset the acknowledgment and clear the cleared-time,
		// and re-stamp the scope (ADR-081): a cycle carries the owners the device has when the
		// cycle begins, so a device sold while its alarm was cleared raises its next alarm for
		// the new owner, not the old one.
		anchors, err := api.deviceScopeAnchors(ctx, existing.OriginatorId)
		if err != nil {
			return err
		}
		updates["scope_anchors"] = anchors
		updates["state"] = string(AlarmStateActive)
		updates["severity"] = severity
		updates["raised_time"] = occurredTime.UTC().Truncate(time.Microsecond)
		updates["cleared_time"] = sql.NullTime{}
		updates["acknowledged"] = false
		updates["acknowledged_time"] = sql.NullTime{}
		updates["acknowledged_by"] = sql.NullString{}
		setLastValue()
		etype = AlarmEventRaised
		mutate = func() {
			existing.State, existing.Severity, existing.RaisedTime = string(AlarmStateActive), severity, updates["raised_time"].(time.Time)
			existing.ClearedTime, existing.Acknowledged = sql.NullTime{}, false
			existing.AcknowledgedTime, existing.AcknowledgedBy = sql.NullTime{}, sql.NullString{}
			existing.ScopeAnchors = anchors
			applyLastValue()
		}
	case anyActive:
		// Stayed ACTIVE: track the current max-tier severity and latest value. Emit only on a severity
		// move — a value-only update is not a state change a subscriber needs.
		updates["severity"] = severity
		setLastValue()
		if t, changed := severityTransition(prevSeverity, severity); changed {
			etype = t
			mutate = func() { existing.Severity = severity; applyLastValue() }
		}
	case prevState == string(AlarmStateActive):
		// The last active contributor resolved: clear the alarm.
		updates["state"] = string(AlarmStateCleared)
		updates["cleared_time"] = sql.NullTime{Time: occurredTime, Valid: true}
		setLastValue()
		etype = AlarmEventCleared
		mutate = func() {
			existing.State = string(AlarmStateCleared)
			existing.ClearedTime = sql.NullTime{Time: occurredTime, Valid: true}
			applyLastValue()
		}
	default:
		// CLEARED→CLEARED: only the contributor set changed (a tombstone update — e.g. an out-of-order
		// resolve for a rule that never re-raised). Persist it (it guards a future equal-ts raise) but
		// emit no event; the row's visible state is unchanged.
	}

	var match *SuppressionMatch
	cycle := *existing
	if etype == AlarmEventRaised {
		match = api.cycleStartSuppression(ctx, existing.OriginatorId, existing.AlarmKey, severity, occurredTime)
		cycle.RaisedTime = updates["raised_time"].(time.Time)
		cycle.ScopeAnchors = updates["scope_anchors"].(rdb.Anchors)
	}
	var prepared *AlarmStateChangeEvent
	if mutate != nil {
		snapshot := *existing
		snapshot.Severity = severity
		prepared = api.prepareAlarmEvent(ctx, &snapshot, etype)
	}
	if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(existing).
			Where("state = ? AND contributor_version = ?", prevState, prevVersion).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errAlarmContributorConflict
		}
		if err := insertCycleSuppression(tx, &cycle, match); err != nil {
			return err
		}
		switch {
		case requiresPosition != nil && *requiresPosition:
			marked := true
			existing.PositionDerived = &marked
		case reclassify:
			existing.PositionDerived = nil
		}
		if mutate != nil {
			mutate()
			prev := prevSeverity
			if etype != AlarmEventEscalated && etype != AlarmEventDeescalated {
				prev = ""
			}
			event := newAlarmStateChangeEvent(existing, etype, prev, occurredTime)
			copyAlarmEventPreparation(event, prepared)
			if etype == AlarmEventRaised && match != nil {
				event.RaisedDuringSuppressionToken = match.WindowToken
			}
			if err := queueAlarmEventOnTx(ctx, tx, existing, event); err != nil {
				return err
			}
			if api.afterAlarmEventEnqueueForTest != nil {
				return api.afterAlarmEventEnqueueForTest(tx)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if reclassify {
		api.classifyAlarm(ctx, existing.ID)
	}
	if mutate != nil {
		api.relayAlarmEvents(ctx)
	}
	return nil
}
