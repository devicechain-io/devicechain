// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxX509RenewalGraceSeconds = 7 * 24 * 60 * 60

// ErrX509RenewalBusy is a retryable refusal when a concurrent write holds a row.
var ErrX509RenewalBusy = errors.New("certificate renewal is busy; retry the connection")

func validateX509RenewalSettings(p *ProvisioningProfile) error {
	if p.X509RenewalGraceSeconds < 0 || p.X509RenewalGraceSeconds > maxX509RenewalGraceSeconds {
		return invalidProvisioning("x509RenewalGraceSeconds must be between 0 and %d", maxX509RenewalGraceSeconds)
	}
	if p.TrustAnchorId == nil && (p.X509RenewalEnabled || p.X509RetireOnFirstUse || p.X509RenewalGraceSeconds != 0) {
		return invalidProvisioning("certificate renewal settings require a certificate provisioning profile")
	}
	return nil
}

// DeviceCertificateRenewal records one issuance. ID is the replacement credential's ID.
// Tokens and fingerprints survive credential retirement and operator resets.
type DeviceCertificateRenewal struct {
	rdb.TenantScoped

	ID                      uint `gorm:"primaryKey;autoIncrement:false"`
	DeviceId                uint
	PredecessorCredentialId uint
	PredecessorToken        string
	ReplacementToken        string
	PredecessorFingerprint  string
	ReplacementFingerprint  string
	PredecessorExpiresAt    time.Time
	TrustAnchorId           uint
	PredecessorIssuerKey    string
	PredecessorIssuerName   string
	PredecessorSerial       string
	CreatedAt               time.Time
	RetireOnFirstUse        bool
	FirstUsedAt             sql.NullTime
	RetiredAt               sql.NullTime
	SupersededAt            sql.NullTime
}

// decideX509Renewal runs with the profile, anchor, device and held credential rows locked.
// The newest pin that has completed issuance is the only eligible predecessor.
func (api *Api) decideX509Renewal(tx *gorm.DB, profile *ProvisioningProfile, device *Device,
	request *ProvisionRequest, held []DeviceCredential) (*provisionDone, error) {
	now := time.Now().UTC()
	reg := request.Certificate
	pin := x509trust.Fingerprint(reg.Leaf)
	var old *DeviceCredential
	var pending bool
	for i := range held {
		c := &held[i]
		if c.ProvisioningProfileId == nil || *c.ProvisioningProfileId != profile.ID {
			continue
		}
		if c.CertificateRenewalPending {
			pending = true
		} else {
			old = c
		}
		if c.CredentialId == pin && CredentialType(c.CredentialType) == CredentialX509Certificate {
			if !c.Enabled || !c.ExpiresAt.Valid || !c.ExpiresAt.Time.After(now) {
				return nil, ErrProvisioningRevoked
			}
			return &provisionDone{outcome: ProvisionReplayed, device: device}, nil
		}
	}
	if old == nil {
		if pending {
			return nil, ErrProvisioningRevoked
		}
		return decideKnownDeviceByCertificate(tx, profile, device, request, nil, len(held) != 0)
	}
	if !old.Enabled {
		return nil, ErrProvisioningRevoked
	}
	grace := time.Duration(profile.X509RenewalGraceSeconds) * time.Second
	if !old.ExpiresAt.Valid || !old.ExpiresAt.Time.Add(grace).After(now) {
		return nil, ErrProvisioningRevoked
	}
	if !reg.NotAfter.After(old.ExpiresAt.Time) ||
		device.Token != DeriveX509DeviceToken(device.ExternalId.String) {
		return nil, ErrProvisioningAlreadyProvisioned
	}
	if !renewalIdentityMatches(old, reg, device.ExternalId.String) {
		return nil, ErrProvisioningAlreadyProvisioned
	}

	var anchor DeviceTrustAnchor
	if err := tx.Where("id = ?", reg.AnchorId).Take(&anchor).Error; err != nil {
		return nil, err
	}
	// The predecessor's stored path has CRL and fingerprint identities. It does not carry
	// the issuer certificates needed to ask an OCSP responder about that predecessor.
	ocspMode, err := anchor.OcspModeOf()
	if err != nil {
		return nil, err
	}
	if ocspMode != x509trust.OCSPOff {
		return nil, ErrProvisioningRenewalOCSP
	}
	leafLink, clear, err := api.predecessorRevocationClear(tx, &anchor, old, now)
	if err != nil {
		return nil, err
	}
	if !clear {
		return nil, ErrProvisioningRevoked
	}
	if err := api.supersedeX509Successors(tx, &anchor, device, old.ID, now); err != nil {
		return nil, err
	}
	if err := api.clearExpiredPredecessors(tx, &anchor, device, held, old.ID, now); err != nil {
		return nil, err
	}
	count, err := countX509Credentials(tx, device.ID)
	if err != nil {
		return nil, err
	}
	if count >= MaxX509CredentialsPerDevice {
		return nil, ErrProvisioningLimitExceeded
	}
	replacement, err := insertCertificateCredential(tx, profile, device, request, true)
	if err != nil {
		return nil, err
	}
	history := &DeviceCertificateRenewal{
		ID:                      replacement.ID,
		DeviceId:                device.ID,
		PredecessorCredentialId: old.ID,
		PredecessorToken:        old.Token,
		ReplacementToken:        replacement.Token,
		PredecessorFingerprint:  old.CredentialId,
		ReplacementFingerprint:  replacement.CredentialId,
		PredecessorExpiresAt:    old.ExpiresAt.Time,
		TrustAnchorId:           anchor.ID,
		PredecessorIssuerKey:    *leafLink.IssuerKey,
		PredecessorIssuerName:   leafLink.IssuerName,
		PredecessorSerial:       leafLink.Serial,
		RetireOnFirstUse:        profile.X509RetireOnFirstUse,
	}
	if err := tx.Create(history).Error; err != nil {
		return nil, err
	}
	return &provisionDone{outcome: ProvisionRenewed, device: device}, nil
}

func renewalIdentityMatches(old *DeviceCredential, reg *X509Registration, externalId string) bool {
	if CredentialType(old.CredentialType) != CredentialX509Certificate ||
		old.TrustAnchorId == nil || *old.TrustAnchorId != reg.AnchorId || !old.CertificatePem.Valid {
		return false
	}
	chain, err := x509trust.ParseChainPEM([]string{old.CertificatePem.String})
	if err != nil {
		return false
	}
	leaf := chain[0]
	return x509trust.Fingerprint(leaf) == old.CredentialId &&
		leaf.Subject.CommonName == externalId && reg.Leaf.Subject.CommonName == externalId &&
		reg.Leaf.NotAfter.After(leaf.NotAfter) &&
		bytes.Equal(leaf.RawSubjectPublicKeyInfo, reg.Leaf.RawSubjectPublicKeyInfo)
}

func (api *Api) predecessorRevocationClear(tx *gorm.DB, anchor *DeviceTrustAnchor,
	old *DeviceCredential, now time.Time) (DeviceCredentialChainLink, bool, error) {
	var leaf DeviceCredentialChainLink
	var links []DeviceCredentialChainLink
	if err := tx.Where("credential_id = ? AND trust_anchor_id = ?", old.ID, anchor.ID).
		Order("depth").Find(&links).Error; err != nil {
		return leaf, false, err
	}
	if len(links) == 0 || links[0].Fingerprint != old.CredentialId || links[0].Depth != 0 {
		return leaf, false, nil
	}
	leaf = links[0]
	var keys x509trust.RevocationQuery
	for i, link := range links {
		if int(link.Depth) != i || link.IssuerKey == nil {
			return leaf, false, nil
		}
		issuer := x509trust.IssuerID{Key: *link.IssuerKey, Name: link.IssuerName}
		keys.Fingerprints = append(keys.Fingerprints, link.Fingerprint)
		keys.Issuers = append(keys.Issuers, issuer)
		if link.Serial != "" {
			keys.Serials = append(keys.Serials, x509trust.IssuerSerial{Issuer: issuer, Serial: link.Serial})
		}
	}
	state, err := identity.ReadRevocationState(tx, anchor.TenantId, anchor, keys, now, api.revocationLimits().DefaultStaleGrace)
	if err != nil {
		return leaf, false, err
	}
	if len(state.RevokedFingerprints) != 0 || len(state.RevokedSerials) != 0 {
		return leaf, false, nil
	}
	var archived int64
	if err := tx.Model(&identity.DevicePastRevokedSerial{}).
		Where("tenant_id = ? AND trust_anchor_id = ? AND issuer_key = ? AND issuer_name = ? AND serial = ?",
			anchor.TenantId, anchor.ID, *leaf.IssuerKey, leaf.IssuerName, leaf.Serial).Count(&archived).Error; err != nil {
		return leaf, false, err
	}
	if archived != 0 {
		return leaf, false, nil
	}
	if state.Mode == x509trust.ModeRequireCurrent {
		if len(keys.Serials) != len(links) {
			return leaf, false, nil
		}
		for _, issuer := range keys.Issuers {
			list, ok := state.Lists[issuer]
			if !ok || now.After(list.NextUpdate.Add(state.StaleGrace)) {
				return leaf, false, nil
			}
		}
	}
	return leaf, true, nil
}

func (api *Api) supersedeX509Successors(tx *gorm.DB, anchor *DeviceTrustAnchor, device *Device, predecessor uint, now time.Time) error {
	live := tx.Model(&DeviceCredential{}).Select("id").Where("tenant_id = ?", device.TenantId)
	var successors []DeviceCertificateRenewal
	if err := tx.Where("predecessor_credential_id = ? AND id IN (?)", predecessor, live).Order("id").Find(&successors).Error; err != nil {
		return err
	}
	for _, renewal := range successors {
		if renewal.FirstUsedAt.Valid {
			return ErrProvisioningAlreadyProvisioned
		}
		if err := api.supersedeX509Replacement(tx, anchor.ID, device, renewal.ID, now); err != nil {
			return err
		}
	}
	return nil
}

func (api *Api) supersedeX509Replacement(tx *gorm.DB, anchorID uint, device *Device, id uint, now time.Time) error {
	// The device and its credentials are already locked. A pin moved to another
	// device belongs to that device's operator and cannot be deleted here.
	res := tx.Unscoped().Where("device_id = ? AND trust_anchor_id = ?", device.ID, anchorID).
		Delete(&DeviceCredential{DeviceCredential: identity.DeviceCredential{Model: gorm.Model{ID: id}}})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrProvisioningAlreadyProvisioned
	}
	return tx.Model(&DeviceCertificateRenewal{}).Where("id = ?", id).Update("superseded_at", now).Error
}

// Prune expired pending replacements and expired predecessors with a used
// successor. The current pin can still authorize renewal during grace.
func (api *Api) clearExpiredPredecessors(tx *gorm.DB, anchor *DeviceTrustAnchor, device *Device,
	held []DeviceCredential, current uint, now time.Time) error {
	var expired []uint
	for _, c := range held {
		if c.ID == current || c.TrustAnchorId == nil ||
			!c.ExpiresAt.Valid || c.ExpiresAt.Time.After(now) {
			continue
		}
		if c.CertificateRenewalPending {
			var unused int64
			if err := tx.Model(&DeviceCertificateRenewal{}).Where("id = ? AND first_used_at IS NULL AND superseded_at IS NULL", c.ID).
				Count(&unused).Error; err != nil {
				return err
			}
			if unused != 0 {
				if err := api.supersedeX509Replacement(tx, *c.TrustAnchorId, device, c.ID, now); err != nil {
					return err
				}
			}
		} else if c.Enabled && *c.TrustAnchorId == anchor.ID {
			expired = append(expired, c.ID)
		}
	}
	if len(expired) == 0 {
		return nil
	}
	var superseded []uint
	if err := tx.Model(&DeviceCertificateRenewal{}).Where("device_id = ? AND predecessor_credential_id IN ? AND first_used_at IS NOT NULL", device.ID, expired).
		Distinct().Pluck("predecessor_credential_id", &superseded).Error; err != nil {
		return err
	}
	for _, id := range superseded {
		if err := api.retireX509Predecessor(tx, anchor, device, id, now, false); err != nil {
			return err
		}
	}
	return nil
}

func (api *Api) retireX509Predecessor(tx *gorm.DB, anchor *DeviceTrustAnchor, device *Device, id uint, now time.Time, resweep bool) error {
	if err := api.widenOwedMarkersOnTx(tx, anchor.TenantId, anchor.ID, id); err != nil {
		return err
	}
	if err := api.queueOwedRevocationKicksOnTx(tx, anchor.TenantId, anchor.ID, []string{device.Token}); err != nil {
		return err
	}
	if err := tx.Unscoped().Where("device_id = ? AND trust_anchor_id = ?", device.ID, anchor.ID).
		Delete(&DeviceCredential{DeviceCredential: identity.DeviceCredential{Model: gorm.Model{ID: id}}}).Error; err != nil {
		return err
	}
	if err := tx.Model(&DeviceCertificateRenewal{}).
		Where("predecessor_credential_id = ? AND superseded_at IS NULL AND retired_at IS NULL", id).
		Update("retired_at", now).Error; err != nil {
		return err
	}
	if err := api.queueCertificateRetirementKick(tx, anchor, device.Token, resweep); err != nil {
		return err
	}
	return tx.Create(&rdb.AuditEvent{OccurredTime: now.UTC(), TenantId: device.TenantId, Category: rdb.AuditCategoryAuth,
		Actor: "device:" + device.Token, Operation: "device.certificate.retired", EntityLabel: device.Token}).Error
}

// CompleteX509Renewal records a grant after the callout has signed the new credential's JWT
// and before it returns that JWT. A failed or replayed grant cannot retire the predecessor.
func (api *Api) CompleteX509Renewal(ctx context.Context, found *X509Connect, verified *x509trust.Verified, now time.Time) error {
	device, anchor := found.Device, found.Anchor
	ctx = rdb.WithAuditActor(ctx, "device:"+device.Token)
	refused := false
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var lockedAnchor DeviceTrustAnchor
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ?", anchor.ID).Take(&lockedAnchor).Error; err != nil {
			return err
		}
		if !lockedAnchor.Enabled || lockedAnchor.FingerprintSha256 != anchor.FingerprintSha256 {
			return ErrCredentialRevoked
		}
		var owner Device
		// Device and credential edits can hold these rows while waiting for the anchor.
		lock := clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}
		if err := tx.Clauses(lock).Where("id = ?", device.ID).Take(&owner).Error; err != nil {
			return err
		}
		if owner.IsDisabled() {
			return ErrCredentialRevoked
		}
		var replacement DeviceCredential
		if err := tx.Clauses(lock).
			Where("id = ? AND device_id = ? AND trust_anchor_id = ?", found.CredentialId, device.ID, anchor.ID).
			Take(&replacement).Error; err != nil {
			return err
		}
		if !replacement.Enabled || replacement.CredentialId != x509trust.Fingerprint(verified.Leaf) {
			return ErrCredentialRevoked
		}
		if err := checkExpiry(&replacement, now); err != nil {
			return err
		}
		if err := identity.RecheckRevocationLocked(tx, anchor.TenantId, &lockedAnchor, verified, api.revocationLimits().DefaultStaleGrace); err != nil {
			return err
		}
		if !replacement.CertificateRenewalPending {
			return nil
		}
		ocspMode, err := lockedAnchor.OcspModeOf()
		if err != nil {
			return err
		}
		if ocspMode != x509trust.OCSPOff {
			return ErrProvisioningRenewalOCSP
		}
		var renewal DeviceCertificateRenewal
		if err := tx.Where("id = ? AND device_id = ?", replacement.ID, device.ID).Take(&renewal).Error; err != nil {
			return err
		}
		var predecessor DeviceCredential
		err = tx.Clauses(lock).Where("id = ?", renewal.PredecessorCredentialId).Take(&predecessor).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			_, clear, err := api.predecessorRevocationClear(tx, &lockedAnchor, &predecessor, now)
			if err != nil {
				return err
			}
			if !predecessor.Enabled || !clear || predecessor.DeviceId != owner.ID {
				// Commit the disable before reporting the refusal to the callout.
				refused = true
				return tx.Model(&replacement).Update("enabled", false).Error
			}
			if renewal.RetireOnFirstUse {
				// An unexpired predecessor grant may already be in flight. Once
				// expired, its sessions have reached the credential's expiry.
				resweep := predecessor.ExpiresAt.Valid && predecessor.ExpiresAt.Time.After(now)
				if err := api.retireX509Predecessor(tx, anchor, device, predecessor.ID, now, resweep); err != nil {
					return err
				}
			}
		}
		if err := tx.Model(&renewal).Update("first_used_at", now.UTC()).Error; err != nil {
			return err
		}
		return tx.Model(&replacement).Update("certificate_renewal_pending", false).Error
	})
	if lockTimedOut(err) {
		return ErrX509RenewalBusy
	}
	if err != nil {
		return err
	}
	if refused {
		api.evictDeviceCredentials(ctx, device.TenantId, device.ID)
		return ErrCredentialRevoked
	}
	return nil
}

// DeviceCertificateRenewals returns a bounded page, newest issuance first. beforeID is exclusive.
func (api *Api) DeviceCertificateRenewals(ctx context.Context, deviceToken string, beforeID *uint, size int32) ([]DeviceCertificateRenewal, error) {
	tenant, err := ctxTenant(ctx)
	if err != nil {
		return nil, err
	}
	if size <= 0 {
		size = 100
	}
	devices := api.RDB.DB(ctx).Model(&Device{}).Select("id").Where("tenant_id = ? AND token = ?", tenant, deviceToken)
	query := api.RDB.DB(ctx).Where("tenant_id = ? AND device_id IN (?)", tenant, devices)
	if beforeID != nil {
		query = query.Where("id < ?", *beforeID)
	}
	var history []DeviceCertificateRenewal
	err = query.Order("id DESC").Limit(int(min(size, 1000))).Find(&history).Error
	return history, err
}
