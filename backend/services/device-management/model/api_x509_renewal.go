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

func validateX509RenewalSettings(p *ProvisioningProfile) error {
	if p.X509RenewalGraceSeconds < 0 || p.X509RenewalGraceSeconds > maxX509RenewalGraceSeconds {
		return identity.InvalidAnchor("x509RenewalGraceSeconds must be between 0 and %d", maxX509RenewalGraceSeconds)
	}
	if p.TrustAnchorId == nil && (p.X509RenewalEnabled || p.X509RetireOnFirstUse || p.X509RenewalGraceSeconds != 0) {
		return identity.InvalidAnchor("certificate renewal settings require a certificate provisioning profile")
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
	CreatedAt               time.Time
	RetireOnFirstUse        bool
	FirstUsedAt             sql.NullTime
	RetiredAt               sql.NullTime
}

// decideX509Renewal runs with the profile, anchor, device and held credential rows locked.
// A newer issuance is the only predecessor, even when it has been revoked.
func (api *Api) decideX509Renewal(tx *gorm.DB, profile *ProvisioningProfile, device *Device,
	request *ProvisionRequest, held []DeviceCredential) (*provisionDone, error) {
	now := time.Now().UTC()
	reg := request.Certificate
	pin := x509trust.Fingerprint(reg.Leaf)
	var old *DeviceCredential
	for i := range held {
		c := &held[i]
		if c.ProvisioningProfileId == nil || *c.ProvisioningProfileId != profile.ID {
			continue
		}
		old = c
		if c.CredentialId == pin && CredentialType(c.CredentialType) == CredentialX509Certificate {
			if !c.Enabled || !c.ExpiresAt.Valid || !c.ExpiresAt.Time.After(now) {
				return nil, ErrProvisioningRevoked
			}
			return &provisionDone{outcome: ProvisionReplayed, device: device}, nil
		}
	}
	if old == nil {
		return decideKnownDeviceByCertificate(tx, profile, device, request, nil, len(held) != 0)
	}
	if !old.Enabled {
		return nil, ErrProvisioningRevoked
	}
	grace := time.Duration(profile.X509RenewalGraceSeconds) * time.Second
	if !old.ExpiresAt.Valid || !old.ExpiresAt.Time.Add(grace).After(now) {
		return nil, ErrProvisioningRevoked
	}
	if old.CertificateRenewalPending || !reg.NotAfter.After(old.ExpiresAt.Time) ||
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
		return nil, ErrProvisioningAlreadyProvisioned
	}
	clear, err := api.predecessorRevocationClear(tx, &anchor, old, now)
	if err != nil {
		return nil, err
	}
	if !clear {
		return nil, ErrProvisioningRevoked
	}
	var successors int64
	if err := tx.Model(&DeviceCertificateRenewal{}).Where("predecessor_credential_id = ?", old.ID).Count(&successors).Error; err != nil {
		return nil, err
	}
	if successors != 0 {
		return nil, ErrProvisioningAlreadyProvisioned
	}

	if err := api.clearExpiredPredecessors(tx, &anchor, device, held, now); err != nil {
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
	old *DeviceCredential, now time.Time) (bool, error) {
	var links []DeviceCredentialChainLink
	if err := tx.Where("credential_id = ? AND trust_anchor_id = ?", old.ID, anchor.ID).
		Order("depth").Find(&links).Error; err != nil {
		return false, err
	}
	if len(links) == 0 || links[0].Fingerprint != old.CredentialId || links[0].Depth != 0 {
		return false, nil
	}
	var keys x509trust.RevocationQuery
	for i, link := range links {
		if int(link.Depth) != i || link.IssuerKey == nil {
			return false, nil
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
		return false, err
	}
	if len(state.RevokedFingerprints) != 0 || len(state.RevokedSerials) != 0 {
		return false, nil
	}
	if state.Mode == x509trust.ModeRequireCurrent {
		if len(keys.Serials) != len(links) {
			return false, nil
		}
		for _, issuer := range keys.Issuers {
			list, ok := state.Lists[issuer]
			if !ok || now.After(list.NextUpdate.Add(state.StaleGrace)) {
				return false, nil
			}
		}
	}
	return true, nil
}

// Prune only known, expired predecessors. An expired current pin may still be the source of
// a renewal during grace, and arbitrarily expiring operator pins still count toward the cap.
func (api *Api) clearExpiredPredecessors(tx *gorm.DB, anchor *DeviceTrustAnchor, device *Device,
	held []DeviceCredential, now time.Time) error {
	var expired []uint
	for _, c := range held {
		if c.TrustAnchorId != nil && *c.TrustAnchorId == anchor.ID &&
			c.Enabled && c.ExpiresAt.Valid && !c.ExpiresAt.Time.After(now) {
			expired = append(expired, c.ID)
		}
	}
	if len(expired) == 0 {
		return nil
	}
	var superseded []uint
	if err := tx.Model(&DeviceCertificateRenewal{}).Where("device_id = ? AND predecessor_credential_id IN ?", device.ID, expired).
		Pluck("predecessor_credential_id", &superseded).Error; err != nil {
		return err
	}
	for _, id := range superseded {
		if err := api.retireX509Predecessor(tx, anchor, device, id); err != nil {
			return err
		}
	}
	return nil
}

func (api *Api) retireX509Predecessor(tx *gorm.DB, anchor *DeviceTrustAnchor, device *Device, id uint) error {
	if err := api.widenOwedMarkersOnTx(tx, anchor.TenantId, anchor.ID, id); err != nil {
		return err
	}
	if err := api.queueOwedRevocationKicksOnTx(tx, anchor.TenantId, anchor.ID, []string{device.Token}); err != nil {
		return err
	}
	return tx.Unscoped().Where("device_id = ? AND trust_anchor_id = ?", device.ID, anchor.ID).
		Delete(&DeviceCredential{DeviceCredential: identity.DeviceCredential{Model: gorm.Model{ID: id}}}).Error
}

// CompleteX509Renewal records a grant after the callout has signed the new credential's JWT
// and before it returns that JWT. A failed or replayed grant cannot retire the predecessor.
func (api *Api) CompleteX509Renewal(ctx context.Context, found *X509Connect, verified *x509trust.Verified, now time.Time) error {
	device, anchor := found.Device, found.Anchor
	ctx = rdb.WithAuditActor(ctx, "device:"+device.Token)
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var lockedAnchor DeviceTrustAnchor
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ?", anchor.ID).Take(&lockedAnchor).Error; err != nil {
			return err
		}
		if !lockedAnchor.Enabled || lockedAnchor.FingerprintSha256 != anchor.FingerprintSha256 {
			return ErrCredentialRevoked
		}
		var owner Device
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", device.ID).Take(&owner).Error; err != nil {
			return err
		}
		if owner.IsDisabled() {
			return ErrCredentialRevoked
		}
		var replacement DeviceCredential
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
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
		var renewal DeviceCertificateRenewal
		if err := tx.Where("id = ? AND device_id = ?", replacement.ID, device.ID).Take(&renewal).Error; err != nil {
			return err
		}
		renewal.FirstUsedAt = sql.NullTime{Time: now.UTC(), Valid: true}
		if renewal.RetireOnFirstUse {
			var predecessor DeviceCredential
			err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
				Where("id = ? AND device_id = ? AND trust_anchor_id = ?", renewal.PredecessorCredentialId, device.ID, anchor.ID).
				Take(&predecessor).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil {
				if err := api.retireX509Predecessor(tx, anchor, device, predecessor.ID); err != nil {
					return err
				}
				// Retirement withdraws a pin that may still have open sessions. Use the
				// existing two-sweep queue to cover a grant racing the withdrawal. It
				// works during a rolling upgrade and the broker kicks by device token.
				if predecessor.ExpiresAt.Time.After(now) {
					if err := api.queueRevocationKickRowsOnTx(tx, anchor.TenantId, anchor.ID, []string{device.Token}); err != nil {
						return err
					}
					renewal.RetiredAt = sql.NullTime{Time: now.UTC(), Valid: true}
				}
			}
		}
		if err := tx.Model(&renewal).Select("first_used_at", "retired_at").Updates(&renewal).Error; err != nil {
			return err
		}
		return tx.Model(&replacement).Update("certificate_renewal_pending", false).Error
	})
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
