// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import "time"

// IdpProtocol is the sign-in protocol a connection speaks.
type IdpProtocol string

const (
	IdpProtocolOidc IdpProtocol = "oidc"
	IdpProtocolSaml IdpProtocol = "saml"
)

// SamlConnection is what a SAML connection has beside its IdpConnection row, whose Issuer is
// the provider's entity ID. It serves exactly one tenant: the token together with the tenant
// row's id, so a tenant created later under the same token is a different one.
type SamlConnection struct {
	ConnectionID      uint `gorm:"primaryKey;autoIncrement:false"`
	TenantId          string
	TenantIncarnation uint
	CreatedAt         time.Time
	UpdatedAt         time.Time

	// SsoURL is the sign-in address a person approved; PendingSsoURL is one that metadata
	// proposed and nobody has approved. Only the first is ever used.
	SsoURL           string
	SsoURLApprovedAt *time.Time
	SsoURLApprovedBy string
	PendingSsoURL    string
	// Enabled is this connection's own switch. The one on the IdpConnection row stays off for
	// good, because that is the one an earlier pod reads.
	Enabled bool
	// AllowedAuthnContexts are the ways of authenticating at the provider that count here. An
	// empty list allows none.
	AllowedAuthnContexts []string `gorm:"serializer:json;not null;default:'[]'"`
	// TrustRevision moves with every change to what is trusted or proposed.
	TrustRevision int64
}

func (SamlConnection) TableName() string { return "iam_saml_connections" }

// SamlCertificateState is where one signing certificate stands. It moves only forward:
// staged, then active, then retired. A retired row is kept, because it is what stops the same
// certificate, or a new one around the same key, from coming back.
type SamlCertificateState string

const (
	SamlCertificateStaged  SamlCertificateState = "staged"
	SamlCertificateActive  SamlCertificateState = "active"
	SamlCertificateRetired SamlCertificateState = "retired"
)

// SamlCertificate is one signing certificate of a SAML connection's provider.
type SamlCertificate struct {
	ID           uint `gorm:"primarykey"`
	ConnectionID uint
	TenantId     string
	// Fingerprint is the hex SHA-256 of the certificate, KeyDigest that of its public key.
	Fingerprint string
	KeyDigest   string
	// Certificate is the PEM block.
	Certificate string
	NotBefore   time.Time
	NotAfter    time.Time
	State       SamlCertificateState
	StagedAt    time.Time
	StagedBy    string
	ConfirmedAt *time.Time
	ConfirmedBy string
	RetiredAt   *time.Time
	RetiredBy   string
}

func (SamlCertificate) TableName() string { return "iam_saml_certificates" }

// SamlAssertion is an assertion somebody signed in with, kept until its provider's own dates
// refuse it.
type SamlAssertion struct {
	ConnectionID uint   `gorm:"primaryKey;autoIncrement:false"`
	AssertionID  string `gorm:"primaryKey"`
	TenantId     string
	ExpiresAt    time.Time
}

func (SamlAssertion) TableName() string { return "iam_saml_assertions" }
