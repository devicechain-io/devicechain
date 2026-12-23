// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const MaxEscalationReservations = 5

type EscalationPending struct {
	Tier     sql.NullInt64
	Lease    sql.NullTime
	Attempts sql.NullInt64
	Owner    sql.NullString
}

func (s *NotificationState) HasPendingEscalation() bool {
	return s.EscalationPending.Tier.Valid && s.EscalationPending.Tier.Int64 == int64(s.EscalationLevel+1)
}

type EscalationReservation struct {
	state     *NotificationState
	owner     string
	Tier      int
	Attempt   int64
	Exhausted bool
}

// ReserveEscalation commits a lease with a fresh owner before an external call.
func (api *Api) ReserveEscalation(ctx context.Context, expected *NotificationState, lease time.Duration) (*EscalationReservation, error) {
	var claim *EscalationReservation
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lockEscalation(tx, expected)
		if err != nil || row == nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		tier, attempts := row.EscalationLevel+1, int64(0)
		if row.HasPendingEscalation() {
			p := row.EscalationPending
			if p.Owner != expected.EscalationPending.Owner || now.Before(p.Lease.Time) {
				return nil
			}
			attempts = p.Attempts.Int64
		}
		claim = &EscalationReservation{state: row, owner: rand.Text(), Tier: tier,
			Attempt: min(attempts+1, MaxEscalationReservations), Exhausted: attempts >= MaxEscalationReservations}
		return tx.Model(row).UpdateColumns(map[string]any{
			"pending_escalation_tier": tier, "pending_escalation_attempts": claim.Attempt,
			"pending_escalation_lease": now.Add(lease).UTC(), "pending_escalation_owner": claim.owner,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return claim, nil
}

// EscalationOwned rechecks the lease and alarm before an external call,
// releasing the database connection before returning to the caller.
func (api *Api) EscalationOwned(ctx context.Context, claim *EscalationReservation) (bool, error) {
	db := api.RDB.DB(ctx)
	result := ownedEscalation(escalationSnapshot(db, claim.state), claim).Select("id").Take(&NotificationState{})
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if result.Error != nil {
		return false, result.Error
	}
	err := rdb.ReadFenceIfEnforced(ctx, db, claim.state.TenantId)
	return err == nil, err
}

// SettleEscalation advances only the still-owned tier. A dead letter passes
// the tier and starts the next window without changing the page count or throttle clock.
func (api *Api) SettleEscalation(ctx context.Context, claim *EscalationReservation, at time.Time) error {
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := rdb.LockPinned[NotificationState](tx, claim.state.ID, "UPDATE")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// Same-cycle changes can stale a send without revoking its owner.
		if !sameNullTime(row.CycleRaisedAt, claim.state.CycleRaisedAt) || row.pendingSeverity() ||
			row.EscalationLevel != claim.Tier-1 || row.AcknowledgedAt.Valid || row.ClearedAt.Valid {
			return nil
		}
		updates := clearEscalationReservation()
		updates["escalation_level"] = claim.Tier
		clocks := map[string]sql.NullTime{"escalation_base_at": row.EscalationBaseAt}
		if !claim.Exhausted {
			updates["notify_count"] = gorm.Expr("notify_count + 1")
			clocks["last_escalated_at"], clocks["last_notified_at"] = row.LastEscalatedAt, row.LastNotifiedAt
		}
		for column, current := range clocks {
			if !current.Valid || at.After(current.Time) {
				updates[column] = at
			}
		}
		return ownedEscalation(tx.Model(row), claim).Updates(updates).Error
	})
}

func ownedEscalation(db *gorm.DB, claim *EscalationReservation) *gorm.DB {
	return db.Where("id = ? AND pending_escalation_tier = ? AND pending_escalation_owner = ?", claim.state.ID, claim.Tier, claim.owner).
		Where("pending_escalation_lease > ?", rdb.WallNowExpr(db, time.Now))
}

func (api *Api) ClearExpiredEscalation(ctx context.Context, state *NotificationState) error {
	if !state.HasPendingEscalation() {
		return nil
	}
	db := api.RDB.DB(ctx)
	return escalationSnapshot(db, state).Where("id = ? AND pending_escalation_owner = ?", state.ID, state.EscalationPending.Owner).
		Where("pending_escalation_lease <= ?", rdb.WallNowExpr(db, time.Now)).
		UpdateColumns(clearEscalationReservation()).Error
}

func clearEscalationReservation() map[string]any {
	return map[string]any{"pending_escalation_tier": nil, "pending_escalation_attempts": nil,
		"pending_escalation_lease": nil, "pending_escalation_owner": nil}
}

func lockEscalation(tx *gorm.DB, expected *NotificationState) (*NotificationState, error) {
	var row NotificationState
	q := escalationSnapshot(tx, expected)
	if expected.ID != 0 {
		q = q.Where("id = ?", expected.ID)
	}
	err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}
