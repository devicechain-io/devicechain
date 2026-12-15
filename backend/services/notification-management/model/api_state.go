// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// NotificationStatesByAlarmToken loads the notification state for one or more
// raised alarms by their alarm tokens. Returns an empty slice when none exist
// (the dispatcher has not yet notified about the alarm).
func (api *Api) NotificationStatesByAlarmToken(ctx context.Context, alarmTokens []string) ([]*NotificationState, error) {
	return verifiedHistory(ctx, api, func(db *gorm.DB) ([]*NotificationState, error) {
		return api.notificationStatesByAlarmToken(db, alarmTokens)
	},
		func(_ *gorm.DB, result []*NotificationState) ([]string, error) {
			tokens := []string{}
			for _, row := range result {
				tokens = append(tokens, row.AlarmToken)
			}
			return tokens, nil
		})
}

func (api *Api) notificationStatesByAlarmToken(db *gorm.DB, alarmTokens []string) ([]*NotificationState, error) {
	found := make([]*NotificationState, 0)
	if err := rdb.FindByKeys(notificationHistoryRead(db, false), &found, "alarm_token", alarmTokens); err != nil {
		return nil, err
	}
	return found, nil
}

// NotificationStates searches per-alarm notification state by criteria. This is
// the operator-facing "who was paged, and has it been acknowledged/escalated"
// surface the escalation scheduler (N.D) and the console read.
func (api *Api) NotificationStates(ctx context.Context, criteria NotificationStateSearchCriteria) (*NotificationStateSearchResults, error) {
	filter := func(result *gorm.DB) *gorm.DB {
		result = notificationHistoryRead(result, false)
		if criteria.AlarmKey != nil {
			result = result.Where("alarm_key = ?", *criteria.AlarmKey)
		}
		if criteria.Severity != nil {
			result = result.Where("severity = ?", *criteria.Severity)
		}
		return result
	}
	return verifiedHistory(ctx, api, func(base *gorm.DB) (*NotificationStateSearchResults, error) {
		results := make([]NotificationState, 0)
		db, pag := api.RDB.ListOfDB(base, &NotificationState{}, filter, criteria.Pagination)
		if err := db.Find(&results).Error; err != nil {
			return nil, err
		}
		return &NotificationStateSearchResults{Results: results, Pagination: pag}, nil
	}, func(base *gorm.DB, result *NotificationStateSearchResults) ([]string, error) {
		var tokens []string
		err := filter(base.Model(&NotificationState{})).
			Distinct("alarm_token").Limit(maxHistoryVerificationTokens+1).Pluck("alarm_token", &tokens).Error
		// Also verify the loaded page so every returned row receives a verdict.
		for _, row := range result.Results {
			tokens = append(tokens, row.AlarmToken)
		}
		return tokens, err
	})
}

// RecordNotification upserts the per-alarm notification state after the dispatcher
// (N.C) delivers a RAISED/ESCALATED transition: it creates the row on first sight of
// a raised alarm and advances the notified timestamps + count (the throttle basis)
// and current severity. It is the write path of the escalation substrate (N.D reads
// FirstNotifiedAt/LastNotifiedAt/NotifyCount to decide re-notification).
//
// Concurrent dispatch workers can handle two transitions for one alarm at once, so
// the read-modify-write runs under a row lock (SELECT … FOR UPDATE) — like the
// device-state merge — so same-alarm updates serialize. If another writer creates
// the row first, merge into that row without repeating the delivery.
//
// raisedTime names the alarm CYCLE the notification belongs to (the event's RaisedTime;
// see NotificationState.CycleRaisedAt). A notification for a later cycle than the row's
// starts that cycle first — clearing the previous cycle's acknowledgement, clear and
// escalation tier — so a re-raised alarm is escalated like a new one. One for an earlier
// cycle is a stale redelivery and changes nothing.
func (api *Api) RecordNotification(ctx context.Context, alarmToken, alarmKey, severity string,
	raisedTime, at time.Time) error {
	_, err := api.RecordPaged(ctx, alarmToken, alarmKey, severity, raisedTime, at, nil)
	return err
}

// RecordPaged is RecordNotification that also merges the targets that delivered into the
// cycle's paged set, and returns the row as it stands afterwards. The caller needs the row
// because a CLEARED can be processed before the RAISED it follows is recorded (the dispatch
// pool is unordered): the clear stamped a tombstone, and only the page's own dispatch knows,
// once its targets are recorded, that an unannounced clear is now owed.
func (api *Api) RecordPaged(ctx context.Context, alarmToken, alarmKey, severity string,
	raisedTime, at time.Time, targets []PagedTarget) (*NotificationState, error) {
	return api.RecordPagedFrom(ctx, alarmToken, alarmKey, severity, raisedTime, at, targets, AlarmSource{}, time.Time{}, at)
}

// RecordPagedFrom is RecordPaged that also keeps the alarm's source (originator and device
// facts) on the row, so a notification rendered from the row alone can name the device. An
// empty field of src leaves the stored value alone. sourceAt is the event occurrence time;
// delivery and escalation stamps do not order source facts. notifiedAt is the notifier-clock
// time the page was sent, advanced independently and only forward within the cycle.
func (api *Api) RecordPagedFrom(ctx context.Context, alarmToken, alarmKey, severity string,
	raisedTime, at time.Time, targets []PagedTarget, src AlarmSource, sourceAt, notifiedAt time.Time) (*NotificationState, error) {
	return api.recordPaged(ctx, alarmToken, alarmKey, severity, raisedTime, at, targets, src, sourceAt, notifiedAt, false)
}

// RecordUnverifiedPage is RecordPagedFrom for a page whose severity nobody could order: a held
// page released with no state row to compare it with. An older pod may have consumed a severity
// change while it was held, and with no row its update left no trace. The row is recorded as
// unverified, so the scheduler asks the alarm's owner before it routes a reminder from it.
func (api *Api) RecordUnverifiedPage(ctx context.Context, alarmToken, alarmKey, severity string,
	raisedTime, at time.Time, targets []PagedTarget, src AlarmSource, sourceAt, notifiedAt time.Time) (*NotificationState, error) {
	return api.recordPaged(ctx, alarmToken, alarmKey, severity, raisedTime, at, targets, src, sourceAt, notifiedAt, true)
}

func (api *Api) recordPaged(ctx context.Context, alarmToken, alarmKey, severity string,
	raisedTime, at time.Time, targets []PagedTarget, src AlarmSource, sourceAt, notifiedAt time.Time,
	unverified bool) (*NotificationState, error) {
	raised := cycleKey(raisedTime)
	// The database keeps microseconds; an event time compared raw against what it stored would
	// let an older event inside the same microsecond pass as newer.
	if !sourceAt.IsZero() {
		sourceAt = sourceAt.UTC().Truncate(time.Microsecond)
	}
	severityAt := sourceAt
	if severityAt.IsZero() {
		severityAt = at.UTC().Truncate(time.Microsecond)
	}
	var out *NotificationState
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		found := &NotificationState{}
		result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("alarm_token = ?", alarmToken).First(found)
		if result.Error != nil {
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				created := &NotificationState{
					AlarmToken:         alarmToken,
					AlarmKey:           alarmKey,
					Severity:           severity,
					SeverityAt:         sql.NullTime{Time: severityAt, Valid: true},
					OrderedSeverity:    severity,
					SeverityCycle:      raised,
					SeverityUnverified: unverified,
					FirstNotifiedAt:    sql.NullTime{Time: at, Valid: true},
					LastNotifiedAt:     sql.NullTime{Time: at, Valid: true},
					EscalationBaseAt:   sql.NullTime{Time: notifiedAt, Valid: true},
					NotifyCount:        1,
					CycleRaisedAt:      raised,
				}
				created.applySource(src, false)
				if !src.IsZero() && !sourceAt.IsZero() {
					created.SourceAt = sql.NullTime{Time: sourceAt, Valid: true}
				}
				created.PagedTargets = mergePaged(nil, raised, targets)
				if created.PagedTargets != nil {
					created.PagedCycle = raised
				}
				// FOR UPDATE cannot lock an absent row. A clear can win this insert
				// after the page has gone out. Avoid aborting the transaction and
				// merge into the winner under the usual tenant and cycle guards.
				insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(created)
				if insert.Error != nil || insert.RowsAffected == 1 {
					out = created
					return insert.Error
				}
				result = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("alarm_token = ?", alarmToken).First(found)
			}
			if result.Error != nil {
				return result.Error
			}
		}
		out = found
		positionChanged := false
		if src.PositionObserved || src.PositionDerived != nil {
			positionChanged = found.applyPosition(src.PositionDerived)
		}
		if !enterCycle(found, raised) {
			// A notification about an EARLIER cycle (an unordered redelivery). The row
			// describes a newer cycle; only the alarm-wide position verdict belongs on it.
			if positionChanged {
				return tx.Model(found).Update("position_derived", found.PositionDerived).Error
			}
			return nil
		}
		// Before this page changes the row: what an older pod left on it is evidence only
		// until an ordered write makes the columns agree again.
		found.noteUnverified()
		if unverified {
			found.SeverityUnverified = true
		}
		fillOnly := found.SourceAt.Valid && !sourceAt.After(found.SourceAt.Time)
		found.applySource(src, fillOnly)
		if !fillOnly && !src.IsZero() && !sourceAt.IsZero() {
			found.SourceAt = sql.NullTime{Time: sourceAt, Valid: true}
		}
		found.PagedTargets = mergePaged(found.PagedTargets, found.CycleRaisedAt, targets)
		if len(targets) > 0 {
			found.PagedCycle = found.CycleRaisedAt
		}
		if !found.EscalationBaseAt.Valid || notifiedAt.After(found.EscalationBaseAt.Time) {
			found.EscalationBaseAt = sql.NullTime{Time: notifiedAt, Valid: true}
		}
		found.NotifyCount++
		if !found.FirstNotifiedAt.Valid {
			found.FirstNotifiedAt = sql.NullTime{Time: at, Valid: true}
		}
		// A delayed page still counts for throttle, but its event may predate
		// a severity change that did not send a page.
		if !found.LastNotifiedAt.Valid || at.After(found.LastNotifiedAt.Time) {
			found.LastNotifiedAt = sql.NullTime{Time: at, Valid: true}
		}
		found.mergeSeverity(severity, found.CycleRaisedAt, severityAt, sourceAt.IsZero() || !fillOnly)
		return tx.Save(found).Error
	})
	return out, err
}

// mergePaged unions targets into the stored set, by identity, keeping first-seen order. It
// returns the stored value unchanged when there is nothing to add.
func mergePaged(stored *datatypes.JSON, cycle sql.NullTime, add []PagedTarget) *datatypes.JSON {
	if len(add) == 0 {
		return stored
	}
	label := cycleLabel(cycle)
	var have []PagedTarget
	if stored != nil {
		var doc pagedDoc
		if json.Unmarshal(*stored, &doc) == nil && doc.Cycle == label {
			have = doc.Targets
		}
	}
	seen := make(map[string]bool, len(have))
	for _, t := range have {
		seen[t.Key()] = true
	}
	for _, t := range add {
		if !seen[t.Key()] {
			seen[t.Key()] = true
			have = append(have, t)
		}
	}
	raw, err := json.Marshal(pagedDoc{Cycle: label, Targets: have})
	if err != nil {
		return stored
	}
	j := datatypes.JSON(raw)
	return &j
}

// AddPagedTargets merges targets that delivered into the cycle's paged set without counting a
// notification (an escalation's claim already did). A stale cycle, or no row, changes nothing.
func (api *Api) AddPagedTargets(ctx context.Context, alarmToken string, cycle sql.NullTime,
	targets []PagedTarget) error {
	if len(targets) == 0 {
		return nil
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		found := &NotificationState{}
		result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("alarm_token = ?", alarmToken).First(found)
		if result.Error != nil {
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				return nil
			}
			return result.Error
		}
		if cycle.Valid && found.CycleRaisedAt.Valid && !found.CycleRaisedAt.Time.Equal(cycle.Time) {
			return nil
		}
		return tx.Model(found).Updates(map[string]any{
			"paged_targets": mergePaged(found.PagedTargets, found.CycleRaisedAt, targets),
			"paged_cycle":   found.CycleRaisedAt,
		}).Error
	})
}

// ClaimClearAnnouncement claims the right to announce THIS cycle's clear: a compare-and-set of
// clear_notified_at from NULL, only on a row that is already stamped cleared and is still on
// the cycle named. Exactly one caller across replicas and redeliveries wins, and only after the
// clear has been recorded (which is what stops escalation), so a clear announced is a clear
// that also ended the alarm's paging. raisedTime is the event's RaisedTime.
func (api *Api) ClaimClearAnnouncement(ctx context.Context, alarmToken string, cycle sql.NullTime, at time.Time) (bool, error) {
	q := api.RDB.DB(ctx).Model(&NotificationState{}).
		Where("alarm_token = ? AND cleared_at IS NOT NULL", alarmToken)
	set := map[string]any{"clear_notified_at": at}
	if cycle.Valid {
		// By CYCLE, never by comparing times: the stamp that wins names the cycle it won.
		q = q.Where("cycle_raised_at = ? AND (clear_notified_cycle IS NULL OR clear_notified_cycle <> ?)",
			cycle.Time, cycle.Time)
		set["clear_notified_cycle"] = cycle.Time
	} else {
		q = q.Where("cycle_raised_at IS NULL AND clear_notified_at IS NULL")
	}
	result := q.Updates(set)
	return result.RowsAffected == 1, result.Error
}

// PendingClearStates lists the caller tenant's alarms whose clear is stamped, whose cycle paged
// someone, and whose clear has not been claimed, cleared since `since`. It is what the scheduler
// walks to send a clear that overtook its page or failed to send when it first came due, so
// neither depends on a message being redelivered.
//
// Rows whose paged set belongs to another cycle are excluded in SQL (paged_cycle), and rows
// touched after untouchedSince are skipped: a failed send gives its claim back, which touches
// the row, so this is the backoff between attempts.
func (api *Api) PendingClearStates(ctx context.Context, since, untouchedSince time.Time, limit int) ([]*NotificationState, error) {
	found := make([]*NotificationState, 0)
	err := api.RDB.DB(ctx).
		Where("cleared_at IS NOT NULL AND cleared_at > ? AND paged_targets IS NOT NULL AND cycle_raised_at IS NOT NULL "+
			"AND paged_cycle = cycle_raised_at AND updated_at < ? "+
			"AND (clear_notified_cycle IS NULL OR clear_notified_cycle <> cycle_raised_at)", since.UTC(), untouchedSince.UTC()).
		// Least recently touched first: a clear whose send failed has its claim given back (which
		// touches the row), so it moves behind the ones not yet tried instead of starving them.
		Order("updated_at ASC").Limit(limit).Find(&found).Error
	return found, err
}

// UnclaimClearAnnouncement gives the claim back after a clear that reached no channel and may
// be retried, so a redelivery can try again. It only clears the stamp the caller set.
func (api *Api) UnclaimClearAnnouncement(ctx context.Context, alarmToken string, at time.Time) error {
	return api.RDB.DB(ctx).Model(&NotificationState{}).
		Where("alarm_token = ? AND clear_notified_at = ?", alarmToken, at).
		Updates(map[string]any{"clear_notified_at": nil, "clear_notified_cycle": nil}).Error
}

// MarkAcknowledged stamps AcknowledgedAt on the alarm's state row so the escalation
// scheduler (N.D) stops re-notifying. It is an upsert tombstone (see markTerminal):
// idempotent, and it creates a resolved row even when the alarm was never notified so a
// later out-of-order RAISED cannot resurrect it into an escalating open row. raisedTime
// names the alarm cycle acknowledged (see markTerminal).
func (api *Api) MarkAcknowledged(ctx context.Context, alarmToken, alarmKey, severity string,
	raisedTime, at time.Time, position ...*bool) error {
	return api.markTerminal(ctx, alarmToken, alarmKey, severity, "acknowledged_at", raisedTime, at, position...)
}

// MarkCleared stamps ClearedAt on the alarm's state row so escalation stops and the
// retention sweep can prune it after the grace window. Upsert tombstone, like
// MarkAcknowledged.
func (api *Api) MarkCleared(ctx context.Context, alarmToken, alarmKey, severity string,
	raisedTime, at time.Time, position ...*bool) error {
	return api.markTerminal(ctx, alarmToken, alarmKey, severity, "cleared_at", raisedTime, at, position...)
}

// markTerminal records a terminal (acknowledged or cleared) transition on the alarm's
// state row, stamping the named column. It is an upsert tombstone: if the row already
// exists the stamp is set only when still NULL (idempotent under at-least-once
// redelivery); if no row exists yet it CREATES a resolved tombstone row carrying the
// stamp.
//
// Creating the tombstone is what closes the unordered-delivery race the escalation
// scheduler depends on: the dispatch pool is unordered, so a CLEARED/ACKNOWLEDGED can
// be processed before the RAISED that would create the row. Were this a plain
// update-if-exists, the terminal event would be a no-op and a later-delivered RAISED
// would create a fresh OPEN row (both stamps NULL) that the scheduler would then
// escalate forever, even though the alarm is already resolved. With the tombstone the
// row exists resolved first; the later RAISED's RecordNotification finds it and only
// bumps NotifyCount, preserving the terminal stamp, so the scheduler's
// "cleared_at IS NULL AND acknowledged_at IS NULL" filter permanently excludes it.
//
// The read-modify-write runs under a row lock (SELECT … FOR UPDATE) so concurrent
// terminal transitions for one alarm serialize; a concurrent first insert loses the
// (tenant_id, alarm_token) unique-index race and errors out, which the caller returns
// as a safe redelivery (the transition is idempotent).
//
// 🔴 "SET ONLY WHEN NULL" IS PER CYCLE, NOT PER ROW. An alarm token outlives a clear:
// device-management re-raises the SAME token on a fresh cycle, so a row stamped by cycle
// one used to keep those stamps for every later cycle — OpenNotificationStates excluded
// it, and the second cycle of an alarm was never escalated. raisedTime (the event's
// RaisedTime) names the cycle the transition belongs to:
//
//   - a LATER cycle than the row's starts it (enterCycle resets the previous cycle's
//     stamps and tier) and then stamps — so a cycle-two acknowledgement that overtakes
//     cycle two's RAISED still leaves a resolved row for that RAISED to find;
//   - the SAME cycle stamps only when still NULL, exactly as before;
//   - an EARLIER cycle is a stale redelivery and changes nothing — so cycle one's
//     late acknowledgement cannot silence cycle two.
func (api *Api) markTerminal(ctx context.Context, alarmToken, alarmKey, severity, column string,
	raisedTime, at time.Time, position ...*bool) error {
	raised := cycleKey(raisedTime)
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		found := &NotificationState{}
		result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("alarm_token = ?", alarmToken).First(found)
		if result.Error != nil {
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				tombstone := &NotificationState{
					AlarmToken:    alarmToken,
					AlarmKey:      alarmKey,
					Severity:      severity,
					CycleRaisedAt: raised,
				}
				stamp(tombstone, column, at)
				if len(position) > 0 {
					tombstone.applyPosition(position[0])
				}
				return tx.Create(tombstone).Error
			}
			return result.Error
		}
		positionChanged := false
		if len(position) > 0 {
			positionChanged = found.applyPosition(position[0])
		}
		before := found.CycleRaisedAt
		if !enterCycle(found, raised) {
			// An EARLIER cycle cannot touch lifecycle stamps, but its alarm-wide
			// position verdict still applies.
			if positionChanged {
				return tx.Model(found).Update("position_derived", found.PositionDerived).Error
			}
			return nil
		}
		// Stamp only when still NULL (within this cycle) so a redelivered terminal event
		// does not move the first-seen resolution time.
		if terminalStampIsNull(found, column) {
			stamp(found, column, at)
			return tx.Save(found).Error
		}
		if !before.Valid && found.CycleRaisedAt.Valid {
			// Nothing to stamp, but the row adopted a cycle it had none recorded for
			// (see enterCycle); keep that, so the next event can be ordered.
			return tx.Save(found).Error
		}
		if positionChanged {
			return tx.Model(found).Update("position_derived", found.PositionDerived).Error
		}
		return nil
	})
}

// OnLaterCycleThan reports whether the row describes a LATER alarm cycle than the one
// raised at `raised` (an event's RaisedTime). An alarm only re-raises from cleared, so an
// event of an earlier cycle is about an alarm that has since been cleared. A row with no
// cycle recorded, or an event naming none, cannot be ordered and reports false.
func (s *NotificationState) OnLaterCycleThan(raised time.Time) bool {
	k := cycleKey(raised)
	return s != nil && s.CycleRaisedAt.Valid && k.Valid && k.Time.Before(s.CycleRaisedAt.Time)
}

// cycleKey normalizes an event's RaisedTime into the value stored as CycleRaisedAt.
//
// 🔴 THE TRUNCATION IS LOAD-BEARING. PostgreSQL keeps microseconds, and the events of ONE
// cycle do not agree below that: device-management builds a RAISED from its in-memory row
// (the detection's nanosecond time) but an ACKNOWLEDGED or CLEARED from the row as read
// back from its database (microseconds). Compared raw, every later event of a cycle would
// look like a NEWER cycle than its own RAISED and reset it. A zero time names no cycle.
func cycleKey(raised time.Time) sql.NullTime {
	if raised.IsZero() {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: raised.UTC().Truncate(time.Microsecond), Valid: true}
}

// enterCycle reconciles a state row with the cycle an event belongs to, and reports
// whether the event should be applied to it. A later cycle resets the row's per-cycle
// fields (see NotificationState.CycleRaisedAt) and is applied; the same cycle is applied
// as-is; an earlier cycle is stale and is not.
//
// An event that names no cycle cannot be ordered, so it is applied with the old per-row
// semantics.
//
// 🔴 A ROW WITH NO CYCLE RECORDED (written before cycles were tracked) is ordered by its
// CLEAR. Such a row kept its FIRST cycle's stamps for ever, so on an upgraded instance
// every alarm that has cleared at least once carries a NULL-cycle row stamped cleared.
// A cycle raised AFTER that clear is a later cycle — an alarm only re-raises from cleared
// — and resets the row like any other new cycle; adopting it onto the old stamps would
// leave that cycle unescalated, which is the defect the cycle key exists to fix. Anything
// else (a cycle raised before the clear, a row never cleared) is adopted WITHOUT a reset:
// it is the row's own cycle redelivered, or a cycle nothing can place, and resetting
// there could let a stale RAISED reopen an acknowledged alarm. The clear is the stamp to
// order by because it and the raise are both detection event times; an acknowledgement is
// stamped when an operator acts, which is a different clock.
func enterCycle(s *NotificationState, raised sql.NullTime) bool {
	if !raised.Valid {
		return true
	}
	if !s.CycleRaisedAt.Valid {
		if s.ClearedAt.Valid && s.ClearedAt.Time.Before(raised.Time) {
			startCycle(s, raised)
		} else {
			s.CycleRaisedAt = raised
		}
		return true
	}
	current := s.CycleRaisedAt.Time
	switch {
	case raised.Time.Before(current):
		return false
	case raised.Time.After(current):
		startCycle(s, raised)
	}
	return true
}

// startCycle resets a state row's per-cycle fields for the cycle raised at `raised`.
// LastNotifiedAt is kept: it is the throttle basis, not per-cycle progress.
func startCycle(s *NotificationState, raised sql.NullTime) {
	s.AcknowledgedAt = sql.NullTime{}
	s.ClearedAt = sql.NullTime{}
	s.EscalationLevel = 0
	s.LastEscalatedAt = sql.NullTime{}
	s.EscalationBaseAt = sql.NullTime{}
	// A de-escalation can arrive before the first page of this cycle.
	if s.SeverityCycle.Valid && s.SeverityCycle.Time.Equal(raised.Time) {
		s.Severity = s.OrderedSeverity
	} else if !s.SeverityCycle.Valid || s.SeverityCycle.Time.Before(raised.Time) {
		s.SeverityAt = sql.NullTime{}
		s.SeverityCycle = sql.NullTime{}
		s.OrderedSeverity = ""
	}
	// What was unverified or checked described the previous cycle's routing.
	s.SeverityUnverified = false
	s.SeverityCheckedAt = sql.NullTime{}
	s.FirstNotifiedAt = sql.NullTime{}
	s.NotifyCount = 0
	s.ClearNotifiedAt = sql.NullTime{}
	s.PagedTargets = nil
	s.PagedCycle = sql.NullTime{}
	s.CycleRaisedAt = raised
}

// stamp sets the named terminal timestamp column on a state row.
func stamp(s *NotificationState, column string, at time.Time) {
	v := sql.NullTime{Time: at, Valid: true}
	if column == "cleared_at" {
		s.ClearedAt = v
	} else {
		s.AcknowledgedAt = v
	}
}

// terminalStampIsNull reports whether the named terminal timestamp column is unset.
func terminalStampIsNull(s *NotificationState, column string) bool {
	if column == "cleared_at" {
		return !s.ClearedAt.Valid
	}
	return !s.AcknowledgedAt.Valid
}

// mergeSeverity keeps the ordered event separate from the legacy, writable
// severity column. When the two disagree, a legacy pod wrote severity alone
// and its write may be a genuine newer de-escalation, so no replay may undo
// it: the disagreement is kept as SeverityUnverified (see noteUnverified, which
// callers run first) until the scheduler reconciles it against the alarm owner.
//
// An event that occurred no later than the owner's last answer for this cycle cannot be
// ordered against it: the owner may have read it already, or the event may have happened
// while the answer was in flight. It is applied, and the row is marked unverified so the
// owner is asked again, rather than being dropped as older than a clock nobody's event set.
func (s *NotificationState) mergeSeverity(severity string, cycle sql.NullTime, at time.Time, newerSource bool) bool {
	if s.SeverityCycle.Valid && (!cycle.Valid || cycle.Time.Before(s.SeverityCycle.Time)) {
		return false
	}
	if s.SeverityAt.Valid && !at.After(s.SeverityAt.Time) {
		return false
	}
	if !newerSource {
		return false
	}
	sameCycle := sameNullTime(s.SeverityCycle, cycle)
	if s.SeverityCheckedAt.Valid && sameCycle && !at.After(s.SeverityCheckedAt.Time) && !s.pendingFor(cycle) {
		s.SeverityUnverified = true
	}
	if !sameCycle {
		// The owner's answer was about another cycle.
		s.SeverityCheckedAt = sql.NullTime{}
	}
	s.SeverityCycle = cycle
	s.SeverityAt = sql.NullTime{Time: at, Valid: true}
	s.OrderedSeverity = severity
	// Leave the previous cycle's lifecycle and throttle stamps intact
	// until the first page or terminal transition enters the new cycle.
	if !s.pendingSeverity() {
		s.Severity = severity
	}
	return true
}

func (s *NotificationState) pendingSeverity() bool {
	return s.SeverityCycle.Valid && s.CycleRaisedAt.Valid && s.SeverityCycle.Time.After(s.CycleRaisedAt.Time)
}

// pendingFor reports whether cycle is later than the cycle the row routes.
func (s *NotificationState) pendingFor(cycle sql.NullTime) bool {
	return cycle.Valid && s.CycleRaisedAt.Valid && cycle.Time.After(s.CycleRaisedAt.Time)
}

func sameNullTime(a, b sql.NullTime) bool {
	return a.Valid == b.Valid && (!a.Valid || a.Time.Equal(b.Time))
}

// TouchSeverity can precede the page that normally creates the row. Serialize
// with RecordPagedFrom and terminal stamps. As for a concurrent first terminal
// insert, a unique conflict returns an error for idempotent redelivery.
func (api *Api) TouchSeverity(ctx context.Context, alarmToken, alarmKey, severity string, raisedTime, occurredTime time.Time) error {
	raised := cycleKey(raisedTime)
	at := occurredTime.UTC().Truncate(time.Microsecond)
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		s := &NotificationState{}
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("alarm_token = ?", alarmToken).First(s).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			s.AlarmToken, s.AlarmKey, s.CycleRaisedAt = alarmToken, alarmKey, raised
			s.mergeSeverity(severity, raised, at, true)
			return tx.Create(s).Error
		}
		if err != nil || s.OnLaterCycleThan(raisedTime) {
			return err
		}
		if !raised.Valid {
			raised = s.CycleRaisedAt
		}
		noted := s.noteUnverified()
		if !s.mergeSeverity(severity, raised, at, !s.SourceAt.Valid || at.After(s.SourceAt.Time)) && !noted {
			return nil
		}
		return tx.Save(s).Error
	})
}

// NeedsSeverityCheck reports a row whose routed severity no ordered write or owner
// lookup vouches for: it is marked unverified, or it carries the trace an older pod's
// unordered write leaves (see severityEvidence). A severity pending for a later cycle
// is not routed yet and is not checked.
func (s *NotificationState) NeedsSeverityCheck() bool {
	if s.pendingSeverity() {
		return false
	}
	return s.SeverityUnverified || s.severityEvidence()
}

// severityEvidence reads the trace an older pod's write leaves on the row as it stands:
//   - no clock and no owner check at all: the row was created, or last cycled, by a pod
//     that predates ordering (including every row from before the upgrade);
//   - the routed severity differs from the ordered one: it was overwritten alone;
//   - the ordered severity belongs to another cycle: an older pod started this one.
func (s *NotificationState) severityEvidence() bool {
	if !s.SeverityAt.Valid && !s.SeverityCheckedAt.Valid {
		return true
	}
	return s.OrderedSeverity == "" || s.OrderedSeverity != s.Severity ||
		s.SeverityCycle.Valid && !s.SameCycleAs(s.SeverityCycle.Time)
}

// noteUnverified makes the evidence of an unordered write durable before an ordered write
// can erase it, and reports whether it changed the row. A row with no page in its current
// cycle has routed nothing (a tombstone, or a cycle a new pod just entered), so its missing
// clock is not evidence.
func (s *NotificationState) noteUnverified() bool {
	if s.SeverityUnverified || s.pendingSeverity() || !s.FirstNotifiedAt.Valid || !s.severityEvidence() {
		return false
	}
	s.SeverityUnverified = true
	return true
}

// ReconcileSeverity repairs an unverified snapshot with the owner's answer, only if the
// row has not changed since it was read. observedAt is when the answer arrived. It is kept
// as SeverityCheckedAt, NOT as the event clock: the owner says nothing about when its
// severity changed, so a later event that occurred before observedAt is neither accepted
// as newer nor dropped as older but sends the row back for another check (mergeSeverity).
func (api *Api) ReconcileSeverity(ctx context.Context, expected *NotificationState, severity string, observedAt time.Time) error {
	if !expected.NeedsSeverityCheck() || expected.pendingSeverity() || !SeverityAtOrAbove(severity, "INDETERMINATE") {
		return errors.New("cannot reconcile alarm severity")
	}
	// updated_at catches any write since the read; the verification columns are pinned as
	// well, so a write that leaves updated_at unchanged at the clock's resolution still
	// refuses a stale answer.
	q := api.escalationSnapshot(ctx, expected).Where("updated_at = ?", expected.UpdatedAt).
		Where("severity_unverified = ?", expected.SeverityUnverified)
	if expected.OrderedSeverity == "" {
		// NULL on a row no ordered writer has touched since the column was added.
		q = q.Where("(ordered_severity IS NULL OR ordered_severity = '')")
	} else {
		q = q.Where("ordered_severity = ?", expected.OrderedSeverity)
	}
	if expected.SeverityCheckedAt.Valid {
		q = q.Where("severity_checked_at = ?", expected.SeverityCheckedAt.Time)
	} else {
		q = q.Where("severity_checked_at IS NULL")
	}
	return q.Updates(map[string]any{
		"severity":            severity,
		"ordered_severity":    severity,
		"severity_cycle":      expected.CycleRaisedAt,
		"severity_checked_at": observedAt.UTC().Truncate(time.Microsecond),
		"severity_unverified": false,
	}).Error
}

// OpenNotificationStates loads the caller tenant's escalation candidates: rows for
// alarms that have been notified at least once (LastNotifiedAt set) and are still
// neither acknowledged nor cleared. The escalation scheduler (N.D) weighs each against
// the tenant's escalation-enabled policies to decide re-notification. The set is the
// tenant's currently-open unresolved alarms — small operator-actionable data, not
// device-scale — so it is loaded unpaginated. The per-policy escalation cap
// (EscalationLevel) is evaluated in the scheduler, not filtered here.
func (api *Api) OpenNotificationStates(ctx context.Context) ([]*NotificationState, error) {
	found := make([]*NotificationState, 0)
	result := api.RDB.DB(ctx).
		Where("cleared_at IS NULL AND acknowledged_at IS NULL AND last_notified_at IS NOT NULL").
		Where("(severity_cycle IS NULL OR cycle_raised_at IS NULL OR severity_cycle <= cycle_raised_at)").
		Order("last_notified_at ASC").Order("id ASC").
		Find(&found)
	return found, result.Error
}

// ClaimEscalation atomically claims the next escalation tier for an open alarm BEFORE
// the scheduler (N.D) delivers it, returning whether the claim was won. It is a
// compare-and-swap: a single predicated UPDATE advances EscalationLevel (and re-arms the
// notified stamps/count — an escalation IS a notification) only if the row is still at
// expectedLevel and still neither acknowledged nor cleared.
//
// Claiming before delivering is what makes the timer loop safe to run in EVERY replica
// and across a rolling update's overlapping old+new pods (unlike the durable consumer,
// the scheduler has no JetStream one-of-N delivery to lean on). Two pods that both plan
// the same tier race on this UPDATE; PostgreSQL row-locks it, so exactly one sees
// escalation_level == expectedLevel and wins (RowsAffected == 1) — the loser matches no
// row (RowsAffected == 0) and must not deliver. The tradeoff versus recording after the
// send is a rare MISSED escalation if a pod dies between winning the claim and sending —
// preferred over paging every operator twice on every deploy. A CAS loss also covers the
// alarm resolving between the scheduler's read and the claim.
//
// The claim is also pinned to the CYCLE the scheduler read (the row's
// CycleRaisedAt). A new cycle resets the tier to 0, so between the read and the claim the
// alarm could clear and re-raise and land back on the very level the scheduler expects;
// without the cycle in the predicate that claim would win and escalate the new cycle on
// the old cycle's clock, moments after its first page.
//
// An unverified row can be claimed: the scheduler reconciles it first when the owner
// answers, and pages at the stored severity when it cannot (an unavailable owner must not
// silence reminders). The row stays unverified until the owner answers.
func (api *Api) ClaimEscalation(ctx context.Context, expected *NotificationState, at time.Time) (bool, error) {
	if expected.pendingSeverity() {
		return false, nil
	}
	result := api.escalationSnapshot(ctx, expected).Updates(map[string]any{
		"escalation_level":   gorm.Expr("escalation_level + 1"),
		"last_escalated_at":  at,
		"escalation_base_at": at,
		"last_notified_at":   at,
		"notify_count":       gorm.Expr("notify_count + 1"),
	})
	return result.RowsAffected == 1, result.Error
}

func (api *Api) escalationSnapshot(ctx context.Context, expected *NotificationState) *gorm.DB {
	q := api.RDB.DB(ctx).Model(&NotificationState{}).
		Where("alarm_token = ? AND escalation_level = ? AND acknowledged_at IS NULL AND cleared_at IS NULL",
			expected.AlarmToken, expected.EscalationLevel).
		Where("severity = ?", expected.Severity)
	// Replan if a writer changed the route, even if severity has since
	// returned to its old value. Legacy rows have no severity clock.
	if expected.SeverityAt.Valid {
		q = q.Where("severity_at = ?", expected.SeverityAt.Time)
	} else {
		q = q.Where("severity_at IS NULL")
	}
	// A page recorded between the read and the claim restarts the escalation window, even
	// when it left the tier and severity alone (a held page of an older event).
	for _, c := range []struct {
		column string
		value  sql.NullTime
	}{
		{"cycle_raised_at", expected.CycleRaisedAt},
		{"escalation_base_at", expected.EscalationBaseAt},
		{"last_escalated_at", expected.LastEscalatedAt},
		{"last_notified_at", expected.LastNotifiedAt},
	} {
		if c.value.Valid {
			q = q.Where(c.column+" = ?", c.value.Time)
		} else {
			q = q.Where(c.column + " IS NULL")
		}
	}
	return q
}

// DistinctStateTenants lists the tenants that currently have any notification-state
// rows. It runs under a system context (the retention sweep's cross-tenant maintenance
// loop) so it is not tenant-scoped; the per-tenant prune that follows IS scoped.
func (api *Api) DistinctStateTenants(ctx context.Context) ([]string, error) {
	var tenants []string
	err := api.RDB.DB(ctx).Model(&NotificationState{}).
		Distinct().Order("tenant_id").Pluck("tenant_id", &tenants).Error
	return tenants, err
}

// PruneResolvedStates hard-deletes the caller tenant's RESOLVED state rows — acknowledged,
// cleared, or both — whose terminal stamps are all older than before. It bounds the table
// so per-alarm state never grows into an alarm index in the wrong service (ADR-041
// history-home concern). It runs under a tenant context, so the rdb tenant-scope predicate
// keeps the delete to that tenant; Unscoped bypasses only the soft-delete filter so the
// rows are truly removed.
//
// 🔴 IT USED TO FILTER ON cleared_at ALONE, AND THAT LEFT AN IMMORTAL CLASS. markTerminal
// writes a tombstone row for EVERY acknowledged or cleared alarm, in every tenant,
// including a tenant with no notification policies at all — because the tombstone is what
// closes the unordered-delivery race, not a record of a page (see markTerminal). So an
// alarm that a human acknowledged and that then stopped on its own, with no CLEARED ever
// arriving, left a row with acknowledged_at set and cleared_at null: settled forever,
// invisible to escalation (OpenNotificationStates excludes it), and matched by no prune
// predicate. One row per acknowledged-and-never-cleared alarm, kept for the life of the
// instance, is exactly the unbounded alarm index the sweep exists to prevent.
//
// 🔑 THE FIX IS TO WIDEN THE PRUNE, NOT TO STOP WRITING THE ROWS — and that was the real
// decision here, because "only write a tombstone for a tenant that has a policy" looks
// cheaper. It is wrong twice over. The tombstone's job is the RACE, not the page: a
// tenant that adds its first policy between an alarm's CLEARED and its late-arriving
// RAISED would, without the row, open a fresh state row for an alarm that is already
// resolved and escalate it forever. And deciding whether to write would mean a policy
// query on every lifecycle event, which is new latency and a new failure mode on the
// cheapest path this service has. A resolved row is bounded data with a retention window;
// a missing one is a correctness hole.
//
// The predicate is "terminal, and every stamp it does carry is older than the cutoff", so
// a row acknowledged long ago but cleared a minute ago still survives its full grace
// window.
//
// 🔴 WHAT PRUNING COSTS, SAID PLAINLY, BECAUSE THE ROW HAS A MACHINE READER. An earlier
// draft of this comment claimed a resolved row's only remaining reader is a human. It is
// not: RecordNotification reads the row on every RAISED/ESCALATED for that token and
// PRESERVES the terminal stamp, which is the whole mechanism keeping the scheduler
// suppressed after an acknowledgement (OpenNotificationStates excludes any row with either
// stamp set). Deleting the row is what re-arms it.
//
// And the reader is not hypothetical, because an alarm token OUTLIVES a clear.
// device-management reactivates the SAME alarm row on a fresh cycle — same token, state
// back to ACTIVE, Acknowledged reset — so the tombstone for token T is read by every later
// transition of T. (A transition of a NEWER cycle resets the stamps rather than honouring
// them, see enterCycle; within one cycle they hold.) The concrete case: an operator acknowledges a known-bad sensor whose alarm
// stays ACTIVE. Past the retention window the sweep removes the acked-only row; a later
// transition for that token then finds no state, opens a fresh row, and re-pages up to the
// escalation cap while device-management still shows the alarm acknowledged.
//
// That window is accepted rather than closed, and the trade is deliberate: before the
// widening the row was IMMORTAL, so the re-page could not happen — and neither could the
// table ever stop growing. An unbounded table is the worse of the two. What follows from
// it is a CONTRACT, not a footnote: an acknowledgement suppresses escalation for the
// RETENTION WINDOW, not forever. StateRetentionSeconds is therefore the knob that decides
// how long an ack is honoured, which is why lowering it is not purely a storage decision.
//
// 🔑 DO NOT RE-DERIVE SAFETY FROM THE STREAM'S RETENTION. The same earlier draft argued the
// 7d window "outlives the alarm stream's own retention, so no redelivery can arrive to find
// the tombstone gone". Those two numbers are EQUAL, not ordered, and only one of them is a
// knob: messaging's stream max age is an unexported 7d constant, while StateRetentionSeconds
// is operator-configurable and nothing pins the relation. Set it to a day and the sentence
// is false with no test noticing.
func (api *Api) PruneResolvedStates(ctx context.Context, before time.Time) (int64, error) {
	result := api.RDB.DB(ctx).Unscoped().
		Where("(cleared_at IS NOT NULL OR acknowledged_at IS NOT NULL)").
		Where("(cleared_at IS NULL OR cleared_at < ?)", before).
		Where("(acknowledged_at IS NULL OR acknowledged_at < ?)", before).
		// A newer cycle's de-escalation recorded before its first page lives on this
		// row; deleting it would lose the severity. A pending one that never gets a
		// page is still pruned once it is itself older than the cutoff.
		Where("NOT (severity_cycle IS NOT NULL AND cycle_raised_at IS NOT NULL AND severity_cycle > cycle_raised_at "+
			"AND (severity_at IS NULL OR severity_at >= ?))", before).
		Delete(&NotificationState{})
	return result.RowsAffected, result.Error
}
