// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SQLite omits FOR from the SQL. Observe the requested lock and verify
// that the dependent write uses the very same transaction.
func TestSSOWritesHoldParentLocks(t *testing.T) {
	ctx := t.Context()
	s := newSsoStore(t)
	ssoTenant(t, s, "acme")
	conn := ssoConnection(t, s, "okta", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, conn, []string{"acme"}))
	require.NoError(t, s.sys(ctx).Model(conn).Updates(map[string]any{
		"enabled": true, "discovery_approved_at": time.Now().UTC(),
	}).Error)
	id := ssoIdentity(t, s, "pat@example.com")
	link := &IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "pat"}
	require.NoError(t, s.CreateIdentityLink(ctx, link))
	role := Role{Scope: ScopeTenant, Token: "operator"}
	require.NoError(t, s.CreateRole(ctx, &role))

	db := s.sys(ctx)
	var parent, tenant gorm.ConnPool
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:parents", func(tx *gorm.DB) {
		lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if !ok {
			return
		}
		switch tx.Statement.Table {
		case "iam_idp_connection_tenants":
			require.Equal(t, "UPDATE", lock.Strength)
			parent = tx.Statement.ConnPool
		case "iam_tenants":
			require.Equal(t, "SHARE", lock.Strength)
			tenant = tx.Statement.ConnPool
		}
	}))
	var deleted, created bool
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:replace", func(tx *gorm.DB) {
		if tx.Statement.Table == "iam_idp_role_mappings" {
			require.NotNil(t, parent, "even an empty mapping set needs a lock before deletion")
			require.Same(t, parent, tx.Statement.ConnPool)
			deleted = true
		}
	}))
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:sync", func(tx *gorm.DB) {
		if tx.Statement.Table == "iam_memberships" {
			require.NotNil(t, tenant, "purge must wait for the membership insert")
			require.Same(t, tenant, tx.Statement.ConnPool)
			created = true
		}
	}))
	require.NoError(t, s.ReplaceIdpRoleMappings(ctx, conn.ID, "acme", []IdpRoleMapping{{GroupValue: "ops", RoleID: role.ID}}))
	require.True(t, deleted)
	changed, err := s.SyncManagedMembership(ctx, id.ID, "acme", conn.ID, link.ID, []Role{role})
	require.NoError(t, err)
	require.True(t, changed)
	require.True(t, created)
}
