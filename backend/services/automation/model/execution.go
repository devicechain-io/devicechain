// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// CodeApprovalNotCurrent refuses terms whose review is not approved, or no longer covers the intent.
const CodeApprovalNotCurrent = "APPROVAL_NOT_CURRENT"

// CodeWithdrawalUnconfirmed: review is off, or one review is withdrawn, but device-management did not
// confirm that what acted under it stopped. Repeating the same call repeats the withdrawal.
const CodeWithdrawalUnconfirmed = "WITHDRAWAL_UNCONFIRMED"

// Why the approval behind a permit no longer stands. device-management closes the permit with it.
const (
	permitWithdrawn   = "APPROVAL_WITHDRAWN"
	permitSuspended   = "INTENT_SUSPENDED"
	permitRetired     = "INTENT_RETIRED"
	permitPlanChanged = "PLAN_CHANGED"
)

const (
	// PermitInterval is how often each open permit's approval is confirmed. device-management lets a
	// permit post for five minutes after each confirmation.
	PermitInterval = time.Minute
	permitWorkers  = 4
	permitBudget   = 45 * time.Second
	// withdrawTimeout bounds the two calls a person waits for when review is turned off.
	withdrawTimeout = 30 * time.Second
)

// ExecutionState is what device-management holds once the terms were offered.
type ExecutionState struct{ State, TermsDigest string }

// ExecutionPermit is one open permit in device-management: a person let this approval act.
type ExecutionPermit struct {
	ID, Token, ApprovalDigest string
	ApprovalRound             int32
}

// OutcomePermit names only the frozen review and the exact terms a person started.
type OutcomePermit struct{ PermitID, ReviewDigest, TermsDigest string }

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
	Reviewers                       []PromotionReviewer
}

// Executor is device-management's side of an acting intent. 🔴 This area holds no authority over a
// device: it offers terms a person must start there, and confirms there that an approval still stands.
type Executor interface {
	OutcomePermits(context.Context, string) ([]OutcomePermit, string, error)
	ConfirmOutcomePermit(context.Context, OutcomePermit, string) error
	Permits(ctx context.Context) ([]ExecutionPermit, error)
	OfferExecution(ctx context.Context, o ExecutionOffer) (*ExecutionState, error)
	// RunWave confirms the permit, or closes it when stop says why its approval no longer stands. It
	// answers why no bulk change was made, or empty when one was.
	RunWave(ctx context.Context, permit, stop string) (string, error)
	// WithdrawPermits closes the permits together. Without an error, none of them acts again.
	WithdrawPermits(ctx context.Context, permits []string) error
	// Standing is the Observer's: whether principal could run a bulk change now.
	Standing(ctx context.Context, principal string) (StandingAnswer, error)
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
	if raw, ok := strings.CutPrefix(digest, outcomePrefix); ok {
		return api.prepareOutcomeExecution(ctx, raw, &outcomeOperation{token: token, version: &version})
	}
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
	if api.PromotionStanding == nil {
		return nil, refuse(CodeInvalidStanding, "the reviewers' current standing could not be confirmed")
	}
	reviewers, err := api.PromotionStanding.CheckIntentReviewers(ctx, sessions)
	if err != nil {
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
		ExpiresAt: *round.ExpiresAt, Members: evidence.Subject.Members, Reviewers: reviewers})
}

// permitStop answers why the approval behind a permit no longer stands, or empty when it does. An error
// means that is not known: the permit is neither confirmed nor closed, and it stops posting by itself.
func (api *Api) permitStop(ctx context.Context, tenant string, permit ExecutionPermit) (string, error) {
	db := api.RDB.DB(ctx)
	in, err := findIntent(db, tenant, permit.Token)
	if err != nil {
		return "", err
	}
	switch in.Lifecycle {
	case string(intent.LifecycleSuspended):
		return permitSuspended, nil
	case string(intent.LifecycleRetired):
		return permitRetired, nil
	}
	evidence, _, standing, err := api.approvedTerms(db, in, permit.ApprovalDigest, permit.ApprovalRound)
	if err != nil {
		return "", err
	}
	if !standing {
		return permitWithdrawn, nil
	}
	// Asked now: the last evaluation's answer may be a day old.
	owner, err := callSeam(ctx, 0, func() (StandingAnswer, error) { return api.Execution.Standing(ctx, in.Owner) })
	if err != nil {
		return "", err
	}
	if owner.Qualifies == nil {
		return "", errors.New("the intent owner's standing is not known")
	}
	if !*owner.Qualifies {
		return permitWithdrawn, nil
	}
	// device-management heeds this until the permit's first bulk change, which itself changes the plan.
	current, err := api.promotionStillCurrent(db, evidence.Subject)
	if err == nil && !current {
		return permitPlanChanged, nil
	}
	return "", err
}

// ConfirmPermits is one pass: for every tenant that ever opted into review it asks device-management for
// the open permits, judges each approval here, and reports the answer there.
func (api *Api) ConfirmPermits(ctx context.Context) error {
	if api.Execution == nil {
		return nil
	}
	tenants, err := api.RDB.TenantsWith(ctx, &IntentActuationPolicy{})
	if err != nil {
		return err
	}
	api.permitTurns.Range(func(tenant, _ any) bool { // A deleted tenant is never visited again.
		if !slices.Contains(tenants, tenant.(string)) {
			api.permitTurns.Delete(tenant)
		}
		return true
	})
	_, err = core.ForEachTenantN(ctx, tenants, permitWorkers, func(ctx context.Context, tenant string) error {
		ctx, cancel := context.WithTimeout(ctx, permitBudget)
		defer cancel()
		return errors.Join(api.reportPermits(ctx, tenant, ""), api.reportOutcomes(ctx, true, nil))
	})
	return err
}

// reportPermits reports the tenant's permits: all of them, or, right after a person changed the intent
// token names, only that its permit no longer stands. A pass that keeps running out of time on permits
// that cannot be confirmed must not leave the same ones out: each pass starts one further on.
func (api *Api) reportPermits(ctx context.Context, tenant, token string) error {
	permits, err := api.Execution.Permits(ctx)
	if errors.Is(err, ErrSeamUnserved) {
		return nil // An older device-management holds no permits.
	}
	if err != nil {
		return err
	}
	if token == "" && len(permits) == 0 {
		api.permitTurns.Delete(tenant)
	} else if token == "" {
		turn, _ := api.permitTurns.LoadOrStore(tenant, 0)
		api.permitTurns.Store(tenant, turn.(int)+1) // One pass handles a tenant once.
		first := turn.(int) % len(permits)
		permits = slices.Concat(permits[first:], permits[:first])
	}
	var errs []error
	for _, permit := range permits {
		if token != "" && permit.Token != token {
			continue
		}
		stop, err := api.permitStop(ctx, tenant, permit)
		if err == nil && (token == "" || stop != "") {
			_, err = api.Execution.RunWave(ctx, permit.ID, stop)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("the permit of intent %s: %w", permit.Token, err))
		}
	}
	return errors.Join(errs...)
}

// Check after listing so a later generation's permits cannot be in the list.
func (off IntentActuationPolicy) checkWithdrawal(db *gorm.DB) error {
	current, err := readActuationPolicy(db, off.TenantId)
	if err != nil {
		return err
	}
	if current.Generation != off.Generation || current.Enabled {
		return errors.New("the review policy was changed again")
	}
	return nil
}

// Fixed permits close together. Outcome permits acknowledge closure individually.
// A permit started later has no lease and faces the new policy before it gets one.
func (api *Api) withdrawPermits(ctx context.Context, off IntentActuationPolicy) error {
	if api.Execution == nil {
		return errors.New("device-management is not configured on this pod")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), withdrawTimeout)
	defer cancel()
	permits, err := api.Execution.Permits(ctx)
	if err != nil {
		return err
	}
	if err := off.checkWithdrawal(api.RDB.DB(ctx)); err != nil {
		return err
	}
	if len(permits) == 0 {
		return api.reportOutcomes(ctx, false, &off)
	}
	ids := make([]string, len(permits))
	for i, permit := range permits {
		ids[i] = permit.ID
	}
	return errors.Join(api.Execution.WithdrawPermits(ctx, ids), api.reportOutcomes(ctx, false, &off))
}

// stopActing tells device-management at once that a person suspended, retired or revoked, or published
// another version. It is best effort: the next pass says it again, and with neither the permit stops posting by itself.
// A tenant that never opted into review has no permit, so its people do not wait for the answer.
func (api *Api) stopActing(ctx context.Context, tenant, token string) {
	if api.Execution == nil {
		return
	}
	if policy, err := readActuationPolicy(api.RDB.DB(ctx), tenant); err == nil && policy.Generation == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := api.reportPermits(ctx, tenant, token); err != nil {
		log.Warn().Err(err).Str("tenant", tenant).Str("intent", token).
			Msg("Unable to tell device-management at once that an intent may no longer act; the next pass tells it again")
	}
}

// An older service has no outcome permits. Once a permit is listed, withdrawal
// needs a positive acknowledgment even during rollout.
func (api *Api) reportOutcomes(ctx context.Context, renew bool, off *IntentActuationPolicy) error {
	driver := api.Execution
	if driver == nil || renew && !api.OutcomePreview {
		return nil
	}
	// A permit needs a review stored here, and reviews are kept. A tenant without one
	// must not wait for, or fail on, a question about outcomes.
	var reviews []OutcomeApproval
	if err := api.RDB.DB(ctx).Select("digest").Limit(1).Find(&reviews).Error; err != nil || len(reviews) == 0 {
		return err
	}
	var result error
	for after := ""; ; {
		rows, next, err := driver.OutcomePermits(ctx, after)
		if after == "" && errors.Is(err, ErrSeamUnserved) {
			return result
		}
		if err != nil {
			return errors.Join(result, err)
		}
		// Policy shutdown withdraws the whole page, even if the original
		// review is unreadable. Fence the list against a later opt-in.
		if off != nil {
			if err := off.checkWithdrawal(api.RDB.DB(ctx)); err != nil {
				return errors.Join(result, err)
			}
		}
		for _, p := range rows {
			if off != nil {
				result = errors.Join(result, driver.ConfirmOutcomePermit(ctx, p, permitWithdrawn))
				continue
			}
			var offer *o.Offer
			if renew {
				offer = new(o.Offer)
			}
			err := api.checkOutcome(ctx, p.ReviewDigest, nil, offer, true, nil)
			switch CodeOf(err) {
			case CodeVersionMismatch, CodeActuationOff, "OUTCOME_POLICY_CHANGED", "OUTCOME_REVOKED", "OUTCOME_EXPIRED", "OUTCOME_REFUSED":
				err = driver.ConfirmOutcomePermit(ctx, p, permitWithdrawn)
			default:
				if err != nil || !renew {
					break
				}
				if digest, e := offer.TermsDigest(); e != nil || digest != p.TermsDigest {
					err = refuse(CodeStaleEvidence, "outcome terms changed")
				} else {
					err = driver.ConfirmOutcomePermit(ctx, p, "")
				}
			}
			if err != nil && (!renew || !errors.Is(err, ErrSeamUnserved)) {
				result = errors.Join(result, err)
			}
		}
		if next == "" {
			return result
		}
		after = next
	}
}

// Best effort after a publication change, including a lost commit reply.
// Only withdraw. A later minute pass retries any unanswered request.
func (api *Api) stopStaleOutcomes(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := api.reportOutcomes(ctx, false, nil); err != nil {
		log.Warn().Err(err).Msg("Unable to withdraw stale outcome permits")
	}
}
