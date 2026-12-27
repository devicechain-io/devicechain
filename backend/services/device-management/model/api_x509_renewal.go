// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/x509"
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

// SetProvisioningProfileRenewal serializes policy edits with profile updates and registrations.
func (api *Api) SetProvisioningProfileRenewal(ctx context.Context, token string, input X509RenewalPolicyInput) (*ProvisioningProfile, error) {
	var updated *ProvisioningProfile
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockProfileByToken(tx, token)
		if err != nil {
			return err
		}
		locked.X509RenewalEnabled, err = input.Enabled.ApplyToRequired("enabled", locked.X509RenewalEnabled)
		if err != nil {
			return err
		}
		locked.X509RenewalGraceSeconds, err = input.GraceSeconds.ApplyToRequired("graceSeconds", locked.X509RenewalGraceSeconds)
		if err != nil {
			return err
		}
		locked.X509RetireOnFirstUse, err = input.RetireOnFirstUse.ApplyToRequired("retireOnFirstUse", locked.X509RetireOnFirstUse)
		if err != nil {
			return err
		}
		locked.X509RenewalKeyChange, err = input.AllowKeyChange.ApplyToRequired("allowKeyChange", locked.X509RenewalKeyChange)
		if err != nil {
			return err
		}
		if err := validateX509RenewalSettings(locked); err != nil {
			return err
		}
		updated = locked
		return tx.Select("X509RenewalEnabled", "X509RenewalGraceSeconds", "X509RetireOnFirstUse", "X509RenewalKeyChange").Updates(locked).Error
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func validateX509RenewalSettings(p *ProvisioningProfile) error {
	if p.X509RenewalGraceSeconds < 0 || p.X509RenewalGraceSeconds > maxX509RenewalGraceSeconds {
		return invalidProvisioning("graceSeconds must be between 0 and %d", maxX509RenewalGraceSeconds)
	}
	if p.TrustAnchorId == nil && (p.X509RenewalEnabled || p.X509RetireOnFirstUse || p.X509RenewalKeyChange || p.X509RenewalGraceSeconds != 0) {
		return invalidProvisioning("certificate renewal settings require a certificate provisioning profile")
	}
	return nil
}

// DeviceCertificateRenewal records one issuance. ID is the replacement credential's ID.
// Tokens and fingerprints survive credential retirement, operator resets, and device deletion.
type DeviceCertificateRenewal struct {
	rdb.TenantScoped

	ID                      uint `gorm:"primaryKey;autoIncrement:false"`
	DeviceId                uint // Zero when the owning device was deleted and the FK was cleared.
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
	KeyChanged              bool `gorm:"not null;default:false"`
	FirstUsedAt             sql.NullTime
	RetiredAt               sql.NullTime
	SupersededAt            sql.NullTime
}

func refuseRetiredCertificate(tx *gorm.DB, tenant, fingerprint string) error {
	var ids []uint
	if err := tx.Model(&DeviceCertificateRenewal{}).
		Where("tenant_id = ? AND predecessor_fingerprint = ? AND retired_at IS NOT NULL", tenant, fingerprint).
		Limit(1).Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) != 0 {
		return errProvisioningRetiredCertificate
	}
	return nil
}

// decideX509Renewal runs with the profile, anchor, device and held credential rows locked.
// The newest pin that has completed issuance is the only eligible predecessor.
func (api *Api) decideX509Renewal(tx *gorm.DB, profile *ProvisioningProfile, device *Device,
	request *ProvisionRequest, held []DeviceCredential, reset bool, generation uint) (*provisionDone, error) {
	now := time.Now().UTC()
	reg := request.Certificate
	pin := x509trust.Fingerprint(reg.Leaf)
	var old *DeviceCredential
	var pending *DeviceCredential
	for i := range held {
		c := &held[i]
		if c.ProvisioningProfileId == nil || *c.ProvisioningProfileId != profile.ID {
			continue
		}
		if c.CertificateRenewalPending {
			pending = c
		} else {
			old = c
		}
		if c.CredentialId == pin && CredentialType(c.CredentialType) == CredentialX509Certificate {
			if (!c.Enabled && !c.CertificateRenewalPending) || !c.ExpiresAt.Valid || !c.ExpiresAt.Time.After(now) {
				return nil, ErrProvisioningRevoked
			}
			return &provisionDone{outcome: ProvisionReplayed, device: device}, nil
		}
	}
	// A pin present in the renewal chain cannot be reissued after its row was removed.
	// A manually enrolled pin goes through the ordinary pin lookup instead.
	var previouslyIssued int64
	if err := tx.Model(&DeviceCertificateRenewal{}).
		Where("tenant_id = ? AND device_id = ? AND (predecessor_fingerprint = ? OR replacement_fingerprint = ?)",
			device.TenantId, device.ID, pin, pin).Limit(1).Count(&previouslyIssued).Error; err != nil {
		return nil, err
	}
	if previouslyIssued != 0 {
		return nil, ErrProvisioningRevoked
	}
	if old == nil {
		if pending != nil {
			return nil, ErrProvisioningRevoked
		}
		// An operator's certificate reset authorizes a different certificate on this row
		// whether or not the profile renews in place.
		return decideKnownDeviceByCertificate(tx, profile, device, request, nil, len(held) != 0, reset, generation)
	}
	if err := requireCurrentCredential(tx, old, generation); err != nil {
		return nil, err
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
	// First staged wins ties. A delayed candidate cannot replace a later expiry.
	if pending != nil && pending.ExpiresAt.Valid && !reg.NotAfter.After(pending.ExpiresAt.Time) {
		return nil, ErrProvisioningAlreadyProvisioned
	}
	current, ok := renewalPredecessor(old, reg, device.ExternalId.String)
	if !ok {
		return nil, ErrProvisioningAlreadyProvisioned
	}
	keyChanged := !sameKey(current, reg.Leaf)
	if keyChanged {
		// The CA's word that this is the same device is not enough to move it to another key:
		// the holder of the current key has to have signed for this very certificate.
		if !profile.X509RenewalKeyChange {
			return nil, ErrProvisioningAlreadyProvisioned
		}
		if err := x509trust.VerifyKeyChange(device.TenantId, device.ExternalId.String, current, reg.Leaf, reg.KeyChangeProof); err != nil {
			return nil, ErrProvisioningKeyChangeRefused
		}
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
	if keyChanged {
		if err := api.retireFormerKeyPins(tx, device, held, old.ID, current, now); err != nil {
			return nil, err
		}
	}
	count, err := countX509Credentials(tx, device.ID)
	if err != nil {
		return nil, err
	}
	if count >= MaxX509CredentialsPerDevice {
		return nil, ErrProvisioningLimitExceeded
	}
	replacement, err := insertCertificateCredential(tx, profile, device, request, true, old.ReplacementGeneration)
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
		// A changed key always retires the old one on first use. The row carries it, so a pod
		// that knows nothing of key changes retires it too.
		RetireOnFirstUse: profile.X509RetireOnFirstUse || keyChanged,
		KeyChanged:       keyChanged,
	}
	if err := tx.Create(history).Error; err != nil {
		return nil, err
	}
	return &provisionDone{outcome: ProvisionRenewed, device: device}, nil
}

// renewalPredecessor is the certificate old pins, when reg can be its successor: the same trust
// anchor and common name, and a later expiry. Whether the KEY may differ is the caller's question.
func renewalPredecessor(old *DeviceCredential, reg *X509Registration, externalId string) (*x509.Certificate, bool) {
	if old.TrustAnchorId == nil || *old.TrustAnchorId != reg.AnchorId {
		return nil, false
	}
	leaf, ok := pinnedCertificate(old)
	return leaf, ok && leaf.Subject.CommonName == externalId && reg.Leaf.Subject.CommonName == externalId &&
		reg.Leaf.NotAfter.After(leaf.NotAfter)
}

// pinnedCertificate is the certificate a pin stores, if it stores the one it pins.
func pinnedCertificate(c *DeviceCredential) (*x509.Certificate, bool) {
	if CredentialType(c.CredentialType) != CredentialX509Certificate || !c.CertificatePem.Valid {
		return nil, false
	}
	chain, err := x509trust.ParseChainPEM([]string{c.CertificatePem.String})
	if err != nil || x509trust.Fingerprint(chain[0]) != c.CredentialId {
		return nil, false
	}
	return chain[0], true
}

func sameKey(a, b *x509.Certificate) bool {
	return bytes.Equal(a.RawSubjectPublicKeyInfo, b.RawSubjectPublicKeyInfo)
}

// retireFormerKeyPins removes every other live pin of the device that holds the key being
// replaced: an overlap left by an earlier same-key renewal, or a pin made by hand. Left in place,
// a stolen old key would keep working through it after the change. The current pin stays, so the
// device can still connect with the old certificate until the new one is first used; it goes then.
func (api *Api) retireFormerKeyPins(tx *gorm.DB, device *Device, held []DeviceCredential, current uint,
	key *x509.Certificate, now time.Time) error {
	for i := range held {
		c := &held[i]
		if c.ID == current || CredentialType(c.CredentialType) != CredentialX509Certificate || !c.Enabled ||
			c.TrustAnchorId == nil || (c.ExpiresAt.Valid && !c.ExpiresAt.Time.After(now)) {
			continue
		}
		cert, ok := pinnedCertificate(c)
		if !ok {
			// Whose key this pin holds cannot be told, so it cannot be shown to be another one.
			return ErrProvisioningKeyChangeRefused
		}
		if !sameKey(cert, key) {
			continue
		}
		// The pin may be under an anchor other than the registering one. Its lock orders this
		// removal against a revocation there, which would otherwise miss the device's open
		// session. That revocation holds the anchor while it waits for credential rows held
		// here, so this never waits: the device is told the registration is busy and retries.
		anchor := &DeviceTrustAnchor{}
		if err := tx.Clauses(clause.Locking{Strength: "SHARE", Options: "NOWAIT"}).
			Where("id = ?", *c.TrustAnchorId).Take(anchor).Error; err != nil {
			return err
		}
		if err := api.retireX509Predecessor(tx, anchor, device, c.ID, now, true); err != nil {
			return err
		}
	}
	return nil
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
	if len(keys.Serials) != 0 {
		serials := make([][]string, 0, len(keys.Serials))
		for _, key := range keys.Serials {
			serials = append(serials, []string{key.Issuer.Key, key.Issuer.Name, key.Serial})
		}
		var archived int64
		if err := tx.Model(&identity.DevicePastRevokedSerial{}).
			Where("tenant_id = ? AND trust_anchor_id = ? AND (issuer_key, issuer_name, serial) IN ?",
				anchor.TenantId, anchor.ID, serials).Count(&archived).Error; err != nil {
			return leaf, false, err
		}
		if archived != 0 {
			return leaf, false, nil
		}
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
	return tx.Model(&DeviceCertificateRenewal{ID: id}).Where("id = ?", id).Update("superseded_at", now).Error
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
	if resweep {
		if err := api.queueCertificateRetirementKick(tx, device, id); err != nil {
			return err
		}
	}
	return tx.Create(&rdb.AuditEvent{OccurredTime: now.UTC(), TenantId: device.TenantId, Category: rdb.AuditCategoryAuth,
		Actor: "device:" + device.Token, Operation: "device.certificate.retired", EntityLabel: device.Token}).Error
}

// X509Admission identifies the broker connection that can consume one JWT reply.
type X509Admission struct {
	Server     string
	Connection uint64
	Deadline   time.Time
}

// CompleteX509Renewal rechecks the exact device and credential generations before
// releasing the reply. It holds both rows until the broker has acknowledged admission.
func (api *Api) CompleteX509Renewal(ctx context.Context, found *X509Connect, verified *x509trust.Verified,
	now time.Time, admission *X509Admission, confirm func(context.Context) error) error {
	device, anchor := found.Device, found.Anchor
	ctx = rdb.WithAuditActor(ctx, "device:"+device.Token)
	var sweep *PendingCertificateRetirementKick
	if admission != nil {
		// Persist the exact connection before publishing anything. A crash or a lost
		// broker acknowledgment leaves a targeted re-sweep, independent of device state.
		var err error
		sweep, err = api.recordX509AdmissionSweep(ctx, device, *admission)
		if err != nil {
			return err
		}
	}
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
		// Device and credential edits can hold these rows while waiting for the anchor. The device
		// takes the unit lock strength (a foreign-key check's KEY SHARE must still pass), the
		// credential a full row lock.
		lock := clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}
		deviceLock := clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"}
		if err := tx.Clauses(deviceLock).Where("id = ?", device.ID).Take(&owner).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCredentialRevoked
			}
			return err
		}
		if owner.IsDisabled() || owner.StateGeneration != device.StateGeneration || owner.Token != device.Token {
			return ErrCredentialRevoked
		}
		if err := admitLockedUnit(tx, device.ID, found.unitGeneration); err != nil {
			return err
		}
		var replacement DeviceCredential
		if err := tx.Clauses(lock).
			Where("id = ? AND device_id = ? AND trust_anchor_id = ?", found.CredentialId, device.ID, anchor.ID).
			Take(&replacement).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCredentialRevoked
			}
			return err
		}
		if err := requireCurrentCredential(tx, &replacement, found.unitGeneration); err != nil {
			return err
		}
		if (!replacement.Enabled && !replacement.CertificateRenewalPending) ||
			replacement.CredentialId != x509trust.Fingerprint(verified.Leaf) ||
			!replacement.UpdatedAt.Equal(found.CredentialUpdatedAt) {
			return ErrCredentialRevoked
		}
		if err := checkExpiry(&replacement, now); err != nil {
			return err
		}
		if err := identity.RecheckRevocationLocked(tx, anchor.TenantId, &lockedAnchor, verified, api.revocationLimits().DefaultStaleGrace); err != nil {
			return err
		}
		if !replacement.CertificateRenewalPending {
			if err := confirm(ctx); err != nil {
				return err
			}
			return deleteX509AdmissionSweep(tx, sweep)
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
		err = tx.Clauses(lock).Where("id = ? AND device_id = ?", renewal.PredecessorCredentialId, device.ID).Take(&predecessor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			refused = true
			return invalidatePendingX509Renewals(tx, device.TenantId, []uint{replacement.ID}, now)
		}
		if err != nil {
			return err
		}
		if err := requireCurrentCredential(tx, &predecessor, found.unitGeneration); err != nil {
			return err
		}
		_, clear, err := api.predecessorRevocationClear(tx, &lockedAnchor, &predecessor, now)
		if err != nil {
			return err
		}
		if !predecessor.Enabled || !clear || predecessor.DeviceId != owner.ID {
			refused = true
			return invalidatePendingX509Renewals(tx, device.TenantId, []uint{replacement.ID}, now)
		}
		if err := confirm(ctx); err != nil {
			return err
		}
		if renewal.RetireOnFirstUse {
			resweep := predecessor.ExpiresAt.Valid && predecessor.ExpiresAt.Time.After(now)
			if err := api.retireX509Predecessor(tx, anchor, device, predecessor.ID, now, resweep); err != nil {
				return err
			}
		}
		if err := tx.Model(&renewal).Update("first_used_at", now.UTC()).Error; err != nil {
			return err
		}
		if err := tx.Model(&replacement).Updates(map[string]any{"enabled": true, "certificate_renewal_pending": false}).Error; err != nil {
			return err
		}
		return deleteX509AdmissionSweep(tx, sweep)
	})
	if rdb.IsLockNotAvailable(err) {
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
