// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"time"

	"gorm.io/gorm"
)

// verifyOriginalRenewalSchema checks the frozen migration's column projections
// without reading any tenant rows. Each snapshot is named for its table, so the
// naming strategy resolves it; no statement here names a table as a string.
func verifyOriginalRenewalSchema(tx *gorm.DB) error {
	// The projection of each original renewal table at 20270111090000, declared
	// here so each shadows the package-level snapshot of the same name (those
	// are the baseline or later shapes) and the naming strategy resolves the
	// table from the type name. The executable DDL is frozen in NewX509RenewalSchema.
	type provisioningProfile struct {
		X509RenewalEnabled      bool
		X509RenewalGraceSeconds int32
		X509RetireOnFirstUse    bool
	}

	type deviceCredential struct {
		CertificateRenewalPending bool
	}

	type devicePastRevokedSerial struct {
		TenantId      string
		TrustAnchorId uint64
		IssuerKey     string
		IssuerName    string
		Serial        string
	}

	type deviceCertificateRenewal struct {
		ID                      uint64
		TenantId                string
		DeviceId                uint64
		PredecessorCredentialId uint64
		PredecessorToken        string
		ReplacementToken        string
		PredecessorFingerprint  string
		ReplacementFingerprint  string
		PredecessorExpiresAt    time.Time
		TrustAnchorId           uint64
		PredecessorIssuerKey    string
		PredecessorIssuerName   string
		PredecessorSerial       string
		CreatedAt               time.Time
		RetireOnFirstUse        bool
		FirstUsedAt             sql.NullTime
		RetiredAt               sql.NullTime
		SupersededAt            sql.NullTime
	}

	type pendingCertificateRetirementKick struct {
		TenantId    string
		DeviceToken string
		Origin      uint64
		Generation  int64
		RequestedAt time.Time
		NotBefore   sql.NullTime
	}
	for _, snapshot := range []any{
		&provisioningProfile{},
		&deviceCredential{},
		&devicePastRevokedSerial{},
		&deviceCertificateRenewal{},
		&pendingCertificateRetirementKick{},
	} {
		if err := tx.Session(&gorm.Session{QueryFields: true}).Limit(0).Find(snapshot).Error; err != nil {
			return err
		}
	}
	return nil
}
