// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"gorm.io/gorm"
)

// ScimPath is where SCIM directories are served, below the service's own address.
const ScimPath = "/scim/v2"

// maxScimTokenDays is the longest a SCIM token can work. A provider's secret has to be replaced
// some day, and a token nobody remembers must not work for ever.
const maxScimTokenDays = 365

// ErrScimOff refuses a change that would open SCIM access while the Preview is switched off.
// Closing access is never refused for this reason.
var ErrScimOff error = &featureOffError{"SCIM directories are not switched on for this instance"}

// featureOffError refuses an operation of a Preview that is switched off on this instance.
type featureOffError struct{ msg string }

func (e *featureOffError) Error() string { return e.msg }

// Extensions is what a GraphQL client branches on.
func (e *featureOffError) Extensions() map[string]any {
	return map[string]any{"code": "FEATURE_SWITCHED_OFF"}
}

// SetScimPreview switches SCIM directories on.
func (m *Manager) SetScimPreview(on bool) { m.scimPreview = on }

// ScimPreview is whether the instance opted in to SCIM directories.
func (m *Manager) ScimPreview() bool { return m.scimPreview }

// scimWritable is the gate every operation that opens SCIM access passes first.
func (m *Manager) scimWritable() error {
	if !m.scimPreview {
		return ErrScimOff
	}
	if m.issuerUrl == "" {
		return ErrSsoNoPublicIssuer
	}
	return nil
}

// ScimEndpoint is the address a provider is given for a directory, or "" without a public one.
func ScimEndpoint(issuer string, directory uint) string {
	if issuer == "" {
		return ""
	}
	return fmt.Sprintf("%s%s/%d", strings.TrimRight(issuer, "/"), ScimPath, directory)
}

// ScimDirectoryDetail is a connection's directory as an operator sees it.
type ScimDirectoryDetail struct {
	iam.ScimDirectoryView
	Connection string
	Endpoint   string
}

// scimConnection resolves a connection of either protocol.
func (m *Manager) scimConnection(ctx context.Context, token string) (*iam.IdpConnection, error) {
	c, err := m.iam.IdpConnectionByToken(ctx, token)
	return c, idpWriteErr(err)
}

// ScimDirectory returns the directory of a connection, or iam.ErrScimNoDirectory. It answers with
// the Preview switched off too: whoever closes access has to see what is open.
func (m *Manager) ScimDirectory(ctx context.Context, token string) (*ScimDirectoryDetail, error) {
	c, err := m.scimConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	v, err := m.iam.ScimDirectoryOf(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	return &ScimDirectoryDetail{ScimDirectoryView: *v, Connection: c.Token, Endpoint: ScimEndpoint(m.issuerUrl, v.Directory.ID)}, nil
}

// openScim resolves a directory for an operation that opens access. seen is the directory the
// person decided about. The store then acts on that ID, which no other directory ever gets, so one
// that is replaced after this check is not touched either.
func (m *Manager) openScim(ctx context.Context, token string, seen uint) (*ScimDirectoryDetail, error) {
	if err := m.scimWritable(); err != nil {
		return nil, err
	}
	d, err := m.ScimDirectory(ctx, token)
	if err != nil {
		return nil, err
	}
	if d.Directory.ID != seen {
		return nil, iam.ErrScimStale
	}
	return d, nil
}

// scimRefusal says to an operator what the store says to nobody else.
func scimRefusal(err error) error {
	switch {
	case errors.Is(err, iam.ErrScimTokenLimit):
		return invalid("a SCIM directory has at most two tokens that work; revoke one first")
	case errors.Is(err, iam.ErrScimDenied):
		return invalid("SCIM needs a connection people can sign in through, for exactly one tenant, and that tenant must be enabled")
	case errors.Is(err, iam.ErrScimConflict):
		return invalid("the directory was changed at the same time; repeat the operation")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return iam.ErrScimNoDirectory
	}
	return err
}

func (m *Manager) auditScim(ctx context.Context, connection, tenant, what string) {
	m.recordAuthLabeled(ctx, rdb.AuditOpScimDirectoryChanged, actor(ctx), tenant, connection+" "+what)
}

// CreateScimDirectory gives a connection a directory for its one tenant. Nobody can write to it
// before it has a token, and it grants nothing before SetScimGrants.
func (m *Manager) CreateScimDirectory(ctx context.Context, token string) (*ScimDirectoryDetail, error) {
	if err := m.scimWritable(); err != nil {
		return nil, err
	}
	c, err := m.scimConnection(ctx, token)
	if err != nil {
		return nil, err
	}
	d, err := m.iam.CreateScimDirectory(ctx, c.ID)
	if conflict.Is(err) {
		return nil, conflict.New("the connection already has a SCIM directory")
	}
	if err != nil {
		return nil, scimRefusal(err)
	}
	m.auditScim(ctx, c.Token, d.TenantId, "directory created")
	return m.ScimDirectory(ctx, token)
}

// IssueScimToken returns a new token's id and, this once, its value. The value is kept nowhere:
// not in the database, the journal or the log.
func (m *Manager) IssueScimToken(ctx context.Context, token string, seen uint, days int32) (uint, string, error) {
	d, err := m.openScim(ctx, token, seen)
	if err != nil {
		return 0, "", err
	}
	if days < 1 || days > maxScimTokenDays {
		return 0, "", invalid("a SCIM token works for 1 to %d days", maxScimTokenDays)
	}
	id, value, err := m.iam.IssueScimToken(ctx, m.secrets, d.Directory.ID, time.Duration(days)*24*time.Hour, actor(ctx))
	if err != nil {
		return 0, "", scimRefusal(err)
	}
	m.auditScim(ctx, d.Connection, d.Directory.TenantId, fmt.Sprintf("token %d issued for %d days", id, days))
	return id, value, nil
}

// RevokeScimToken ends a token of the connection's directory at once. It reports false when there
// is none with that id that works.
func (m *Manager) RevokeScimToken(ctx context.Context, token string, id uint) (bool, error) {
	d, err := m.ScimDirectory(ctx, token)
	if err != nil {
		return false, err
	}
	err = m.iam.RevokeScimToken(ctx, d.Directory.ID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	m.auditScim(ctx, d.Connection, d.Directory.TenantId, fmt.Sprintf("token %d revoked", id))
	return true, nil
}

// SetScimGrants says who decides the tenant's roles: the directory's groups, or the sign-ins.
func (m *Manager) SetScimGrants(ctx context.Context, token string, seen uint, on bool) (*ScimDirectoryDetail, error) {
	d, err := m.openScim(ctx, token, seen)
	if err != nil {
		return nil, err
	}
	what := "grants from the directory switched off"
	if on {
		what = "grants from the directory switched on"
	}
	if err := m.iam.SetScimGrants(ctx, d.Directory.ID, on); err != nil {
		// Its earlier pages are committed, so the journal says that it was begun.
		m.auditScim(ctx, d.Connection, d.Directory.TenantId, what+", not finished")
		return nil, scimRefusal(err)
	}
	m.auditScim(ctx, d.Connection, d.Directory.TenantId, what)
	return m.ScimDirectory(ctx, token)
}

// DeleteScimDirectory deletes a connection's directory for good. confirm is the connection's token
// or its name, given again by the person, and seen the directory they decided about.
func (m *Manager) DeleteScimDirectory(ctx context.Context, token string, seen uint, confirm string) (bool, error) {
	c, err := m.scimConnection(ctx, token)
	if err != nil {
		return false, err
	}
	if confirm != c.Token && confirm != c.Name {
		return false, invalid("to delete the SCIM directory, confirm with the ID or the name of its connection")
	}
	d, err := m.iam.DeleteScimDirectory(ctx, c.ID, seen)
	if errors.Is(err, iam.ErrScimNoDirectory) || errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	m.auditScim(ctx, c.Token, d.TenantId, "directory deleted")
	return true, nil
}
