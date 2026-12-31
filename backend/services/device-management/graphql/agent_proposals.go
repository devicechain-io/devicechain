// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	gql "github.com/graph-gophers/graphql-go"

	"github.com/devicechain-io/dc-device-management/model"
)

// AGENT PROPOSALS (agentic actions, preview). Every operation here starts with the actiongate
// check for its caller: an agent proposes (actiongate.AuthorizeProposer) and a person decides
// (actiongate.AuthorizeApprover). Neither check can be reached by the other kind of caller, and
// neither accepts a service token or a scoped grant.

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func rfc3339Ptr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := rfc3339(*t)
	return &s
}

// AgentProposalResolver resolves AgentProposal.
type AgentProposalResolver struct {
	actiongate.View
	M model.AgentProposal
	S *SchemaResolver
}

func newProposalResolver(m model.AgentProposal, s *SchemaResolver) *AgentProposalResolver {
	r := &AgentProposalResolver{M: m, S: s}
	r.View = actiongate.ViewOf(&r.M.Record, m.CreatedAt)
	return r
}

// readsValues reports whether the caller may learn what the devices hold. A bulk change's digest and
// payload move with it, so whoever may not is shown neither: an agent sees its own proposals
// without device:read.
func (r *AgentProposalResolver) readsValues(ctx context.Context) bool {
	return r.M.Kind != string(actiongate.KindBulkChange) || auth.Authorize(ctx, auth.DeviceRead) == nil
}

func (r *AgentProposalResolver) Digest(ctx context.Context) string {
	if !r.readsValues(ctx) {
		return ""
	}
	return r.View.Digest()
}

func (r *AgentProposalResolver) Payload(ctx context.Context) (string, error) {
	if r.readsValues(ctx) {
		return r.View.Payload(), nil
	}
	stored, err := model.ProposedBulkChangeOf(&r.M)
	if err != nil {
		return "", err
	}
	stored.ValuesDigest = ""
	raw, err := actiongate.Canonical(stored)
	return string(raw), err
}

func (r *AgentProposalResolver) BulkChange() (*AgentBulkChangeResolver, error) {
	stored, err := model.ProposedBulkChangeOf(&r.M)
	if err != nil || stored == nil {
		return nil, err
	}
	return &AgentBulkChangeResolver{M: *stored, P: r}, nil
}

// AgentAlarmProposalPreviewResolver resolves AgentAlarmProposalPreview.
type AgentAlarmProposalPreviewResolver struct{ M model.AlarmProposalPreview }

func (r *AgentAlarmProposalPreviewResolver) DeviceId() *gql.ID {
	if r.M.DeviceId == 0 {
		return nil
	}
	id := gql.ID(fmt.Sprint(r.M.DeviceId))
	return &id
}

func (r *AgentAlarmProposalPreviewResolver) RaisedTime() *string {
	return util.FormatTime(r.M.RaisedTime)
}
func (r *AgentAlarmProposalPreviewResolver) Severity() *string { return &r.M.Severity }

func (r *AgentAlarmProposalPreviewResolver) AlarmToken() string       { return r.M.AlarmToken }
func (r *AgentAlarmProposalPreviewResolver) State() string            { return r.M.State }
func (r *AgentAlarmProposalPreviewResolver) Acknowledged() bool       { return r.M.Acknowledged }
func (r *AgentAlarmProposalPreviewResolver) HidesLiveCondition() bool { return r.M.HidesLiveCondition }

// AgentProposalOutcomeResolver resolves AgentProposalOutcome.
type AgentProposalOutcomeResolver struct {
	actiongate.OutcomeView
	M model.ProposalOutcome
	S *SchemaResolver
}

func (r *AgentProposalOutcomeResolver) Proposal() *AgentProposalResolver {
	if r.M.Proposal == nil {
		return nil
	}
	return newProposalResolver(*r.M.Proposal, r.S)
}
func (r *AgentProposalOutcomeResolver) Preview() []*AgentAlarmProposalPreviewResolver {
	out := make([]*AgentAlarmProposalPreviewResolver, 0, len(r.M.Preview))
	for _, p := range r.M.Preview {
		out = append(out, &AgentAlarmProposalPreviewResolver{M: p})
	}
	return out
}

// AgentProposalSearchResultsResolver resolves AgentProposalSearchResults.
type AgentProposalSearchResultsResolver struct {
	M model.AgentProposalSearchResults
	S *SchemaResolver
	C context.Context
}

func (r *AgentProposalSearchResultsResolver) Results() []*AgentProposalResolver {
	out := make([]*AgentProposalResolver, 0, len(r.M.Results))
	for _, p := range r.M.Results {
		out = append(out, newProposalResolver(p, r.S))
	}
	return out
}

func (r *AgentProposalSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{M: r.M.Pagination, S: r.S, C: r.C}
}

// AgentAlarmProposalInput is the GraphQL input of proposeAlarmAction.
type AgentAlarmProposalInput struct {
	Action      string
	AlarmTokens []string
	RequestId   string
	Rationale   *string
	DryRun      *bool

	ExpectedDigest *string
}

// authorizeProposal checks the raw input before the model deduplicates alarm tokens.
// Every non-alarm mutation passes nil, even if the grant carries extra authorities.
func authorizeProposal(ctx context.Context, right auth.Authority, alarm *AgentAlarmProposalInput) (actiongate.Proposer, error) {
	proposer, err := actiongate.AuthorizeProposer(ctx, right)
	if err != nil || proposer.Client != auth.ConsoleAssistantClientID {
		return proposer, err
	}
	if right != auth.AlarmPropose || alarm == nil || alarm.Action != string(model.AlarmProposalAck) || len(alarm.AlarmTokens) != 1 {
		return actiongate.Proposer{}, actiongate.Refusal(actiongate.ReasonProposerNotInStanding,
			"the Console assistant may only propose acknowledging one alarm", true)
	}
	if (alarm.DryRun == nil || !*alarm.DryRun) && (alarm.ExpectedDigest == nil || *alarm.ExpectedDigest == "") {
		return actiongate.Proposer{}, actiongate.Refusal(actiongate.ReasonDependencyChanged,
			"submit the digest from the alarm preview", false)
	}
	return proposer, nil
}

// ProposeAlarmAction is an agent's request to acknowledge or clear alarms. Only an agent's token
// holding alarm:propose reaches the model.
func (r *SchemaResolver) ProposeAlarmAction(ctx context.Context, args struct {
	Input AgentAlarmProposalInput
}) (*AgentProposalOutcomeResolver, error) {
	proposer, err := authorizeProposal(ctx, auth.AlarmPropose, &args.Input)
	if err != nil {
		return nil, err
	}
	in := args.Input
	out, err := r.GetApi(ctx).ProposeAlarmAction(ctx, proposer, model.AlarmProposalRequest{
		Action: model.AlarmProposalAction(in.Action), AlarmTokens: in.AlarmTokens, RequestId: in.RequestId,
		Rationale: in.Rationale, DryRun: in.DryRun != nil && *in.DryRun, ExpectedDigest: in.ExpectedDigest,
	})
	if err != nil {
		return nil, err
	}
	return &AgentProposalOutcomeResolver{OutcomeView: out.View(), M: *out, S: r}, nil
}

// proposalViewer decides who may read the ledger, and which kinds: a person sees the kinds whose
// read authority they hold (nil viewer); an agent holding a proposal authority of this area sees
// its own client's proposals for the principal it acts for. Anyone else is refused, and so is every
// scoped caller.
func proposalViewer(ctx context.Context) (*actiongate.Proposer, []string, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return nil, nil, auth.ErrUnauthenticated
	}
	agent := auth.IsAgentOrigin(claims)
	// A service token is not agent-origin by the predicate, and no service token may read the
	// ledger: no service token is allowed on any agent path.
	if !agent && claims.TokenType != auth.TokenTypeAccess {
		return nil, nil, auth.ErrForbidden
	}
	var viewer *actiongate.Proposer
	var kinds []string
	var refusal error
	for _, kind := range actiongate.Kinds {
		rights, ok := model.ProposalRights[kind]
		if !ok {
			continue
		}
		var err error
		if agent {
			var p actiongate.Proposer
			if p, err = actiongate.AuthorizeProposer(ctx, rights.Propose); err == nil {
				viewer = &p
			}
		} else {
			err = auth.Authorize(ctx, rights.Read)
		}
		if err == nil {
			kinds = append(kinds, string(kind))
		} else if refusal == nil {
			refusal = err
		}
	}
	if len(kinds) == 0 {
		return nil, nil, refusal
	}
	return viewer, kinds, nil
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
	viewer, kinds, err := proposalViewer(ctx)
	if err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).AgentProposals(ctx, model.AgentProposalSearchCriteria{
		Pagination: rdb.Pagination{PageNumber: args.Criteria.PageNumber, PageSize: args.Criteria.PageSize},
		Search:     actiongate.Search{State: args.Criteria.State, Kind: args.Criteria.Kind, Kinds: kinds},
	}, viewer)
	if err != nil {
		return nil, err
	}
	return &AgentProposalSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// AgentProposal reads one proposal.
func (r *SchemaResolver) AgentProposal(ctx context.Context, args struct{ Token string }) (*AgentProposalResolver, error) {
	viewer, kinds, err := proposalViewer(ctx)
	if err != nil {
		return nil, err
	}
	p, err := r.GetApi(ctx).AgentProposalByToken(ctx, args.Token, viewer)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(kinds, p.Kind) {
		return nil, auth.ErrForbidden
	}
	return newProposalResolver(*p, r), nil
}

// authorizeDecision is the structural check on a person deciding the proposal token: every raw
// write its kind needs, from a person's own access token.
func (r *SchemaResolver) authorizeDecision(ctx context.Context, token string) (actiongate.Approver, error) {
	// One of the writes is asserted before the proposal is read, so that a caller who could decide
	// nothing learns nothing about it.
	var approver actiongate.Approver
	var refusal error
	allowed := false
	for _, kind := range actiongate.Kinds {
		rights, ok := model.ProposalRights[kind]
		if !ok || allowed {
			continue
		}
		a, err := actiongate.AuthorizeApprover(ctx, rights.Write[0])
		if err == nil {
			approver, allowed = a, true
		} else if refusal == nil {
			refusal = err
		}
	}
	if !allowed {
		return actiongate.Approver{}, refusal
	}
	p, err := r.GetApi(ctx).AgentProposalByToken(ctx, token, nil)
	if err != nil {
		return actiongate.Approver{}, err
	}
	rights, ok := model.ProposalRights[actiongate.Kind(p.Kind)]
	if !ok {
		return actiongate.Approver{}, auth.ErrForbidden
	}
	for _, w := range rights.Write {
		if err := auth.Authorize(ctx, w); err != nil {
			return actiongate.Approver{}, err
		}
	}
	return approver, nil
}

// ApproveAgentProposal records a person's approval.
func (r *SchemaResolver) ApproveAgentProposal(ctx context.Context, args struct {
	Token         string
	Digest        string
	ApprovalsSeen *int32
	RequiredSeen  *int32
	ValuesSeen    *string
}) (*AgentProposalResolver, error) {
	approver, err := r.authorizeDecision(ctx, args.Token)
	if err != nil {
		return nil, err
	}
	approver = approver.Shown(args.ApprovalsSeen, args.RequiredSeen)
	approver.ValuesSeen = args.ValuesSeen
	p, err := r.GetApi(ctx).ApproveAgentProposal(ctx, approver, args.Token, args.Digest)
	if err != nil {
		return nil, err
	}
	return newProposalResolver(*p, r), nil
}

// RejectAgentProposal records a person's rejection.
func (r *SchemaResolver) RejectAgentProposal(ctx context.Context, args struct {
	Token string
	Note  *string
}) (*AgentProposalResolver, error) {
	person, err := r.authorizeDecision(ctx, args.Token)
	if err != nil {
		return nil, err
	}
	p, err := r.GetApi(ctx).RejectAgentProposal(ctx, person, args.Token, args.Note)
	if err != nil {
		return nil, err
	}
	return newProposalResolver(*p, r), nil
}
