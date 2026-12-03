// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"time"

	"gorm.io/gorm"
)

// The projection of each original renewal table at 20270108090000. The
// executable DDL is frozen in NewX509RenewalSchema.
type x509RenewalProfileSnapshot struct {
	X509RenewalEnabled      bool
	X509RenewalGraceSeconds int32
	X509RetireOnFirstUse    bool
}

type x509RenewalCredentialSnapshot struct {
	CertificateRenewalPending bool
}

type x509PastRevokedSerialSnapshot struct {
	TenantId      string
	TrustAnchorId uint64
	IssuerKey     string
	IssuerName    string
	Serial        string
}

type x509CertificateRenewalSnapshot struct {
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

type x509RetirementKickSnapshot struct {
	TenantId    string
	DeviceToken string
	Origin      uint64
	Generation  int64
	RequestedAt time.Time
	NotBefore   sql.NullTime
}

// verifyOriginalRenewalSchema checks the frozen migration's column projections
// without reading any tenant rows.
func verifyOriginalRenewalSchema(tx *gorm.DB) error {
	for _, shape := range []struct {
		model    string
		snapshot any
	}{
		{"ProvisioningProfile", &x509RenewalProfileSnapshot{}},
		{"DeviceCredential", &x509RenewalCredentialSnapshot{}},
		{"DevicePastRevokedSerial", &x509PastRevokedSerialSnapshot{}},
		{"DeviceCertificateRenewal", &x509CertificateRenewalSnapshot{}},
		{"PendingCertificateRetirementKick", &x509RetirementKickSnapshot{}},
	} {
		if err := tx.Session(&gorm.Session{QueryFields: true}).
			Table(tx.NamingStrategy.TableName(shape.model)).Limit(0).Find(shape.snapshot).Error; err != nil {
			return err
		}
	}
	return nil
}
