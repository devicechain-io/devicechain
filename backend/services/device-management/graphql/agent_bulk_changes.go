// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"

	"github.com/devicechain-io/dc-device-management/model"
)

// AgentBulkChangeProposalInput is the GraphQL input of proposeBulkChange.
type AgentBulkChangeProposalInput struct {
	Name              string
	Kind              string
	ConfigSet         *FleetConfigSetInput
	FacetsSet         *FleetFacetsSetInput
	DevicesSetEnabled *FleetDevicesSetEnabledInput
	GroupsMembership  *FleetGroupsMembershipInput
	DeviceTokens      []string
	Safety            *FleetOperationCreateSafetyInput
	RequestId         string
	Rationale         *string
	DryRun            *bool
	ExpectedDigest    *string
}

// ProposeBulkChange is an agent's request for a bulk change. Only an agent's token holding
// bulkchange:propose reaches the model; planBulkChange and startBulkChange still refuse it.
func (r *SchemaResolver) ProposeBulkChange(ctx context.Context, args struct {
	Input AgentBulkChangeProposalInput
}) (*AgentBulkChangeProposalOutcomeResolver, error) {
	proposer, err := actiongate.AuthorizeProposer(ctx, auth.BulkChangePropose)
	if err != nil {
		return nil, err
	}
	in := args.Input
	change := FleetOperationCreateRequestInput{Name: in.Name, Kind: in.Kind, ConfigSet: in.ConfigSet, FacetsSet: in.FacetsSet,
		DevicesSetEnabled: in.DevicesSetEnabled, GroupsMembership: in.GroupsMembership, DeviceTokens: in.DeviceTokens, Safety: in.Safety}
	out, err := r.GetApi(ctx).ProposeBulkChange(ctx, proposer, model.BulkChangeProposalRequest{
		Change: *change.toModel(), RequestId: in.RequestId, Rationale: in.Rationale, DryRun: in.DryRun != nil && *in.DryRun,
		ExpectedDigest: in.ExpectedDigest})
	if err != nil {
		return nil, err
	}
	return &AgentBulkChangeProposalOutcomeResolver{
		AgentProposalOutcomeResolver: AgentProposalOutcomeResolver{OutcomeView: out.View(), M: model.ProposalOutcome{Outcome: out.Outcome}, S: r}, plan: out.Plan}, nil
}

// AgentBulkChangeProposalOutcomeResolver resolves AgentBulkChangeProposalOutcome.
type AgentBulkChangeProposalOutcomeResolver struct {
	AgentProposalOutcomeResolver
	plan *model.FleetPlan
}

// Digest moves with what the devices hold, so it takes device:read.
func (r *AgentBulkChangeProposalOutcomeResolver) Digest(ctx context.Context) *string {
	if auth.Authorize(ctx, auth.DeviceRead) != nil {
		return nil
	}
	digest := r.OutcomeView.Digest()
	return &digest
}

func (r *AgentBulkChangeProposalOutcomeResolver) Plan() *FleetOperationPlanResolver {
	if r.plan == nil {
		return nil
	}
	return &FleetOperationPlanResolver{M: r.plan}
}

// AgentBulkChangeResolver resolves AgentBulkChange.
type AgentBulkChangeResolver struct {
	M model.ProposedBulkChange
	P *AgentProposalResolver
}

func (r *AgentBulkChangeResolver) Name() string           { return r.M.Name }
func (r *AgentBulkChangeResolver) Kind() string           { return r.M.Kind }
func (r *AgentBulkChangeResolver) Change() string         { return string(r.M.Intent) }
func (r *AgentBulkChangeResolver) ContractDigest() string { return r.M.ContractDigest }
func (r *AgentBulkChangeResolver) MaxPostsPerSecond() *int32 {
	return narrowInt(r.M.Safety.MaxPostsPerSecond)
}
func (r *AgentBulkChangeResolver) FailureThreshold() *int32 {
	return narrowInt(r.M.Safety.FailureThreshold)
}
func (r *AgentBulkChangeResolver) AmbiguityThreshold() *int32 {
	return narrowInt(r.M.Safety.AmbiguityThreshold)
}
func (r *AgentBulkChangeResolver) SettleDeadlineSeconds() int32 {
	return int32(r.M.Safety.SettleDeadlineSeconds)
}

func narrowInt(v *int64) *int32 {
	if v == nil {
		return nil
	}
	n := int32(*v)
	return &n
}

// CurrentValues is read on demand: only a review page asks for it. What devices hold is read with
// device:read, whoever may read the proposal: an agent may see its own without it.
func (r *AgentBulkChangeResolver) CurrentValues(ctx context.Context) (*AgentBulkChangeCurrentValuesResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	values, err := r.P.S.GetApi(ctx).ProposalCurrentValues(ctx, &r.P.M)
	if err != nil || values == nil {
		return nil, err
	}
	return &AgentBulkChangeCurrentValuesResolver{M: *values}, nil
}

// AgentBulkChangeCurrentValuesResolver resolves AgentBulkChangeCurrentValues.
type AgentBulkChangeCurrentValuesResolver struct{ M model.ProposalCurrentValues }

func (r *AgentBulkChangeCurrentValuesResolver) Digest() string { return r.M.Digest }
func (r *AgentBulkChangeCurrentValuesResolver) Changed() bool  { return r.M.Changed }
func (r *AgentBulkChangeCurrentValuesResolver) Values() []*AgentBulkChangeCurrentValueResolver {
	out := make([]*AgentBulkChangeCurrentValueResolver, 0, len(r.M.Held))
	for _, v := range r.M.Held {
		out = append(out, &AgentBulkChangeCurrentValueResolver{M: v})
	}
	return out
}

// AgentBulkChangeCurrentValueResolver resolves AgentBulkChangeCurrentValue.
type AgentBulkChangeCurrentValueResolver struct{ M model.ProposalCurrentValue }

func (r *AgentBulkChangeCurrentValueResolver) Value() *string     { return r.M.Value }
func (r *AgentBulkChangeCurrentValueResolver) ValueType() *string { return r.M.ValueType }
func (r *AgentBulkChangeCurrentValueResolver) DeviceCount() int32 { return int32(r.M.Devices) }
