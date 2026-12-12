// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// raceAtWrite starts the second operation immediately before the first writes.
// Use the first transaction's own connection to observe its waiter. With wait,
// only a real dependency releases the write; without it, the second operation
// must finish while the first is parked, and waiting on it fails the test. The
// deadline just bounds a broken test.
func raceAtWrite(t *testing.T, db *gorm.DB, table string, wait bool, first, second func() error) error {
	t.Helper()
	var started atomic.Bool
	done := make(chan error, 1)
	park := func(tx *gorm.DB) {
		if tx.Statement.Table != table || !started.CompareAndSwap(false, true) {
			return
		}
		go func() { done <- second() }()
		for {
			if len(done) != 0 {
				if wait {
					tx.AddError(errors.New("second operation returned without waiting for the first"))
				}
				return
			}
			var blocked bool
			err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, `SELECT EXISTS (
				SELECT 1 FROM pg_locks WHERE NOT granted
				AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
			)`).Scan(&blocked)
			if err != nil {
				tx.AddError(err)
				return
			}
			if blocked {
				if !wait {
					tx.AddError(errors.New("second operation waited for the first"))
				}
				return
			}
		}
	}
	const hook = "test:race-at-write"
	switch table {
	case "iam_identities":
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, park))
		defer db.Callback().Update().Remove(hook)
	case "iam_identity_links":
		require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register(hook, park))
		defer db.Callback().Delete().Remove(hook)
	case "iam_invitations":
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register(hook, park))
		defer db.Callback().Create().Remove(hook)
	}
	err := first()
	if !started.Load() {
		t.Fatalf("first operation missed the write to %s: %v", table, err)
	}
	secondErr := <-done
	require.NoError(t, err, "second operation returned %v", secondErr)
	return secondErr
}

func TestPostgresClearPasswordRacingUnlink(t *testing.T) {
	for _, first := range []string{"clear", "unlink"} {
		t.Run(first, func(t *testing.T) {
			e := newMfaPgEnv(t)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			const email = "pat@example.com"
			e.member(t, email, "password")
			id, err := e.store.IdentityByEmail(ctx, email)
			require.NoError(t, err)
			now := time.Now()
			conn := &iam.IdpConnection{
				Token: "ops", Name: "ops", Kind: iam.IdpKindInstance, Enabled: true,
				Issuer: "https://idp.example.com", ClientID: "ops", ClientSecretRef: "ref",
				DiscoverySnapshot: &iam.DiscoverySnapshot{Issuer: "https://idp.example.com"}, DiscoveryApprovedAt: &now,
			}
			require.NoError(t, e.store.CreateIdpConnection(ctx, conn))
			require.NoError(t, e.m.LinkIdentity(ctx, email, conn.Token, "pat"))
			clear := func() error {
				_, err := e.m.ClearPassword(ctx, email)
				return err
			}
			unlink := func() error {
				removed, err := e.m.UnlinkIdentity(ctx, email, conn.Token)
				if err == nil && !removed {
					return errors.New("unlink missed the only link")
				}
				return err
			}
			if first == "clear" {
				// The alternate route has been checked, but the password is still present.
				require.NoError(t, raceAtWrite(t, e.db, "iam_identities", true, clear, unlink))
			} else {
				require.ErrorIs(t, raceAtWrite(t, e.db, "iam_identity_links", true, unlink, clear), ErrClearPasswordNoOtherWayIn)
			}
			links, err := e.store.LinksForIdentity(ctx, id.ID)
			require.NoError(t, err)
			require.Empty(t, links)
			after, err := e.store.IdentityByID(ctx, id.ID)
			require.NoError(t, err)
			if first == "clear" {
				require.Empty(t, after.PasswordHash)
				require.NotEqual(t, id.SessionEpoch, after.SessionEpoch)
			} else {
				require.Equal(t, id.PasswordHash, after.PasswordHash)
				require.Equal(t, id.SessionEpoch, after.SessionEpoch)
			}
		})
	}
}

func TestPostgresAcceptanceRacingMembershipRemoval(t *testing.T) {
	e := newMfaPgEnv(t)
	const email = "new@example.com"
	s, code, _ := inviteTwoTenants(t, e, email)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// Acceptance holds the invitation but has yet to write the membership.
	// A delete that reaches the cascade now will deadlock with that write.
	err := raceAtWrite(t, e.db, "iam_identities", true, func() error {
		_, err := e.m.AcceptInvitation(ctx, code, ptr("password"), nil)
		return err
	}, func() error {
		_, err := s.RemoveMembership(ctx, email, "acme")
		return err
	})
	require.NoError(t, err)
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	require.True(t, id.PasswordFromInvitation)
	_, err = e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = e.store.InvitationByDigest(ctx, admin.InvitationDigest(code))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestPostgresMutualInvitations(t *testing.T) {
	e := newMfaPgEnv(t)
	s, _, _ := inviteTwoTenants(t, e, "new@example.com")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	invite := func(tenant, other string) func() error {
		return func() error {
			boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant,
				Username: "boss-" + tenant + "@example.com", Authorities: []string{"*"}})
			_, _, err := s.InviteMember(boss, admin.InviteInput{Email: "boss-" + other + "@example.com"})
			return err
		}
	}
	// Parked before its InvitedBy check, the first invitation holds its invitee. The reverse
	// invitation's own InvitedBy check needs that identity FOR KEY SHARE, which a FOR NO KEY
	// UPDATE does not block: it finishes, where a FOR UPDATE on the invitee made each wait on
	// the other.
	require.NoError(t, raceAtWrite(t, e.db, "iam_invitations", false, invite("acme", "globex"), invite("globex", "acme")))
	for tenant, other := range map[string]string{"acme": "globex", "globex": "acme"} {
		inviter, err := e.store.IdentityByEmail(ctx, "boss-"+tenant+"@example.com")
		require.NoError(t, err)
		target, err := e.store.IdentityByEmail(ctx, "boss-"+other+"@example.com")
		require.NoError(t, err)
		mem, err := e.store.MembershipByIdentityTenant(ctx, target.ID, tenant)
		require.NoError(t, err)
		require.False(t, mem.Enabled)
		invs, err := e.store.InvitationsForMemberships(ctx, []uint{mem.ID})
		require.NoError(t, err)
		require.Len(t, invs[mem.ID], 1)
		require.Equal(t, &inviter.ID, invs[mem.ID][0].InvitedBy)
	}
}
