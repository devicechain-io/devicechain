// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

func TestDelegatedAlarmAckRollout(t *testing.T) {
	const tenant, target = "acme", "worker@acme.example"
	for _, grant := range []auth.Authority{auth.AlarmDelegatedAckPropose, auth.AlarmDelegatedAckReview} {
		t.Run(string(grant), func(t *testing.T) {
			e, _ := saEnv(t)
			e.member(t, target, tenant, nil, "customer-a")
			ctx := t.Context()
			input := TenantRoleInput{Token: "ack-role", Authorities: []string{string(grant)}}
			update := &RoleUpdateRequest{Authorities: dcgraphql.OptionalStringListOf(input.Authorities)}
			_, err := e.s.CreateTenantRole(boss(), input)
			cls, ok := integrity.Refused(err)
			require.True(t, ok && cls == integrity.ClassInvalid, "an undefinable authority: %v", err)
			_, err = e.s.CreateTenantRole(boss(), TenantRoleInput{Token: "empty"})
			require.NoError(t, err)
			_, err = e.s.UpdateTenantRole(boss(), "empty", update)
			require.Error(t, err)

			e.s.SetDelegatedAlarmAck(true)
			for _, scope := range []iam.RoleScope{iam.ScopeTenant, iam.ScopeSystem} {
				_, err = e.s.CreateRole(ctx, RoleInput{Scope: string(scope), Token: "catalogue", Authorities: input.Authorities})
				require.Error(t, err)
				_, err = e.s.CreateRole(ctx, RoleInput{Scope: string(scope), Token: "catalogue"})
				require.NoError(t, err)
				_, err = e.s.UpdateRole(ctx, string(scope), "catalogue", update, nil)
				require.Error(t, err)
			}
			// A tenant administrator can issue the first explicit grant. Their
			// wildcard alone never authorizes a proposal or a review.
			role, err := e.s.CreateTenantRole(boss(), input)
			require.NoError(t, err)
			require.Equal(t, tenant, *role.TenantID)
			require.Equal(t, input.Authorities, role.Authorities)
			_, err = e.s.UpdateTenantRole(boss(), "empty", update)
			require.NoError(t, err)
			tokens := []string{role.Token}
			_, err = e.s.SetMemberRoles(boss(), target, tokens)
			require.NoError(t, err)
			_, code, err := e.s.InviteMember(boss(), InviteInput{Email: "invited@example.com", RoleTokens: tokens})
			require.NoError(t, err)
			require.NotEmpty(t, code)

			// A disabled writer sharing the same store must refuse existing
			// grants too, even with a fully privileged caller.
			off := NewService(e.s.iam, 0, 0, nil)
			_, err = off.SetMemberScope(boss(), target, customers("customer-b"))
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMembershipScope(ctx, target, tenant, nil)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, _, err = off.ReissueInvitation(boss(), "invited@example.com")
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMemberEnabled(boss(), target, false)
			require.NoError(t, err)
			_, err = off.SetMemberEnabled(boss(), target, true)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMembershipEnabled(ctx, target, tenant, true)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMemberRoles(boss(), target, nil)
			require.NoError(t, err)
			_, err = off.SetMemberRoles(boss(), target, tokens)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMemberAccess(boss(), target, tokens, customers("customer-b"))
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMembershipRoles(ctx, target, tenant, tokens)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.AddMembership(ctx, "boss@globex.example", tenant, tokens)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, _, err = off.InviteMember(boss(), InviteInput{Email: "another@example.com", RoleTokens: tokens})
			require.ErrorIs(t, err, auth.ErrForbidden)
			unchanged, err := off.Member(boss(), target)
			require.NoError(t, err)
			require.False(t, unchanged.Membership.Enabled)
			require.Empty(t, unchanged.Membership.TenantRoles)
			require.Equal(t, []string{"customer:customer-a"}, unchanged.Membership.Scope)
		})
	}
}

func TestDelegatedAlarmAckRoleAfterSwitchOff(t *testing.T) {
	e, _ := saEnv(t)
	e.s.SetDelegatedAlarmAck(true)
	propose, review := string(auth.AlarmDelegatedAckPropose), string(auth.AlarmDelegatedAckReview)
	initial := []string{"*", propose, review}
	_, err := e.s.CreateTenantRole(boss(), TenantRoleInput{Token: "ops", Authorities: initial})
	require.NoError(t, err)

	e.s.SetDelegatedAlarmAck(false)
	require.NotContains(t, e.s.TenantRoleAuthorities(), propose)
	require.NotContains(t, e.s.TenantRoleAuthorities(), review)
	update := func(grants ...string) (*iam.Role, error) {
		return e.s.UpdateTenantRole(boss(), "ops", &RoleUpdateRequest{
			Authorities: dcgraphql.OptionalStringListOf(grants),
		})
	}
	// The console resubmits the stored authorities even for a description edit.
	role, err := e.s.UpdateTenantRole(boss(), "ops", &RoleUpdateRequest{
		Description: dcgraphql.OptionalStringOf("On call"),
		Authorities: dcgraphql.OptionalStringListOf(initial),
	})
	require.NoError(t, err)
	require.Equal(t, "On call", role.Description.String)
	require.ElementsMatch(t, initial, role.Authorities)
	role, err = update("*", review)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"*", review}, role.Authorities)
	_, err = update("*", propose)
	require.Error(t, err, "a wildcard cannot restore a removed explicit grant")
	role, err = update("*")
	require.NoError(t, err)
	require.Equal(t, []string{"*"}, role.Authorities)
	_, err = update("*", review)
	require.Error(t, err)
}

func TestDelegatedAlarmAckRejectsCatalogueAndMachineAssignments(t *testing.T) {
	e, _ := saEnv(t)
	e.s.SetDelegatedAlarmAck(true)
	grant := []string{string(auth.AlarmDelegatedAckReview)}
	require.NoError(t, e.s.iam.CreateRole(t.Context(), &iam.Role{Scope: iam.ScopeTenant, Token: "planted", Authorities: grant}))
	_, _, err := e.s.InviteMember(boss(), InviteInput{Email: "new@example.com", RoleTokens: []string{"planted"}})
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = e.s.CreateTenantRole(boss(), TenantRoleInput{Token: "review", Authorities: grant})
	require.NoError(t, err)
	_, _, err = e.s.CreateServiceAccount(boss(), ServiceAccountInput{Token: "bot", RoleTokens: []string{"review"}})
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = e.s.CreateTenantRole(boss(), TenantRoleInput{Token: "machine"})
	require.NoError(t, err)
	_, _, err = e.s.CreateServiceAccount(boss(), ServiceAccountInput{Token: "bot", RoleTokens: []string{"machine"}})
	require.NoError(t, err)
	_, err = e.s.SetServiceAccountAccess(boss(), "bot", []string{"review"}, nil)
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = e.s.UpdateTenantRole(boss(), "machine", &RoleUpdateRequest{Authorities: dcgraphql.OptionalStringListOf(grant)})
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestDelegatedAlarmAckRoleCeiling(t *testing.T) {
	e := newPlaneEnv(t)
	e.s.SetDelegatedAlarmAck(true)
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
			_, err := e.s.CreateTenantRole(withoutWrite, TenantRoleInput{Token: "too-much", Authorities: role.Authorities})
			require.Equal(t, CodeEscalation, refusalCode(err))
			_, err = e.s.SetMemberRoles(withoutWrite, target, []string{role.Token})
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
	e.s.SetDelegatedAlarmAck(true)
	const tenant, admin = "acme", "boss@acme.example"
	const target, scopeOnly = "worker@acme.example", "scope-only@acme.example"
	e.member(t, admin, tenant, []string{iam.TenantAdminRoleToken})
	grant := string(auth.AlarmDelegatedAckReview)
	owner := tenant
	role := &iam.Role{Scope: iam.ScopeTenant, TenantID: &owner, Token: "ack-review", Authorities: []string{grant}}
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
	e.s.SetDelegatedAlarmAck(true)
	const tenant, boss, target = "acme", "boss@acme.example", "worker@acme.example"
	const invitee = "invitee@acme.example"
	e.member(t, boss, tenant, []string{iam.TenantAdminRoleToken})
	grant := string(auth.AlarmDelegatedAckReview)
	owner := tenant
	role := &iam.Role{Scope: iam.ScopeTenant, TenantID: &owner, Token: "ack-review", Authorities: []string{grant}}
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
	e.s.SetDelegatedAlarmAck(true)
	const tenant, boss, target = "acme", "boss@acme.example", "worker@acme.example"
	e.member(t, boss, tenant, []string{iam.TenantAdminRoleToken})
	grant := string(auth.AlarmDelegatedAckReview)
	owner := tenant
	role := &iam.Role{Scope: iam.ScopeTenant, TenantID: &owner, Token: "ack-review", Authorities: []string{grant}}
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
	e.s.SetDelegatedAlarmAck(false)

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

func TestDiagnosticRoleRollout(t *testing.T) {
	const target = "member@example.invalid"
	for _, grant := range []string{"diagnostic:read", "diagnostic:request"} {
		t.Run(grant, func(t *testing.T) {
			e, _ := saEnv(t)
			e.member(t, target, "acme", nil)
			ctx := t.Context()
			input := TenantRoleInput{Token: "support", Authorities: []string{grant}}
			edit := &RoleUpdateRequest{Authorities: dcgraphql.OptionalStringListOf(input.Authorities)}
			off := NewService(e.s.iam, 0, 0, nil)
			e.s.SetDelegatedAlarmAck(true)
			require.NotContains(t, e.s.TenantRoleAuthorities(), grant)
			_, err := e.s.CreateTenantRole(boss(), input)
			require.Error(t, err)
			_, err = e.s.CreateTenantRole(boss(), TenantRoleInput{Token: "operations", Authorities: []string{"*"}})
			require.NoError(t, err)
			_, err = off.UpdateTenantRole(boss(), "operations", edit)
			require.Error(t, err)

			e.s.SetDiagnostics(true)
			require.Contains(t, e.s.TenantRoleAuthorities(), grant)
			_, err = e.s.CreateRole(ctx, RoleInput{Scope: "tenant", Token: "catalogue", Authorities: input.Authorities})
			require.Error(t, err)
			role, err := e.s.CreateTenantRole(boss(), input)
			require.NoError(t, err)
			roles := []string{role.Token}
			_, err = off.SetMemberRoles(boss(), target, roles)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMembershipRoles(ctx, target, "acme", roles)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = e.s.SetMemberRoles(boss(), target, roles)
			require.NoError(t, err)
			_, err = off.SetMemberScope(boss(), target, customers("sample"))
			require.NoError(t, err)
			_, err = off.SetMemberScope(boss(), target, nil)
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, err = off.SetMemberEnabled(boss(), target, false)
			require.NoError(t, err)
			_, err = off.SetMemberEnabled(boss(), target, true)
			require.ErrorIs(t, err, auth.ErrForbidden)

			_, _, err = e.s.CreateServiceAccount(boss(), ServiceAccountInput{Token: "bot", RoleTokens: roles})
			require.ErrorIs(t, err, auth.ErrForbidden)
			_, _, err = e.s.CreateServiceAccount(boss(), ServiceAccountInput{Token: "bot", RoleTokens: []string{"operations"}})
			require.NoError(t, err)
			_, err = e.s.UpdateTenantRole(boss(), "operations", edit)
			require.ErrorIs(t, err, auth.ErrForbidden)

			stored, err := off.UpdateTenantRole(boss(), role.Token, edit)
			require.NoError(t, err)
			require.Equal(t, input.Authorities, stored.Authorities)
			_, err = off.UpdateTenantRole(boss(), role.Token, &RoleUpdateRequest{
				Authorities: dcgraphql.OptionalStringListOf([]string{}),
			})
			require.NoError(t, err)
			_, err = off.UpdateTenantRole(boss(), role.Token, edit)
			require.Error(t, err)
		})
	}
}
