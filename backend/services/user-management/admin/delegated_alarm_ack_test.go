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
			full := as(boss, tenant, string(grant), string(auth.AlarmWrite), string(auth.RoleWrite), string(auth.MemberWrite))
			_, err = e.s.SetMemberRoles(full, target, []string{role.Token})
			require.NoError(t, err)
			_, err = e.s.SetMemberRoles(full, target, nil)
			require.NoError(t, err)
		})
	}
}
