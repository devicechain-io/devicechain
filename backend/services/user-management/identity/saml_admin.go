// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"gorm.io/gorm"
)

// ErrSamlOff refuses a change that would add SAML trust while the Preview is switched off.
// Withdrawing trust is never refused for this reason.
var ErrSamlOff error = &featureOffError{"SAML connections are not switched on for this instance"}

// SetSamlPreview switches SAML connections on. Off, the default, none can be created and none
// can gain trust.
//
// 🔴 SWITCH IT ON ONLY ONCE EVERY POD RUNS A RELEASE THAT KNOWS SAML. A pod of an earlier release
// cannot sign anybody in through a SAML row, because of the shape the database holds that row to
// (schema.NewSamlMigration). But it takes the row for a disabled OpenID Connect connection, and
// its administration can still change or delete it: a tenant change made there removes the
// connection's whole SAML trust. Pods of this release refuse those operations (ErrIdpNotOidc).
func (m *Manager) SetSamlPreview(on bool) { m.samlPreview = on }

// SamlPreview is whether the instance opted in to SAML connections.
func (m *Manager) SamlPreview() bool { return m.samlPreview }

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
	key, err := newSamlSigningKey(in.Token, m.clock())
	if err != nil {
		return nil, err
	}
	conn := &iam.IdpConnection{Token: in.Token, Name: name, Kind: iam.IdpKindTenant}
	d, err := m.iam.CreateSamlConnection(ctx, m.secrets, key, conn, &iam.SamlConnection{TenantId: in.Tenant}, *proposal, actor(ctx))
	if err != nil {
		return nil, err
	}
	m.auditSaml(ctx, d, "created")
	return d, nil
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
	return m.changeSaml(ctx, token, "metadata imported", func(id uint) (*iam.SamlDetail, bool, error) {
		return m.iam.ProposeSamlTrust(ctx, id, *proposal, actor(ctx))
	})
}

// ApproveSamlEndpoint approves the sign-in address the administrator reviewed.
func (m *Manager) ApproveSamlEndpoint(ctx context.Context, token, ssoURL string, revision int64) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "sign-in address approved: "+samlURLLabel(ssoURL), func(id uint) (*iam.SamlDetail, bool, error) {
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
	return m.changeSaml(ctx, token, "certificate confirmed: "+fp, func(id uint) (*iam.SamlDetail, bool, error) {
		return m.iam.ConfirmSamlCertificate(ctx, id, fp, revision, actor(ctx))
	})
}

// RetireSamlCertificate withdraws a certificate for good. It works with the Preview switched
// off as well: nothing may stand in the way of withdrawing trust, not even that this was the
// last way into a tenant that requires single sign-on. A superuser gets in there regardless.
func (m *Manager) RetireSamlCertificate(ctx context.Context, token, fingerprint string) (*iam.SamlDetail, error) {
	fp, err := samlFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "certificate retired: "+fp, func(id uint) (*iam.SamlDetail, bool, error) {
		return m.iam.RetireSamlCertificate(ctx, id, fp, actor(ctx))
	})
}

// maxSamlAuthnContexts bounds how many ways of authenticating a connection accepts.
const maxSamlAuthnContexts = 16

// SetSamlAuthnContexts replaces the ways of authenticating at the provider that count here. An
// empty list is refused: it would let nobody in while the connection still looks switched on.
func (m *Manager) SetSamlAuthnContexts(ctx context.Context, token string, contexts []string, revision int64) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	var kept []string
	for _, c := range contexts {
		if c == "" || len(c) > maxSamlAuthnContext || strings.ContainsFunc(c, notInIdentifier) {
			return nil, invalid("a way of authenticating is an identifier of up to %d characters, without spaces", maxSamlAuthnContext)
		}
		if !slices.Contains(kept, c) {
			kept = append(kept, c)
		}
	}
	if len(kept) == 0 || len(kept) > maxSamlAuthnContexts {
		return nil, invalid("between 1 and %d ways of authenticating are required", maxSamlAuthnContexts)
	}
	return m.changeSaml(ctx, token, "ways of authenticating set: "+strings.Join(kept, " "), func(id uint) (*iam.SamlDetail, bool, error) {
		return m.iam.SetSamlAuthnContexts(ctx, id, kept, revision)
	})
}

// EnableSamlConnection lets people sign in through the connection.
func (m *Manager) EnableSamlConnection(ctx context.Context, token string, revision int64) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "enabled", func(id uint) (*iam.SamlDetail, bool, error) {
		return m.iam.EnableSaml(ctx, id, revision)
	})
}

// DisableSamlConnection stops sign-ins through the connection and ends the ones it let in at
// their next exchange. Refused while it is the only way into a tenant that requires single
// sign-on, as for an OpenID Connect connection.
func (m *Manager) DisableSamlConnection(ctx context.Context, token string) (*iam.SamlDetail, error) {
	d, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := m.refuseStrandingEnforcedTenants(ctx, &d.Connection, nil); err != nil {
		return nil, err
	}
	return m.changeSaml(ctx, token, "disabled", func(id uint) (*iam.SamlDetail, bool, error) {
		return m.iam.DisableSaml(ctx, id)
	})
}

// DeleteSamlConnection removes a SAML connection and everything attached to it. Idempotent.
// Refused on the same ground as DisableSamlConnection.
func (m *Manager) DeleteSamlConnection(ctx context.Context, token string) (bool, error) {
	d, err := m.SamlConnection(ctx, token)
	if errors.Is(err, ErrIdpNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := m.refuseStrandingEnforcedTenants(ctx, &d.Connection, nil); err != nil {
		return false, err
	}
	if err := m.iam.DeleteIdpConnection(ctx, m.secrets, &d.Connection); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	m.auditSaml(ctx, d, "deleted")
	return true, nil
}

// AddSamlDomain has people with an address in domain sent to this connection when they sign in by
// address. It admits nobody: whom a sign-in reaches is decided by the links alone.
func (m *Manager) AddSamlDomain(ctx context.Context, token, domain string) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	d, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	normal, err := m.assertDomain(ctx, &d.Connection, domain)
	if err != nil {
		return nil, err
	}
	m.auditSaml(ctx, d, "domain added: "+normal)
	return d, nil
}

// RemoveSamlDomain takes a domain from the connection. Idempotent.
func (m *Manager) RemoveSamlDomain(ctx context.Context, token, domain string) (*iam.SamlDetail, error) {
	d, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	normal, removed, err := m.withdrawDomain(ctx, &d.Connection, domain)
	if err != nil {
		return nil, err
	}
	if removed {
		m.auditSaml(ctx, d, "domain removed: "+normal)
	}
	return d, nil
}

// SetSamlRoleMappings replaces the roles the directory's groups grant in the connection's tenant.
// Only a directory names groups to a SAML connection: those an assertion lists are not read.
func (m *Manager) SetSamlRoleMappings(ctx context.Context, token string, mappings, expected []RoleMappingInput, acknowledgeFullAuthority bool) (*iam.SamlDetail, error) {
	if err := m.samlWritable(); err != nil {
		return nil, err
	}
	d, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	if d.Settings == nil {
		return nil, invalid("the connection's tenant is gone, so the connection can only be deleted")
	}
	if err := m.replaceRoleMappings(ctx, &d.Connection, d.Settings.TenantId, mappings, &expected, acknowledgeFullAuthority); err != nil {
		return nil, err
	}
	return d, nil
}

// SamlDomains returns a connection's domains, sorted.
func (m *Manager) SamlDomains(ctx context.Context, connectionID uint) ([]iam.IdpConnectionDomain, error) {
	return m.iam.ListIdpDomains(ctx, connectionID)
}

// SamlRoleMappings returns a connection's group-to-role mappings.
func (m *Manager) SamlRoleMappings(ctx context.Context, connectionID uint) ([]IdpRoleMappingDetail, error) {
	return m.roleMappingDetails(ctx, connectionID)
}

// samlURLLabel names an approved address in the journal without its query, which may carry
// something of the provider's that not every reader of the journal should see. The digest is of
// the whole address, so which one was approved can still be proved.
func samlURLLabel(raw string) string {
	digest := sha256.Sum256([]byte(raw))
	plain, _, _ := strings.Cut(raw, "?")
	return plain + " (SHA-256 of the full address " + hex.EncodeToString(digest[:]) + ")"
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

// changeSaml runs one change and audits it from what its own transaction read, and only if it
// changed something.
func (m *Manager) changeSaml(ctx context.Context, token, what string, change func(id uint) (*iam.SamlDetail, bool, error)) (*iam.SamlDetail, error) {
	found, err := m.SamlConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	d, changed, err := change(found.Connection.ID)
	if err != nil {
		return nil, idpWriteErr(err)
	}
	if changed {
		m.auditSaml(ctx, d, what)
	}
	return d, nil
}

func (m *Manager) auditSaml(ctx context.Context, d *iam.SamlDetail, what string) {
	tenant := ""
	if d.Settings != nil {
		tenant = d.Settings.TenantId
	}
	m.recordAuthLabeled(ctx, rdb.AuditOpSamlTrustChanged, actor(ctx), tenant, d.Connection.Token+" "+what)
}
