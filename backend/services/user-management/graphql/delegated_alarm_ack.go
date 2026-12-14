// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-user-management/identity"
)

type delegatedAlarmAckProposalResolver struct {
	proposal *identity.DelegatedAlarmAckProposal
}

func (r *delegatedAlarmAckProposalResolver) Protocol() string      { return r.proposal.Protocol }
func (r *delegatedAlarmAckProposalResolver) Customer() string      { return r.proposal.Customer }
func (r *delegatedAlarmAckProposalResolver) Principal() string     { return r.proposal.Principal }
func (r *delegatedAlarmAckProposalResolver) Session() string       { return r.proposal.Session }
func (r *delegatedAlarmAckProposalResolver) Membership() string    { return r.proposal.Membership }
func (r *delegatedAlarmAckProposalResolver) ProposerProof() string { return r.proposal.ProposerProof }
func (r *delegatedAlarmAckProposalResolver) TtlSeconds() int32     { return r.proposal.TTLSeconds }
func (r *delegatedAlarmAckProposalResolver) ProposalsPerHour() int32 {
	return r.proposal.ProposalsPerHour
}

type delegatedAlarmAckReviewTermsResolver struct {
	proposal *identity.DelegatedAlarmAckProposal
}

func (r *delegatedAlarmAckReviewTermsResolver) Required() int32 {
	return int32(r.proposal.Review.Required)
}
func (r *delegatedAlarmAckReviewTermsResolver) Authorities() []string {
	return r.proposal.Review.Authorities
}
func (r *delegatedAlarmAckReviewTermsResolver) StepUpMaxAgeSeconds() int32 {
	return int32(r.proposal.Review.StepUpMaxAgeSeconds)
}
func (r *delegatedAlarmAckReviewTermsResolver) SelfRule() string {
	return string(r.proposal.Review.SelfRule)
}
func (r *delegatedAlarmAckReviewTermsResolver) PolicySource() string {
	return r.proposal.Review.Policy.Source
}
func (r *delegatedAlarmAckReviewTermsResolver) PolicyVersion() string {
	return r.proposal.Review.Policy.Version
}

func (r *delegatedAlarmAckProposalResolver) Review() *delegatedAlarmAckReviewTermsResolver {
	return &delegatedAlarmAckReviewTermsResolver{proposal: r.proposal}
}

func (r *SchemaResolver) DelegatedAlarmAckProposalAuthority(ctx context.Context, args struct{ Customer string }) (*delegatedAlarmAckProposalResolver, error) {
	proposal, err := r.getIdentityManager(ctx).DelegatedAlarmAckProposalAuthority(ctx, args.Customer)
	if err != nil || proposal == nil {
		return nil, err
	}
	return &delegatedAlarmAckProposalResolver{proposal: proposal}, nil
}

func (r *SchemaResolver) DelegatedAlarmAckReviewAuthority(ctx context.Context, args struct {
	Input struct {
		Customer, Principal, Session, Membership, PolicyVersion, ProposerProof string
	}
}) (*string, error) {
	input := args.Input
	binding := identity.DelegatedAlarmAckBinding{
		Customer: input.Customer, Principal: input.Principal, Session: input.Session,
		Membership: input.Membership, PolicyVersion: input.PolicyVersion,
	}
	return r.getIdentityManager(ctx).DelegatedAlarmAckReviewAuthority(ctx, binding, input.ProposerProof)
}
