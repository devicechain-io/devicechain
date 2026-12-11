// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const delegatedAlarmAckProtocol = "delegated-alarm-ack/v1"

type delegatedAlarmAckDecision struct {
	Protocol string `json:"protocol"`
}

// allows requires a positive result from the ACK protocol. Legacy approvals and
// missing answers cannot satisfy it.
func (d delegatedAlarmAckDecision) allows() bool { return d.Protocol == delegatedAlarmAckProtocol }

// decideDelegatedAlarmAck is dormant. Both claim sets must originate from verified
// console access tokens. The selected customer must be in both token scopes and
// both live memberships in the same tenant. The area will separately check targets.
// Session records are read from the KV leader before one bounded IAM snapshot.
func (m *Manager) decideDelegatedAlarmAck(ctx context.Context, proposer, reviewer *auth.Claims, customer string) (delegatedAlarmAckDecision, error) {
	var decision delegatedAlarmAckDecision
	if proposer == nil || reviewer == nil || proposer.Tenant != reviewer.Tenant ||
		core.ValidateToken(proposer.Tenant) != nil || core.ValidateToken(customer) != nil {
		return decision, auth.ErrForbidden
	}
	tenant := proposer.Tenant
	anchor := auth.AnchorKindCustomer + ":" + customer
	if !delegatedAckClaim(ctx, proposer, anchor, auth.AlarmDelegatedAckPropose) ||
		!delegatedAckClaim(ctx, reviewer, anchor, auth.AlarmDelegatedAckReview) {
		return decision, auth.ErrForbidden
	}
	proposerSession, err := m.loadSession(proposer.SessionID, proposer.Username)
	if err != nil {
		return decision, delegatedAckSessionError(err)
	}
	reviewerSession, err := m.loadSession(reviewer.SessionID, reviewer.Username)
	if err != nil {
		return decision, delegatedAckSessionError(err)
	}
	err = m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		proposerID, _, err := m.delegatedAckMember(ctx, proposerSession, tenant, anchor, auth.AlarmDelegatedAckPropose)
		if err != nil || proposerID == 0 {
			return err
		}
		reviewerID, proof, err := m.delegatedAckMember(ctx, reviewerSession, tenant, anchor, auth.AlarmDelegatedAckReview)
		if err != nil || reviewerID == 0 || proposerID == reviewerID {
			return err
		}
		now := m.clock()
		stepUp := auth.StepUp{MaxAge: 15 * time.Minute}
		if !auth.StepUpFresh(reviewer, stepUp, now) || !auth.StepUpFreshAt(proof.amr, proof.mfaAt, stepUp, now) {
			return nil
		}
		decision.Protocol = delegatedAlarmAckProtocol
		return ctx.Err()
	})
	if err != nil {
		return delegatedAlarmAckDecision{}, err
	}
	return decision, nil
}

func delegatedAckClaim(ctx context.Context, claims *auth.Claims, anchor string, grant auth.Authority) bool {
	sid, err := uuid.Parse(string(claims.SessionID))
	if err != nil || sid.String() != string(claims.SessionID) || claims.Username == "" {
		return false
	}
	scope, _ := auth.ScopeFromContext(auth.WithClaims(ctx, claims))
	return claims.HasAuthority(grant) && slices.Contains(scope.Anchors(), anchor)
}

func delegatedAckSessionError(err error) error {
	if errors.Is(err, errSessionEnded) || errors.Is(err, errTenantAccessDenied) {
		return nil
	}
	return err
}

func (m *Manager) delegatedAckMember(ctx context.Context, session *sessionRecord, tenant, anchor string, grant auth.Authority) (uint, *signIn, error) {
	id, err := m.iam.IdentityByEmail(ctx, session.Email)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return 0, nil, nil
	case err != nil:
		return 0, nil, err
	case !id.Enabled || isSuperuser(id) || session.Epoch == "" || session.Epoch != id.SessionEpoch:
		return 0, nil, nil
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil {
		return 0, nil, nil
	}
	_, _, scope, proof, err := m.resolveTenantGrantRecord(ctx, session, id, tenant, mem, false)
	if err != nil {
		return 0, nil, delegatedAckSessionError(err)
	}
	if !slices.Contains(scope.Anchors(), anchor) {
		return 0, nil, nil
	}
	if !slices.ContainsFunc(mem.TenantRoles, func(role iam.Role) bool {
		return role.TenantID != nil && *role.TenantID == tenant && slices.Contains(role.Authorities, string(grant))
	}) {
		return 0, nil, nil
	}
	return id.ID, proof, nil
}
