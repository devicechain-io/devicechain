// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInvitationPasswordCannotOverwriteACommittedPassword(t *testing.T) {
	ctx := context.Background()
	s, _ := newSsoFixture(t)
	ssoTenant(t, s, "acme")
	stale := &Identity{Email: "invitee@example.com", Enabled: true,
		Memberships: []Membership{{TenantId: "acme"}},
	}
	require.NoError(t, s.CreateIdentity(ctx, stale))
	live, err := s.IdentityByID(ctx, stale.ID)
	require.NoError(t, err)
	require.NoError(t, s.SetPasswordHash(ctx, live, "committed-hash"))

	mem := &stale.Memberships[0]
	staleEpoch := stale.SessionEpoch
	err = s.InTransaction(ctx, func(tx *Store) error {
		return tx.SetInvitedPasswordHash(ctx, stale, mem, "invitation-hash")
	})
	require.Error(t, err)
	require.Empty(t, stale.PasswordHash)
	require.Equal(t, staleEpoch, stale.SessionEpoch)
	require.False(t, mem.AdmitsInvitedPassword)
	after, err := s.IdentityByID(ctx, stale.ID)
	require.NoError(t, err)
	require.Equal(t, live.PasswordHash, after.PasswordHash)
	require.Equal(t, live.SessionEpoch, after.SessionEpoch)
	require.False(t, after.PasswordFromInvitation)
	require.Len(t, after.Memberships, 1)
	require.False(t, after.Memberships[0].AdmitsInvitedPassword)
}
