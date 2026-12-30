// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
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
	// EntityID is the provider's entity ID, fixed for good: another provider is another
	// connection.
	EntityID string
}

// CreateSamlConnection creates a connection that trusts nothing yet, so nothing can sign in
// through it.
func (m *Manager) CreateSamlConnection(ctx context.Context, in SamlConnectionInput) error {
	if err := m.samlWritable(); err != nil {
		return err
	}
	if err := core.ValidateToken(in.Token); err != nil {
		return invalid("the token %q is not a valid token", in.Token)
	}
	if err := core.ValidateToken(in.Tenant); err != nil {
		return invalid("%q is not a valid tenant token", in.Tenant)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 256 || in.EntityID == "" || len(in.EntityID) > 512 {
		return invalid("a name (up to 256 characters) and the provider's entity ID (up to 512) are required")
	}
	return m.iam.CreateSamlConnection(ctx,
		&iam.IdpConnection{Token: in.Token, Name: name, Kind: iam.IdpKindTenant, Issuer: in.EntityID},
		&iam.SamlConnection{TenantId: in.Tenant})
}
