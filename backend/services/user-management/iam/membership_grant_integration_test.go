// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func TestPostgresRoleNarrowingAdvancesConcurrentHolderGrant(t *testing.T) {
	store := newPlacementPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	role := Role{Scope: ScopeTenant, Token: "share-author", Authorities: []string{string(auth.DashboardShareLink)}}
	require.NoError(t, store.CreateRole(ctx, &role))
	person := Identity{Email: "author@example.com", Enabled: true}
	require.NoError(t, store.sys(ctx).Create(&person).Error)
	tier := seedTier(t, store, "share-tier")
	tenant := Tenant{Token: "acme", Enabled: true, PurgeState: PurgeActive, TierID: tier.ID}
	require.NoError(t, store.CreateTenant(ctx, &tenant))
	holder := Membership{TenantId: tenant.Token, IdentityID: person.ID, Enabled: true}
	require.NoError(t, store.sys(ctx).Create(&holder).Error)

	assign := store.sys(ctx).Begin()
	require.NoError(t, assign.Error)
	defer assign.Rollback()
	// This is also the insert issued by an older pod through the GORM association.
	require.NoError(t, assign.Exec("INSERT INTO iam_membership_tenant_roles (membership_id, role_id) VALUES (?, ?)", holder.ID, role.ID).Error)
	var assigned Membership
	require.NoError(t, assign.Take(&assigned, holder.ID).Error)
	require.Greater(t, assigned.GrantGeneration, holder.GrantGeneration)

	narrow := store.sys(ctx).Begin()
	require.NoError(t, narrow.Error)
	defer narrow.Rollback()
	var narrowerPID int
	require.NoError(t, narrow.Raw("SELECT pg_backend_pid()").Scan(&narrowerPID).Error)
	updated := make(chan error, 1)
	go func() {
		updated <- narrow.Model(&role).Update("authorities", `[]`).Error
	}()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-updated:
			require.NoError(t, err)
			require.NoError(t, assign.Commit().Error)
			require.NoError(t, narrow.Commit().Error)
			var current Membership
			require.NoError(t, store.sys(ctx).Take(&current, holder.ID).Error)
			t.Fatalf("role narrowing missed the concurrent holder: assignment generation %d, current %d",
				assigned.GrantGeneration, current.GrantGeneration)
		case <-ctx.Done():
			t.Fatal("role narrowing did not reach the assignment's lock")
		case <-ticker.C:
			var blocked bool
			require.NoError(t, assign.Raw("SELECT cardinality(pg_blocking_pids(?)) > 0", narrowerPID).Scan(&blocked).Error)
			if !blocked {
				continue
			}
			require.NoError(t, assign.Commit().Error)
			require.NoError(t, <-updated)
			require.NoError(t, narrow.Commit().Error)

			var current Membership
			require.NoError(t, store.sys(ctx).Take(&current, holder.ID).Error)
			require.Equal(t, assigned.GrantGeneration+1, current.GrantGeneration)
			ok, err := store.VerifyMembershipGrant(ctx, tenant.Token, auth.MembershipGrant{ID: holder.ID, Generation: assigned.GrantGeneration})
			require.NoError(t, err)
			require.False(t, ok)
			return
		}
	}
}
