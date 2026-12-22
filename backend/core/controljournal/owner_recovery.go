// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal implements the shared owner recovery protocol.
//
// Pattern: restore a prepared activation under the owner lock
// Use: CaptureUndo, AbortPrepared, CheckOwnerRecovery
// Replaces: separate owner-specific tombstone checks and before-image restoration
// Example: backend/services/device-management/model/control_activation_v20.go check the epoch before any transition
// Not for: deciding ABORT, authenticating operations or undoing a committed policy
// Tags: activation, abort, recovery, delivery
package controljournal

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/control"
)

// All recovery storage belongs to the owner's routed tenant database.
// Callers hold its exclusive activation lock across every transition.
type RecoveryKey struct {
	TenantId    string `gorm:"primaryKey"`
	Incarnation uint
	Epoch       int64
	BindingHash []byte
}

type ActivationUndo struct {
	RecoveryKey
	Previous, PreviousHash []byte
}

func (ActivationUndo) TableName() string { return "control_activation_undo" }
func (ActivationUndo) AuditExempt() bool { return true }

type ActivationAbort struct {
	TenantId      string `gorm:"primaryKey"`
	Incarnation   uint   `gorm:"primaryKey;autoIncrement:false"`
	Epoch         int64  `gorm:"primaryKey;autoIncrement:false"`
	BindingHash   []byte
	RequestID     string
	Authorization []byte
}

func (ActivationAbort) TableName() string { return "control_activation_aborts" }
func (ActivationAbort) AuditExempt() bool { return true }

// deliveryRelease reads only the common binding columns in either owner's
// immutable history. The store has already verified the current release.
type deliveryRelease struct{ RecoveryKey }

func (deliveryRelease) TableName() string { return "control_activation_releases" }
func (deliveryRelease) AuditExempt() bool { return true }

type DeliveryHold struct {
	RecoveryKey
	ReturnedEpoch *int64
}

func (DeliveryHold) TableName() string { return "control_delivery_holds" }
func (DeliveryHold) AuditExempt() bool { return true }

func recoveryKey(b ActivationBinding) (RecoveryKey, error) {
	raw, err := b.Canonical()
	if err != nil {
		return RecoveryKey{}, err
	}
	sum := sha256.Sum256(raw)
	return RecoveryKey{TenantId: b.TenantId, Incarnation: b.Incarnation, Epoch: b.Epoch, BindingHash: sum[:]}, nil
}

func (k RecoveryKey) matches(other RecoveryKey) bool {
	return k.TenantId == other.TenantId && k.Incarnation == other.Incarnation && k.Epoch == other.Epoch && bytes.Equal(k.BindingHash, other.BindingHash)
}

// CheckOwnerRecovery returns true only for a byte-identical ABORT replay.
// Check the exact tombstone before inspecting any newer stage. A prior release
// can still be read back after an abort, but cannot be staged again.
func CheckOwnerRecovery(tx *gorm.DB, b ActivationBinding, abort []byte, newEpoch bool) (bool, error) {
	key, err := recoveryKey(b)
	if err != nil {
		return false, err
	}
	var a ActivationAbort
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", b.TenantId, b.Incarnation, b.Epoch).Limit(1).Find(&a).Error; err != nil {
		return false, err
	}
	if a.TenantId != "" {
		if len(abort) == 0 || a.RequestID != b.RequestID || !bytes.Equal(a.BindingHash, key.BindingHash) || !bytes.Equal(a.Authorization, abort) {
			return false, ErrOwnerProof
		}
		return true, nil
	}
	if newEpoch || len(abort) != 0 {
		var n int64
		if err := tx.Model(&ActivationAbort{}).Where("tenant_id = ? AND (incarnation <> ? OR epoch >= ? OR request_id = ?)", b.TenantId, b.Incarnation, b.Epoch, b.RequestID).Count(&n).Error; err != nil {
			return false, err
		}
		if n != 0 {
			return false, ErrOwnerProof
		}
	}
	var h DeliveryHold
	if err := tx.Where("tenant_id = ?", b.TenantId).Limit(1).Find(&h).Error; err != nil {
		return false, err
	}
	if h.TenantId != "" && h.ReturnedEpoch == nil {
		// Allow the original ACK/release and only a fresh SHADOW return.
		if h.matches(key) {
			if len(abort) != 0 {
				return false, ErrOwnerProof
			}
		} else if b.Incarnation != h.Incarnation || b.Epoch <= h.Epoch || b.Target != control.ModeShadow {
			return false, ErrOwnerProof
		}
	}
	return false, nil
}

// CaptureUndo is insert-only. JSON null explicitly records pristine SHADOW.
// The dispatch gate is never modified by PREPARE or ABORT.
func CaptureUndo(tx *gorm.DB, b ActivationBinding, previous any) error {
	key, err := recoveryKey(b)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(previous)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	return tx.Create(&ActivationUndo{RecoveryKey: key, Previous: raw, PreviousHash: sum[:]}).Error
}

func undoAt(tx *gorm.DB, b ActivationBinding) *gorm.DB {
	return tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", b.TenantId, b.Incarnation, b.Epoch)
}

// DiscardUndo runs in the transaction that commits the policy or cancels
// preparation. A missing or foreign image cannot be silently replaced.
func DiscardUndo(tx *gorm.DB, b ActivationBinding) error {
	k, err := recoveryKey(b)
	if err != nil {
		return err
	}
	return exactlyOne(undoAt(tx, b).Where("binding_hash = ?", k.BindingHash).Delete(&ActivationUndo{}))
}

func exactlyOne(r *gorm.DB) error {
	if r.Error != nil || r.RowsAffected != 1 {
		return errors.Join(ErrOwnerProof, r.Error)
	}
	return nil
}

// AbortPrepared restores only a validated previous release (or a nil
// identity). The caller has checked the current binding, stage, phase and
// projection. verify checks the previous identity against immutable history
// before any change, also on an owner that never staged.
func AbortPrepared[T any](tx *gorm.DB, b ActivationBinding, authorization []byte, current *T, prepared bool, verify func(*T) error) error {
	return inspectUndo(tx, b, authorization, current, prepared, verify, false)
}

// CheckUndo runs exactly the read side of AbortPrepared. Discovery must
// never install a tombstone or mutate a stage, even transiently.
func CheckUndo[T any](tx *gorm.DB, b ActivationBinding, current *T, prepared bool, verify func(*T) error) error {
	return inspectUndo(tx, b, nil, current, prepared, verify, true)
}

func inspectUndo[T any](tx *gorm.DB, b ActivationBinding, authorization []byte, current *T, prepared bool, verify func(*T) error, probe bool) error {
	k, err := recoveryKey(b)
	if err != nil {
		return err
	}
	var u ActivationUndo
	if err := tx.Where("tenant_id = ?", b.TenantId).Limit(1).Find(&u).Error; err != nil {
		return err
	}
	previous := current
	if prepared {
		sum := sha256.Sum256(u.Previous)
		previous = nil
		if !k.matches(u.RecoveryKey) || !bytes.Equal(sum[:], u.PreviousHash) || json.Unmarshal(u.Previous, &previous) != nil {
			return ErrOwnerProof
		}
	} else if u.TenantId != "" {
		return ErrOwnerProof
	}
	if err := verify(previous); err != nil || probe {
		return err
	}
	if err := tx.Create(&ActivationAbort{TenantId: b.TenantId, Incarnation: b.Incarnation, Epoch: b.Epoch, RequestID: b.RequestID, BindingHash: k.BindingHash, Authorization: authorization}).Error; err != nil {
		return err
	}
	if !prepared {
		return nil
	}
	if err := exactlyOne(undoAt(tx, b).Where("state = ? AND binding_hash = ?", OwnerPrepared, k.BindingHash).Delete(current)); err != nil {
		return err
	}
	if previous != nil {
		if err := tx.Create(previous).Error; err != nil {
			return err
		}
	}
	if err := exactlyOne(tx.Where("tenant_id = ? AND prepared_epoch = ? AND prepared_revision = ?", b.TenantId, b.Epoch, b.Revision).Delete(&ActivationStage{})); err != nil {
		return err
	}
	return DiscardUndo(tx, b)
}

// ApplyDelivery requires a matching local activation. For a return, the
// caller has also checked its released identity, projection and exact release.
func ApplyDelivery(tx *gorm.DB, o DeliveryOperation) error {
	k, err := recoveryKey(o.Held)
	if err != nil {
		return err
	}
	var h DeliveryHold
	if err := tx.Where("tenant_id = ?", k.TenantId).Limit(1).Find(&h).Error; err != nil {
		return err
	}
	if o.Return != nil {
		// UM asks both owners even when only one (or neither) received
		// a hold. An absent hold is already clear, but only confirm the
		// exact previous release. Never clear a different open hold.
		if h.TenantId == "" || h.ReturnedEpoch != nil && h.Incarnation == k.Incarnation && *h.ReturnedEpoch < k.Epoch {
			var prior deliveryRelease
			if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch < ?", k.TenantId, k.Incarnation, o.Return.Epoch).Order("epoch DESC").Take(&prior).Error; err != nil {
				return err
			}
			if !k.matches(prior.RecoveryKey) {
				return ErrOwnerProof
			}
			return nil
		}
		if !k.matches(h.RecoveryKey) {
			return ErrOwnerProof
		}
		if h.ReturnedEpoch != nil {
			if *h.ReturnedEpoch != o.Return.Epoch {
				return ErrOwnerProof
			}
			return nil
		}
		return exactlyOne(tx.Model(&h).Where("returned_epoch IS NULL").Update("returned_epoch", o.Return.Epoch))
	}
	if h.TenantId != "" {
		if h.ReturnedEpoch == nil {
			if !k.matches(h.RecoveryKey) {
				return ErrOwnerProof
			}
			return nil
		}
		if h.Incarnation != k.Incarnation || k.Epoch <= *h.ReturnedEpoch {
			return ErrOwnerProof
		}
	}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}}, UpdateAll: true}).Create(&DeliveryHold{RecoveryKey: k}).Error
}

// RequireDeliveryOpen is for new sends only. A hold must never prevent
// status reads, cancellation or settlement of an already accepted attempt.
func RequireDeliveryOpen(tx *gorm.DB, tenant string) error {
	var count int64
	if err := tx.Model(&DeliveryHold{}).Where("tenant_id = ? AND returned_epoch IS NULL", tenant).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrOwnerProof
	}
	return nil
}
