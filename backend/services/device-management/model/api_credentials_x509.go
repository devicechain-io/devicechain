// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/pem"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// createX509Credential creates an X509_CERTIFICATE credential on an already resolved device.
//
// Everything about the credential is derived from the certificate, so none of it is a caller's
// to get wrong or to forge:
//   - the id is the hex SHA-256 of the leaf DER (a caller-supplied id is refused);
//   - the expiry is the earliest notAfter over the verified chain (a caller-supplied one is
//     refused), which the connect path also clamps the session to;
//   - the chain is verified NOW against the named anchor, which must be enabled, so a stored
//     row that could never authenticate does not exist.
//
// The text holds the device's certificate first, then any intermediates that link it to the
// anchor. Only the leaf is stored (the device presents its intermediates at connect).
func (api *Api) createX509Credential(ctx context.Context, device *Device, generation uint, request *DeviceCredentialCreateRequest) (*DeviceCredential, error) {
	if request.CredentialId != "" {
		return nil, identity.InvalidAnchor("credentialId is computed from the certificate and must be omitted for %s", CredentialX509Certificate)
	}
	if request.CredentialValue != nil && *request.CredentialValue != "" {
		return nil, identity.InvalidAnchor("credentialValue does not apply to %s", CredentialX509Certificate)
	}
	if request.ExpiresAt != nil {
		return nil, identity.InvalidAnchor("expiresAt is the certificate chain's and cannot be set for %s", CredentialX509Certificate)
	}
	anchorToken := identity.TrimmedToken(request.TrustAnchorToken)
	if anchorToken == "" {
		return nil, identity.InvalidAnchor("trustAnchorToken is required for %s", CredentialX509Certificate)
	}
	if request.CertificatePem == nil || *request.CertificatePem == "" {
		return nil, identity.InvalidAnchor("certificatePem is required for %s", CredentialX509Certificate)
	}
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, err
	}
	_, presented, err := x509trust.ParseCertificates(*request.CertificatePem)
	if err != nil {
		return nil, identity.InvalidAnchor("certificatePem: %v", err)
	}
	if len(presented) == 0 || len(presented) > x509trust.MaxPresentedCerts {
		return nil, identity.InvalidAnchor("certificatePem must hold the device certificate and at most %d intermediates",
			x509trust.MaxPresentedCerts-1)
	}

	anchor, err := api.trustAnchorByToken(ctx, anchorToken)
	if err != nil {
		return nil, err
	}
	if err := identity.RequireUsableAnchor(anchor); err != nil {
		return nil, err
	}
	anchorCert, err := anchor.Certificate()
	if err != nil {
		return nil, err
	}
	verified, err := x509trust.VerifyClientChain(anchorCert, presented, time.Now())
	if err != nil {
		return nil, identity.InvalidAnchor("the certificate does not chain to trust anchor %q: %s", anchorToken, x509trust.ReasonOf(err))
	}

	leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: verified.Leaf.Raw}))
	created := &DeviceCredential{
		DeviceCredential: identity.DeviceCredential{
			TokenReference: rdb.TokenReference{Token: request.Token},
			MetadataEntity: rdb.MetadataEntity{Metadata: metadataJSON},
			DeviceId:       device.ID,
			CredentialType: string(CredentialX509Certificate),
			CredentialId:   verified.Fingerprint,
			TrustAnchorId:  &anchor.ID,
			CertificatePem: sql.NullString{String: leafPEM, Valid: true},
			Enabled:        request.Enabled,
			ExpiresAt:      sql.NullTime{Time: verified.NotAfter, Valid: true},
		},
		Device: device,
	}
	insert := func(tx *gorm.DB) error {
		// The anchor is held FOR SHARE from here to the commit and re-checked: it was read, and
		// the chain verified, before this transaction, and a disable or a delete since then must
		// not be missed. Anchor first, then a nonblocking device lock.
		locked, err := identity.LockTrustAnchorShareByToken(tx, anchorToken)
		if err != nil {
			return err
		}
		if locked.ID != anchor.ID || locked.FingerprintSha256 != anchor.FingerprintSha256 {
			return identity.InvalidAnchor("trust anchor %q changed while the credential was being created; try again", anchorToken)
		}
		if err := identity.RequireUsableAnchor(locked); err != nil {
			return err
		}
		// The device is locked so the count below is the count the insert lands on.
		// Anchor first: yield to a device-first move or withdrawal.
		if err := tx.Clauses(clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"}).Select("id").First(&Device{}, device.ID).Error; err != nil {
			return err
		}
		if err := admitLockedUnit(tx, device.ID, generation); err != nil {
			return err
		}
		n, err := countX509Credentials(tx, device.ID)
		if err != nil {
			return err
		}
		if n >= MaxX509CredentialsPerDevice {
			return identity.InvalidAnchor("device %q already holds %d certificate credentials, the most it may hold; remove one first",
				device.Token, n)
		}
		created.ReplacementGeneration = &generation
		if err := tx.Omit("Device").Create(created).Error; err != nil {
			return err
		}
		// The unique pin insert can wait for a concurrent retirement to remove the
		// old pin. Recheck after that wait while the new pin can still roll back.
		if err := refuseRetiredCertificate(tx, device.TenantId, verified.Fingerprint); err != nil {
			return err
		}
		// The path it was created through, for a later revocation to find its sessions by. A
		// hint, in the credential's own transaction so a credential never exists without it.
		return identity.WriteChainLinks(tx, created.ID, anchor.ID, verified.Chain)
	}
	// Yield without holding the anchor. Concurrent creates can still fill
	// the available slots, but retries cannot follow a swap or recreation.
	for attempt := 0; ; attempt++ {
		err = api.RDB.DB(ctx).Transaction(insert)
		if !rdb.IsLockNotAvailable(err) || attempt == 5 || created.ID != 0 {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After((2 * time.Millisecond) << attempt):
		}
	}
	if rdb.IsLockNotAvailable(err) {
		return nil, &DeviceBusyError{Token: device.Token}
	}
	if err != nil {
		return nil, identity.ReferenceToNotFound(err, anchorToken)
	}
	return created, nil
}

// DeviceBusyError is certificate creation's refusal when device-first writers held the
// device through every one of its bounded NOWAIT attempts. Nothing was written. It is served
// as the existing retryable stale-write refusal (code STALE_WRITE), never INVALID_VALUE: the
// request is valid and the same request may succeed when repeated.
type DeviceBusyError struct{ Token string }

func (e *DeviceBusyError) Error() string {
	return fmt.Sprintf("device %q is busy; retry certificate creation", e.Token)
}

// Extensions carries the stale-write code, so a GraphQL client branches on it, not on prose.
func (e *DeviceBusyError) Extensions() map[string]any {
	return rdb.NewStaleWriteError("device").Extensions()
}
