// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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
	// good, because that is the one an earlier pod reads. Nothing sets this one yet.
	Enabled bool
	// AllowedAuthnContexts are the ways of authenticating at the provider that count here. An
	// empty list allows none. Nothing sets it yet.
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

// SamlProposal is what a provider's metadata says. Nothing in it is trusted by being stored.
type SamlProposal struct {
	EntityID     string
	SsoURL       string
	Certificates []SamlCertificate
}

// CreateSamlConnection inserts a SAML connection, the tenant it serves, its settings and what
// its provider's metadata proposes, together, and seals the connection's own signing key where an
// OpenID Connect connection has its client secret, so that deleting the connection deletes it. Nothing proposed is trusted yet. The caller has
// checked that SAML is switched on. The base row stays disabled for good (the database refuses
// anything else), which is what keeps a pod that does not know the protocol from using it.
func (s *Store) CreateSamlConnection(ctx context.Context, store secrets.SecretStore, key []byte, c *IdpConnection, settings *SamlConnection, p SamlProposal, by string) (*SamlDetail, error) {
	if c.Kind != IdpKindTenant {
		return nil, fmt.Errorf("%w: a SAML connection serves a tenant", ErrInvalidIdpConnection)
	}
	if store == nil || len(key) == 0 {
		return nil, errors.New("a SAML connection needs a signing key and the secret store to seal it in")
	}
	c.Issuer = p.EntityID
	c.Protocol, c.EmailClaim, c.SessionMaxAgeSeconds = IdpProtocolSaml, "email", DefaultSessionMaxAgeSeconds
	var d *SamlDetail
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		incarnation, err := holdLiveTenant(tx, settings.TenantId)
		if err != nil {
			return err
		}
		if err := tx.Create(c).Error; err != nil {
			if rdb.IsUniqueViolation(err) {
				return fmt.Errorf("%w: the token %q is already used by another identity provider connection", ErrInvalidIdpConnection, c.Token)
			}
			return err
		}
		sealed, err := secrets.BindTx(store, tx)
		if err != nil {
			return err
		}
		if err := sealed.Put(ctx, IdpConnectionSecretRef(c.ID), key); err != nil {
			return err
		}
		if err := tx.Create(&IdpConnectionTenant{ConnectionID: c.ID, TenantId: settings.TenantId}).Error; err != nil {
			return err
		}
		settings.ConnectionID, settings.TenantIncarnation, settings.TrustRevision = c.ID, incarnation, 1
		if err := tx.Create(settings).Error; err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if _, err = proposeSamlTrust(tx, &samlTrust{settings: *settings, now: now}, p, by); err != nil {
			return err
		}
		d, err = readSamlDetail(tx, c.ID, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// holdLiveTenant keeps a tenant from being deleted until the caller's transaction ends, and
// returns its row's id. A deletion already begun is ErrUnknownTenant. So nothing new is trusted
// for a tenant once its deletion has begun, and the erasure that follows meets no such writer.
func holdLiveTenant(tx *gorm.DB, token string) (uint, error) {
	var tenant Tenant
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").
		Where("token = ? AND purge_state = ?", token, PurgeActive).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, fmt.Errorf("%w: %q", ErrUnknownTenant, token)
	}
	return tenant.ID, err
}
