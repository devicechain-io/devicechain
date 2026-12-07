// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

type shareIssuerEnv struct {
	store  *iam.Store
	mgr    *Manager
	tenant *iam.Tenant
	other  *iam.Tenant
	admin  iam.Role
	viewer iam.Role
	id     *iam.Identity
}

func newShareIssuerEnv(t *testing.T, authorities ...string) *shareIssuerEnv {
	t.Helper()
	db := putest.NewSQLiteDB(t, &iam.TenantTier{}, &iam.Tenant{}, &iam.Role{}, &iam.Identity{}, &iam.Membership{})
	rdbm := &rdb.RdbManager{Database: db}
	e := &shareIssuerEnv{store: iam.NewStore(rdbm), mgr: NewManager(nil, rdbm, nil, nil, 0, 0, "", BootstrapConfig{}, nil)}
	ctx := context.Background()
	tier := &iam.TenantTier{Token: "gold"}
	require.NoError(t, e.store.CreateTenantTier(ctx, tier))
	e.tenant = &iam.Tenant{Token: "acme", Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}
	require.NoError(t, e.store.CreateTenant(ctx, e.tenant))
	e.other = &iam.Tenant{Token: "globex", Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}
	require.NoError(t, e.store.CreateTenant(ctx, e.other))
	if len(authorities) == 0 {
		authorities = []string{string(auth.DashboardWrite), string(auth.MemberWrite)}
	}
	e.admin = iam.Role{Scope: iam.ScopeTenant, Token: "publisher", Authorities: authorities}
	require.NoError(t, e.store.CreateRole(ctx, &e.admin))
	e.viewer = iam.Role{Scope: iam.ScopeTenant, Token: "viewer", Authorities: []string{string(auth.DashboardRead)}}
	require.NoError(t, e.store.CreateRole(ctx, &e.viewer))
	e.id = &iam.Identity{Email: "pat@example.invalid", Enabled: true, PasswordHash: "x", SessionEpoch: "e1",
		Memberships: []iam.Membership{
			{TenantId: "acme", Enabled: true, TenantRoles: []iam.Role{e.admin}},
			{TenantId: "globex", Enabled: true, TenantRoles: []iam.Role{e.viewer}},
		}}
	require.NoError(t, e.store.CreateIdentity(ctx, e.id))
	return e
}

func (e *shareIssuerEnv) standing(t *testing.T, tenant string) sharelink.IssuerStanding {
	t.Helper()
	got, err := e.mgr.ShareIssuerStanding(context.Background(), tenant, "pat@example.invalid")
	require.NoError(t, err)
	if !got.Qualifies {
		require.Empty(t, got.Grant, "a refused standing carried a grant")
	}
	return got
}

func (e *shareIssuerEnv) membership(t *testing.T, tenant string) *iam.Membership {
	t.Helper()
	id, err := e.store.IdentityByEmail(context.Background(), "pat@example.invalid")
	require.NoError(t, err)
	mem := findMembership(id.Memberships, tenant)
	require.NotNil(t, mem)
	return mem
}

func TestShareIssuerQualifiesOnlyWithBothAuthoritiesUnscopedInThatTenant(t *testing.T) {
	e := newShareIssuerEnv(t)
	got := e.standing(t, "acme")
	require.True(t, got.Qualifies)
	require.Len(t, got.Grant, 64)
	require.Equal(t, got, e.standing(t, "acme"), "the grant is not stable while nothing changes")
	// The same person holds only a viewer role in globex: a grant in one tenant is no grant in another.
	require.False(t, e.standing(t, "globex").Qualifies)
	require.False(t, e.standing(t, "initech").Qualifies, "a tenant that does not exist qualified")
	unknown, err := e.mgr.ShareIssuerStanding(context.Background(), "acme", "nobody@example.invalid")
	require.NoError(t, err)
	require.False(t, unknown.Qualifies)

	require.True(t, newShareIssuerEnv(t, string(auth.AuthorityAll)).standing(t, "acme").Qualifies, "* holds both")
	require.False(t, newShareIssuerEnv(t, string(auth.DashboardWrite)).standing(t, "acme").Qualifies, "member:write is required")
	require.False(t, newShareIssuerEnv(t, string(auth.MemberWrite)).standing(t, "acme").Qualifies, "dashboard:write is required")
}

func TestShareIssuerGrantMovesWithEveryRecordItRestsOn(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(t *testing.T, e *shareIssuerEnv){
		"membership disabled and re-enabled": func(t *testing.T, e *shareIssuerEnv) {
			mem := e.membership(t, "acme")
			require.NoError(t, e.store.SetMembershipEnabled(ctx, mem, false))
			require.False(t, e.standing(t, "acme").Qualifies)
			require.NoError(t, e.store.SetMembershipEnabled(ctx, mem, true))
		},
		"scoped and unscoped again": func(t *testing.T, e *shareIssuerEnv) {
			mem := e.membership(t, "acme")
			require.NoError(t, e.store.SetMembershipScope(ctx, mem, []string{"customer:one"}))
			require.False(t, e.standing(t, "acme").Qualifies)
			require.NoError(t, e.store.SetMembershipScope(ctx, mem, nil))
		},
		"role removed and assigned again": func(t *testing.T, e *shareIssuerEnv) {
			mem := e.membership(t, "acme")
			require.NoError(t, e.store.ReplaceMembershipRoles(ctx, mem, []iam.Role{e.viewer}))
			require.False(t, e.standing(t, "acme").Qualifies)
			require.NoError(t, e.store.ReplaceMembershipRoles(ctx, mem, []iam.Role{e.admin}))
		},
		"role edited": func(t *testing.T, e *shareIssuerEnv) {
			role := e.admin
			role.Description.Valid, role.Description.String = true, "edited"
			require.NoError(t, e.store.UpdateRole(ctx, &role))
		},
		"identity disabled and re-enabled": func(t *testing.T, e *shareIssuerEnv) {
			require.NoError(t, e.store.SetIdentityEnabled(ctx, e.id, false))
			require.False(t, e.standing(t, "acme").Qualifies)
			require.NoError(t, e.store.SetIdentityEnabled(ctx, e.id, true))
		},
		"tenant disabled and re-enabled": func(t *testing.T, e *shareIssuerEnv) {
			require.NoError(t, e.store.SetTenantEnabled(ctx, e.tenant, false))
			require.False(t, e.standing(t, "acme").Qualifies)
			require.NoError(t, e.store.SetTenantEnabled(ctx, e.tenant, true))
		},
		"membership removed and added again": func(t *testing.T, e *shareIssuerEnv) {
			mem := e.membership(t, "acme")
			require.NoError(t, e.store.RemoveMembership(ctx, mem))
			require.False(t, e.standing(t, "acme").Qualifies)
			_, err := e.store.AddScopedMembership(ctx, e.id.ID, "acme", []iam.Role{e.admin}, nil, true)
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newShareIssuerEnv(t)
			before := e.standing(t, "acme")
			require.True(t, before.Qualifies)
			change(t, e)
			after := e.standing(t, "acme")
			require.True(t, after.Qualifies, "the standing was restored")
			require.NotEqual(t, before.Grant, after.Grant, "a link issued before the change would open again")
		})
	}
}
