// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	// TrustRevision moves with every change to what is trusted or proposed.
	TrustRevision int64
}

func (SamlConnection) TableName() string { return "iam_saml_connections" }

// CreateSamlConnection inserts a SAML connection, the tenant it serves and its settings
// together. The caller has checked that SAML is switched on. The base row stays disabled for
// good (the database refuses anything else), which is what keeps a pod that does not know the
// protocol from using it.
func (s *Store) CreateSamlConnection(ctx context.Context, c *IdpConnection, settings *SamlConnection) error {
	if c.Kind != IdpKindTenant {
		return fmt.Errorf("%w: a SAML connection serves a tenant", ErrInvalidIdpConnection)
	}
	c.Protocol, c.EmailClaim, c.SessionMaxAgeSeconds = IdpProtocolSaml, "email", DefaultSessionMaxAgeSeconds
	return s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// Held through commit, so a purge cannot begin and count nothing in between.
		var tenant Tenant
		err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").
			Where("token = ? AND purge_state = ?", settings.TenantId, PurgeActive).First(&tenant).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: %q", ErrUnknownTenant, settings.TenantId)
		}
		if err != nil {
			return err
		}
		if err := tx.Create(c).Error; err != nil {
			return err
		}
		if err := tx.Create(&IdpConnectionTenant{ConnectionID: c.ID, TenantId: settings.TenantId}).Error; err != nil {
			return err
		}
		settings.ConnectionID, settings.TenantIncarnation, settings.TrustRevision = c.ID, tenant.ID, 1
		return tx.Create(settings).Error
	})
}
