// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DeferNotifications records notifications that quiet hours held, one row per (alarm,
// policy). An existing row for the same alarm and policy is REPLACED by the newer event —
// newer by occurred time, so an out-of-order redelivery of an older event cannot overwrite
// a later one — and its release time moves to the new one either way, since that is the
// end of the stretch the policy is quiet for NOW.
//
// It is idempotent, which is what lets the dispatcher write it BEFORE delivering anything
// else for the alarm: a failure here returns an error with nothing sent, and the
// redelivery writes the same rows again.
func (api *Api) DeferNotifications(ctx context.Context, deferrals []*NotificationDeferral) error {
	if len(deferrals) == 0 {
		return nil
	}
	for _, d := range deferrals {
		d.HoldUntil = sql.NullTime{Time: d.ReleaseAt, Valid: true}
	}
	db := api.RDB.DB(ctx)
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "alarm_token"}, {Name: "policy_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			// The audit follows the held event: a newer event replaces it (with NULL when the
			// newer event was held by quiet hours alone), an older redelivery leaves it alone.
			"held_by_window": newerOf("held_by_window"),
			// A lease belongs to one event. Only a later event replaces it.
			"lease_until": clause.Expr{SQL: "CASE WHEN excluded.occurred_time > notification_deferrals.occurred_time " +
				"THEN NULL ELSE notification_deferrals.lease_until END"},
			"release_at": clause.Column{Table: "excluded", Name: "release_at"},
			"hold_until": clause.Column{Table: "excluded", Name: "hold_until"},
			"updated_at": deferralVersionFloor(db, "notification_deferrals.updated_at", clause.Column{Table: "excluded", Name: "updated_at"}),
			"attempts":   clause.Column{Table: "excluded", Name: "attempts"},
			// The event columns move together, and only forward in event time.
			"alarm_key":     newerOf("alarm_key"),
			"severity":      newerOf("severity"),
			"event":         newerOf("event"),
			"occurred_time": newerOf("occurred_time"),
		}),
	}).Create(&deferrals).Error
}

// newerOf is the upsert value of a held event's column: the incoming one when the incoming
// event is at least as recent as the stored one, otherwise the stored one.
func newerOf(column string) clause.Expr {
	return clause.Expr{SQL: "CASE WHEN excluded.occurred_time >= notification_deferrals.occurred_time " +
		"THEN excluded." + column + " ELSE notification_deferrals." + column + " END"}
}

// DueNotificationDeferrals loads the caller tenant's deferrals whose quiet stretch has
// ended at `now`, earliest first, at most limit of them. The scheduler releases them.
func (api *Api) DueNotificationDeferrals(ctx context.Context, now time.Time, limit int) ([]*NotificationDeferral, error) {
	found := make([]*NotificationDeferral, 0)
	db := api.RDB.DB(ctx)
	// An older policy editor can bring release_at forward during a send.
	// Sample the clock in the statement so the release_at index can use the bound.
	clock := gorm.Expr("(SELECT ?)", rdb.WallNowExpr(db, func() time.Time { return now }))
	err := dueDeferrals(db, clock).
		Order("release_at ASC, id ASC").Limit(limit).Find(&found).Error
	return found, err
}

func dueDeferrals(db *gorm.DB, now any) *gorm.DB {
	return db.Where("release_at <= ? AND (lease_until IS NULL OR lease_until <= ?)", now, now)
}

func unchangedDeferral(db *gorm.DB, d *NotificationDeferral) *gorm.DB {
	return db.Where("updated_at = ? AND occurred_time = ? AND release_at = ?", d.UpdatedAt, d.OccurredTime, d.ReleaseAt).
		Where(clause.Eq{Column: "lease_until", Value: d.LeaseUntil})
}

// ClaimNotificationDeferral takes a due deferral by deleting the snapshot the
// worker read. This is the drop path. A worker that sends must lease instead.
func (api *Api) ClaimNotificationDeferral(ctx context.Context, d *NotificationDeferral) (bool, error) {
	result := unchangedDeferral(api.RDB.DB(ctx), d).
		Delete(&NotificationDeferral{ID: d.ID})
	return result.RowsAffected == 1, result.Error
}

// LeaseNotificationDeferral takes a deferral for release WITHOUT deleting it.
// On success d carries the exact deadline stored by the DB.
//
// 🔴 WHY A LEASE AND NOT A DELETE. A held notification is the ONLY page about its alarm:
// nothing went out when it was raised. Deleting it before sending (the escalation claim's
// shape) means a pod that dies between the claim and the send — a rolling deploy at the
// end of the night is exactly when the morning backlog releases — loses that page with no
// trace at all, and so does a failed write-back after a failed send. With a lease the row
// survives until the send is known: a release that never finishes comes due again when
// the lease runs out and is sent then. The cost is the other direction, a page sent twice
// if the pod dies between the send and the finish, and for an alerting service a
// duplicate page is the failure to prefer.
func (api *Api) LeaseNotificationDeferral(ctx context.Context, d *NotificationDeferral,
	duration time.Duration, clock func() time.Time) (bool, error) {
	db := api.RDB.DB(ctx)
	leased := NotificationDeferral{ID: d.ID}
	claim := unchangedDeferral(db.Model(&leased), d)
	now := rdb.WallNowExpr(db, clock)
	var result *gorm.DB
	if db.Dialector.Name() == "postgres" {
		// Lock the candidate before sampling the clock in the UPDATE. Returning
		// reads the token in that same statement, including PostgreSQL's precision.
		locked := unchangedDeferral(db.Model(&NotificationDeferral{}), d).
			Where(clause.Eq{Column: "id", Value: d.ID}).
			Select("id", "release_at", "lease_until").Limit(1).Clauses(clause.Locking{Strength: "UPDATE"})
		candidate := gorm.Expr("(SELECT id FROM (?) AS locked WHERE release_at <= ? AND (lease_until IS NULL OR lease_until <= ?))",
			locked, now, now)
		claim = claim.Where(clause.Eq{Column: clause.PrimaryColumn, Value: candidate})
		deadline := gorm.Expr(`(SELECT deadline, deadline FROM (
			SELECT GREATEST(? + ? * INTERVAL '1 microsecond',
			                updated_at + INTERVAL '1 microsecond',
			                lease_until + INTERVAL '1 microsecond') AS deadline OFFSET 0
		) AS stamp)`, now, max(1, duration.Microseconds()))
		result = claim.Clauses(clause.Returning{Columns: []clause.Column{{Name: "lease_until"}}},
			clause.Set{
				{Column: clause.Column{Name: "(release_at, lease_until)", Raw: true}, Value: deadline},
				{Column: clause.Column{Name: "updated_at"}, Value: deferralVersionFloor(db, "updated_at", now)},
			}).Updates(map[string]any{})
	} else {
		at := now.(time.Time)
		until := at.Add(max(time.Microsecond, duration))
		result = claim.Where("lease_until IS NULL OR lease_until <= ?", at).Updates(map[string]any{"release_at": until, "lease_until": until,
			"updated_at": deferralVersionFloor(db, "updated_at", at)})
		leased.LeaseUntil = sql.NullTime{Time: until, Valid: true}
	}
	if result.Error != nil || result.RowsAffected != 1 {
		return false, result.Error
	}
	d.LeaseUntil = leased.LeaseUntil
	return true, nil
}

// deferralVersionFloor preserves the last cleared lease's deadline in updated_at.
// Even after clearing a lease and stepping the clock back, a new deadline cannot
// repeat the token of an earlier lease on this event.
func deferralVersionFloor(db *gorm.DB, column string, value any) clause.Expr {
	if db.Dialector.Name() == "postgres" {
		return gorm.Expr("GREATEST("+column+", ?)", value)
	}
	return gorm.Expr("MAX("+column+", ?)", value)
}

func ownedDeferral(db *gorm.DB, d *NotificationDeferral) *gorm.DB {
	return db.Where("occurred_time = ? AND lease_until = ?", d.OccurredTime, d.LeaseUntil)
}

// FinishNotificationDeferral removes the held event only while this worker owns
// its lease. A later lease or a replacement event makes settlement a no-op.
func (api *Api) FinishNotificationDeferral(ctx context.Context, d *NotificationDeferral) (bool, error) {
	result := ownedDeferral(api.RDB.DB(ctx), d).Delete(&NotificationDeferral{ID: d.ID})
	return result.RowsAffected == 1, result.Error
}

// RetryNotificationDeferral returns our lease and spends one attempt.
func (api *Api) RetryNotificationDeferral(ctx context.Context, d *NotificationDeferral, at time.Time) error {
	return api.returnDeferral(ctx, d, at, map[string]any{"attempts": d.Attempts + 1})
}

// ReturnUnattemptedDeferral returns our lease without spending an attempt.
func (api *Api) ReturnUnattemptedDeferral(ctx context.Context, d *NotificationDeferral, now time.Time) error {
	return api.returnDeferral(ctx, d, now, make(map[string]any))
}

func (api *Api) returnDeferral(ctx context.Context, d *NotificationDeferral, at time.Time, updates map[string]any) error {
	db := api.RDB.DB(ctx)
	updates["release_at"], updates["hold_until"], updates["lease_until"] = at, at, nil
	updates["updated_at"] = deferralVersionFloor(db, "updated_at", d.LeaseUntil)
	return ownedDeferral(db.Model(&NotificationDeferral{ID: d.ID}), d).Updates(updates).Error
}

// ResolveNotificationDeferrals deletes what is held for an alarm that was acknowledged or
// cleared at `at`, for every policy, and reports how many rows went. Only events that
// occurred at or before `at` are resolved by it; a newer one is a later cycle of the same
// alarm token and stays held.
//
// This is what makes "acknowledged or cleared while held" hold across alarm cycles. The
// notification state's terminal stamps describe the cycle the state row is on, and a cycle
// whose only page is held has not been recorded there (nothing was sent), so the state
// alone cannot show that the held cycle was resolved.
func (api *Api) ResolveNotificationDeferrals(ctx context.Context, alarmToken string, at time.Time) (int64, error) {
	result := api.RDB.DB(ctx).Where("alarm_token = ? AND occurred_time <= ?", alarmToken, at).
		Delete(&NotificationDeferral{})
	return result.RowsAffected, result.Error
}

// SupersedeNotificationDeferrals deletes what the given policies hold for an alarm about an
// event that occurred at or before `at`, because a page about the alarm as of `at` has just
// gone out through those policies. Releasing the held one afterwards would page twice, the
// second time with the older event.
func (api *Api) SupersedeNotificationDeferrals(ctx context.Context, alarmToken string, policyIDs []uint,
	at time.Time) (int64, error) {
	total, _, err := api.SupersedeNotificationDeferralsWithAudit(ctx, alarmToken, policyIDs, at)
	return total, err
}

// SupersedeNotificationDeferralsWithAudit also reports the window-held subset
// actually deleted, preserving the same event-time and policy guards.
func (api *Api) SupersedeNotificationDeferralsWithAudit(ctx context.Context, alarmToken string, policyIDs []uint,
	at time.Time) (int64, int, error) {
	if len(policyIDs) == 0 {
		return 0, 0, nil
	}
	var rows []*NotificationDeferral
	result := api.RDB.DB(ctx).Clauses(clause.Returning{}).
		Where("alarm_token = ? AND policy_id IN ? AND occurred_time <= ?", alarmToken, policyIDs, at).
		Delete(&rows)
	suppressed := 0
	for _, d := range rows {
		if d.HeldByWindow.Valid {
			suppressed++
		}
	}
	return result.RowsAffected, suppressed, result.Error
}

// RescheduleNotificationDeferral moves a deferral's release to `at`: the policy is quiet
// for it again (its quiet hours were edited, or a new stretch began before the scheduler
// reached it). The (id, updated_at) guard leaves a row a newer event replaced alone; that
// event's write already set the release it needs.
func (api *Api) RescheduleNotificationDeferral(ctx context.Context, d *NotificationDeferral, at time.Time) error {
	// The model carries the row's id so the audit journal records which row moved.
	db := api.RDB.DB(ctx)
	return unchangedDeferral(db.Model(&NotificationDeferral{ID: d.ID}), d).
		Updates(map[string]any{"release_at": at, "hold_until": at,
			"updated_at": deferralVersionFloor(db, "updated_at", db.NowFunc())}).Error
}

// DistinctDeferralTenants lists the tenants holding any deferred notification. It runs
// under a system context, like DistinctStateTenants: a tenant whose only alarm so far was
// held by quiet hours has no notification state yet, and must still be visited to be
// released.
func (api *Api) DistinctDeferralTenants(ctx context.Context) ([]string, error) {
	var tenants []string
	err := api.RDB.DB(ctx).Model(&NotificationDeferral{}).
		Distinct().Order("tenant_id").Pluck("tenant_id", &tenants).Error
	return tenants, err
}

// NotificationDeferralsByAlarmToken loads the caller tenant's deferrals for the given
// alarms.
func (api *Api) NotificationDeferralsByAlarmToken(ctx context.Context, alarmTokens []string) ([]*NotificationDeferral, error) {
	found := make([]*NotificationDeferral, 0)
	err := api.RDB.DB(ctx).Where("alarm_token IN ?", alarmTokens).Order("id ASC").Find(&found).Error
	return found, err
}

// RescheduleSuppressedNotificationDeferral preserves the reschedule CAS while recording
// the window responsible for this re-hold. It does not change the held event or a
// concurrent replacement; callers re-hold only after a successful live suppression lookup.
func (api *Api) RescheduleSuppressedNotificationDeferral(ctx context.Context, d *NotificationDeferral, at time.Time, window string) error {
	db := api.RDB.DB(ctx)
	return unchangedDeferral(db.Model(&NotificationDeferral{ID: d.ID}), d).
		Updates(map[string]any{"release_at": at, "hold_until": at, "held_by_window": window,
			"updated_at": deferralVersionFloor(db, "updated_at", db.NowFunc())}).Error
}

// ResolveNotificationDeferralsWithAudit returns the window-held subset actually deleted,
// so a concurrent replacement cannot be counted as resolved. Only events at or before
// the resolution stamp are removed, preserving pages for a later alarm cycle.
func (api *Api) ResolveNotificationDeferralsWithAudit(ctx context.Context, alarmToken string, at time.Time) (int64, int, error) {
	var rows []*NotificationDeferral
	result := api.RDB.DB(ctx).Clauses(clause.Returning{}).Where("alarm_token = ? AND occurred_time <= ?", alarmToken, at).Delete(&rows)
	suppressed := 0
	for _, d := range rows {
		if d.HeldByWindow.Valid {
			suppressed++
		}
	}
	return result.RowsAffected, suppressed, result.Error
}
