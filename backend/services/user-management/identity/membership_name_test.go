// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func (e *sessionEnv) nameTenant(t *testing.T, token string, name any) *iam.Tenant {
	t.Helper()
	tenant, err := e.store.TenantByToken(t.Context(), token)
	require.NoError(t, err)
	require.NoError(t, e.store.UpdateTenantFields(t.Context(), tenant, map[string]any{"name": name}))
	return tenant
}

func TestMembershipTenantName(t *testing.T) {
	e := newSessionEnv(t)
	ctx := t.Context()
	const email = "member@example.com"
	e.createMember(t, email, "member-pw")
	e.seedTenant(t, "foreign")
	e.nameTenant(t, "foreign", "Foreign tenant")
	acme := e.nameTenant(t, "acme", "Acme")
	login, err := e.m.Login(ctx, email, "member-pw")
	require.NoError(t, err)
	require.Equal(t, []MembershipInfo{{Tenant: "acme", TenantName: ptr("Acme"), Roles: []string{}}}, login.Memberships)

	assertName := func(want *string) {
		t.Helper()
		memberships, err := e.m.Memberships(ctx, login.IdentityToken)
		require.NoError(t, err)
		require.Len(t, memberships, 1)
		require.Equal(t, "acme", memberships[0].Tenant)
		require.Equal(t, want, memberships[0].TenantName)
	}
	e.nameTenant(t, "acme", "Renamed Acme")
	assertName(ptr("Renamed Acme"))
	e.nameTenant(t, "acme", nil)
	assertName(nil)
	e.nameTenant(t, "acme", "Renamed Acme")

	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	mem, err := e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.NoError(t, err)
	require.NoError(t, e.store.SetMembershipEnabled(ctx, mem, false))
	assertName(nil)
	require.NoError(t, e.store.SetMembershipEnabled(ctx, mem, true))

	require.NoError(t, e.store.SetTenantEnabled(ctx, acme, false))
	assertName(nil)
	require.NoError(t, e.store.SetTenantEnabled(ctx, acme, true))
	assertName(ptr("Renamed Acme"))

	// The name is still stored during deletion. Keep enabled true to exercise
	// the lifecycle guard independently of the suspension guard.
	require.NoError(t, e.store.UpdateTenantFields(ctx, acme, map[string]any{"purge_state": iam.PurgePurging}))
	assertName(nil)
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Unscoped().Delete(acme).Error)
	assertName(nil)
}

func TestSsoMembershipTenantNameReadCount(t *testing.T) {
	e := newSsoEnv(t)
	ctx := t.Context()
	email := "reader@" + ssoTestDomain
	e.seedTenant(t, "foreign")
	e.nameTenant(t, "foreign", "Foreign tenant")
	e.nameTenant(t, "acme", "Acme")
	served := []string{"acme"}
	for i := range 8 {
		token := fmt.Sprintf("extra-%d", i)
		e.seedTenant(t, token)
		e.nameTenant(t, token, "Extra tenant")
		served = append(served, token)
	}
	_, err := e.m.SetIdpConnectionTenants(ctx, "acme-idp", served)
	require.NoError(t, err)
	e.ssoIdentity(t, email, "acme-idp", "reader", "acme", "foreign")
	login, _ := e.signInOK(t, "acme-idp", "reader", email)
	require.Equal(t, []MembershipInfo{{Tenant: "acme", TenantName: ptr("Acme"), Roles: []string{}}}, login.Memberships)

	var queries, tenantQueries int
	const counter = "test:membership-name-query-count"
	callback := e.db().Callback().Query()
	require.NoError(t, callback.After("gorm:query").Register(counter, func(db *gorm.DB) {
		queries++
		if db.Statement.Table == "iam_tenants" {
			tenantQueries++
		}
	}))
	t.Cleanup(func() { require.NoError(t, callback.Remove(counter)) })
	read := func(want int) int {
		t.Helper()
		queries, tenantQueries = 0, 0
		memberships, err := e.m.Memberships(ctx, login.IdentityToken)
		require.NoError(t, err)
		require.Len(t, memberships, want)
		for _, membership := range memberships {
			require.NotNil(t, membership.TenantName)
		}
		require.Equal(t, 1, tenantQueries, "one read supplies all tenant names")
		return queries
	}
	one := read(1)
	for _, token := range served[1:] {
		_, err := e.admin.AddMembership(ctx, email, token, nil)
		require.NoError(t, err)
	}
	require.Equal(t, one, read(len(served)), "the sign-in roster uses a fixed number of statements")
}
