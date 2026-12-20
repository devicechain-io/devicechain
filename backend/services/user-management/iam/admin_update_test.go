// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The store receives an already folded copy. Interleave a committed change
// or hard delete after the read and before it reaches the store.
func testLoadedEdit[T any](t *testing.T, seed T, change func(*T), save func(*Store, context.Context, *T) error) {
	t.Helper()
	for _, action := range []string{"edit", "delete"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			s := NewStore(&rdb.RdbManager{Database: putest.NewSQLiteDB(t, new(T))})
			db := s.sys(ctx)
			row := seed
			require.NoError(t, db.Create(&row).Error)
			var stale T
			require.NoError(t, db.First(&stale).Error)
			change(&stale)
			if action == "delete" {
				require.NoError(t, db.Unscoped().Delete(&row).Error)
				err := save(s, ctx, &stale)
				var count int64
				require.NoError(t, db.Unscoped().Model(new(T)).Count(&count).Error)
				require.Zero(t, count, "update resurrected a deleted row (err=%v)", err)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				return
			}
			// The concurrent writer's version is set explicitly: a coarse test clock (Windows)
			// would otherwise give it the same updated_at as the read, which no real writer
			// on PostgreSQL's microsecond clock does.
			require.NoError(t, db.Model(&row).Updates(map[string]any{
				"name": "winner", "updated_at": time.Now().Add(time.Hour),
			}).Error)
			err := save(s, ctx, &stale)
			var name string
			require.NoError(t, db.Model(&row).Select("name").Scan(&name).Error)
			require.Equal(t, "winner", name)
			var conflict *rdb.StaleWriteError
			require.ErrorAs(t, err, &conflict)
			require.Equal(t, "STALE_WRITE", conflict.Extensions()["code"])
		})
	}
}

func TestUpdateOAuthClientFromLoadedCopy(t *testing.T) {
	testLoadedEdit(t, OAuthClient{ClientId: "client", Enabled: true},
		func(c *OAuthClient) { c.Scopes = []string{"read"} }, (*Store).UpdateOAuthClient)
}

func TestUpdateIdpConnectionFromLoadedCopy(t *testing.T) {
	testLoadedEdit(t, IdpConnection{Token: "idp", Kind: IdpKindTenant, Name: "before"},
		func(c *IdpConnection) { c.GroupsClaim = "groups" },
		func(s *Store, ctx context.Context, c *IdpConnection) error {
			return s.UpdateIdpConnection(ctx, c, "GroupsClaim")
		})
}

func TestUpdateRoleFromLoadedCopy(t *testing.T) {
	testLoadedEdit(t, Role{Scope: ScopeSystem, Token: "ops"},
		func(r *Role) { r.Authorities = []string{"role:read"} }, (*Store).UpdateRole)
}

func TestUpdateOAuthClientCannotUndoDisable(t *testing.T) {
	ctx := context.Background()
	db := putest.NewSQLiteDB(t, &OAuthClient{})
	frozen := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	db.NowFunc = func() time.Time { return frozen }
	s := NewStore(&rdb.RdbManager{Database: db})
	c := &OAuthClient{ClientId: "client", Enabled: true}
	require.NoError(t, s.CreateOAuthClient(ctx, c))
	stale, err := s.OAuthClientByClientId(ctx, c.ClientId)
	require.NoError(t, err)
	require.NoError(t, s.SetOAuthClientEnabled(ctx, c, false))
	stale.Name.String, stale.Name.Valid = "rename", true
	err = s.UpdateOAuthClient(ctx, stale)
	stored, readErr := s.OAuthClientByClientId(ctx, c.ClientId)
	require.NoError(t, readErr)
	require.False(t, stored.Enabled)
	var conflict *rdb.StaleWriteError
	require.ErrorAs(t, err, &conflict)
}

func TestSetIdpClientSecretRefOnlyWritesReference(t *testing.T) {
	ctx := context.Background()
	s := NewStore(&rdb.RdbManager{Database: putest.NewSQLiteDB(t, &IdpConnection{})})
	c := ssoConnection(t, s, "idp", IdpKindTenant)
	stale := *c
	c.Name = "winner"
	require.NoError(t, s.UpdateIdpConnection(ctx, c, "Name"))
	require.NoError(t, s.SetIdpClientSecretRef(ctx, &stale, "ref"))
	after, err := s.IdpConnectionByToken(ctx, c.Token)
	require.NoError(t, err)
	require.Equal(t, "winner", after.Name)
	require.Equal(t, "ref", after.ClientSecretRef)
	require.NoError(t, s.sys(ctx).Delete(c).Error)
	require.ErrorIs(t, s.SetIdpClientSecretRef(ctx, &stale, "late"), gorm.ErrRecordNotFound)
}

// Each IdP operation writes the fields it names and nothing else, even when the copy it
// writes from carries other in-memory changes.
func TestUpdateIdpConnectionWritesOnlyNamedFields(t *testing.T) {
	ctx := context.Background()
	s := NewStore(&rdb.RdbManager{Database: putest.NewSQLiteDB(t, &IdpConnection{})})
	c := ssoConnection(t, s, "idp", IdpKindTenant)
	c.Name, c.GroupsClaim, c.JitEnabled = "renamed", "groups", true
	require.NoError(t, s.UpdateIdpConnection(ctx, c, "Name"))
	after, err := s.IdpConnectionByToken(ctx, "idp")
	require.NoError(t, err)
	require.Equal(t, "renamed", after.Name)
	require.Empty(t, after.GroupsClaim, "a field the write did not name was written")
	require.False(t, after.JitEnabled, "a field the write did not name was written")

	// Naming nothing, an unknown field, or a column with a writer of its own fails loudly.
	for _, fields := range [][]string{nil, {"Nope"}, {"Issuer"}, {"ClientSecretRef"}, {"DiscoverySnapshot"}, {"Token"}} {
		require.Error(t, s.UpdateIdpConnection(ctx, after, fields...), "fields %v", fields)
	}
}

// An approval names the fingerprint the administrator was shown. A refresh that replaced the
// snapshot after the approval's read must refuse the approval, never let it approve a
// snapshot nobody reviewed.
func TestApprovalRefusedAfterConcurrentSnapshotReplacement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		legacy bool
	}{
		{name: "refresh"},
		{name: "legacy refresh", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := putest.NewSQLiteDB(t, &IdpConnection{})
			frozen := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
			db.NowFunc = func() time.Time { return frozen }
			s := NewStore(&rdb.RdbManager{Database: db})
			c := &IdpConnection{Token: "idp", Name: "IdP", Kind: IdpKindTenant, Issuer: "https://idp.example",
				DiscoverySnapshot: &DiscoverySnapshot{Issuer: "https://idp.example", AuthorizationEndpoint: "https://idp.example/auth"}}
			require.NoError(t, s.CreateIdpConnection(ctx, c))
			approving, err := s.IdpConnectionByToken(ctx, c.Token)
			require.NoError(t, err)
			refreshing, err := s.IdpConnectionByToken(ctx, c.Token)
			require.NoError(t, err)
			refreshing.DiscoverySnapshot = &DiscoverySnapshot{Issuer: c.Issuer, AuthorizationEndpoint: "https://elsewhere.example/auth"}
			fields := []string{"DiscoverySnapshot", "DiscoveryApprovedAt", "DiscoveryApprovedBy"}
			if tc.legacy {
				// An old pod stamps the update from its clock, which can repeat the loaded version.
				require.NoError(t, s.sys(ctx).Model(&IdpConnection{ID: c.ID}).Select(fields).Updates(refreshing).Error)
			} else {
				// A refresh loaded before an intervening edit must advance past that edit's version.
				approving.Name = "renamed during refresh"
				require.NoError(t, s.UpdateIdpConnection(ctx, approving, "Name"))
				approving, err = s.IdpConnectionByToken(ctx, c.Token)
				require.NoError(t, err)
				require.NoError(t, s.UpdateIdpConnectionFields(ctx, refreshing, fields...))
			}

			readVersion := approving.UpdatedAt
			now := readVersion.Add(time.Second)
			approving.DiscoveryApprovedAt, approving.DiscoveryApprovedBy = &now, "admin"
			err = s.UpdateIdpConnection(ctx, approving, "DiscoveryApprovedAt", "DiscoveryApprovedBy")
			var conflict *rdb.StaleWriteError
			require.ErrorAs(t, err, &conflict)
			after, err := s.IdpConnectionByToken(ctx, c.Token)
			require.NoError(t, err)
			require.Nil(t, after.DiscoveryApprovedAt, "an unreviewed snapshot was approved")
			require.Equal(t, refreshing.DiscoverySnapshot, after.DiscoverySnapshot)
			if tc.legacy {
				require.True(t, after.UpdatedAt.Equal(readVersion), "the legacy writer must reproduce the version collision")
			} else {
				require.True(t, after.UpdatedAt.After(readVersion), "the refresh must advance beyond the latest version")
				require.Equal(t, approving.Name, after.Name)
			}
		})
	}
}
