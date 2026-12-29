// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	CodeReviewClosed        = "INTENT_REVIEW_CLOSED"
	CodeReviewRoundMismatch = "INTENT_REVIEW_ROUND_MISMATCH"
	CodeIndependentReview   = "INDEPENDENT_REVIEW_REQUIRED"
	promotionLife           = 7 * 24 * time.Hour
	reviewWindow            = 24 * time.Hour
)

// IntentActuationPolicy defaults to disabled when the tenant has no row.
type IntentActuationPolicy struct {
	TenantId     string    `gorm:"primaryKey;size:128;not null"`
	Enabled      bool      `gorm:"not null"`
	Generation   int64     `gorm:"not null"`
	Installation string    `gorm:"size:64;not null"`
	ChangedAt    time.Time `gorm:"not null"`
	ChangedBy    string    `gorm:"size:320;not null"`
}

func (IntentActuationPolicy) TableName() string { return "intent_actuation_policies" }

func readActuationPolicy(db *gorm.DB, tenant string) (IntentActuationPolicy, error) {
	var policy IntentActuationPolicy
	err := db.Where("tenant_id = ?", tenant).Take(&policy).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return IntentActuationPolicy{TenantId: tenant}, nil
	}
	return policy, err
}

func (api *Api) currentActuationPolicy(db *gorm.DB, tenant string) (IntentActuationPolicy, error) {
	policy, err := readActuationPolicy(db, tenant)
	if err != nil || !policy.Enabled {
		return policy, err
	}
	installation, err := api.verifiedInstallation()
	if err != nil {
		return IntentActuationPolicy{}, err
	}
	policy.Enabled = installation == policy.Installation
	return policy, nil
}

func (api *Api) verifiedInstallation() (string, error) {
	if api.PromotionInstallation != nil {
		if installation, err := api.PromotionInstallation(); err == nil && installation != "" {
			return installation, nil
		}
	}
	return "", refuse(CodeDependencyUnavailable, "this automation installation could not be verified")
}

func (api *Api) IntentActuationPolicy(ctx context.Context) (IntentActuationPolicy, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return IntentActuationPolicy{}, err
	}
	return api.currentActuationPolicy(api.RDB.DB(ctx), tenant)
}

func (api *Api) SetIntentActuationPolicy(ctx context.Context, enabled bool, actor string) (IntentActuationPolicy, error) {
	var out IntentActuationPolicy
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	if err := checkActor(actor); err != nil {
		return out, err
	}
	err = api.write(ctx, tenant, func(tx *gorm.DB, now time.Time) error {
		out, err = readActuationPolicy(tx, tenant)
		if err != nil {
			return err
		}
		installation := ""
		if enabled {
			installation, err = api.verifiedInstallation()
			if err != nil {
				return err
			}
		}
		if out.Enabled == enabled && (!enabled || installation == out.Installation) {
			return nil
		}
		// Every toggle invalidates reviews from the previous opt-in generation.
		out.Enabled, out.Generation, out.ChangedAt, out.ChangedBy = enabled, out.Generation+1, now.UTC(), actor
		out.Installation = installation
		if out.Generation == 1 {
			return tx.Create(&out).Error
		}
		return tx.Model(&out).Where("tenant_id = ?", tenant).Updates(map[string]any{
			"enabled": enabled, "generation": out.Generation, "installation": installation, "changed_at": out.ChangedAt, "changed_by": actor,
		}).Error
	})
	if err != nil || enabled {
		return out, err
	}
	if err := api.withdrawPermits(ctx, tenant, out); err != nil {
		log.Warn().Err(err).Str("tenant", tenant).Msg("Review is off, but the withdrawal of its acting intents is not confirmed")
		return out, refuse(CodeWithdrawalUnconfirmed, "review is off, but it is not confirmed that every acting intent has stopped; "+
			"repeat this request to confirm it. Without that, each one stops within five minutes")
	}
	return out, nil
}

type promotionRow struct {
	TenantId  string `gorm:"primaryKey;size:128;not null"`
	Digest    string `gorm:"primaryKey;size:71;not null"`
	Evidence  string `gorm:"type:text;not null"`
	Reviews   string `gorm:"type:text;not null"`
	RevokedAt *time.Time
	RevokedBy *string `gorm:"size:320"`
}

func (promotionRow) TableName() string    { return "intent_promotions" }
func (p promotionRow) AuditLabel() string { return p.Digest }

// PromotionSession binds a review to an individual human sign-in.
type PromotionSession struct {
	Principal string `json:"principal"`
	Sid       string `json:"sid"`
}

// PromotionReviewer is a reviewer as the identity that voted. It outlives the sign-in, but not a reset
// of the identity or its deletion.
type PromotionReviewer struct{ Principal, Incarnation string }

// PromotionStanding confirms every named reviewer under the current tenant's review authorities.
// A missing answer or transport failure refuses the review.
type PromotionStanding interface {
	CheckIntentReviewers(context.Context, []PromotionSession) ([]PromotionReviewer, error)
}

type promotionVote struct {
	PromotionSession
	At                time.Time
	StepUpAt          time.Time
	StandingCheckedAt time.Time
}

type promotionRound struct {
	RequestedBy string
	RequestedAt time.Time
	ReviewBy    time.Time
	Votes       []promotionVote
	ExpiresAt   *time.Time
	Refused     bool `json:",omitempty"`
}

// IntentPromotion is a review receipt. Its evidence captures the journal at request time and
// makes no claim about current retention. The digest stays the same across renewal rounds.
// StandingCheckedAt records when user-management last confirmed all counted voters in the
// current round. Any future activation must check every counted voter again.
type IntentPromotion struct {
	ReviewedEvidence      *OutcomeEvidence
	Digest                string
	Evidence              PromotionEvidence
	Round                 int32
	State                 string
	RequestedBy           string
	RequestedAt, ReviewBy time.Time
	ExpiresAt             *time.Time
	RevokedAt             *time.Time
	Reviewers             []string
	StandingCheckedAt     *time.Time
	PriorApproval         *PriorIntentApproval
}

// PriorIntentApproval is the unexpired approval that a renewal is replacing.
type PriorIntentApproval struct {
	Round     int32
	ExpiresAt time.Time
	Reviewers []string
}

func promotionReceipt(row promotionRow, evidence PromotionEvidence, rounds []promotionRound, now time.Time, current bool) IntentPromotion {
	round := rounds[len(rounds)-1]
	state := approval.StateRequested
	switch {
	case row.RevokedAt != nil:
		state = approval.StateRevoked
	case !current:
		state = approval.StateExpired
	case round.ExpiresAt != nil && now.Before(*round.ExpiresAt):
		state = approval.StateApproved
	case round.ExpiresAt != nil || !now.Before(round.ReviewBy):
		state = approval.StateExpired
	}
	out := IntentPromotion{Digest: row.Digest, Evidence: evidence, Round: int32(len(rounds)), State: string(state),
		RequestedBy: round.RequestedBy, RequestedAt: round.RequestedAt, ReviewBy: round.ReviewBy,
		ExpiresAt: round.ExpiresAt, RevokedAt: row.RevokedAt, Reviewers: promotionReviewers(round)}
	if len(round.Votes) != 0 {
		checked := round.Votes[len(round.Votes)-1].StandingCheckedAt
		if !checked.IsZero() {
			out.StandingCheckedAt = &checked
		}
	}
	if state == approval.StateRequested && len(rounds) > 1 {
		prior := rounds[len(rounds)-2]
		if prior.ExpiresAt != nil && now.Before(*prior.ExpiresAt) {
			out.PriorApproval = &PriorIntentApproval{
				Round: int32(len(rounds) - 1), ExpiresAt: *prior.ExpiresAt, Reviewers: promotionReviewers(prior),
			}
		}
	}
	return out
}

func promotionReviewers(round promotionRound) []string {
	reviewers := make([]string, 0, len(round.Votes))
	for _, vote := range round.Votes {
		reviewers = append(reviewers, vote.Principal)
	}
	return reviewers
}

func loadPromotion(db *gorm.DB, tenant, token, digest string) (promotionRow, PromotionEvidence, []promotionRound, error) {
	row, evidence, rounds, err := loadPromotionRow(db, tenant, digest)
	if err == nil && evidence.Subject.Token != token {
		return row, evidence, nil, rdb.NewNotFound("no matching intent review exists")
	}
	return row, evidence, rounds, err
}

func loadPromotionRow(db *gorm.DB, tenant, digest string) (promotionRow, PromotionEvidence, []promotionRound, error) {
	var row promotionRow
	var evidence PromotionEvidence
	var rounds []promotionRound
	if len(digest) != len(promotionDigest(nil)) {
		return row, evidence, nil, refuse(CodePromotionDigestMismatch, "an exact evidence digest is required")
	}
	err := db.Where("tenant_id = ? AND digest = ?", tenant, digest).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, evidence, nil, rdb.NewNotFound("no matching intent review exists")
	}
	if err != nil {
		return row, evidence, nil, err
	}
	evidence, rounds, err = decodePromotion(row)
	return row, evidence, rounds, err
}

// decodePromotion reads a stored review, refusing one whose evidence is not what its digest names.
func decodePromotion(row promotionRow) (PromotionEvidence, []promotionRound, error) {
	var evidence PromotionEvidence
	var rounds []promotionRound
	if promotionDigest([]byte(row.Evidence)) != row.Digest || json.Unmarshal([]byte(row.Evidence), &evidence) != nil ||
		evidence.Subject.Tenant != row.TenantId {
		return evidence, nil, refuse(CodeStaleEvidence, "stored review evidence is invalid")
	}
	if err := json.Unmarshal([]byte(row.Reviews), &rounds); err != nil || len(rounds) == 0 {
		return evidence, nil, refuse(CodeStaleEvidence, "stored review history is invalid")
	}
	return evidence, rounds, nil
}

func savePromotionReviews(tx *gorm.DB, row *promotionRow, rounds []promotionRound, insert bool) error {
	doc, err := json.Marshal(rounds)
	if err != nil {
		return err
	}
	row.Reviews = string(doc)
	if insert {
		return tx.Create(row).Error
	}
	return tx.Model(row).Where("tenant_id = ? AND digest = ?", row.TenantId, row.Digest).Update("reviews", row.Reviews).Error
}

// RequestIntentActivation starts a review of the exact preview digest. Opening a new review
// requires journal coverage of the full 24-hour evidence window. Repeating a request or renewing
// it reuses the saved report and still checks the live subject. Renewal needs new independent votes.
func (api *Api) RequestIntentActivation(ctx context.Context, token string, version int32, digest, actor string, renew bool) (IntentPromotion, error) {
	var out IntentPromotion
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	if err := checkActor(actor); err != nil {
		return out, err
	}
	if raw, ok := strings.CutPrefix(digest, outcomePrefix); ok {
		return api.requestOutcomeActivation(ctx, tenant, token, version, raw, actor, renew)
	}
	err = api.write(ctx, tenant, func(tx *gorm.DB, now time.Time) error {
		subject, from, to, err := api.promotionSubject(tx, tenant, token, version, true)
		if err != nil {
			return err
		}
		now, err = api.dbNow(tx)
		if err != nil {
			return err
		}
		var row promotionRow
		var evidence PromotionEvidence
		var rounds []promotionRound
		row, evidence, rounds, err = loadPromotion(tx, tenant, token, digest)
		insert := errors.Is(err, gorm.ErrRecordNotFound) && !renew
		switch {
		case insert:
			preview, doc, err := api.promotionPreview(tx, subject, from, to)
			if err != nil {
				return err
			}
			if digest != preview.Digest {
				return refuse(CodePromotionDigestMismatch, "review requires the current preview digest")
			}
			row = promotionRow{TenantId: tenant, Digest: digest, Evidence: string(doc)}
			evidence = preview.Evidence
		case err != nil:
			return err
		default:
			if !reflect.DeepEqual(evidence.Subject, subject) {
				return refuse(CodeStaleEvidence, "the pinned subject differs from the current shadow observation")
			}
			if row.RevokedAt != nil {
				return refuse(CodeReviewClosed, "this approval was revoked")
			}
			latest := rounds[len(rounds)-1]
			if !renew || latest.ExpiresAt == nil && now.Before(latest.ReviewBy) {
				out = promotionReceipt(row, evidence, rounds, now, true)
				return nil
			}
			if latest.ExpiresAt != nil && now.Before(latest.ExpiresAt.Add(-reviewWindow)) {
				return refuse(CodeReviewClosed, "renewal opens during the last day of approval")
			}
			if now.Add(promotionLife).After(rounds[0].RequestedAt.Add(approval.MaxStandingLifetime)) {
				return refuse(CodeReviewClosed, "renewal exceeds the 90-day limit")
			}
		}
		rounds = append(rounds, promotionRound{RequestedBy: actor, RequestedAt: now.UTC(), ReviewBy: now.Add(reviewWindow).UTC()})
		if err := savePromotionReviews(tx, &row, rounds, insert); err != nil {
			return err
		}
		out = promotionReceipt(row, evidence, rounds, now, true)
		return nil
	})
	return out, err
}

// IntentApproval returns the pinned evidence and latest review receipt for this publication.
// It reads the saved report regardless of current journal retention.
func (api *Api) IntentApproval(ctx context.Context, token string, version int32, digest string) (IntentPromotion, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return IntentPromotion{}, err
	}
	var out IntentPromotion
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: 2500 * time.Millisecond}, func(_ context.Context, tx *gorm.DB) error {
		row, evidence, rounds, err := loadPromotion(tx, tenant, token, digest)
		if err != nil {
			return err
		}
		if evidence.Subject.Version != version {
			return refuse(CodeVersionMismatch, "the review is for a different published version")
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		current := false
		if row.RevokedAt == nil {
			current, err = api.promotionStillCurrent(tx, evidence.Subject)
			if err != nil {
				return err
			}
		}
		out = promotionReceipt(row, evidence, rounds, now, current)
		return nil
	})
	return out, err
}

// A receipt can outlive the journal and an individual observation's freshness window.
// An intervening publication, lifecycle transition, plan or policy change ends its term.
func (api *Api) promotionStillCurrent(db *gorm.DB, subject PromotionSubject) (bool, error) {
	in, err := findIntent(db, subject.Tenant, subject.Token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !subjectPublished(subject, in) {
		return false, nil
	}
	policy, err := api.currentActuationPolicy(db, subject.Tenant)
	if err != nil || !policy.Enabled || policy.Generation != subject.PolicyGeneration {
		return false, err
	}
	var rt IntentRuntime
	err = db.Select("last_plan_id").Where("tenant_id = ? AND intent_id = ?", subject.Tenant, subject.IntentID).Take(&rt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return subjectPlanned(subject, rt), err
}

func subjectPublished(subject PromotionSubject, in *Intent) bool {
	return in.ID == subject.IntentID && in.Token == subject.Token && in.PublishedVersion.Valid && in.PublishedVersion.Int32 == subject.Version &&
		in.Epoch == subject.Epoch && in.Lifecycle == string(intent.LifecycleShadow) && subject.PlanID != 0
}

func subjectPlanned(subject PromotionSubject, rt IntentRuntime) bool {
	return rt.LastPlanId.Valid && rt.LastPlanId.Int64 == int64(subject.PlanID)
}

func (api *Api) reviewSigner(ctx context.Context, tenant string) (*auth.Claims, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims == nil || claims.Tenant != tenant || claims.SessionID == "" {
		return nil, refuse(CodeInvalidStanding, "review needs a person's own sign-in with recent TOTP step-up")
	}
	if !auth.StepUpFresh(claims, auth.StepUp{MaxAge: approval.MaxStepUpAge}, api.now()) {
		return nil, &Error{Code: CodeInvalidStanding, Message: "review needs a person's own sign-in with recent TOTP step-up", StepUpRequired: true}
	}
	if err := checkActor(claims.Username); err != nil {
		return nil, err
	}
	return claims, nil
}

func (api *Api) confirmReviewers(ctx context.Context, sessions []PromotionSession) ([]PromotionReviewer, error) {
	if api.PromotionStanding == nil {
		return nil, refuse(CodeInvalidStanding, "the reviewers' current standing could not be confirmed")
	}
	reviewers, err := api.PromotionStanding.CheckIntentReviewers(ctx, sessions)
	if err != nil {
		return nil, refuse(CodeInvalidStanding, "the reviewers' current standing could not be confirmed")
	}
	return reviewers, nil
}

// Check standing outside SQL. Apply only to the same rounds, after reloading
// the subject and checking for concurrent votes or revocation under the lock.
func (api *Api) prepareVote(ctx context.Context, claims *auth.Claims, subject PromotionSubject, rounds []promotionRound, revoked bool, expectedRound int32, decline bool) (func(time.Time) error, error) {
	if int32(len(rounds)) != expectedRound {
		return nil, refuse(CodeReviewRoundMismatch, "re-read the current review round before voting")
	}
	round := &rounds[len(rounds)-1]
	if revoked || round.ExpiresAt != nil {
		return nil, refuse(CodeReviewClosed, "this review round is closed")
	}
	if subject.Authors == nil {
		return nil, refuse(CodeUnknownAuthors, "review requires a publication with a complete draft author history")
	}
	if !independentReviewer(subject, rounds, claims.Username) {
		return nil, refuse(CodeIndependentReview, "each reviewer must be distinct from the requesters, owner, publisher, draft authors, and other reviewers")
	}
	reviewer := PromotionSession{Principal: claims.Username, Sid: string(claims.SessionID)}
	sessions := []PromotionSession{reviewer}
	for _, vote := range round.Votes {
		sessions = append(sessions, vote.PromotionSession)
	}
	if _, err := api.confirmReviewers(ctx, sessions); err != nil {
		return nil, err
	}
	standingCheckedAt := api.now().UTC()
	return func(now time.Time) error {
		if !now.Before(round.ReviewBy) {
			return refuse(CodeReviewClosed, "this review round has expired")
		}
		if !auth.StepUpFresh(claims, auth.StepUp{MaxAge: approval.MaxStepUpAge}, now) {
			return &Error{Code: CodeInvalidStanding, Message: "the second factor is no longer recent", StepUpRequired: true}
		}
		if decline {
			round.Refused = true
			return nil
		}
		round.Votes = append(round.Votes, promotionVote{PromotionSession: reviewer, At: now.UTC(), StepUpAt: claims.MfaTime.Time.UTC(), StandingCheckedAt: standingCheckedAt})
		if int32(len(round.Votes)) >= subject.RequiredApprovals {
			expires := now.Add(promotionLife).UTC()
			if expires.After(rounds[0].RequestedAt.Add(approval.MaxStandingLifetime)) {
				return refuse(CodeReviewClosed, "the approval would exceed the 90-day limit")
			}
			round.ExpiresAt = &expires
		}
		return nil
	}, nil
}

// ApproveIntentActivation records a vote only while the observed subject, tenant opt-in
// generation, and request round still match. It reviews the saved report and checks the live
// subject. The standing RPC runs outside database locks.
func (api *Api) ApproveIntentActivation(ctx context.Context, token string, version int32, digest string, expectedRound int32) (IntentPromotion, error) {
	if raw, ok := strings.CutPrefix(digest, outcomePrefix); ok {
		return api.voteOutcome(ctx, token, version, raw, expectedRound, false)
	}
	var out IntentPromotion
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	claims, err := api.reviewSigner(ctx, tenant)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	seen, evidence, rounds, err := loadPromotion(api.RDB.DB(ctx), tenant, token, digest)
	if err != nil {
		return out, err
	}
	if evidence.Subject.Version != version {
		return out, refuse(CodeVersionMismatch, "the review is for a different published version")
	}
	record, err := api.prepareVote(ctx, claims, evidence.Subject, rounds, seen.RevokedAt != nil, expectedRound, false)
	if err != nil {
		return out, err
	}
	err = api.write(ctx, tenant, func(tx *gorm.DB, now time.Time) error {
		subject, _, _, err := api.promotionSubject(tx, tenant, token, version, true)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(evidence.Subject, subject) {
			return refuse(CodeStaleEvidence, "the reviewed subject differs from the current shadow observation")
		}
		current, _, _, err := loadPromotion(tx, tenant, token, digest)
		if err != nil {
			return err
		}
		if current.RevokedAt != nil || current.Reviews != seen.Reviews {
			return refuse(CodeConflict, "the review changed while standing was checked")
		}
		now, err = api.dbNow(tx)
		if err != nil {
			return err
		}
		if err := record(now); err != nil {
			return err
		}
		if err := savePromotionReviews(tx, &current, rounds, false); err != nil {
			return err
		}
		out = promotionReceipt(current, evidence, rounds, now, true)
		return nil
	})
	return out, err
}

// RevokeIntentApproval revokes the pinned review regardless of current journal retention.
func (api *Api) RevokeIntentApproval(ctx context.Context, token, digest, actor string) (IntentPromotion, error) {
	if raw, ok := strings.CutPrefix(digest, outcomePrefix); ok {
		op := &outcomeOperation{token: token}
		err := api.revokeOutcomeApproval(ctx, raw, actor, op)
		return op.receipt, err
	}
	var out IntentPromotion
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	if err := checkActor(actor); err != nil {
		return out, err
	}
	err = api.write(ctx, tenant, func(tx *gorm.DB, now time.Time) error {
		row, evidence, rounds, err := loadPromotion(tx, tenant, token, digest)
		if err != nil {
			return err
		}
		if row.RevokedAt == nil {
			at := now.UTC()
			row.RevokedAt, row.RevokedBy = &at, &actor
			if err := tx.Model(&row).Where("tenant_id = ? AND digest = ?", tenant, digest).
				Updates(map[string]any{"revoked_at": at, "revoked_by": actor}).Error; err != nil {
				return err
			}
		}
		out = promotionReceipt(row, evidence, rounds, now, true)
		return nil
	})
	if err == nil {
		api.stopActing(ctx, tenant, token)
	}
	return out, err
}
