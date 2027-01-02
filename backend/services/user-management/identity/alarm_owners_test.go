// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// Exercise directory changes under the same live bearer throughout.
func TestAlarmOwnerDirectory(t *testing.T) {
	e := newSessionEnv(t)
	for _, email := range []string{"actor@example.com", "owner@example.com"} {
		e.standingMember(t, email, "pw-1", auth.AlarmRead, auth.AlarmWrite, auth.MemberRead)
	}
	_, pair := e.login(t, "actor@example.com", "pw-1")
	claims, err := e.validator.Validate(pair.AccessToken)
	require.NoError(t, err)
	ctx := core.WithTenant(auth.WithClaims(context.Background(), claims), "acme")
	id, err := e.store.IdentityByEmail(ctx, "owner@example.com")
	require.NoError(t, err)
	mem := &id.Memberships[0]
	ref := ownerReference(mem)
	lookup := func(t *testing.T, refs ...string) []AlarmOwnerMember {
		t.Helper()
		got, err := e.m.AlarmOwners(ctx, AlarmOwnerQuery{References: refs})
		require.NoError(t, err)
		return got.Members
	}
	require.True(t, lookup(t, ref)[0].Available)

	t.Run("foreign", func(t *testing.T) {
		e.seedTenant(t, "other")
		foreign, err := e.store.AddMembership(ctx, id.ID, "other", mem.TenantRoles)
		require.NoError(t, err)
		for _, key := range []string{ownerReference(foreign), fmt.Sprintf("other:%d", mem.ID), fmt.Sprintf("acme:%d", foreign.ID)} {
			require.Equal(t, []AlarmOwnerMember{{Reference: key}}, lookup(t, key))
		}
	})
	t.Run("scoped", func(t *testing.T) {
		require.NoError(t, e.store.SetMembershipScope(ctx, mem, []string{"customer:one"}))
		page, err := e.m.AlarmOwners(ctx, AlarmOwnerQuery{Page: &rdb.Pagination{PageSize: 10}})
		require.NoError(t, err)
		require.Len(t, page.Members, 1)
		require.Equal(t, page.Reference, page.Members[0].Reference)
		require.NoError(t, e.store.SetMembershipScope(ctx, mem, nil))
	})
	t.Run("disabled", func(t *testing.T) {
		require.NoError(t, e.store.SetIdentityEnabled(ctx, id, false))
		require.Equal(t, []AlarmOwnerMember{{Reference: ref}}, lookup(t, ref))
		require.NoError(t, e.store.SetIdentityEnabled(ctx, id, true))
		require.True(t, lookup(t, ref)[0].Available)
	})
	t.Run("reinvited", func(t *testing.T) {
		roles := mem.TenantRoles
		require.NoError(t, e.store.RemoveMembership(ctx, mem))
		next, err := e.store.AddMembership(ctx, id.ID, "acme", roles)
		require.NoError(t, err)
		members := lookup(t, ref, ownerReference(next))
		require.False(t, members[0].Available)
		require.True(t, members[1].Available)
	})
}
