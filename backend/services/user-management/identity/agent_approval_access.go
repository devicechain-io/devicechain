// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/agentpolicy"
)

// ApprovalAccess is visibility of the caller's own approvals inbox, not authorization to act.
type ApprovalAccess struct {
	InstanceEnabled bool
	CanApprove      bool
	// Kinds are the action kinds the caller could approve now.
	Kinds []agentpolicy.Kind
	// MayConfirmOwn: the policy lets a person approve what their own agent proposed, when it is of
	// normal impact and needs one approval.
	MayConfirmOwn bool
}

// inboxKinds are the kinds an inbox can hold in this release.
var inboxKinds = []agentpolicy.Kind{agentpolicy.KindAlarmAck, agentpolicy.KindAlarmClear, agentpolicy.KindCommandSend,
	agentpolicy.KindBulkChange, agentpolicy.KindIntentPublish}

// AgentApprovalAccess reads only the caller's current standing, with the check the execution
// decision makes of every approver. CanApprove keeps its first meaning, alarm proposals; Kinds
// answers for every kind.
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
	for _, kind := range inboxKinds {
		ok, err := m.approverStanding(ctx, claims.Tenant, claims.Username, doc.ApproverRoles(), kindSource[kind])
		if err != nil {
			return ApprovalAccess{}, err
		}
		if ok {
			out.Kinds = append(out.Kinds, kind)
		}
	}
	out.CanApprove = slices.Contains(out.Kinds, agentpolicy.KindAlarmAck)
	return out, nil
}
