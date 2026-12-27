// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-device-management/model"
)

func (r *SchemaResolver) AutomationApprovalsWaiting(ctx context.Context) (*AutomationApprovalsWaitingResolver, error) {
	if err := authorizeReviewPolicyRead(ctx); err != nil {
		return nil, err
	}
	out, err := r.GetApi(ctx).AutomationApprovalsWaiting(ctx)
	if err != nil {
		return nil, err
	}
	return &AutomationApprovalsWaitingResolver{M: out}, nil
}

type AutomationApprovalsWaitingResolver struct {
	M *model.AutomationApprovalsWaiting
}

func (r *AutomationApprovalsWaitingResolver) Limited() bool { return r.M.Limited }

func (r *AutomationApprovalsWaitingResolver) Reviews() []*AutomationReviewWaitingResolver {
	out := make([]*AutomationReviewWaitingResolver, 0, len(r.M.Reviews))
	for _, row := range r.M.Reviews {
		out = append(out, &AutomationReviewWaitingResolver{M: row})
	}
	return out
}

func (r *AutomationApprovalsWaitingResolver) PolicyChanges() []*AutomationPolicyChangeWaitingResolver {
	out := make([]*AutomationPolicyChangeWaitingResolver, 0, len(r.M.PolicyChanges))
	for _, row := range r.M.PolicyChanges {
		out = append(out, &AutomationPolicyChangeWaitingResolver{M: row})
	}
	return out
}

type AutomationReviewWaitingResolver struct{ M model.AutomationReviewWaiting }

func (r *AutomationReviewWaitingResolver) Token() string        { return r.M.Review.Token }
func (r *AutomationReviewWaitingResolver) ProfileToken() string { return r.M.ProfileToken }
func (r *AutomationReviewWaitingResolver) RuleToken() *string   { return r.M.Review.RuleToken }
func (r *AutomationReviewWaitingResolver) Kind() string         { return r.M.Review.Kind }
func (r *AutomationReviewWaitingResolver) Outcome() string      { return r.M.Review.Outcome }
func (r *AutomationReviewWaitingResolver) CreatedBy() string    { return r.M.Review.CreatedBy }
func (r *AutomationReviewWaitingResolver) CreatedAt() string    { return rfc3339(r.M.Review.CreatedAt) }
func (r *AutomationReviewWaitingResolver) Approvals() int32     { return int32(r.M.Approvals) }
func (r *AutomationReviewWaitingResolver) RequiredApprovals() int32 {
	return int32(r.M.RequiredApprovals)
}

type AutomationPolicyChangeWaitingResolver struct {
	M model.AutomationPolicyChangeWaiting
}

func (r *AutomationPolicyChangeWaitingResolver) Token() string        { return r.M.Change.Token }
func (r *AutomationPolicyChangeWaitingResolver) ProfileToken() string { return r.M.ProfileToken }
func (r *AutomationPolicyChangeWaitingResolver) ProposedBy() string   { return r.M.Change.ProposedBy }
func (r *AutomationPolicyChangeWaitingResolver) ProposedAt() string {
	return rfc3339(r.M.Change.CreatedAt)
}
func (r *AutomationPolicyChangeWaitingResolver) EffectiveAt() *string {
	if !r.M.Change.EffectiveAt.Valid {
		return nil
	}
	return rfc3339Ptr(&r.M.Change.EffectiveAt.Time)
}
