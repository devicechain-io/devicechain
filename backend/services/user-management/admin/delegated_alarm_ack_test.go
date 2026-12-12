// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// The delegated ACK grants are not grantable yet: no served path may define a role carrying
// them, for any caller, on either plane, while an older pod could still assign or re-validate
// such a role.
func TestDelegatedAlarmAckGrantsAreNotDefinable(t *testing.T) {
	e := newPlaneEnv(t)
	const tenant, boss = "acme", "boss@acme.example"
	e.member(t, boss, tenant, []string{iam.TenantAdminRoleToken})
	for _, grant := range []auth.Authority{auth.AlarmDelegatedAckPropose, auth.AlarmDelegatedAckReview} {
		t.Run(string(grant), func(t *testing.T) {
			input := TenantRoleInput{Token: "ack-role", Authorities: []string{string(grant)}}
			_, err := e.s.CreateTenantRole(as(boss, tenant, "*"), input)
			cls, ok := integrity.Refused(err)
			require.True(t, ok && cls == integrity.ClassInvalid, "an undefinable authority: %v", err)
			_, err = e.s.CreateRole(context.Background(), RoleInput{Scope: string(iam.ScopeTenant), Token: "ack-role", Authorities: input.Authorities})
			require.Error(t, err)
			_, err = e.s.CreateRole(context.Background(), RoleInput{Scope: string(iam.ScopeSystem), Token: "ack-role", Authorities: input.Authorities})
			require.Error(t, err)
		})
	}
}

// The assignment ceiling is in place before the grants become definable: a role carrying one,
// however it came to exist, is assigned only by a caller holding alarm:write and role:write.
func TestDelegatedAlarmAckRoleCeiling(t *testing.T) {
	e := newPlaneEnv(t)
	ctx := context.Background()
	const tenant, boss, target = "acme", "boss@acme.example", "worker@acme.example"
	e.member(t, boss, tenant, []string{iam.TenantAdminRoleToken})
	e.member(t, target, tenant, nil, "customer-a")
	for _, grant := range []auth.Authority{auth.AlarmDelegatedAckPropose, auth.AlarmDelegatedAckReview} {
		t.Run(string(grant), func(t *testing.T) {
			owner := tenant
			role := &iam.Role{Scope: iam.ScopeTenant, TenantID: &owner, Token: "staged-" + string(grant)[len("alarm:"):],
				Authorities: []string{string(grant)}}
			require.NoError(t, e.s.iam.CreateRole(ctx, role))
			withoutWrite := as(boss, tenant, string(grant), string(auth.RoleWrite), string(auth.MemberWrite))
			_, err := e.s.SetMemberRoles(withoutWrite, target, []string{role.Token})
			require.Equal(t, CodeEscalation, refusalCode(err))
			withoutRole := as(boss, tenant, string(grant), string(auth.AlarmWrite), string(auth.MemberWrite))
			_, err = e.s.SetMemberRoles(withoutRole, target, []string{role.Token})
			require.Equal(t, CodeEscalation, refusalCode(err))
			_, err = e.s.SetMemberAccess(withoutRole, target, []string{role.Token}, customers("customer-a"))
			require.Equal(t, CodeEscalation, refusalCode(err), "adding a delegated role still requires the ceiling")
			full := as(boss, tenant, string(grant), string(auth.AlarmWrite), string(auth.RoleWrite), string(auth.MemberWrite))
			_, err = e.s.SetMemberRoles(full, target, []string{role.Token})
			require.NoError(t, err)
			_, err = e.s.SetMemberRoles(full, target, nil)
			require.NoError(t, err)
		})
	}
}

func TestCombinedMemberAccessMatchesScopeReductionAndRetry(t *testing.T) {
	e := newPlaneEnv(t)
	const tenant, admin = "acme", "boss@acme.example"
	const target, scopeOnly = "worker@acme.example", "scope-only@acme.example"
	e.member(t, admin, tenant, []string{iam.TenantAdminRoleToken})
	grant := string(auth.AlarmDelegatedAckReview)
	role := &iam.Role{Scope: iam.ScopeTenant, Token: "staged-ack-review", Authorities: []string{grant}}
	require.NoError(t, e.s.iam.CreateRole(t.Context(), role))
	e.member(t, target, tenant, []string{role.Token, iam.ViewerRoleToken}, "customer-a", "customer-b")
	e.member(t, scopeOnly, tenant, []string{role.Token, iam.ViewerRoleToken}, "customer-a", "customer-b")
	caller := as(admin, tenant, grant, string(auth.MemberWrite))
	tokens := []string{iam.ViewerRoleToken, role.Token, iam.ViewerRoleToken}

	t.Run("role-only retry", func(t *testing.T) {
		_, err := e.s.SetMemberRoles(caller, target, tokens)
		require.NoError(t, err, "resubmitting the same roles is a retry")
	})
	for _, scope := range [][]ScopeAnchorInput{
		customers("customer-b", "customer-a"), // reordered retry
		customers("customer-a"),               // narrower
		customers("customer-a"),               // retry after narrowing
	} {
		combined, err := e.s.SetMemberAccess(caller, target, tokens, scope)
		require.NoError(t, err)
		single, err := e.s.SetMemberScope(caller, scopeOnly, scope)
		require.NoError(t, err)
		wantScope, err := NormalizeScope(scope)
		require.NoError(t, err)
		require.Equal(t, wantScope, combined.Membership.Scope)
		require.Equal(t, combined.Membership.Scope, single.Membership.Scope)
		require.Len(t, combined.Membership.TenantRoles, 2)
		require.ElementsMatch(t, []string{iam.ViewerRoleToken, role.Token},
			[]string{combined.Membership.TenantRoles[0].Token, combined.Membership.TenantRoles[1].Token})
	}

	for _, scope := range [][]ScopeAnchorInput{customers("customer-a", "customer-b"), customers("customer-c"), nil} {
		_, err := e.s.SetMemberScope(caller, scopeOnly, scope)
		require.Equal(t, CodeEscalation, refusalCode(err))
		_, err = e.s.SetMemberAccess(caller, target, tokens, scope)
		require.Equal(t, CodeEscalation, refusalCode(err))
	}
	// Removing the delegated role and widening in one write grants no delegated reach.
	member, err := e.s.SetMemberAccess(caller, target, []string{iam.ViewerRoleToken}, nil)
	require.NoError(t, err)
	require.Empty(t, member.Membership.Scope)
	require.Len(t, member.Membership.TenantRoles, 1)
	require.Equal(t, iam.ViewerRoleToken, member.Membership.TenantRoles[0].Token)
}

func TestDelegatedAlarmAckMembershipCeiling(t *testing.T) {
	e := newPlaneEnv(t)
	const tenant, boss, target = "acme", "boss@acme.example", "worker@acme.example"
	const invitee = "invitee@acme.example"
	e.member(t, boss, tenant, []string{iam.TenantAdminRoleToken})
	grant := string(auth.AlarmDelegatedAckReview)
	role := &iam.Role{Scope: iam.ScopeTenant, Token: "staged-ack-review", Authorities: []string{grant}}
	require.NoError(t, e.s.iam.CreateRole(context.Background(), role))
	e.member(t, target, tenant, []string{role.Token}, "customer-a")
	full := as(boss, tenant, grant, string(auth.MemberWrite), string(auth.AlarmWrite), string(auth.RoleWrite))
	_, err := e.s.SetMemberEnabled(full, target, false)
	require.NoError(t, err)
	_, originalCode, err := e.s.InviteMember(full, InviteInput{Email: invitee, RoleTokens: []string{role.Token}})
	require.NoError(t, err)

	for _, held := range []auth.Authority{auth.AlarmWrite, auth.RoleWrite} {
		caller := as(boss, tenant, grant, string(auth.MemberWrite), string(held))
		t.Run(string(held)+"/scope", func(t *testing.T) {
			_, err := e.s.SetMemberScope(caller, target, nil)
			require.Equal(t, CodeEscalation, refusalCode(err))
		})
		t.Run(string(held)+"/enable", func(t *testing.T) {
			_, err := e.s.SetMemberEnabled(caller, target, true)
			require.Equal(t, CodeEscalation, refusalCode(err))
		})
		t.Run(string(held)+"/reissue", func(t *testing.T) {
			_, code, err := e.s.ReissueInvitation(caller, invitee)
			require.Equal(t, CodeEscalation, refusalCode(err))
			require.Empty(t, code)
		})
	}
	member, err := e.s.Member(full, target)
	require.NoError(t, err)
	require.True(t, member.Membership.IsScoped())
	require.False(t, member.Membership.Enabled)
	invite, err := e.s.iam.InvitationByDigest(full, InvitationDigest(originalCode))
	require.NoError(t, err)
	require.Nil(t, invite.RevokedAt)

	_, err = e.s.SetMemberScope(full, target, nil)
	require.NoError(t, err)
	_, err = e.s.SetMemberEnabled(full, target, true)
	require.NoError(t, err)
	_, code, err := e.s.ReissueInvitation(full, invitee)
	require.NoError(t, err)
	require.NotEmpty(t, code)
}

// TestDelegatedAlarmAckCeilingSparesReductionsAndRetries pins what the ceiling is for: a
// change that can widen a delegated-ACK member's reach. Narrowing the scope, replacing it
// with the same one, disabling, and enabling a member who is already enabled add nothing,
// so a caller who may otherwise change the member needs neither alarm:write nor role:write.
func TestDelegatedAlarmAckCeilingSparesReductionsAndRetries(t *testing.T) {
	e := newPlaneEnv(t)
	const tenant, boss, target = "acme", "boss@acme.example", "worker@acme.example"
	e.member(t, boss, tenant, []string{iam.TenantAdminRoleToken})
	grant := string(auth.AlarmDelegatedAckReview)
	role := &iam.Role{Scope: iam.ScopeTenant, Token: "staged-ack-review", Authorities: []string{grant}}
	require.NoError(t, e.s.iam.CreateRole(context.Background(), role))
	e.member(t, target, tenant, []string{role.Token}, "customer-a", "customer-b")
	customer := func(tokens ...string) []ScopeAnchorInput {
		var out []ScopeAnchorInput
		for _, token := range tokens {
			out = append(out, ScopeAnchorInput{Kind: auth.AnchorKindCustomer, Token: token})
		}
		return out
	}
	caller := as(boss, tenant, grant, string(auth.MemberWrite))

	_, err := e.s.SetMemberEnabled(caller, target, true) // already enabled: a retry
	require.NoError(t, err)
	_, err = e.s.SetMemberScope(caller, target, customer("customer-a", "customer-b")) // unchanged
	require.NoError(t, err)
	member, err := e.s.SetMemberScope(caller, target, customer("customer-a")) // narrowed
	require.NoError(t, err)
	require.Equal(t, []string{auth.AnchorKindCustomer + ":customer-a"}, member.Membership.Scope)

	// Widening back, to another customer or to the whole tenant, still needs the ceiling.
	for name, scope := range map[string][]ScopeAnchorInput{
		"restore": customer("customer-a", "customer-b"), "other": customer("customer-c"), "tenant": nil,
	} {
		_, err = e.s.SetMemberScope(caller, target, scope)
		require.Equal(t, CodeEscalation, refusalCode(err), name)
	}
	_, err = e.s.SetMemberEnabled(caller, target, false)
	require.NoError(t, err)
	_, err = e.s.SetMemberEnabled(caller, target, true) // disabled to enabled restores reach
	require.Equal(t, CodeEscalation, refusalCode(err))
}
