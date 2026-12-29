// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
)

var promotionPolicyAuthorities = []auth.Authority{auth.IntentActuationPolicy}

func (r *SchemaResolver) IntentActuationPolicy(ctx context.Context) (*IntentActuationPolicyResolver, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	policy, err := api.IntentActuationPolicy(ctx)
	return &IntentActuationPolicyResolver{policy}, err
}

func (r *SchemaResolver) SetIntentActuationPolicy(ctx context.Context, args struct{ Enabled bool }) (*IntentActuationPolicyResolver, error) {
	rule := stopsOnly
	if args.Enabled {
		rule = boundaryRequired
	}
	api, actor, err := r.intentWriter(ctx, rule, promotionPolicyAuthorities)
	if err != nil {
		return nil, err
	}
	policy, err := api.SetIntentActuationPolicy(ctx, args.Enabled, actor)
	return &IntentActuationPolicyResolver{policy}, err
}

func (r *SchemaResolver) PreviewIntentActivation(ctx context.Context, args struct {
	Token          string
	Version        int32
	ApprovalDigest *string
}) (*IntentActivationPreviewResolver, error) {
	if _, err := r.intentCaller(ctx, auth.IntentRead, auth.DeviceRead); err != nil {
		return nil, err
	}
	api, err := r.api()
	if err != nil {
		return nil, err
	}
	if args.ApprovalDigest != nil {
		approval, err := api.IntentApproval(ctx, args.Token, args.Version, *args.ApprovalDigest)
		if err != nil {
			return nil, err
		}
		return &IntentActivationPreviewResolver{digest: approval.Digest, evidence: approval.Evidence,
			approval: &IntentApprovalResolver{approval}}, nil
	}
	preview, err := api.PreviewIntentActivation(ctx, args.Token, args.Version)
	return &IntentActivationPreviewResolver{digest: preview.Digest, evidence: preview.Evidence}, err
}

func (r *SchemaResolver) RequestIntentActivation(ctx context.Context, args struct {
	Token          string
	Version        int32
	EvidenceDigest string
	Renew          bool
}) (*IntentApprovalResolver, error) {
	api, actor, err := r.intentWriter(ctx, boundaryRequired, writeAuthorities, auth.DeviceRead)
	if err != nil {
		return nil, err
	}
	out, err := api.RequestIntentActivation(ctx, args.Token, args.Version, args.EvidenceDigest, actor, args.Renew)
	return &IntentApprovalResolver{out}, err
}

type intentVoteArgs struct {
	Token          string
	Version        int32
	ApprovalDigest string
	Round          int32
}

func (r *SchemaResolver) ApproveIntentActivation(ctx context.Context, args intentVoteArgs) (*IntentApprovalResolver, error) {
	return r.reviewIntent(ctx, args, false)
}

func (r *SchemaResolver) DeclineOutcomeReview(ctx context.Context, args intentVoteArgs) (*IntentApprovalResolver, error) {
	return r.reviewIntent(ctx, args, true)
}

func (r *SchemaResolver) reviewIntent(ctx context.Context, args intentVoteArgs, decline bool) (*IntentApprovalResolver, error) {
	api, _, err := r.intentWriter(ctx, boundaryRequired, []auth.Authority{auth.FleetOperate}, auth.IntentRead, auth.DeviceRead, auth.DeviceWrite)
	if err != nil {
		return nil, err
	}
	vote := api.ApproveIntentActivation
	if decline {
		vote = api.DeclineOutcomeReview
	}
	out, err := vote(ctx, args.Token, args.Version, args.ApprovalDigest, args.Round)
	return &IntentApprovalResolver{out}, err
}

// PrepareIntentExecution needs the authority that opts a tenant into review. The act itself is the
// person's startIntentExecution on device-management.
func (r *SchemaResolver) PrepareIntentExecution(ctx context.Context, args struct {
	Token          string
	Version        int32
	ApprovalDigest string
}) (*IntentExecutionTermsResolver, error) {
	api, _, err := r.intentWriter(ctx, boundaryRequired, promotionPolicyAuthorities)
	if err != nil {
		return nil, err
	}
	state, err := api.PrepareIntentExecution(ctx, args.Token, args.Version, args.ApprovalDigest)
	if err != nil {
		return nil, err
	}
	return &IntentExecutionTermsResolver{*state}, nil
}

type IntentExecutionTermsResolver struct{ m model.ExecutionState }

func (r *IntentExecutionTermsResolver) State() string       { return r.m.State }
func (r *IntentExecutionTermsResolver) TermsDigest() string { return r.m.TermsDigest }

func (r *SchemaResolver) RevokeIntentApproval(ctx context.Context, args struct {
	Token          string
	ApprovalDigest string
}) (*IntentApprovalResolver, error) {
	api, actor, err := r.intentWriter(ctx, stopsOnly, writeAuthorities)
	if err != nil {
		return nil, err
	}
	out, err := api.RevokeIntentApproval(ctx, args.Token, args.ApprovalDigest, actor)
	return &IntentApprovalResolver{out}, err
}

// IntentApprovalsWaiting takes the authorities approving takes, so it never lists a review the
// caller would be refused.
func (r *SchemaResolver) IntentApprovalsWaiting(ctx context.Context) (*IntentApprovalsWaitingResolver, error) {
	if _, err := r.intentCaller(ctx, auth.IntentRead, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate); err != nil {
		return nil, err
	}
	api, err := r.api()
	if err != nil {
		return nil, err
	}
	out, err := api.IntentApprovalsWaiting(ctx)
	if err != nil {
		return nil, err
	}
	return &IntentApprovalsWaitingResolver{waiting: out, api: api}, nil
}

type IntentApprovalsWaitingResolver struct {
	waiting model.WaitingPromotions
	api     *model.Api
}

// Resolve only on selection. An outcome failure stops at this nullable field.
func (r *IntentApprovalsWaitingResolver) Outcomes(ctx context.Context) (*OutcomeApprovalsWaitingResolver, error) {
	out, err := r.api.OutcomeApprovalsWaiting(ctx)
	if err != nil {
		return nil, err
	}
	return &OutcomeApprovalsWaitingResolver{out}, nil
}

type OutcomeApprovalsWaitingResolver struct{ waiting model.WaitingPromotions }

func (r *OutcomeApprovalsWaitingResolver) Limited() bool { return r.waiting.Limited }

func (r *OutcomeApprovalsWaitingResolver) Reviews() []*IntentReviewWaitingResolver {
	return waitingReviews(r.waiting)
}

func (r *IntentApprovalsWaitingResolver) Limited() bool { return r.waiting.Limited }
func (r *IntentApprovalsWaitingResolver) Reviews() []*IntentReviewWaitingResolver {
	return waitingReviews(r.waiting)
}

func waitingReviews(waiting model.WaitingPromotions) []*IntentReviewWaitingResolver {
	out := make([]*IntentReviewWaitingResolver, 0, len(waiting.Reviews))
	for _, receipt := range waiting.Reviews {
		out = append(out, &IntentReviewWaitingResolver{receipt})
	}
	return out
}

type IntentReviewWaitingResolver struct{ receipt model.IntentPromotion }

func (r *IntentReviewWaitingResolver) Token() string { return r.receipt.Evidence.Subject.Token }
func (r *IntentReviewWaitingResolver) CohortSize() int32 {
	return r.receipt.Evidence.Subject.CohortSize
}
func (r *IntentReviewWaitingResolver) RequiredApprovals() int32 {
	return r.receipt.Evidence.Subject.RequiredApprovals
}
func (r *IntentReviewWaitingResolver) Approval() *IntentApprovalResolver {
	return &IntentApprovalResolver{r.receipt}
}

func (r *IntentReviewWaitingResolver) ReviewedEvidence() *outcomeTrial {
	return resolveTrial(r.receipt.ReviewedEvidence)
}

type IntentActuationPolicyResolver struct{ policy model.IntentActuationPolicy }

func (r *IntentActuationPolicyResolver) Enabled() bool          { return r.policy.Enabled }
func (r *IntentActuationPolicyResolver) ActivationServed() bool { return ActivationServed }

type IntentActivationPreviewResolver struct {
	digest   string
	evidence model.PromotionEvidence
	approval *IntentApprovalResolver
}

func (r *IntentActivationPreviewResolver) Digest() string { return r.digest }
func (r *IntentActivationPreviewResolver) Version() int32 { return r.evidence.Subject.Version }
func (r *IntentActivationPreviewResolver) Epoch() string {
	return strconv.FormatInt(r.evidence.Subject.Epoch, 10)
}
func (r *IntentActivationPreviewResolver) SpecDigest() string { return r.evidence.Subject.SpecDigest }
func (r *IntentActivationPreviewResolver) CompilerBuild() string {
	return r.evidence.Subject.CompilerBuild
}
func (r *IntentActivationPreviewResolver) ObservationDigest() string {
	return r.evidence.Subject.ObservationDigest
}
func (r *IntentActivationPreviewResolver) CohortSize() int32 { return r.evidence.Subject.CohortSize }
func (r *IntentActivationPreviewResolver) RequiredApprovals() int32 {
	return r.evidence.Subject.RequiredApprovals
}
func (r *IntentActivationPreviewResolver) MaxDevicesPerWave() int32 {
	return r.evidence.Subject.MaxDevicesPerWave
}
func (r *IntentActivationPreviewResolver) MaxWavesPerHour() int32 {
	return r.evidence.Subject.MaxWavesPerHour
}
func (r *IntentActivationPreviewResolver) MaxOpenWaves() int32 {
	return r.evidence.Subject.MaxOpenWaves
}
func (r *IntentActivationPreviewResolver) Approval() *IntentApprovalResolver { return r.approval }
func (r *IntentActivationPreviewResolver) ShadowReport() *IntentShadowReportResolver {
	return &IntentShadowReportResolver{m: &r.evidence.Report}
}

type IntentApprovalResolver struct{ receipt model.IntentPromotion }

func (r *IntentApprovalResolver) Digest() string      { return r.receipt.Digest }
func (r *IntentApprovalResolver) Version() int32      { return r.receipt.Evidence.Subject.Version }
func (r *IntentApprovalResolver) Round() int32        { return r.receipt.Round }
func (r *IntentApprovalResolver) State() string       { return r.receipt.State }
func (r *IntentApprovalResolver) RequestedBy() string { return r.receipt.RequestedBy }
func (r *IntentApprovalResolver) RequestedAt() string { return rfc3339(r.receipt.RequestedAt) }
func (r *IntentApprovalResolver) ReviewBy() string    { return rfc3339(r.receipt.ReviewBy) }
func (r *IntentApprovalResolver) Reviewers() []string { return r.receipt.Reviewers }

func (r *IntentApprovalResolver) ExpiresAt() *string { return promotionTime(r.receipt.ExpiresAt) }
func (r *IntentApprovalResolver) RevokedAt() *string { return promotionTime(r.receipt.RevokedAt) }

func (r *IntentApprovalResolver) StandingCheckedAt() *string {
	return promotionTime(r.receipt.StandingCheckedAt)
}

func (r *IntentApprovalResolver) PriorApproval() *IntentPriorApprovalResolver {
	if r.receipt.PriorApproval == nil {
		return nil
	}
	return &IntentPriorApprovalResolver{prior: *r.receipt.PriorApproval}
}

type IntentPriorApprovalResolver struct{ prior model.PriorIntentApproval }

func (r *IntentPriorApprovalResolver) Round() int32        { return r.prior.Round }
func (r *IntentPriorApprovalResolver) ExpiresAt() string   { return rfc3339(r.prior.ExpiresAt) }
func (r *IntentPriorApprovalResolver) Reviewers() []string { return r.prior.Reviewers }

func promotionTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := rfc3339(*t)
	return &s
}
