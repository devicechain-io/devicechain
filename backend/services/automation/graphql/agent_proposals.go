// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// AGENT PROPOSALS (Preview): an agent asks for a new intent (proposeIntent) and a person decides.
// The agent's token is still refused by createIntent and publishIntent (intentWriter).

// proposingAgent is the guard of an agent's request, and of its reads of its own proposals. Like
// previewIntent it needs device:read: the answer says what the area learned about devices.
func (r *SchemaResolver) proposingAgent(ctx context.Context) (*model.Api, actiongate.Proposer, error) {
	proposer, err := actiongate.AuthorizeProposer(ctx, auth.IntentPropose)
	if err != nil {
		return nil, proposer, err
	}
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, proposer, err
	}
	if err := r.Lifecycle.admit(ctx, proposer.Tenant); err != nil {
		return nil, proposer, err
	}
	api, err := r.api()
	return api, proposer, err
}

// AgentIntentProposalInput is the GraphQL input of proposeIntent.
type AgentIntentProposalInput struct {
	Token       string
	Name        string
	Description *string
	Spec        string
	RequestId   string
	Rationale   *string
	DryRun      *bool

	ExpectedDigest *string
}

// ProposeIntent is an agent's request for a new intent.
func (r *SchemaResolver) ProposeIntent(ctx context.Context, args struct {
	Input AgentIntentProposalInput
}) (*AgentIntentProposalOutcomeResolver, error) {
	api, proposer, err := r.proposingAgent(ctx)
	if err != nil {
		return nil, err
	}
	in := args.Input
	out, err := api.ProposeIntent(ctx, proposer, model.IntentProposalRequest{
		Intent:    model.CreateRequest{Token: in.Token, Name: in.Name, Description: in.Description, Spec: in.Spec},
		RequestId: in.RequestId, Rationale: in.Rationale, DryRun: in.DryRun != nil && *in.DryRun, ExpectedDigest: in.ExpectedDigest,
		ReadsIntents: auth.Authorize(ctx, auth.IntentRead) == nil})
	if err != nil {
		return nil, err
	}
	return &AgentIntentProposalOutcomeResolver{OutcomeView: out.View(), m: out}, nil
}

// proposalReader is the guard of the ledger reads: a person with intent:read sees every proposal
// (nil viewer), an agent its own.
func (r *SchemaResolver) proposalReader(ctx context.Context) (*model.Api, *actiongate.Proposer, error) {
	if claims, ok := auth.ClaimsFromContext(ctx); ok && auth.IsAgentOrigin(claims) {
		api, proposer, err := r.proposingAgent(ctx)
		return api, &proposer, err
	}
	api, err := r.intentReader(ctx)
	return api, nil, err
}

// AgentProposals pages the ledger.
func (r *SchemaResolver) AgentProposals(ctx context.Context, args struct {
	Criteria struct {
		PageNumber int32
		PageSize   int32
		State      *string
		Kind       *string
	}
}) (*AgentProposalSearchResultsResolver, error) {
	api, viewer, err := r.proposalReader(ctx)
	if err != nil {
		return nil, err
	}
	c := args.Criteria
	found, err := api.AgentProposals(ctx, rdb.Pagination{PageNumber: c.PageNumber, PageSize: c.PageSize},
		actiongate.Search{State: c.State, Kind: c.Kind, Kinds: []string{string(actiongate.KindIntentPublish)}}, viewer)
	if err != nil {
		return nil, err
	}
	return &AgentProposalSearchResultsResolver{m: found}, nil
}

// AgentProposal reads one proposal.
func (r *SchemaResolver) AgentProposal(ctx context.Context, args struct{ Token string }) (*AgentProposalResolver, error) {
	api, viewer, err := r.proposalReader(ctx)
	if err != nil {
		return nil, err
	}
	return newAgentProposal(api.AgentProposalByToken(ctx, args.Token, viewer))
}

// proposalApprover is intentWriter for a decision about a proposal: what publishing needs, from a
// person's own session, with the sign-in the decision is recorded under.
func (r *SchemaResolver) proposalApprover(ctx context.Context, rule boundaryRule) (*model.Api, actiongate.Approver, error) {
	api, _, err := r.intentWriter(ctx, rule, writeAuthorities, publishAlsoNeeds...)
	if err != nil {
		return nil, actiongate.Approver{}, err
	}
	approver, err := actiongate.AuthorizeApprover(ctx, auth.IntentWrite)
	return api, approver, err
}

// ApproveAgentProposal records a person's approval; the final one publishes the intent.
func (r *SchemaResolver) ApproveAgentProposal(ctx context.Context, args struct {
	Token         string
	Digest        string
	ApprovalsSeen *int32
	RequiredSeen  *int32
}) (*AgentProposalResolver, error) {
	api, approver, err := r.proposalApprover(ctx, boundaryRequired)
	if err != nil {
		return nil, err
	}
	return newAgentProposal(api.ApproveAgentProposal(ctx, approver.Shown(args.ApprovalsSeen, args.RequiredSeen), args.Token, args.Digest))
}

// RejectAgentProposal records a person's rejection.
func (r *SchemaResolver) RejectAgentProposal(ctx context.Context, args struct {
	Token string
	Note  *string
}) (*AgentProposalResolver, error) {
	api, person, err := r.proposalApprover(ctx, stopsOnly)
	if err != nil {
		return nil, err
	}
	return newAgentProposal(api.RejectAgentProposal(ctx, person, args.Token, args.Note))
}

// AgentProposalResolver resolves AgentProposal.
type AgentProposalResolver struct {
	actiongate.View
	m *model.AgentProposal
}

func newAgentProposal(p *model.AgentProposal, err error) (*AgentProposalResolver, error) {
	if err != nil {
		return nil, err
	}
	return &AgentProposalResolver{View: actiongate.ViewOf(&p.Record, p.CreatedAt), m: p}, nil
}

func (r *AgentProposalResolver) Intent() (*AgentIntentResolver, error) {
	stored, err := model.ProposedIntentOf(r.m)
	if err != nil {
		return nil, err
	}
	return &AgentIntentResolver{m: stored}, nil
}

// AgentIntentResolver resolves AgentIntent.
type AgentIntentResolver struct{ m *model.ProposedIntent }

func (r *AgentIntentResolver) Token() string        { return r.m.Token }
func (r *AgentIntentResolver) Name() string         { return r.m.Name }
func (r *AgentIntentResolver) Description() *string { return r.m.Description }
func (r *AgentIntentResolver) Spec() string         { return string(r.m.Spec) }
func (r *AgentIntentResolver) SpecDigest() string   { return r.m.SpecDigest }

// AgentProposalSearchResultsResolver resolves AgentProposalSearchResults.
type AgentProposalSearchResultsResolver struct {
	m *model.AgentProposalSearchResults
}

func (r *AgentProposalSearchResultsResolver) Results() ([]*AgentProposalResolver, error) {
	out := make([]*AgentProposalResolver, 0, len(r.m.Results))
	for i := range r.m.Results {
		p, err := newAgentProposal(&r.m.Results[i], nil)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
func (r *AgentProposalSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{m: r.m.Pagination}
}

// AgentIntentProposalOutcomeResolver resolves AgentIntentProposalOutcome.
type AgentIntentProposalOutcomeResolver struct {
	actiongate.OutcomeView
	m *model.IntentProposalOutcome
}

func (r *AgentIntentProposalOutcomeResolver) Proposal() (*AgentProposalResolver, error) {
	if r.m.Proposal == nil {
		return nil, nil
	}
	return newAgentProposal(r.m.Proposal, nil)
}
func (r *AgentIntentProposalOutcomeResolver) Preview() *IntentPreviewResolver {
	if r.m.Preview == nil {
		return nil
	}
	return &IntentPreviewResolver{m: r.m.Preview}
}
