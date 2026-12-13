// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// The admin plane's membership writes judge the served caller's authority again inside the
// write, after the resolver's check. These drive the service as the resolver does, with the
// state moved between the check and the write, which is the window the recheck closes.

// deskEnv is the plane env with an operator ("desk") whose system role covers user writes and
// nothing a tenant-admin membership grants, and a roleless member of acme.
func deskEnv(t *testing.T) (*planeEnv, *iam.Identity) {
	t.Helper()
	e := newPlaneEnv(t)
	ctx := context.Background()
	require.NoError(t, e.s.iam.CreateRole(ctx, &iam.Role{Scope: iam.ScopeSystem, Token: "member-desk",
		Authorities: []string{"user:read", "user:write"}}))
	desk, err := e.s.CreateIdentity(ctx, CreateIdentityInput{Email: "desk@example.com", Password: "pw", Enabled: true,
		SystemRoles: []string{"member-desk"}})
	require.NoError(t, err)
	e.member(t, "worker@acme.example", "acme", nil)
	return e, desk
}

func deskCaller(desk *iam.Identity) context.Context {
	return auth.WithClaims(context.Background(), &auth.Claims{TokenType: auth.TokenTypeIdentity,
		Username: desk.Email, SessionEpoch: auth.SessionEpoch(desk.SessionEpoch), Authorities: []string{"user:read", "user:write"}})
}

// The resolver's addition check skips the role ceiling when the membership already exists (the
// write's duplicate error is the answer it leaves to). If the membership is removed before the
// write, the insert must not grant roles the caller does not hold.
func TestOperatorAdditionJudgesItsGrantsAtTheInsert(t *testing.T) {
	e, desk := deskEnv(t)
	caller := deskCaller(desk)
	const worker = "worker@acme.example"
	require.NoError(t, e.s.CheckAdminMembershipAddition(caller, worker, "acme", []string{iam.TenantAdminRoleToken}),
		"the fixture is the duplicate the resolver lets through")
	_, err := e.s.RemoveMembership(context.Background(), worker, "acme")
	require.NoError(t, err)

	_, err = e.s.AddScopedMembership(caller, worker, "acme", []string{iam.TenantAdminRoleToken}, nil)
	require.Equal(t, CodeEscalation, refusalCode(err), "%v", err)
	id, err := e.s.iam.IdentityByEmail(context.Background(), worker)
	require.NoError(t, err)
	_, err = e.s.iam.MembershipByIdentityTenant(context.Background(), id.ID, "acme")
	require.Error(t, err, "a tenant-admin membership was granted by an operator without the authority")

	// Control: a grant within the caller's authority is added.
	_, err = e.s.AddScopedMembership(caller, worker, "acme", nil, nil)
	require.NoError(t, err)
}

// A role change judges the roles it grants inside the write, not only at the resolver.
func TestOperatorRoleChangeJudgesItsGrantsInTheWrite(t *testing.T) {
	e, desk := deskEnv(t)
	_, err := e.s.SetMembershipRoles(deskCaller(desk), "worker@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	require.Equal(t, CodeEscalation, refusalCode(err), "%v", err)
	_, err = e.s.SetMembershipRoles(deskCaller(desk), "worker@acme.example", "acme", []string{iam.ViewerRoleToken})
	require.Error(t, err, "the viewer role grants authorities the desk does not hold either")
	_, err = e.s.SetMembershipRoles(deskCaller(desk), "worker@acme.example", "acme", nil)
	require.NoError(t, err, "clearing the roles is within the desk's authority")
}

// The recheck reads the caller by sign-in name, so it must still be the identity that signed
// in: a caller disabled, or replaced under the same address, while the request waited is
// refused rather than judged with whatever roles the address now has.
func TestOperatorRecheckIsBoundToTheAuthenticatedCaller(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		e, desk := deskEnv(t)
		caller := deskCaller(desk)
		_, err := e.s.SetIdentityEnabled(context.Background(), desk.Email, false)
		require.NoError(t, err)
		_, err = e.s.SetMembershipEnabled(caller, "worker@acme.example", "acme", false)
		require.ErrorIs(t, err, auth.ErrForbidden)
	})
	t.Run("another session epoch", func(t *testing.T) {
		e, desk := deskEnv(t)
		stale := *desk
		stale.SessionEpoch = iam.NewSessionEpoch()
		_, err := e.s.SetMembershipEnabled(deskCaller(&stale), "worker@acme.example", "acme", false)
		require.ErrorIs(t, err, auth.ErrForbidden)
	})
	t.Run("control", func(t *testing.T) {
		e, desk := deskEnv(t)
		_, err := e.s.SetMembershipEnabled(deskCaller(desk), "worker@acme.example", "acme", false)
		require.NoError(t, err)
	})
}
