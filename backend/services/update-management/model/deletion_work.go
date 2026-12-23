// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type deviceDeletionWork struct {
	TenantId          string    `gorm:"primaryKey;size:128"`
	DeviceToken       string    `gorm:"primaryKey;size:128"`
	DeviceIncarnation uint64    `gorm:"primaryKey;autoIncrement:false"`
	DeletedAt         time.Time `gorm:"primaryKey"`
	AttemptedAt       time.Time `gorm:"not null;default:CURRENT_TIMESTAMP"`
	ClaimId           string    `gorm:"not null;size:64"`
}

// DeletionCleanupError reports a failure after the deletion receipt committed.
type DeletionCleanupError struct{ Err error }

func (e *DeletionCleanupError) Error() string { return e.Err.Error() }
func (e *DeletionCleanupError) Unwrap() error { return e.Err }

func (work deviceDeletionWork) receipt(db *gorm.DB) *gorm.DB {
	return db.Model(&deviceDeletionWork{}).Where("device_token = ? AND device_incarnation = ? AND deleted_at = ?",
		work.DeviceToken, work.DeviceIncarnation, work.DeletedAt)
}

// RecordDeviceDeletion saves work from the broker recorder without running cleanup.
func (api *Api) RecordDeviceDeletion(ctx context.Context, token string, incarnation uint64, deletedAt time.Time) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	return api.storeDeletion(rdb.WithAuditActor(ctx, "device deleted"),
		&deviceDeletionWork{TenantId: tenant, DeviceToken: token, DeviceIncarnation: incarnation, DeletedAt: deletedAt})
}

func (api *Api) storeDeletion(ctx context.Context, work *deviceDeletionWork) error {
	db := api.RDB.DB(ctx)
	work.ClaimId = rand.Text()
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "device_token"}, {Name: "device_incarnation"}, {Name: "deleted_at"}},
		DoUpdates: clause.Assignments(map[string]any{
			"claim_id": work.ClaimId, "attempted_at": rdb.WallNowExpr(db, api.now),
		}),
	}).Create(work).Error
}

func (api *Api) completeDeletion(ctx context.Context, work deviceDeletionWork) error {
	return work.receipt(api.RDB.DB(ctx)).Where("claim_id = ?", work.ClaimId).Delete(&deviceDeletionWork{}).Error
}

func (api *Api) claimDeletion(ctx context.Context, tenant string) (work deviceDeletionWork, err error) {
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, api.now)
		if err != nil {
			return err
		}
		selected := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate, Options: clause.LockingOptionsSkipLocked}).
			Where("attempted_at <= ?", now.Add(-messaging.AckWait)).
			Order("attempted_at, deleted_at, device_token, device_incarnation").Limit(1).Find(&work)
		if selected.Error != nil || selected.RowsAffected == 0 {
			return selected.Error
		}
		work.ClaimId = rand.Text()
		return work.receipt(tx).Updates(map[string]any{
			"claim_id": work.ClaimId, "attempted_at": rdb.WallNowExpr(tx, api.now),
		}).Error
	})
	return work, err
}

// SweepDeviceDeletions gives each active tenant one receipt per round within a bounded pass.
func (api *Api) SweepDeviceDeletions(ctx context.Context) error {
	pass, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tenants, err := api.RDB.TenantsWith(pass, &deviceDeletionWork{})
	if err != nil {
		return err
	}
	slices.Sort(tenants)
	after, _ := api.deletionPassAfter.Load().(string)
	split, found := slices.BinarySearch(tenants, after)
	if found {
		split++
	}
	tenants = append(tenants[split:len(tenants):len(tenants)], tenants[:split]...)
	var attempted, failed int
	var lastErr error
	for len(tenants) > 0 && pass.Err() == nil {
		next := tenants[:0]
		_, _ = core.ForEachTenant(pass, tenants, func(turn context.Context, tenant string) error {
			api.deletionPassAfter.Store(tenant)
			turn, stop := context.WithTimeout(rdb.WithAuditActor(turn, "device deleted"), time.Second)
			defer stop()
			work, err := api.claimDeletion(turn, tenant)
			if errors.Is(err, rdb.ErrTenantPurged) || (err == nil && work.ClaimId == "") {
				return nil
			}
			attempted++
			if err == nil {
				next = append(next, tenant)
				err = api.cleanDeviceDeletion(turn, work, false)
				if err == nil {
					err = api.completeDeletion(turn, work)
				}
			}
			if err != nil && !errors.Is(err, rdb.ErrTenantPurged) {
				failed++
				lastErr = err
				log.Warn().Err(err).Str("tenant", tenant).Str("device", work.DeviceToken).
					Time("deleted_at", work.DeletedAt).Msg("Device deletion cleanup remains pending.")
			}
			return nil
		})
		tenants = next
	}
	return errors.Join(ctx.Err(), core.PassResult(attempted, failed, lastErr))
}

func unfinishedDeletionAssignments(q, db *gorm.DB, tenant string) *gorm.DB {
	// Missing attempts remain unfinished. Cancelled or superseded assignments
	// need another turn only while they still occupy a rollout slot.
	dispatched := db.Model(&UpdateRolloutTarget{}).Select("1").
		Where("tenant_id = ? AND assignment_id = update_assignments.id AND status = ?", tenant, TargetDispatched)
	settled := db.Model(&UpdateAttempt{}).Select("1").
		Where("tenant_id = ? AND assignment_id = update_assignments.id", tenant).
		Where("state IN ? OR ((state = ? OR update_assignments.superseded_at IS NOT NULL) AND NOT EXISTS (?))",
			[]ota.State{ota.StateUpdated, ota.StateFailed, ota.StateTimedOut}, ota.StateCancelled, dispatched)
	return q.Where("NOT EXISTS (?)", settled)
}
