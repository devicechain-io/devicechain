// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

func (api *Api) outcomeOwner(ctx context.Context, owner string) error {
	obs, ok := api.Seam.(Observer)
	if ok {
		a, err := obs.Standing(ctx, owner)
		if err == nil && a.Qualifies != nil && *a.Qualifies {
			return nil
		}
	}
	return refuse("OUTCOME_OWNER_STANDING", "owner standing unconfirmed")
}

// Rebuild only the stable terms. Ordinary decisions move the window, not the
// publication head. At insertion the report must still end at the newest row.
func (api *Api) outcomeBinding(tx *gorm.DB, s *trialState, tenant, token string, version int32, closing string, started *o.Binding) (o.Binding, o.Spec, error) {
	var b o.Binding
	var spec o.Spec
	i := s.index(token, version)
	p, ok := s.Published[token]
	if i < 0 || !ok {
		return b, spec, refuse(CodeVersionMismatch, "outcome retired or replaced")
	}
	if p.Refusal != "" {
		return b, spec, refuse("OUTCOME_REFUSED", "%s", p.Refusal)
	}
	if started == nil && s.Reset {
		return b, spec, refuse("OUTCOME_RESET", "trial reset pending")
	}
	policy, err := api.currentActuationPolicy(tx, tenant)
	if err != nil {
		return b, spec, err
	}
	if !policy.Enabled {
		return b, spec, refuse(CodeActuationOff, "review disabled")
	}
	t := s.Targets[i]
	var v OutcomeVersion
	q := tx.Where("tenant_id = ? AND token = ? AND version = ?", tenant, token, version)
	if err := q.Take(&v).Error; err != nil {
		return b, spec, err
	}
	spec, err = trialSpec(t)
	if err != nil || v.Spec != t.Spec || spec.Digest() != v.SpecDigest || v.CompilerBuild != intent.CompilerBuild || v.PublishedBy != p.Owner {
		return b, spec, refuse("OUTCOME_PUBLICATION_CHANGED", "publication binding changed")
	}
	floor := o.ReviewFloor()
	b = o.Binding{Format: "outcome-review/1", Tenant: tenant, Epoch: s.Epoch, Token: token, Version: version,
		Publisher: v.PublishedBy, CompilerBuild: v.CompilerBuild, SpecDigest: spec.Digest(), RequiredApprovals: int32(floor),
		PolicyGeneration: policy.Generation, Head: p.Head, Since: p.Since, Baseline: p.Baseline,
		Incarnation: t.Incarnation, Generation: t.Generation}
	// Device-management owns the expected baseline after Start. Its first
	// legitimate step can restart the trial without changing the publication.
	if started != nil {
		b.Head, b.Since, b.Baseline = started.Head, started.Since, started.Baseline
		return b, spec, nil
	}
	var row OutcomeDecision
	if err := tx.Where("tenant_id = ? AND token = ? AND version = ?", tenant, token, version).
		Order("evaluated_at DESC, digest DESC").Take(&row).Error; err != nil {
		return b, spec, err
	}
	if closing != "" && row.Digest != closing {
		return b, spec, refuse(CodeConflict, "trial advanced during request")
	}
	var e trialEvidence
	if err := json.Unmarshal([]byte(row.Evidence), &e); err != nil {
		return b, spec, err
	}
	if e.Publication != p {
		return b, spec, refuse("OUTCOME_BASELINE_CHANGED", "trial restarted")
	}
	if e.Standing.Qualifies == nil || !*e.Standing.Qualifies {
		return b, spec, refuse(CodeInvalidStanding, "latest tick lacks owner standing")
	}
	now, err := api.dbNow(tx)
	if err != nil {
		return b, spec, err
	}
	if !e.fresh(row.EvaluatedAt, spec, now) {
		return b, spec, refuse("OUTCOME_STALE_DECISION", "latest decision lacks fresh evidence")
	}
	return b, spec, nil
}

func loadOutcomeReview(db *gorm.DB, tenant, digest string) (OutcomeApproval, error) {
	var row OutcomeApproval
	err := db.Where("tenant_id = ? AND digest = ?", tenant, digest).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, rdb.NewNotFound("no matching outcome review exists")
	}
	return row, err
}

// OutcomeReview reads the stored evidence and votes even after withdrawal or retirement.
func (api *Api) OutcomeReview(ctx context.Context, digest string) (OutcomeApproval, error) {
	var row OutcomeApproval
	tenant, err := tenantOf(ctx)
	if err != nil {
		return row, err
	}
	if core.IsSystemContext(ctx) {
		return row, ErrSeamUnserved
	}
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: 2500 * time.Millisecond}, func(ctx context.Context, tx *gorm.DB) error {
		if err := rdb.CheckTenantFence(ctx, tx, tenant); err != nil {
			return err
		}
		row, err = loadOutcomeReview(tx, tenant, digest)
		return err
	})
	return row, err
}

const outcomePrefix = "outcome:"

// Only public operations supply a token. Withdrawal has no version argument.
type outcomeOperation struct {
	token   string
	version *int32
	decline bool
	receipt IntentPromotion
}

func decodeOutcomeReview(row OutcomeApproval, tenant string) (o.Review, []promotionRound, error) {
	r, err := o.ParseReview([]byte(row.Evidence), row.Digest)
	var rounds []promotionRound
	if err != nil || r.Tenant != tenant || r.Report.Last.Digest != row.DecisionDigest || !o.Decode(row.Reviews, &rounds) || len(rounds) != 1 {
		return r, nil, refuse(CodeStaleEvidence, "invalid stored outcome approval")
	}
	return r, rounds, nil
}

func (op *outcomeOperation) decode(row OutcomeApproval, tenant string) (o.Review, []promotionRound, error) {
	r, rounds, err := decodeOutcomeReview(row, tenant)
	if err != nil {
		return r, nil, err
	}
	if op != nil && (op.token != r.Token || op.version != nil && *op.version != r.Version) {
		return r, nil, refuse(CodeVersionMismatch, "the review is for a different outcome publication")
	}
	return r, rounds, nil
}

func outcomeSubject(r o.Review) PromotionSubject {
	return PromotionSubject{Owner: r.Publisher, Publisher: r.Publisher, Authors: []string{}, RequiredApprovals: r.RequiredApprovals,
		Token: r.Token, Version: r.Version, CohortSize: 1}
}

func (op *outcomeOperation) answer(row OutcomeApproval, tenant string, now time.Time) error {
	r, rounds, err := op.decode(row, tenant)
	if err != nil {
		return err
	}
	op.receipt = outcomeReceipt(row, r, rounds, now, true)
	return nil
}

// holds reports whether the review still describes the live trial under the tenant's present opt-in.
func (s *trialState) holds(r o.Review, policy IntentActuationPolicy) bool {
	p := s.Published[r.Token]
	return s.index(r.Token, r.Version) >= 0 && !s.Reset && p.Refusal == "" && policy.Enabled && policy.Generation == r.PolicyGeneration &&
		p.Head == r.Head && p.Since == r.Since && p.Baseline == r.Baseline
}

func outcomeReceipt(row OutcomeApproval, r o.Review, rounds []promotionRound, now time.Time, current bool) IntentPromotion {
	return promotionReceipt(promotionRow{Digest: outcomePrefix + row.Digest, RevokedAt: row.RevokedAt},
		PromotionEvidence{Subject: outcomeSubject(r)}, rounds, now, current)
}

func (api *Api) requestOutcomeActivation(ctx context.Context, tenant, token string, version int32, digest, actor string, renew bool) (IntentPromotion, error) {
	op := &outcomeOperation{token: token, version: &version}
	if !api.OutcomePreview {
		return op.receipt, ErrSeamUnserved
	}
	if renew {
		return op.receipt, refuse(CodeReviewClosed, "outcome reviews cannot be renewed")
	}
	// Replays survive trial advancement, retirement and withdrawal. A concurrent
	// first request is checked again under the same lock at insertion.
	err := api.writeTrial(ctx, func(tx *gorm.DB, _ *outcomeRuntime, s *trialState, now time.Time) error {
		row, err := loadOutcomeReview(tx, tenant, digest)
		if err != nil {
			return err
		}
		r, rounds, err := op.decode(row, tenant)
		if err != nil {
			return err
		}
		policy, err := api.currentActuationPolicy(tx, tenant)
		if err != nil {
			return err
		}
		op.receipt = outcomeReceipt(row, r, rounds, now, s.holds(r, policy))
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		_, err = api.requestOutcomeReview(ctx, token, version, actor, digest, op)
	}
	return op.receipt, err
}

func (api *Api) RequestOutcomeReview(ctx context.Context, token string, version int32, actor string) (OutcomeApproval, error) {
	if err := checkActor(actor); err != nil {
		return OutcomeApproval{}, err
	}
	if !api.OutcomePreview {
		return OutcomeApproval{}, ErrSeamUnserved
	}
	return api.requestOutcomeReview(ctx, token, version, actor, "", nil)
}

func (api *Api) requestOutcomeReview(ctx context.Context, token string, version int32, actor, expected string, op *outcomeOperation) (OutcomeApproval, error) {
	var row OutcomeApproval
	r, err := api.OutcomeTrialReport(ctx, token, version)
	if err != nil {
		return row, err
	}
	if !r.Counts {
		return row, refuse("OUTCOME_TRIAL_INCOMPLETE", "trial does not count")
	}
	var last trialEvidence
	if err := json.Unmarshal([]byte(r.Last.Evidence), &last); err != nil {
		return row, err
	}
	if err := api.outcomeOwner(ctx, last.Publication.Owner); err != nil {
		return row, err
	}
	err = api.writeTrial(ctx, func(tx *gorm.DB, rt *outcomeRuntime, s *trialState, now time.Time) error {
		b, spec, err := api.outcomeBinding(tx, s, rt.TenantId, token, version, r.Last.Digest, nil)
		if err != nil {
			return err
		}
		doc := o.Review{Binding: b, Report: r.summary()}
		wire, digest, err := doc.Freeze(spec)
		if err != nil {
			return err
		}
		if op != nil && digest != expected {
			return refuse(CodePromotionDigestMismatch, "review requires the current outcome evidence digest")
		}
		// The frozen digest identifies the whole round, including a final withdrawal.
		row, err = loadOutcomeReview(tx, rt.TenantId, digest)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			if err == nil && op != nil {
				return op.answer(row, rt.TenantId, now)
			}
			return err
		}
		reviews, err := json.Marshal([]promotionRound{{RequestedBy: actor, RequestedAt: now.UTC(), ReviewBy: now.Add(reviewWindow).UTC()}})
		if err != nil {
			return err
		}
		row = OutcomeApproval{Digest: digest, DecisionDigest: r.Last.Digest, Evidence: string(wire), Reviews: string(reviews)}
		if err := tx.Create(&row).Error; err != nil || op == nil {
			return err
		}
		return op.answer(row, rt.TenantId, now)
	})
	return row, err
}

func (api *Api) ApproveOutcomeReview(ctx context.Context, digest string, expectedRound int32) error {
	return api.checkOutcome(ctx, digest, &expectedRound, nil, false, nil)
}

func (api *Api) DeclineOutcomeReview(ctx context.Context, token string, version int32, digest string, round int32) (IntentPromotion, error) {
	raw, ok := strings.CutPrefix(digest, outcomePrefix)
	if !ok {
		return IntentPromotion{}, refuse(CodePromotionDigestMismatch, "an outcome review digest is required")
	}
	return api.voteOutcome(ctx, token, version, raw, round, true)
}

func (api *Api) voteOutcome(ctx context.Context, token string, version int32, digest string, round int32, decline bool) (IntentPromotion, error) {
	op := &outcomeOperation{token: token, version: &version, decline: decline}
	err := api.checkOutcome(ctx, digest, &round, nil, false, op)
	return op.receipt, err
}

// OutcomeApprovalUsable is a point-in-time check. The caller must check again
// at each effect. No remote call holds the tenant write lock.
func (api *Api) OutcomeApprovalUsable(ctx context.Context, digest string) (o.Offer, error) {
	var offer o.Offer
	if err := api.checkOutcome(ctx, digest, nil, &offer, false, nil); err != nil {
		return o.Offer{}, err
	}
	return offer, nil
}

type outcomeOffers interface {
	OfferOutcomeExecution(context.Context, o.Offer) (*ExecutionState, error)
	RevokeOutcomeOffer(context.Context, string) error
}

func (api *Api) PrepareOutcomeExecution(ctx context.Context, digest string) (*ExecutionState, error) {
	return api.prepareOutcomeExecution(ctx, digest, nil)
}

func (api *Api) prepareOutcomeExecution(ctx context.Context, digest string, op *outcomeOperation) (*ExecutionState, error) {
	var offer o.Offer
	if err := api.checkOutcome(ctx, digest, nil, &offer, false, op); err != nil {
		return nil, err
	}
	seam, ok := api.Seam.(outcomeOffers)
	if !ok {
		return nil, ErrSeamUnserved
	}
	return seam.OfferOutcomeExecution(ctx, offer)
}

func (api *Api) checkOutcome(ctx context.Context, digest string, vote *int32, offer *o.Offer, acting bool, op *outcomeOperation) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	// Only the withdrawal pass checks a started review without issuing terms.
	withdrawing := acting && offer == nil
	if !api.OutcomePreview && !withdrawing || core.IsSystemContext(ctx) {
		return ErrSeamUnserved
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	row, err := loadOutcomeReview(api.RDB.DB(ctx), tenant, digest)
	if err != nil {
		return err
	}
	r, rounds, err := op.decode(row, tenant)
	if err != nil {
		return err
	}
	if row.RevokedAt != nil {
		return refuse("OUTCOME_REVOKED", "review revoked")
	}
	round := &rounds[0]
	subject := outcomeSubject(r)
	var reviewer string
	var record func(time.Time) error
	var standingErr error
	if vote != nil {
		claims, err := api.reviewSigner(ctx, tenant)
		if err != nil {
			return err
		}
		reviewer = claims.Username
		record, err = api.prepareVote(ctx, claims, subject, rounds, false, *vote, op != nil && op.decline)
		if err != nil {
			return err
		}
	} else if offer != nil {
		if round.ExpiresAt == nil || int32(len(round.Votes)) < r.RequiredApprovals {
			return refuse("OUTCOME_FLOOR_UNMET", "independent votes still required")
		}
		var sessions []PromotionSession
		for _, v := range round.Votes {
			sessions = append(sessions, v.PromotionSession)
		}
		reviewers, err := api.confirmReviewers(ctx, sessions)
		standingErr = err
		*offer = o.Offer{Review: row.Evidence, ReviewDigest: digest, ExpiresAt: *round.ExpiresAt}
		// The standing service need not answer in voting order.
		for _, session := range sessions {
			for _, p := range reviewers {
				if p.Principal == session.Principal && p.Incarnation != "" {
					offer.Reviewers = append(offer.Reviewers, o.Reviewer{Principal: p.Principal, Incarnation: p.Incarnation, Session: session.Sid})
				}
			}
		}
		if len(offer.Reviewers) != len(sessions) || len(reviewers) != len(sessions) {
			standingErr = refuse(CodeInvalidStanding, "reviewer identity unconfirmed")
		}
	}
	if standingErr == nil && (vote != nil || offer != nil) {
		standingErr = api.outcomeOwner(ctx, r.Publisher)
	}
	var started *o.Binding
	if acting {
		started = &r.Binding
	} else if standingErr != nil {
		return standingErr
	}
	return api.writeStoredTrial(ctx, func(tx *gorm.DB, rt *outcomeRuntime, s *trialState, _ time.Time) error {
		current, err := loadOutcomeReview(tx, tenant, digest)
		if err != nil {
			return err
		}
		if current.RevokedAt != nil || current != row {
			return refuse(CodeConflict, "approval changed during standing check")
		}
		b, _, err := api.outcomeBinding(tx, s, rt.TenantId, r.Token, r.Version, "", started)
		if err != nil {
			return err
		}
		switch {
		case b.Epoch != r.Epoch:
			return refuse("OUTCOME_EPOCH_CHANGED", "tenant incarnation changed")
		case b.PolicyGeneration != r.PolicyGeneration:
			return refuse("OUTCOME_POLICY_CHANGED", "opt-in generation changed")
		case b.Baseline != r.Baseline || b.Head != r.Head || b.Since != r.Since:
			return refuse("OUTCOME_BASELINE_CHANGED", "trial restarted")
		case b != r.Binding:
			return refuse("OUTCOME_IDENTITY_CHANGED", "binding changed")
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		if record == nil {
			if round.ExpiresAt == nil || !now.Before(*round.ExpiresAt) {
				return refuse("OUTCOME_EXPIRED", "approval expired")
			}
			return standingErr
		}
		if err := record(now); err != nil {
			return err
		}
		raw, err := json.Marshal(rounds)
		if err != nil {
			return err
		}
		row.Reviews = string(raw)
		changes := map[string]any{"reviews": row.Reviews}
		if round.Refused {
			row.RevokedAt, row.RevokedBy = &now, &reviewer
			changes["revoked_at"], changes["revoked_by"] = now.UTC(), reviewer
		}
		if err := tx.Model(&row).Where("tenant_id = ? AND digest = ?", tenant, digest).Updates(changes).Error; err != nil || op == nil {
			return err
		}
		return op.answer(row, tenant, now)
	})
}

// RevokeOutcomeApproval also withdraws a pending request, including after retirement.
// The public API must authorize the caller before invoking this method.
func (api *Api) RevokeOutcomeApproval(ctx context.Context, digest, actor string) error {
	return api.revokeOutcomeApproval(ctx, digest, actor, nil)
}

func (api *Api) revokeOutcomeApproval(ctx context.Context, digest, actor string, op *outcomeOperation) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	err := api.writeStoredTrial(ctx, func(tx *gorm.DB, rt *outcomeRuntime, _ *trialState, now time.Time) error {
		row, err := loadOutcomeReview(tx, rt.TenantId, digest)
		if err != nil {
			return err
		}
		first := row.RevokedAt == nil
		if first {
			row.RevokedAt, row.RevokedBy = &now, &actor
		}
		if op != nil {
			err = op.answer(row, rt.TenantId, now)
		}
		if err != nil || !first {
			return err
		}
		return tx.Model(&row).Where("tenant_id = ? AND digest = ?", rt.TenantId, digest).
			Updates(map[string]any{"revoked_at": now.UTC(), "revoked_by": actor}).Error
	})
	if err != nil {
		return err
	}
	// The local withdrawal stands, so whatever went wrong from here leaves only the other side
	// open. That includes a coded refusal: device-management records an unknown digest as
	// withdrawn and refuses only what it could not carry out. Retrying repeats the same revoke.
	err = ErrSeamUnserved
	if seam, ok := api.Seam.(outcomeOffers); ok {
		err = seam.RevokeOutcomeOffer(ctx, digest)
	}
	if err != nil {
		tenant, _ := core.TenantFromContext(ctx)
		log.Warn().Err(err).Str("tenant", tenant).Str("review", digest).Msg("The review is withdrawn, but device-management has not confirmed it")
		return refuse(CodeWithdrawalUnconfirmed, "the review is withdrawn here, but it is not confirmed that device-management stopped; repeat it")
	}
	return nil
}
