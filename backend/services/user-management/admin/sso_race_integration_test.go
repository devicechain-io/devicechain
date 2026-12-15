// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package admin

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Hold the first writer just past its decision. Release it when PostgreSQL
// shows the second writer waiting, or when an unlocked second writer slips
// through. In either case judge the committed results.
func raceWriters(t *testing.T, db *gorm.DB, afterDelete bool, park func(*gorm.DB) bool, first, second func(context.Context) error) (error, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	parked, release := make(chan struct{}), make(chan struct{})
	var stopped atomic.Bool
	hook := func(tx *gorm.DB) {
		if park(tx) && stopped.CompareAndSwap(false, true) {
			close(parked)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}
	if afterDelete {
		require.NoError(t, db.Callback().Delete().After("gorm:delete").Register("test:park", hook))
	} else {
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:park", hook))
	}
	a, b := make(chan error, 1), make(chan error, 1)
	go func() { a <- first(ctx) }()
	select {
	case <-parked:
	case err := <-a:
		t.Fatalf("first writer never parked: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { b <- second(ctx) }()
	require.Eventually(t, func() bool {
		var waiting bool
		return len(b) != 0 || db.WithContext(ctx).Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'
		)`).Scan(&waiting).Error == nil && waiting
	}, 10*time.Second, 10*time.Millisecond)
	close(release)
	return <-a, <-b
}

func postgresSSO(t *testing.T, e *planeEnv) (*iam.IdpConnection, iam.Role) {
	t.Helper()
	ctx := t.Context()
	db := e.db.WithContext(core.WithSystemContext(ctx))
	now := time.Now().UTC()
	conn := &iam.IdpConnection{Token: "acme-idp", Name: "acme", Kind: iam.IdpKindTenant, Enabled: true,
		Issuer: "https://idp.example.com", ClientID: "c", ClientSecretRef: "r", EmailClaim: "email",
		GroupsClaim: "groups", SessionMaxAgeSeconds: iam.DefaultSessionMaxAgeSeconds, DiscoveryApprovedAt: &now}
	require.NoError(t, db.Create(conn).Error)
	for _, tenant := range []string{"acme", "globex"} {
		require.NoError(t, db.Create(&iam.IdpConnectionTenant{ConnectionID: conn.ID, TenantId: tenant}).Error)
	}
	role, err := e.s.iam.CatalogueRoleByScopeToken(ctx, iam.ScopeTenant, "operator")
	require.NoError(t, err)
	return conn, *role
}

func TestPostgresConcurrentMappingReplacementIsWholeSet(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	conn, role := postgresSSO(t, e)
	replace := func(tenant, group string) func(context.Context) error {
		return func(ctx context.Context) error {
			return e.s.iam.ReplaceIdpRoleMappings(ctx, conn.ID, tenant, []iam.IdpRoleMapping{{GroupValue: group, RoleID: role.ID}})
		}
	}
	require.NoError(t, replace("globex", "sentinel")(t.Context()))
	a, b := raceWriters(t, e.db, true, func(tx *gorm.DB) bool {
		return tx.Statement.Table == "iam_idp_role_mappings"
	}, replace("acme", "first"), replace("acme", "second"))
	require.NoError(t, a)
	require.NoError(t, b)
	rows, err := e.s.iam.ListIdpRoleMappings(t.Context(), conn.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "acme", rows[0].Mapping.TenantId)
	require.Equal(t, "second", rows[0].Mapping.GroupValue)
	require.Equal(t, "globex", rows[1].Mapping.TenantId)
	require.Equal(t, "sentinel", rows[1].Mapping.GroupValue)
	for _, row := range rows {
		require.Equal(t, role.ID, row.Mapping.RoleID)
	}
}

func TestPostgresManagedMembershipSyncRacingTenantPurge(t *testing.T) {
	for _, first := range []string{"sync", "purge"} {
		t.Run(first+" first", func(t *testing.T) {
			e := newPostgresPlaneEnv(t)
			conn, role := postgresSSO(t, e)
			id := &iam.Identity{Email: "pat@acme.example", Enabled: true}
			require.NoError(t, e.s.iam.CreateIdentity(t.Context(), id))
			link := &iam.IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "pat", CreatedBy: "test"}
			require.NoError(t, e.s.iam.CreateIdentityLink(t.Context(), link))
			var changed, started bool
			syncMember := func(ctx context.Context) error {
				var err error
				changed, err = e.s.iam.SyncManagedMembership(ctx, id.ID, "acme", conn.ID, link.ID, []iam.Role{role})
				return err
			}
			purge := func(ctx context.Context) error {
				var err error
				started, err = e.s.DeleteTenant(ctx, "acme")
				return err
			}
			// Ignore the initial, advisory membership count outside the transaction.
			park := func(tx *gorm.DB) bool {
				_, inTx := tx.Statement.ConnPool.(gorm.TxCommitter)
				return inTx && ((first == "sync" && tx.Statement.Table == "iam_tenants") ||
					(first == "purge" && tx.Statement.Table == "iam_memberships"))
			}
			if first == "sync" {
				a, b := raceWriters(t, e.db, false, park, syncMember, purge)
				require.NoError(t, a)
				require.ErrorIs(t, b, ErrTenantHasMemberships)
			} else {
				a, b := raceWriters(t, e.db, false, park, purge, syncMember)
				require.NoError(t, a)
				require.NoError(t, b)
			}
			require.Equal(t, first == "sync", changed)
			require.Equal(t, first == "purge", started)
			n, err := e.s.iam.CountMembershipsInTenant(t.Context(), "acme")
			require.NoError(t, err)
			if changed {
				require.EqualValues(t, 1, n)
			} else {
				require.Zero(t, n)
			}
		})
	}
}
