// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"gorm.io/gorm"
)

// ErrSamlOff refuses a change that would add SAML trust while the Preview is switched off.
// Withdrawing trust is never refused for this reason.
var ErrSamlOff = errors.New("SAML connections are not switched on for this instance")

// SetSamlPreview switches SAML connections on. Off, the default, none can be created and none
// can gain trust.
//
// 🔑 IT IS NOT WHAT PROTECTS A ROLLING UPGRADE. A pod of an earlier release refuses a SAML
// row because of the shape the database holds that row to (schema.NewSamlMigration), so no
// census of the running pods has to pass before the first one is written; the migration, which
// every pod of this release runs before it serves, is the only thing that must be there.
func (m *Manager) SetSamlPreview(on bool) { m.samlPreview = on }

// samlWritable is the gate every operation that adds SAML state or trust passes first.
func (m *Manager) samlWritable() error {
	if !m.samlPreview {
		return ErrSamlOff
	}
	if m.issuerUrl == "" {
		return ErrSsoNoPublicIssuer
	}
	return nil
}

// SamlConnectionInput is the data to create a SAML connection.
type SamlConnectionInput struct {
	Token string
	Name  string
	// Tenant is the one tenant the connection serves, for good.
	Tenant string
	// Metadata is the provider's metadata document. Its entity ID is fixed for good: another
	// provider is another connection.
	Metadata string
}

// SamlConnections returns every SAML connection with its review detail.
func (m *Manager) SamlConnections(ctx context.Context) ([]iam.SamlDetail, error) {
	return m.iam.SamlConnections(ctx, "")
}

// SamlConnection returns one SAML connection, or ErrIdpNotFound. An OpenID Connect connection
// is not one.
func (m *Manager) SamlConnection(ctx context.Context, token string) (*iam.SamlDetail, error) {
	if token == "" {
		return nil, ErrIdpNotFound
	}
	found, err := m.iam.SamlConnections(ctx, token)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrIdpNotFound
	}
	return &found[0], nil
}

// CreateSamlConnection creates a connection from the provider's metadata. It trusts nothing
// yet: every certificate and the sign-in address wait for a person.
func (m *Manager) CreateSamlConnection(ctx context.Context, in SamlConnectionInput) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	if err := core.ValidateToken(in.Token); err != nil {
		return nil, invalid("the token %q is not a valid token", in.Token)
	}
	if err := core.ValidateToken(in.Tenant); err != nil {
		return nil, invalid("%q is not a valid tenant token", in.Tenant)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 256 {
		return nil, invalid("a name of up to 256 characters is required")
	}
	proposal, err := parseSamlMetadata(in.Metadata, m.clock())
	if err != nil {
		return nil, err
	}
	conn := &iam.IdpConnection{Token: in.Token, Name: name, Kind: iam.IdpKindTenant}
	if err := m.iam.CreateSamlConnection(ctx, conn, &iam.SamlConnection{TenantId: in.Tenant}, *proposal, actor(ctx)); err != nil {
		return nil, err
	}
	return m.samlChanged(ctx, in.Token, "created")
}

// ImportSamlMetadata reads the provider's metadata again, to pick up new certificates or a new
// sign-in address. What it finds waits for a person; what is trusted does not change.
func (m *Manager) ImportSamlMetadata(ctx context.Context, token, metadata string) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	proposal, err := parseSamlMetadata(metadata, m.clock())
	if err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "metadata imported", func(id uint) error {
		return m.iam.ProposeSamlTrust(ctx, id, *proposal, actor(ctx))
	})
}

// ApproveSamlEndpoint approves the sign-in address the administrator reviewed.
func (m *Manager) ApproveSamlEndpoint(ctx context.Context, token, ssoURL string, revision int64) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "sign-in address approved: "+ssoURL, func(id uint) error {
		return m.iam.ApproveSamlEndpoint(ctx, id, ssoURL, revision, actor(ctx))
	})
}

// ConfirmSamlCertificate makes a staged certificate trusted. The fingerprint is the person's
// answer, so it is asked for and never defaulted.
func (m *Manager) ConfirmSamlCertificate(ctx context.Context, token, fingerprint string, revision int64) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	fp, err := samlFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "certificate confirmed: "+fp, func(id uint) error {
		return m.iam.ConfirmSamlCertificate(ctx, id, fp, revision, actor(ctx))
	})
}

// RetireSamlCertificate withdraws a certificate for good. It works with the Preview switched
// off as well, like DeleteSamlConnection: nothing may stand in the way of withdrawing trust.
func (m *Manager) RetireSamlCertificate(ctx context.Context, token, fingerprint string) (*iam.SamlDetail, error) {
	fp, err := samlFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "certificate retired: "+fp, func(id uint) error {
		return m.iam.RetireSamlCertificate(ctx, id, fp, actor(ctx))
	})
}

// DeleteSamlConnection removes a SAML connection and everything attached to it. Idempotent.
func (m *Manager) DeleteSamlConnection(ctx context.Context, token string) (bool, error) {
	d, err := m.SamlConnection(ctx, token)
	if errors.Is(err, ErrIdpNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := m.iam.DeleteIdpConnection(ctx, m.secrets, &d.Connection); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	m.auditSaml(ctx, token, d.Settings, "deleted")
	return true, nil
}

// samlFingerprint accepts a SHA-256 fingerprint the way certificate tools print it, with
// colons or spaces and in either case.
func samlFingerprint(raw string) (string, error) {
	fp := strings.ToLower(strings.NewReplacer(":", "", " ", "").Replace(strings.TrimSpace(raw)))
	if b, err := hex.DecodeString(fp); err != nil || len(b) != sha256.Size {
		return "", invalid("a SHA-256 fingerprint is 64 hexadecimal digits")
	}
	return fp, nil
}

func (m *Manager) changeSaml(ctx context.Context, token, what string, change func(id uint) error) (*iam.SamlDetail, error) {
	d, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := change(d.Connection.ID); err != nil {
		return nil, idpWriteErr(err)
	}
	return m.samlChanged(ctx, token, what)
}

func (m *Manager) samlChanged(ctx context.Context, token, what string) (*iam.SamlDetail, error) {
	d, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	m.auditSaml(ctx, token, d.Settings, what)
	return d, nil
}

func (m *Manager) auditSaml(ctx context.Context, token string, settings *iam.SamlConnection, what string) {
	tenant := ""
	if settings != nil {
		tenant = settings.TenantId
	}
	m.recordAuthLabeled(ctx, rdb.AuditOpSamlTrustChanged, actor(ctx), tenant, token+" "+what)
}
