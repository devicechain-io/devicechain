// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/x509trust"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// invalidatePendingX509Renewals makes the pin unreadable to both old and new
// callouts. Its issuance history remains available to the registration gate.
func invalidatePendingX509Renewals(tx *gorm.DB, tenant string, ids []uint, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	if err := tx.Model(&DeviceCredential{}).Where("tenant_id = ? AND id IN ? AND certificate_renewal_pending", tenant, ids).
		Updates(map[string]any{"enabled": false, "certificate_renewal_pending": false}).Error; err != nil {
		return err
	}
	return tx.Model(&DeviceCertificateRenewal{}).
		Where("tenant_id = ? AND id IN ? AND first_used_at IS NULL AND superseded_at IS NULL", tenant, ids).
		Update("superseded_at", now).Error
}

func invalidateDeletedX509Successors(tx *gorm.DB, predecessor DeviceCredential, now time.Time) error {
	successors := tx.Raw(`WITH RECURSIVE successors(id) AS (
		SELECT id FROM device_certificate_renewals
		WHERE tenant_id = ? AND device_id = ? AND predecessor_credential_id = ?
		UNION
		SELECT r.id FROM device_certificate_renewals r JOIN successors s ON r.predecessor_credential_id = s.id
		WHERE r.tenant_id = ? AND r.device_id = ?
	) SELECT id FROM successors`, predecessor.TenantId, predecessor.DeviceId, predecessor.ID,
		predecessor.TenantId, predecessor.DeviceId)
	var ids []uint
	if err := tx.Model(&DeviceCredential{}).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Where("tenant_id = ? AND device_id = ? AND id IN (?) AND certificate_renewal_pending",
			predecessor.TenantId, predecessor.DeviceId, successors).Order("id").Pluck("id", &ids).Error; err != nil {
		return err
	}
	return invalidatePendingX509Renewals(tx, predecessor.TenantId, ids, now)
}

func renewalPredecessors(tx *gorm.DB, tenant string, anchorID uint) *gorm.DB {
	return tx.Model(&DeviceCertificateRenewal{}).Select("predecessor_credential_id").
		Where("tenant_id = ? AND trust_anchor_id = ?", tenant, anchorID)
}

func x509Successors(tx *gorm.DB, tenant string, anchorID uint, predecessors *gorm.DB) *gorm.DB {
	successors := tx.Raw(`WITH RECURSIVE successors(id) AS (
		SELECT r.id FROM device_certificate_renewals r
		WHERE r.tenant_id = ? AND r.trust_anchor_id = ? AND r.predecessor_credential_id IN (?)
		UNION
		SELECT r.id FROM device_certificate_renewals r JOIN successors s ON r.predecessor_credential_id = s.id
		WHERE r.tenant_id = ? AND r.trust_anchor_id = ?
	) SELECT id FROM successors`, tenant, anchorID, predecessors, tenant, anchorID)
	return tx.Where("tenant_id = ? AND trust_anchor_id = ? AND id IN (?)", tenant, anchorID, successors)
}

// disableX509Successors withdraws the whole forward renewal chain. Used successors
// are included because first use does not change the key or cure a key compromise.
// An operator can explicitly re-pin after investigating.
func (api *Api) disableX509Successors(tx *gorm.DB, tenant string, anchorID uint, predecessors *gorm.DB) error {
	pins, err := lockWithdrawal(tx, x509Successors(tx, tenant, anchorID, predecessors), true)
	if err != nil {
		return err
	}
	return api.disableLockedSuccessors(tx, tenant, anchorID, pins)
}

func (api *Api) disableLockedSuccessors(tx *gorm.DB, tenant string, anchorID uint, pins []DeviceCredential) error {
	if len(pins) == 0 {
		return nil
	}
	ids := make(map[uint]struct{}, len(pins))
	for i := range pins {
		pin := &pins[i]
		ids[pin.ID] = struct{}{}
		if pin.CertificateRenewalPending {
			if err := invalidatePendingX509Renewals(tx, tenant, []uint{pin.ID}, time.Now().UTC()); err != nil {
				return err
			}
			continue
		}
		if pin.Enabled {
			if err := tx.Model(pin).Update("enabled", false).Error; err != nil {
				return err
			}
		}
	}
	tokens, err := kickTokensFor(tx, tenant, anchorID, ids, false)
	if err != nil {
		return err
	}
	return api.queueRevocationKickRowsOnTx(tx, tenant, anchorID, tokens)
}

// Renewal history keeps the issuer identity even after the predecessor is retired.
func (api *Api) recordX509CRLWithdrawals(tx *gorm.DB, anchor *DeviceTrustAnchor, issuer x509trust.IssuerID) error {
	serials := tx.Model(&DeviceRevokedCertificate{}).Select("serial").
		Where("tenant_id = ? AND trust_anchor_id = ? AND kind = ? AND issuer_key = ? AND issuer_name = ?",
			anchor.TenantId, anchor.ID, RevokedKindCRL, issuer.Key, issuer.Name)
	predecessors := renewalPredecessors(tx, anchor.TenantId, anchor.ID).
		Where("predecessor_issuer_key = ? AND predecessor_issuer_name = ? AND predecessor_serial IN (?)",
			issuer.Key, issuer.Name, serials)
	return api.disableX509Successors(tx, anchor.TenantId, anchor.ID, predecessors)
}
