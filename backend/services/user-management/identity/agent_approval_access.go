// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-microservice/auth"
)

// ApprovalAccess is visibility of the caller's own approvals inbox, not authorization to act.
type ApprovalAccess struct {
	InstanceEnabled bool
	// CanApprove and CanApproveCommands are standing for alarm and for command proposals: an approver
	// role of the published policy, with the authority to do the thing itself.
	CanApprove         bool
	CanApproveCommands bool
	// MayConfirmOwn: the policy lets a person approve what their own agent proposed, when it is of
	// normal impact and needs one approval.
	MayConfirmOwn bool
}

// AgentApprovalAccess reads only the caller's current standing, with the check the execution
// decision makes of every approver, for each area's raw write authority.
func (m *Manager) AgentApprovalAccess(ctx context.Context, claims *auth.Claims) (ApprovalAccess, error) {
	if claims == nil || claims.Tenant == "" {
		return ApprovalAccess{}, auth.ErrUnauthenticated
	}
	if auth.IsAgentOrigin(claims) || claims.TokenType != auth.TokenTypeAccess || claims.ScopeAnchors != nil {
		return ApprovalAccess{}, fmt.Errorf("%w: agentApprovalAccess answers only a person's own unscoped session", auth.ErrForbidden)
	}
	out := ApprovalAccess{InstanceEnabled: m.agentActuation}
	if !out.InstanceEnabled {
		return out, nil
	}
	_, _, doc, _, err := m.publishedPolicy(ctx, claims.Tenant)
	if err != nil {
		return ApprovalAccess{}, err
	}
	if doc == nil {
		return out, nil
	}
	out.MayConfirmOwn = doc.SelfConfirmAllowed()
	if out.CanApprove, err = m.approverStanding(ctx, claims.Tenant, claims.Username, doc.ApproverRoles(), auth.AlarmWrite); err != nil {
		return ApprovalAccess{}, err
	}
	if out.CanApproveCommands, err = m.approverStanding(ctx, claims.Tenant, claims.Username, doc.ApproverRoles(), auth.CommandWrite); err != nil {
		return ApprovalAccess{}, err
	}
	return out, nil
}
