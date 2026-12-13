// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The single sign-on membership sync against the writers it races, on a REAL PostgreSQL: the
// row locks that serialize them are dropped by SQLite, so only here can a test fail when one
// is removed. Each test holds one side's transaction open at the point the race needs, starts
// the other side, and checks that it WAITS rather than slipping past.
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=$PORT go test -tags integration -count=1 -run SsoPg ./iam/ -v
package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type ssoPgFixture struct {
	s      *Store
	sec    secrets.SecretStore
	db     *gorm.DB
	conn   *IdpConnection
	link   *IdentityLink
	id     *Identity
	role   Role
	tenant string
}

func newSsoPgFixture(t *testing.T) *ssoPgFixture {
	t.Helper()
	s, sec := newMfaPostgres(t)
	ctx := context.Background()
	db := s.sys(ctx)
	tier, err := s.TenantTierByToken(ctx, "silver")
	require.NoError(t, err)
	require.NoError(t, s.CreateTenant(ctx, &Tenant{Token: "acme", Enabled: true, TierID: tier.ID, PurgeState: PurgeActive}))
	approved := time.Now()
	conn := &IdpConnection{Token: "acme-idp", Name: "acme", Kind: IdpKindTenant, Enabled: true,
		Issuer: "https://idp.example.com", ClientID: "c", ClientSecretRef: "r", EmailClaim: "email",
		GroupsClaim: "groups", SessionMaxAgeSeconds: DefaultSessionMaxAgeSeconds, DiscoveryApprovedAt: &approved}
	require.NoError(t, db.Create(conn).Error)
	require.NoError(t, db.Create(&IdpConnectionTenant{ConnectionID: conn.ID, TenantId: "acme"}).Error)
	id := &Identity{Email: "pat@acme-corp.com", Enabled: true}
	require.NoError(t, s.CreateIdentity(ctx, id))
	link := &IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "sub-pat", CreatedBy: "test"}
	require.NoError(t, db.Create(link).Error)
	role := Role{Scope: ScopeTenant, Token: "ssopg-operator", Authorities: []string{"device:read"}}
	require.NoError(t, db.Create(&role).Error)
	return &ssoPgFixture{s: s, sec: sec, db: db, conn: conn, link: link, id: id, role: role, tenant: "acme"}
}

// enabledManaged counts the identity's enabled memberships the connection manages.
func (f *ssoPgFixture) enabledManaged(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.db.Model(&Membership{}).
		Where("identity_id = ? AND managed_by = ? AND enabled = ?", f.id.ID, f.conn.ID, true).Count(&n).Error)
	return n
}

// async runs fn in a goroutine and returns a channel with its error.
func async(fn func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	return done
}

// requireWaiting asserts that done has not completed: the side it belongs to is blocked on a lock.
func requireWaiting(t *testing.T, done <-chan error, what string) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s did not wait for the lock (returned %v)", what, err)
	case <-time.After(400 * time.Millisecond):
	}
}

func receive(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("still blocked after the other side committed")
		return nil
	}
}

// An unlink in flight: the sync waits on the link's row (FOR SHARE), then finds it gone and
// changes no membership.
func TestSsoPgSyncWaitsForAnUnlinkInFlight(t *testing.T) {
	f := newSsoPgFixture(t)
	ctx := context.Background()
	x := f.db.Begin()
	require.NoError(t, x.Error)
	require.NoError(t, x.Where("id = ?", f.link.ID).Delete(&IdentityLink{}).Error)

	done := async(func() error {
		_, err := f.s.SyncManagedMembership(ctx, f.id.ID, f.tenant, f.conn.ID, f.link.ID, []Role{f.role})
		return err
	})
	requireWaiting(t, done, "the sync")
	requireLockWaiter(t, f.db)
	require.NoError(t, x.Commit().Error)
	require.ErrorIs(t, receive(t, done), ErrIdentityLinkGone)
	require.Zero(t, f.enabledManaged(t), "a sync through a removed link granted a membership")
}

// A connection delete in flight, past its membership disable but before it removes the link:
// the sync must wait for it, not insert a grant the disable has already passed.
func TestSsoPgSyncWaitsForAConnectionDeleteInFlight(t *testing.T) {
	f := newSsoPgFixture(t)
	ctx := context.Background()
	x := f.db.Begin()
	require.NoError(t, x.Error)
	_, err := lockConnection(x, f.conn.ID, "UPDATE")
	require.NoError(t, err)
	require.NoError(t, x.Model(&Membership{}).Where("managed_by = ?", f.conn.ID).Update("enabled", false).Error)

	done := async(func() error {
		_, err := f.s.SyncManagedMembership(ctx, f.id.ID, f.tenant, f.conn.ID, f.link.ID, []Role{f.role})
		return err
	})
	requireWaiting(t, done, "the sync")
	requireLockWaiter(t, f.db)
	for _, model := range []any{&IdpConnectionTenant{}, &IdentityLink{}} {
		require.NoError(t, x.Where("connection_id = ?", f.conn.ID).Delete(model).Error)
	}
	require.NoError(t, x.Delete(&IdpConnection{}, "id = ?", f.conn.ID).Error)
	require.NoError(t, x.Commit().Error)
	require.ErrorIs(t, receive(t, done), ErrIdentityLinkGone)
	require.Zero(t, f.enabledManaged(t), "a grant slipped in behind the connection delete")
}

// A sync in flight that has inserted the first managed membership: the connection delete and
// the tenant-set replacement wait for it, and then disable the grant it made.
func TestSsoPgConnectionWritersWaitForASyncInFlight(t *testing.T) {
	for name, write := range map[string]func(f *ssoPgFixture) error{
		"delete": func(f *ssoPgFixture) error {
			return f.s.DeleteIdpConnection(context.Background(), f.sec, f.conn)
		},
		"replace tenants": func(f *ssoPgFixture) error {
			return f.s.ReplaceConnectionTenants(context.Background(), f.conn, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSsoPgFixture(t)
			y := f.db.Begin()
			require.NoError(t, y.Error)
			_, err := lockConnection(y, f.conn.ID, "SHARE")
			require.NoError(t, err)
			by := f.conn.ID
			require.NoError(t, y.Create(&Membership{IdentityID: f.id.ID, TenantId: f.tenant, Enabled: true, ManagedBy: &by}).Error)

			done := async(func() error { return write(f) })
			requireWaiting(t, done, "the connection writer")
			requireLockWaiter(t, f.db)
			require.NoError(t, y.Commit().Error)
			require.NoError(t, receive(t, done))
			require.Zero(t, f.enabledManaged(t), "the sync's grant outlived the connection change")
		})
	}
}

// A tenant dropped from the connection's set (its managed memberships disabled by the replace)
// is not granted again by a sync that computed its roles before the drop.
func TestSsoPgSyncGrantsNothingInATenantNoLongerServed(t *testing.T) {
	f := newSsoPgFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.ReplaceConnectionTenants(ctx, f.conn, nil))
	changed, err := f.s.SyncManagedMembership(ctx, f.id.ID, f.tenant, f.conn.ID, f.link.ID, []Role{f.role})
	require.NoError(t, err)
	require.False(t, changed)
	require.Zero(t, f.enabledManaged(t))

	// Control: served again, the same sync grants.
	require.NoError(t, f.s.ReplaceConnectionTenants(ctx, f.conn, []string{f.tenant}))
	changed, err = f.s.SyncManagedMembership(ctx, f.id.ID, f.tenant, f.conn.ID, f.link.ID, []Role{f.role})
	require.NoError(t, err)
	require.True(t, changed)
	require.EqualValues(t, 1, f.enabledManaged(t))
}

// An operator's membership addition in flight, holding the identity as it does before it
// inserts: a sync that would create the managed membership must wait for the identity before
// it writes, then find the operator's membership and leave it alone. Writing first leaves its
// unique entry for the operator's insert to wait on while it waits on the identity, a cycle
// Postgres breaks by aborting one of the two.
func TestSsoPgSyncWaitsForAnOperatorAdditionInsteadOfDeadlocking(t *testing.T) {
	f := newSsoPgFixture(t)
	ctx := context.Background()
	x := f.db.Begin()
	require.NoError(t, x.Error)
	require.NoError(t, lockIdentityRow(x, f.id.ID))

	done := async(func() error {
		_, err := f.s.SyncManagedMembership(ctx, f.id.ID, f.tenant, f.conn.ID, f.link.ID, []Role{f.role})
		return err
	})
	requireWaiting(t, done, "the sync")
	requireLockWaiter(t, f.db)
	require.NoError(t, x.Create(&Membership{IdentityID: f.id.ID, TenantId: f.tenant, Enabled: true}).Error,
		"the operator's insert must not wait on a membership the sync wrote")
	require.NoError(t, x.Commit().Error)
	require.NoError(t, receive(t, done))
	require.Zero(t, f.enabledManaged(t), "the sync took over a membership an operator added")
}

// An older pod's membership or grant insert takes no identity lock of its own; its foreign-key
// check holds the identity FOR KEY SHARE until it commits. A sync creating a managed membership
// locks the identity FOR NO KEY UPDATE, which that does not conflict with, so the sync goes
// ahead while the old insert is in flight. FOR UPDATE would wait on it, and with the old insert
// waiting in turn on what the sync goes on to write, the two could deadlock. This pins the
// lock's strength: the operator-addition test above holds FOR UPDATE, which blocks either.
func TestSsoPgSyncDoesNotWaitOnAnOlderPodsForeignKeyCheck(t *testing.T) {
	f := newSsoPgFixture(t)
	ctx := context.Background()
	old := f.db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	var held []uint
	require.NoError(t, old.Raw("SELECT id FROM iam_identities WHERE id = ? FOR KEY SHARE", f.id.ID).Scan(&held).Error)
	require.Equal(t, []uint{f.id.ID}, held)

	done := async(func() error {
		_, err := f.s.SyncManagedMembership(ctx, f.id.ID, f.tenant, f.conn.ID, f.link.ID, []Role{f.role})
		return err
	})
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the sync waited on an older pod's foreign-key check: its identity lock is stronger than FOR NO KEY UPDATE")
	}
	require.EqualValues(t, 1, f.enabledManaged(t))
}
