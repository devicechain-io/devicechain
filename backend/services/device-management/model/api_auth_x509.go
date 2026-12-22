// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// ErrCredentialRevoked means a known pin was disabled or refused by unit
// admission. Only ErrCredentialNotResolved may start registration.
var ErrCredentialRevoked = errors.New("presented certificate belongs to a disabled device credential")

// X509Connect is what ResolveX509Connect found for a certificate pin: the device the credential
// belongs to and the trust anchor its chain must reach. Nothing in it is authenticated yet: the
// caller still owes the chain verification against Anchor, and the checks on Device.
type X509Connect struct {
	unitGeneration uint
	// Device carries only its id, tenant, token and when it was disabled, and
	// ConnectCredentialExpiresAt set to the credential's expiry.
	Device *Device
	// Anchor is the credential's trust anchor, or nil when the row it names is gone. A nil or
	// disabled anchor must refuse the connect.
	Anchor *DeviceTrustAnchor

	CredentialId        uint
	CredentialUpdatedAt time.Time
	RenewalPending      bool
	RenewalIssued       bool
}

// x509ConnectColumns is everything an X.509 connect reads from the credential row: an
// allowlist, as for the other connect lookups, so a column added later is not read until it is
// added here. Table-qualified because the device join shares column names with it.
var x509ConnectColumns = []string{
	"device_credentials.id",
	"device_credentials.tenant_id",
	"device_credentials.device_id",
	"device_credentials.credential_type",
	"device_credentials.credential_id",
	"device_credentials.trust_anchor_id",
	"device_credentials.enabled",
	"device_credentials.expires_at",
	"device_credentials.certificate_renewal_pending",
	"device_credentials.token",
	"device_credentials.updated_at",
}

// ResolveX509Connect finds the X509_CERTIFICATE credential that pins fingerprint (the hex
// SHA-256 of the presented leaf's DER) in the context's tenant, with its device and its trust
// anchor: the auth callout's one call into this path for a certificate connect.
//
// 🔴 IT IS A METHOD OF ITS OWN SO THAT NO CACHE CAN SIT IN FRONT OF IT, for the reason
// AuthenticateDeviceConnect is: a connect that succeeds is granted a session the broker
// honours for hours, so one answered from a copy a revocation had not reached would outlive the
// revocation. CachedApi must never override this; every call reads the database, which is what
// makes a disable refuse the next connect on every replica at once. The same holds for the
// anchor, which is read here and not through any cache.
//
// 🔴 THE PIN IS A PUBLIC VALUE. Finding a credential by it authenticates nobody: the caller
// must verify the presented chain to Anchor, and the device proves possession of the
// certificate's key in the TLS handshake. That is why this is not reachable through
// AuthenticateDevice, whose type gate (PresentedById) refuses this type.
//
// Errors, in the order they are decided:
//   - ErrCredentialNotResolved: no live credential pins it (none, deleted, or the device is);
//   - ErrCredentialRevoked: the credential is disabled or belongs to a refused unit;
//   - ErrCredentialExpired: its expiry (the chain's earliest notAfter) has passed;
//   - ErrCredentialMisconfigured: a certificate credential with no anchor (stored before
//     anchors existed), which can never authenticate.
func (api *Api) ResolveX509Connect(ctx context.Context, fingerprint string, now time.Time) (*X509Connect, error) {
	if fingerprint == "" {
		return nil, ErrCredentialNotPresented
	}
	device := api.RDB.Database.Session(&gorm.Session{NewDB: true}).Select(append([]string{"StateGeneration"}, connectDeviceFields...))
	var unitGeneration uint
	var pinGeneration *uint
	columns := x509ConnectColumns
	if api.Replacement == nil {
		// Keep the original renewal snapshot. With replacement available
		// the unit check below supplies this generation in its own snapshot.
		db := api.RDB.DB(ctx)
		journal, err := journalTable(db, &DeviceReplacement{})
		if err != nil {
			return nil, err
		}
		generation := "COALESCE((SELECT MAX(swap.id) FROM " + (&gorm.Statement{DB: db}).Quote(journal) +
			" AS swap WHERE swap.device_id=device_credentials.device_id AND swap.tenant_id=device_credentials.tenant_id),0) AS unit_generation"
		columns = append(columns, generation)
		pinGeneration = &unitGeneration
	}
	found, result := api.credentialsWithDevice(ctx, func(db *gorm.DB) *gorm.DB {
		return db.Where("device_credentials.credential_type = ? AND device_credentials.credential_id = ?",
			string(CredentialX509Certificate), fingerprint)
	}, columns, pinGeneration, device)
	markMetadataUnread(found)
	cred, err := oneLiveCredential(result, found, string(CredentialX509Certificate), fingerprint)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCredentialNotResolved
		}
		return nil, err
	}
	// Belt over the callback's predicate and credentialsWithDevice's own filter: a pin resolves in
	// the calling tenant only.
	if tenant, terr := ctxTenant(ctx); terr != nil || cred.TenantId != tenant {
		return nil, ErrCredentialNotResolved
	}
	if !cred.Enabled && !cred.CertificateRenewalPending {
		return nil, ErrCredentialRevoked
	}
	// A certificate with a retirement record never connects again, whatever pin a writer that
	// predates the record (a v1.12 pod mid-rollout) restored for it on another live device.
	if err := refuseRetiredCertificate(api.RDB.DB(ctx), cred.TenantId, fingerprint); err != nil {
		if errors.Is(err, errProvisioningRetiredCertificate) {
			return nil, ErrCredentialRevoked
		}
		return nil, err
	}
	if err := checkExpiry(cred, now); err != nil {
		return nil, err
	}
	if cred.TrustAnchorId == nil {
		return nil, ErrCredentialMisconfigured
	}
	dev, err := credentialDevice(cred)
	if err != nil {
		return nil, err
	}
	connected := withConnectExpiry(dev, cred)
	if api.Replacement != nil {
		unitGeneration, err = api.connectUnit(ctx, connected)
		if errors.Is(err, ErrCredentialNotResolved) {
			// Only an unknown fingerprint may enter first-connect registration.
			return nil, ErrCredentialRevoked
		}
		if err != nil {
			return nil, err
		}
	}
	out := &X509Connect{unitGeneration: unitGeneration, Device: connected, CredentialId: cred.ID, CredentialUpdatedAt: cred.UpdatedAt,
		RenewalPending: cred.CertificateRenewalPending, RenewalIssued: cred.CertificateRenewalPending}
	if !out.RenewalIssued && cred.Token == "pc-renew-"+fingerprint {
		var issued int64
		if err := api.RDB.DB(ctx).Model(&DeviceCertificateRenewal{}).
			Where("id = ? AND device_id = ? AND tenant_id = ?", cred.ID, dev.ID, cred.TenantId).Count(&issued).Error; err != nil {
			return nil, err
		}
		out.RenewalIssued = issued != 0
	}
	var anchor DeviceTrustAnchor
	switch err := api.RDB.DB(ctx).Where("id = ?", *cred.TrustAnchorId).Take(&anchor).Error; {
	case err == nil:
		out.Anchor = &anchor
	case errors.Is(err, gorm.ErrRecordNotFound):
		// The anchor is gone: left nil, which the caller refuses like a disabled one.
	default:
		return nil, err
	}
	return out, nil
}
