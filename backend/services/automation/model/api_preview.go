// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
)

// Eligible is the eligibility of a previewed spec whose target, declarations and overlap all
// pass. It is not a refusal code, and no refusal code spells it.
const Eligible = "ELIGIBLE"

// Preview is what a spec's target looks like right now, and whether the spec is eligible to be
// published as far as its target, its declarations and its overlap with other intents go.
//
// 🔴 ELIGIBLE IS NOT "WOULD PUBLISH". Publish also checks the intent's lifecycle and draft digest,
// and the tenant's observed-devices quota under its lock, and it asks device-management again.
// A preview repeats none of the first three (the quota on purpose: reading it without the lock
// would be a second implementation that can disagree with the one that decides), so a publish
// may still be refused.
type Preview struct {
	// Eligibility is Eligible, or the refusal code publish would answer about the target, the
	// declarations or the overlap.
	Eligibility string
	// Reason says why, when Eligibility is not Eligible.
	Reason string
	// TargetCode and OtherIntentToken are the refusal's structured fields, as publish serves
	// them in its extensions.
	TargetCode       string
	OtherIntentToken string
	// Observed is device-management's answer about the target: its member count, how its members
	// declare the key (a nil DeclaredValueType counts the members that do not), and how many
	// hold a value. It is nil when the target was not observed (a rejected target, or a refusal
	// decided before device-management was asked), and no count may be reported then.
	Observed *DigestAnswer
	// bound is the member limit Observed was read under.
	bound int64
}

// eligibilityCode reports whether code is a decided answer about a spec's target, declarations or
// overlap, which a preview serves as its eligibility. Every other refusal (an invalid document,
// no usable answer from device-management, a second preview in the tenant) is not an answer
// about the target, and stays an error.
func eligibilityCode(code string) bool {
	switch code {
	case CodeTargetRejected, CodeCeilingExceeded, CodeKeyUndeclared, CodeDeclaredTypeMismatch,
		CodeOverlappingIntent, CodeCandidateTargetRejected, CodeStoredSpecInvalid:
		return true
	}
	return false
}

// Preview observes the target of spec and decides its eligibility, through the function publish
// decides with (observeTarget), and writes nothing: no transaction is opened, and no version,
// event or epoch moves.
//
// token, when set, names the tenant's intent the spec is a draft of. That intent's own published
// version is then left out of the overlap, as publish leaves it out; an unknown token is
// NOT_FOUND. With no token the spec is compared against every live intent on its key and class.
//
// At most one preview runs per tenant in this pod: a second is refused CONFLICT at once rather
// than queued, so the cost a tenant can put on device-management through previews is bounded by
// one deadline. The slot is the previews' own, so a preview never refuses a publish.
func (api *Api) Preview(ctx context.Context, spec string, token *string) (*Preview, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	policy := api.admissionSnapshot()
	s, err := policy.parse([]byte(spec))
	if err != nil {
		return nil, refuse(CodeInvalidSpec, "%v", err)
	}
	release, err := api.previews.Enter(tenant)
	if err != nil {
		return nil, refuse(CodeConflict, "another preview is running in this tenant; retry when it finishes")
	}
	defer release()
	ctx, cancel := WithPublishDeadline(ctx)
	defer cancel()

	db := api.RDB.DB(ctx)
	var selfID int64
	if token != nil {
		in, err := findIntent(db, tenant, *token)
		if err != nil {
			return nil, err
		}
		selfID = int64(in.ID)
	}
	candidates, err := candidateGroup(db, tenant, s.Point.ConfigKey, string(s.Class))
	if err != nil {
		return nil, err
	}
	answer, err := observeTarget(ctx, s, selfID, candidates, api.Seam, api.Rulings, policy.ceiling(), api.parseStored)
	out := &Preview{Eligibility: Eligible, Observed: answer, bound: policy.ceiling()}
	if err != nil {
		var e *Error
		if !errors.As(err, &e) || !eligibilityCode(e.Code) {
			return nil, err
		}
		out.Eligibility, out.Reason = e.Code, e.Message
		out.TargetCode, out.OtherIntentToken = e.TargetCode, e.OtherIntentToken
	}
	// As in PhaseA: an answer reached once the deadline has passed is not one.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, unavailable(ctx, "the preview", ctxErr)
	}
	return out, nil
}
