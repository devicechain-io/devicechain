// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"gorm.io/gorm"
)

// CodeApprovalNotCurrent refuses terms whose review is not approved, or no longer covers the intent.
const CodeApprovalNotCurrent = "APPROVAL_NOT_CURRENT"

// executionActive is the one state of device-management's permission in which an intent acts.
const executionActive = "ACTIVE"

// ExecutionState is what device-management holds about one intent's permission to act.
type ExecutionState struct {
	State, TermsDigest, ApprovalDigest string
	ApprovalRound                      int32
}

// ExecutionOffer is the terms of one finished review.
type ExecutionOffer struct {
	IntentID                        int64
	Token                           string
	Version                         int32
	Epoch                           int64
	CompilerBuild, Spec, SpecDigest string
	ApprovalDigest                  string
	ApprovalRound                   int32
	ExpiresAt                       time.Time
	Members                         []byte
}

// ExecutionWave asks for the next bulk change under one approval.
type ExecutionWave struct {
	IntentID       int64
	Token          string
	Version        int32
	Epoch          int64
	SpecDigest     string
	ApprovalDigest string
	ApprovalRound  int32
	Standing       bool
}

// Executor is device-management's side of an acting intent. 🔴 This area holds no authority over a
// device: it offers terms a person must start there, and asks there for the next wave.
type Executor interface {
	// Execution answers nil when device-management holds no permission for the intent.
	Execution(ctx context.Context, token string) (*ExecutionState, error)
	OfferExecution(ctx context.Context, o ExecutionOffer) (*ExecutionState, error)
	// RunWave answers why no bulk change was made, or empty when one was.
	RunWave(ctx context.Context, w ExecutionWave) (string, error)
}

// approvedTerms reads the exact approval and judges it against the intent as it is now. standing is
// false when it was revoked, ran out, or covers another publication, epoch or opt-in. Unlike a
// review, it does not require the reviewed plan to be the latest: an acting intent changes its plan.
func (api *Api) approvedTerms(db *gorm.DB, in *Intent, digest string, number int32) (evidence PromotionEvidence, round promotionRound, standing bool, err error) {
	row, evidence, rounds, err := loadPromotion(db, in.TenantId, in.Token, digest)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return evidence, round, false, nil
	}
	if err != nil {
		return evidence, round, false, err
	}
	if number < 1 || int(number) > len(rounds) {
		return evidence, round, false, nil
	}
	round = rounds[number-1]
	policy, err := api.currentActuationPolicy(db, in.TenantId)
	if err != nil {
		return evidence, round, false, err
	}
	now, err := api.dbNow(db)
	if err != nil {
		return evidence, round, false, err
	}
	s := evidence.Subject
	standing = row.RevokedAt == nil && round.ExpiresAt != nil && now.Before(*round.ExpiresAt) &&
		policy.Enabled && policy.Generation == s.PolicyGeneration &&
		in.ID == s.IntentID && in.PublishedVersion.Valid && in.PublishedVersion.Int32 == s.Version &&
		in.Epoch == s.Epoch && in.Lifecycle == string(intent.LifecycleShadow)
	return evidence, round, standing, nil
}

// PrepareIntentExecution hands the approved terms to device-management, where a person may start
// them. The review must still be current in full, and every counted reviewer still qualified.
func (api *Api) PrepareIntentExecution(ctx context.Context, token string, version int32, digest string) (*ExecutionState, error) {
	receipt, err := api.IntentApproval(ctx, token, version, digest)
	if err != nil {
		return nil, err
	}
	if receipt.State != "APPROVED" {
		return nil, refuse(CodeApprovalNotCurrent, "the review is %s; an intent acts only on a current approval", receipt.State)
	}
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	db := api.RDB.DB(ctx)
	in, err := findIntent(db, tenant, token)
	if err != nil {
		return nil, err
	}
	evidence, round, standing, err := api.approvedTerms(db, in, digest, receipt.Round)
	if err != nil {
		return nil, err
	}
	if !standing || !reflect.DeepEqual(evidence.Subject, receipt.Evidence.Subject) {
		return nil, refuse(CodeApprovalNotCurrent, "the review no longer covers this intent; review it again")
	}
	sessions := make([]PromotionSession, 0, len(round.Votes))
	for _, vote := range round.Votes {
		sessions = append(sessions, vote.PromotionSession)
	}
	if api.PromotionStanding == nil || api.PromotionStanding.CheckIntentReviewers(ctx, sessions) != nil {
		return nil, refuse(CodeInvalidStanding, "the reviewers' current standing could not be confirmed")
	}
	v, err := versionOf(db, tenant, int64(in.ID), version)
	if err != nil {
		return nil, err
	}
	if api.Execution == nil {
		return nil, refuse(CodeDependencyUnavailable, "device-management could not be reached")
	}
	return api.Execution.OfferExecution(ctx, ExecutionOffer{IntentID: int64(in.ID), Token: token, Version: version, Epoch: in.Epoch,
		CompilerBuild: v.CompilerBuild, Spec: v.Spec, SpecDigest: v.SpecDigest, ApprovalDigest: digest, ApprovalRound: receipt.Round,
		ExpiresAt: *round.ExpiresAt, Members: evidence.Subject.Members})
}

// requestWave follows a completed evaluation. For a tenant that never opted into review it sends
// nothing. For an intent device-management says is acting, it confirms the approval here and asks for
// the next wave there; an approval that no longer stands is reported as such, which stops the intent.
func (api *Api) requestWave(ctx context.Context, cand TickCandidate) (string, error) {
	ctx = core.WithTenant(ctx, cand.TenantID)
	db := api.RDB.DB(ctx)
	policy, err := readActuationPolicy(db, cand.TenantID)
	if err != nil || policy.Generation == 0 || api.Execution == nil {
		return "", err
	}
	var in Intent
	if err := db.Where("tenant_id = ? AND id = ?", cand.TenantID, cand.IntentID).Take(&in).Error; err != nil {
		return "", err
	}
	state, err := api.Execution.Execution(ctx, in.Token)
	if err != nil || state == nil || state.State != executionActive {
		return "", err
	}
	_, _, standing, err := api.approvedTerms(db, &in, state.ApprovalDigest, state.ApprovalRound)
	if err != nil {
		return "", err
	}
	var rt IntentRuntime
	if err := db.Select("owner_qualifies").Where("tenant_id = ? AND intent_id = ?", cand.TenantID, cand.IntentID).Take(&rt).Error; err != nil {
		return "", err
	}
	if !rt.OwnerQualifies.Valid {
		return "", nil // The owner's standing is unknown: ask for nothing, and stop nothing.
	}
	digest, err := publishedDigestOf(db, &in)
	if err != nil {
		return "", err
	}
	return api.Execution.RunWave(ctx, ExecutionWave{IntentID: int64(in.ID), Token: in.Token, Version: in.PublishedVersion.Int32,
		Epoch: in.Epoch, SpecDigest: digest, ApprovalDigest: state.ApprovalDigest, ApprovalRound: state.ApprovalRound,
		Standing: standing && rt.OwnerQualifies.Bool})
}

// waveDue says whether an evaluation observed the intent well enough to ask for a wave.
func waveDue(ev Evaluation, err error) bool {
	return err == nil && !ev.Result.Parked && !ev.Result.EpochMoved &&
		(ev.Outcome == intent.OutcomeRecorded || ev.Outcome == intent.OutcomeUnchanged)
}
