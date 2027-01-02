// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"errors"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MaxCrashBytes      = 8 << 20
	diagnosticCapacity = 256 << 20
	diagnosticOverhead = 12 + 16 // GCM nonce and tag
)

var (
	ErrDiagnosticLimit = errors.New("diagnostic quota exhausted")
	ErrDiagnosticStale = errors.New("diagnostic reservation no longer valid")
)

// All mutations serialize on quota, including the first two offers racing
// to create it. Retry the whole transaction against an older purge order.
func diagnosticTx(db *gorm.DB, epoch time.Time, device uint, run func(*gorm.DB, *DiagnosticQuota, time.Time) error) error {
	ctx := db.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	return unitTransaction(db, func(tx *gorm.DB) error {
		observe, live := rdb.ObserveFreshTenantIncarnation(ctx)
		tx = tx.WithContext(observe)
		q := DiagnosticQuota{TenantId: tenant, TenantEpoch: epoch}
		lock := tx.Clauses(clause.Locking{Strength: "UPDATE"})
		res := lock.Limit(1).Find(&q)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// The create callback may cache a fence proof. Take the fence
			// first and capture the incarnation before that first write.
			if err := controljournal.LockCaptureFence(tx); err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&q).Error; err != nil {
				return err
			}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&q).Error; err != nil {
				return err
			}
		}
		if device != 0 {
			if _, err := rdb.LockPinned[Device](tx.Select("id"), device, "SHARE"); err != nil {
				return err
			}
		}
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		if !live.Known {
			if err := rdb.CheckTenantFence(observe, tx, tenant); err != nil {
				return err
			}
		}
		if !live.Known || !live.Epoch.Equal(epoch) || !q.TenantEpoch.Equal(epoch) {
			return rdb.ErrTenantPurged
		}
		now, err := rdb.WallNow(tx, tx.NowFunc)
		if err != nil {
			return err
		}
		return run(tx, &q, now.UTC())
	}, readCommittedTx(db)...)
}

// ReserveDiagnostic takes server-generated storage identities before body IO.
// A released request can only be retried with a new attempt and the same content.
func ReserveDiagnostic(db *gorm.DB, r DiagnosticRequest, a *DiagnosticAttempt, keys secrets.SecretStore) error {
	return diagnosticTx(db, r.TenantEpoch, r.DeviceID, diagnosticReservation(r, a, keys))
}

// Offers run the same effect inside admission, with the quota already locked.
func diagnosticReservation(r DiagnosticRequest, a *DiagnosticAttempt, keys secrets.SecretStore) func(*gorm.DB, *DiagnosticQuota, time.Time) error {
	return func(tx *gorm.DB, q *DiagnosticQuota, now time.Time) error {
		if r.DeviceID == 0 || r.RequestID == "" || r.RetryID == "" || r.SHA256 == nil || len(*r.SHA256) != 64 ||
			r.SizeBytes == nil || *r.SizeBytes <= 0 || a.AttemptID == "" || a.ObjectRef == "" || a.SecretName == "" ||
			(r.Kind != "log" && r.Kind != "crash") || *r.SizeBytes > MaxCrashBytes || (r.Kind == "log" && *r.SizeBytes > 1<<20) {
			return ErrDiagnosticStale
		}
		if (r.TenantId != "" && r.TenantId != q.TenantId) || (a.TenantId != "" && a.TenantId != q.TenantId) {
			return ErrDiagnosticStale
		}
		var prior DiagnosticRequest
		err := tx.Where("tenant_epoch = ? AND device_id = ? AND unit_generation = ? AND retry_id = ?",
			q.TenantEpoch, r.DeviceID, r.UnitGeneration, r.RetryID).Take(&prior).Error
		fresh := errors.Is(err, gorm.ErrRecordNotFound)
		if !fresh && err != nil {
			return err
		}
		req := r
		req.ExpiresAt = req.ExpiresAt.Round(time.Microsecond)
		if !fresh {
			if prior.RequestID != r.RequestID || prior.Kind != r.Kind || !prior.ExpiresAt.Equal(req.ExpiresAt) ||
				!reflect.DeepEqual(prior.CommandToken, r.CommandToken) || !reflect.DeepEqual(prior.CommandID, r.CommandID) ||
				!reflect.DeepEqual(prior.RequestedBy, r.RequestedBy) || prior.SizeBytes == nil || *prior.SizeBytes != *r.SizeBytes ||
				prior.SHA256 == nil || *prior.SHA256 != *r.SHA256 || prior.AcceptedAt != nil || prior.CurrentAttemptID != nil {
				return ErrDiagnosticStale
			}
			req = prior
		}
		if !now.Before(req.ExpiresAt) {
			return ErrDiagnosticStale
		}
		var active, own, daily int64
		leases := tx.Model(&DiagnosticAttempt{}).Where("lease_until > ?", now).Session(&gorm.Session{})
		if err := leases.Count(&active).Error; err != nil {
			return err
		}
		if err := leases.Where("device_id = ?", r.DeviceID).Count(&own).Error; err != nil {
			return err
		}
		if err := tx.Model(&DiagnosticRequest{}).Where("device_id = ? AND accepted_at > ?", r.DeviceID, now.Add(-24*time.Hour)).Count(&daily).Error; err != nil {
			return err
		}
		charge := *r.SizeBytes + diagnosticOverhead
		if active >= 2 || own != 0 || daily >= 3 || q.ChargedFiles >= 100 || q.ChargedBytes > diagnosticCapacity-charge {
			return ErrDiagnosticLimit
		}
		var pending int64
		if err := tx.Model(&DiagnosticDeletion{}).Where("attempt_id = ? OR object_ref = ?", a.AttemptID, a.ObjectRef).Count(&pending).Error; err != nil {
			return err
		}
		if pending != 0 {
			return ErrDiagnosticStale
		}
		until := now.Add(2 * time.Minute)
		if req.ExpiresAt.Before(until) {
			until = req.ExpiresAt
		}
		attempt := *a
		attempt.TenantId, attempt.TenantEpoch = q.TenantId, q.TenantEpoch
		attempt.DeviceID, attempt.UnitGeneration, attempt.RequestID = req.DeviceID, req.UnitGeneration, req.RequestID
		attempt.CreatedAt, attempt.LeaseUntil, attempt.ChargedBytes = now, &until, charge
		req.TenantId, req.Status, req.CurrentAttemptID = q.TenantId, "uploading", &attempt.AttemptID
		if fresh {
			req.CreatedAt, req.AcceptedAt = now, nil
			err = tx.Create(&req).Error
		} else {
			err = tx.Model(&req).Select("*").Updates(&req).Error
		}
		if err != nil {
			return err
		}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		store, err := secrets.BindTx(keys, tx)
		if err != nil {
			return err
		}
		var key [32]byte
		rand.Read(key[:])
		defer clear(key[:])
		created, err := secrets.CreateIfAbsent(tx.Statement.Context, store, attempt.SecretRef(), key[:])
		if err != nil {
			return err
		}
		if !created {
			return ErrDiagnosticStale
		}
		*a = attempt
		q.ChargedFiles++
		q.ChargedBytes += charge
		return tx.Model(q).Select("charged_files", "charged_bytes").Updates(q).Error
	}
}

func (a DiagnosticAttempt) SecretRef() secrets.SecretRef {
	return secrets.SecretRef{Scope: secrets.ScopeTenant, Tenant: a.TenantId, Name: a.SecretName}
}

// WithDiagnosticObject excludes deletion during Put across replicas. Recheck
// the lease on the pinned session before writing. No transaction spans I/O.
func (api *Api) WithDiagnosticObject(ctx context.Context, id string, run func(*gorm.DB) error) error {
	if api.RDB.Database.Dialector.Name() == "sqlite" {
		return run(api.RDB.DB(ctx))
	}
	return api.RDB.SingletonPassSession(ctx, "diagnostics/"+id, run)
}

func (a DiagnosticAttempt) Confirm(db *gorm.DB) error {
	return finishDiagnostic(db, a, confirmDiagnostic)
}

func (a DiagnosticAttempt) Release(db *gorm.DB) error {
	return finishDiagnostic(db, a, releaseDiagnostic)
}

type diagnosticAction int

const (
	confirmDiagnostic diagnosticAction = iota
	releaseDiagnostic
	expireDiagnostic
)

// A published attempt has a NULL lease. Neither a delayed failure nor a
// stale completion can retire or publish its successor.
func finishDiagnostic(db *gorm.DB, a DiagnosticAttempt, action diagnosticAction) error {
	return diagnosticTx(db, a.TenantEpoch, a.DeviceID, func(tx *gorm.DB, q *DiagnosticQuota, now time.Time) error {
		if a.TenantId != q.TenantId || a.DeviceID == 0 {
			return ErrDiagnosticStale
		}
		var held DiagnosticAttempt
		if err := tx.Where("attempt_id = ? AND device_id = ? AND request_id = ?", a.AttemptID, a.DeviceID, a.RequestID).Take(&held).Error; err != nil {
			return err
		}
		var r DiagnosticRequest
		if err := tx.Where("request_id = ? AND current_attempt_id = ?", held.RequestID, held.AttemptID).Take(&r).Error; err != nil {
			return err
		}
		if held.UnitGeneration != a.UnitGeneration || held.CredentialID != a.CredentialID ||
			!held.TenantEpoch.Equal(q.TenantEpoch) || !r.TenantEpoch.Equal(q.TenantEpoch) || held.LeaseUntil == nil {
			return ErrDiagnosticStale
		}
		live := now.Before(*held.LeaseUntil) && now.Before(r.ExpiresAt)
		switch action {
		case confirmDiagnostic:
			if !live {
				return ErrDiagnosticStale
			}
			r.Status, r.AcceptedAt = "ready", &now
			if err := tx.Model(&held).Update("lease_until", nil).Error; err != nil {
				return err
			}
		case releaseDiagnostic, expireDiagnostic:
			if action == expireDiagnostic && live {
				return ErrDiagnosticStale
			}
			if err := queueDiagnosticDeletion(tx, held, now); err != nil {
				return err
			}
			r.Status, r.CurrentAttemptID = "released", nil
		default:
			return ErrDiagnosticStale
		}
		return tx.Model(&r).Select("*").Updates(&r).Error
	})
}

func queueDiagnosticDeletion(tx *gorm.DB, a DiagnosticAttempt, now time.Time) error {
	// Hard deletion needs no key provider and joins the caller's transaction.
	if err := secrets.NewStore(tx, nil).Delete(tx.Statement.Context, a.SecretRef()); err != nil {
		return err
	}
	job := DiagnosticDeletion{TenantId: a.TenantId, TenantEpoch: a.TenantEpoch, AttemptID: a.AttemptID,
		ObjectRef: a.ObjectRef, ChargedBytes: a.ChargedBytes, NextAttemptAt: now}
	if err := tx.Create(&job).Error; err != nil {
		return err
	}
	return tx.Delete(&a).Error
}

// Only the storage worker, after confirming exact-object deletion, may refund.
func ConfirmDiagnosticDeletion(db *gorm.DB, job DiagnosticDeletion) error {
	return diagnosticTx(db, job.TenantEpoch, 0, func(tx *gorm.DB, q *DiagnosticQuota, now time.Time) error {
		if job.TenantId != q.TenantId {
			return ErrDiagnosticStale
		}
		var stored DiagnosticDeletion
		if err := tx.Where("attempt_id = ? AND object_ref = ? AND tenant_epoch = ?", job.AttemptID, job.ObjectRef, q.TenantEpoch).Take(&stored).Error; err != nil {
			return err
		}
		if err := tx.Delete(&stored).Error; err != nil {
			return err
		}
		q.ChargedFiles--
		q.ChargedBytes -= stored.ChargedBytes
		return tx.Model(q).Select("charged_files", "charged_bytes").Updates(q).Error
	})
}
