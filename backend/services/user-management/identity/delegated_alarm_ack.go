// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	delegatedAlarmAckProtocol = "delegated-alarm-ack/v1"
	delegatedAckPolicyVersion = "1"
	delegatedAckTTL           = time.Hour
	delegatedAckLimit         = 10
	delegatedAckMFA           = 15 * time.Minute
)

// DelegatedAlarmAckEnableEnv gates both role writes and live decisions. Keep it
// off until every user-management and device-management replica has upgraded.
const DelegatedAlarmAckEnableEnv = "DC_DELEGATED_ALARM_ACK_ENABLED"

// SetDelegatedAlarmAck is called at startup, before serving requests.
func (m *Manager) SetDelegatedAlarmAck(enabled bool) { m.delegatedAlarmAck = enabled }

// DelegatedAlarmAckBinding is the immutable proposer binding the area records at
// submission. A request carrying it also needs user-management's signed proof.
type DelegatedAlarmAckBinding struct {
	Customer      string `json:"customer"`
	Principal     string `json:"principal"`
	Session       string `json:"session"`
	Membership    string `json:"membership"`
	PolicyVersion string `json:"policy_version"`
}

// DelegatedAlarmAckProposal gives the downstream area the terms to record with
// the submission, including an attestation usable after the access token expires.
type DelegatedAlarmAckProposal struct {
	DelegatedAlarmAckBinding
	Protocol         string
	Review           approval.Approvers
	TTLSeconds       int32
	ProposalsPerHour int32
	ProposerProof    string
}

type delegatedAlarmAckDecision struct {
	Protocol string `json:"protocol"`
}

// allows requires a positive result from the ACK protocol. Legacy approvals and
// missing answers cannot satisfy it.
func (d delegatedAlarmAckDecision) allows() bool { return d.Protocol == delegatedAlarmAckProtocol }

// DelegatedAlarmAckProposalAuthority checks the original caller's verified
// console access token and live IAM standing for the selected customer.
func (m *Manager) DelegatedAlarmAckProposalAuthority(ctx context.Context, customer string) (*DelegatedAlarmAckProposal, error) {
	if !m.delegatedAlarmAck {
		return nil, nil
	}
	claims, anchor, err := delegatedAckCaller(ctx, customer, auth.AlarmDelegatedAckPropose)
	if err != nil {
		return nil, err
	}
	session, err := m.loadSession(claims.SessionID, claims.Username)
	if err != nil {
		return nil, delegatedAckSessionError(err)
	}
	var member *iam.Membership
	err = m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		member, _, err = m.delegatedAckMember(ctx, session, claims.Tenant, anchor, auth.AlarmDelegatedAckPropose)
		return err
	})
	if err != nil || member == nil {
		return nil, err
	}
	binding := DelegatedAlarmAckBinding{
		Customer: customer, Principal: claims.Username, Session: string(claims.SessionID),
		Membership: delegatedAckMembership(member), PolicyVersion: delegatedAckPolicyVersion,
	}
	proof, err := m.signDelegatedAckProof(claims.Tenant, binding)
	if err != nil {
		return nil, err
	}
	return &DelegatedAlarmAckProposal{
		DelegatedAlarmAckBinding: binding, Protocol: delegatedAlarmAckProtocol, ProposerProof: proof,
		Review: approval.Approvers{
			Required: 1, Authorities: []string{string(auth.AlarmDelegatedAckReview)},
			StepUpMaxAgeSeconds: int64(delegatedAckMFA / time.Second), SelfRule: approval.SelfNever,
			Policy: approval.Policy{Source: "customer-delegated-alarm-ack", Version: delegatedAckPolicyVersion},
		},
		TTLSeconds: int32(delegatedAckTTL / time.Second), ProposalsPerHour: delegatedAckLimit,
	}, nil
}

// DelegatedAlarmAckReviewAuthority requires a live reviewer bearer and signed
// evidence that the original caller qualified against the recorded binding.
func (m *Manager) DelegatedAlarmAckReviewAuthority(ctx context.Context, binding DelegatedAlarmAckBinding, proof string) (*string, error) {
	if !m.delegatedAlarmAck {
		return nil, nil
	}
	reviewer, anchor, err := delegatedAckCaller(ctx, binding.Customer, auth.AlarmDelegatedAckReview)
	if err != nil {
		return nil, err
	}
	if err := m.verifyDelegatedAckProof(ctx, reviewer.Tenant, binding, proof); err != nil {
		return nil, err
	}
	decision, err := m.decideDelegatedAlarmAck(ctx, binding, reviewer, anchor)
	if err != nil || !decision.allows() {
		return nil, err
	}
	return &decision.Protocol, nil
}

func delegatedAckCaller(ctx context.Context, customer string, grant auth.Authority) (*auth.Claims, string, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return nil, "", auth.ErrUnauthenticated
	}
	tenant, _ := core.TenantFromContext(ctx)
	anchor := auth.AnchorKindCustomer + ":" + customer
	if core.IsSystemContext(ctx) || tenant != claims.Tenant ||
		core.ValidateToken(tenant) != nil || core.ValidateToken(customer) != nil ||
		!delegatedAckClaim(ctx, claims, anchor, grant) {
		return nil, "", auth.ErrForbidden
	}
	return claims, anchor, nil
}

// Session records are read from the KV leader before one bounded IAM snapshot.
func (m *Manager) decideDelegatedAlarmAck(ctx context.Context, proposer DelegatedAlarmAckBinding, reviewer *auth.Claims, anchor string) (delegatedAlarmAckDecision, error) {
	var decision delegatedAlarmAckDecision
	tenant := reviewer.Tenant
	proposerSession, err := m.loadSession(auth.SessionID(proposer.Session), proposer.Principal)
	if err != nil {
		return decision, delegatedAckSessionError(err)
	}
	reviewerSession, err := m.loadSession(reviewer.SessionID, reviewer.Username)
	if err != nil {
		return decision, delegatedAckSessionError(err)
	}
	err = m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		proposerMember, _, err := m.delegatedAckMember(ctx, proposerSession, tenant, anchor, auth.AlarmDelegatedAckPropose)
		if err != nil || proposerMember == nil || delegatedAckMembership(proposerMember) != proposer.Membership {
			return err
		}
		reviewerMember, proof, err := m.delegatedAckMember(ctx, reviewerSession, tenant, anchor, auth.AlarmDelegatedAckReview)
		if err != nil || reviewerMember == nil || proposerMember.IdentityID == reviewerMember.IdentityID {
			return err
		}
		// Device-management uses the bearer's location grant to show position-derived
		// alarms. At review and again at commit, refuse a bearer that overstates it.
		live := auth.Claims{Authorities: reviewerMember.TenantAuthorities()}
		if reviewer.HasAuthority(auth.LocationRead) && !live.HasAuthority(auth.LocationRead) {
			return nil
		}
		now := m.clock()
		stepUp := auth.StepUp{MaxAge: delegatedAckMFA}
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

func delegatedAckMembership(mem *iam.Membership) string {
	return strconv.FormatUint(uint64(mem.ID), 10)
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

func (m *Manager) delegatedAckMember(ctx context.Context, session *sessionRecord, tenant, anchor string, grant auth.Authority) (*iam.Membership, *signIn, error) {
	id, err := m.iam.IdentityByEmail(ctx, session.Email)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil, nil, nil
	case err != nil:
		return nil, nil, err
	case !id.Enabled || isSuperuser(id) || session.Epoch == "" || session.Epoch != id.SessionEpoch:
		return nil, nil, nil
	}
	mem := findMembership(id.Memberships, tenant)
	if mem == nil {
		return nil, nil, nil
	}
	_, _, scope, proof, err := m.resolveTenantGrantRecord(ctx, session, id, tenant, mem, false)
	if err != nil {
		return nil, nil, delegatedAckSessionError(err)
	}
	if !slices.Contains(scope.Anchors(), anchor) {
		return nil, nil, nil
	}
	if !slices.ContainsFunc(mem.TenantRoles, func(role iam.Role) bool {
		return role.Scope == iam.ScopeTenant && role.TenantID != nil && *role.TenantID == tenant && slices.Contains(role.Authorities, string(grant))
	}) {
		return nil, nil, nil
	}
	return mem, proof, nil
}
