// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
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
	policy.Enabled = false
	if api.PromotionInstallation != nil {
		installation, err := api.PromotionInstallation()
		policy.Enabled = err == nil && installation != "" && installation == policy.Installation
	}
	return policy, nil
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
			if api.PromotionInstallation != nil {
				installation, err = api.PromotionInstallation()
			}
			if err != nil || installation == "" {
				return refuse(CodeDependencyUnavailable, "this automation installation could not be verified")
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
	return out, err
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

// PromotionStanding confirms every named reviewer under the current tenant's review authorities.
// A missing answer or transport failure refuses the review.
type PromotionStanding interface {
	CheckIntentReviewers(context.Context, []PromotionSession) error
}

type promotionVote struct {
	PromotionSession
	At       time.Time
	StepUpAt time.Time
}

type promotionRound struct {
	RequestedBy string
	RequestedAt time.Time
	ReviewBy    time.Time
	Votes       []promotionVote
	ExpiresAt   *time.Time
}

// IntentPromotion is a review receipt. Its evidence captures the journal at request time and
// makes no claim about current retention. The digest stays the same across renewal rounds.
type IntentPromotion struct {
	Digest                string
	Evidence              PromotionEvidence
	Round                 int32
	State                 string
	RequestedBy           string
	RequestedAt, ReviewBy time.Time
	ExpiresAt             *time.Time
	RevokedAt             *time.Time
	Reviewers             []string
}

func promotionReceipt(row promotionRow, evidence PromotionEvidence, rounds []promotionRound, now time.Time) IntentPromotion {
	round := rounds[len(rounds)-1]
	state := approval.StateRequested
	switch {
	case row.RevokedAt != nil:
		state = approval.StateRevoked
	case round.ExpiresAt != nil && now.Before(*round.ExpiresAt):
		state = approval.StateApproved
	case round.ExpiresAt != nil || !now.Before(round.ReviewBy):
		state = approval.StateExpired
	}
	reviewers := make([]string, 0, len(round.Votes))
	for _, vote := range round.Votes {
		reviewers = append(reviewers, vote.Principal)
	}
	return IntentPromotion{Digest: row.Digest, Evidence: evidence, Round: int32(len(rounds)), State: string(state),
		RequestedBy: round.RequestedBy, RequestedAt: round.RequestedAt, ReviewBy: round.ReviewBy,
		ExpiresAt: round.ExpiresAt, RevokedAt: row.RevokedAt, Reviewers: reviewers}
}

func loadPromotion(db *gorm.DB, tenant, token, digest string) (promotionRow, PromotionEvidence, []promotionRound, error) {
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
	if promotionDigest([]byte(row.Evidence)) != digest || json.Unmarshal([]byte(row.Evidence), &evidence) != nil ||
		evidence.Subject.Tenant != tenant {
		return row, evidence, nil, refuse(CodeStaleEvidence, "stored review evidence is invalid")
	}
	if evidence.Subject.Token != token {
		return row, evidence, nil, rdb.NewNotFound("no matching intent review exists")
	}
	if err := json.Unmarshal([]byte(row.Reviews), &rounds); err != nil || len(rounds) == 0 {
		return row, evidence, nil, refuse(CodeStaleEvidence, "stored review history is invalid")
	}
	return row, evidence, rounds, nil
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
				out = promotionReceipt(row, evidence, rounds, now)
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
		out = promotionReceipt(row, evidence, rounds, now)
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
	db := api.RDB.DB(ctx)
	row, evidence, rounds, err := loadPromotion(db, tenant, token, digest)
	if err != nil {
		return IntentPromotion{}, err
	}
	if evidence.Subject.Version != version {
		return IntentPromotion{}, refuse(CodeVersionMismatch, "the review is for a different published version")
	}
	now, err := api.dbNow(db)
	if err != nil {
		return IntentPromotion{}, err
	}
	return promotionReceipt(row, evidence, rounds, now), nil
}

// ApproveIntentActivation records a vote only while the observed subject, tenant opt-in
// generation, and request round still match. It reviews the saved report and checks the live
// subject. The standing RPC runs outside database locks.
func (api *Api) ApproveIntentActivation(ctx context.Context, token string, version int32, digest string, expectedRound int32) (IntentPromotion, error) {
	var out IntentPromotion
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims == nil || claims.Tenant != tenant || claims.SessionID == "" ||
		!auth.StepUpFresh(claims, auth.StepUp{MaxAge: approval.MaxStepUpAge}, api.now()) {
		return out, refuse(CodeInvalidStanding, "review needs a person's own sign-in with recent TOTP step-up")
	}
	if err := checkActor(claims.Username); err != nil {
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
	if int32(len(rounds)) != expectedRound {
		return out, refuse(CodeReviewRoundMismatch, "re-read the current review round before voting")
	}
	round := &rounds[len(rounds)-1]
	if seen.RevokedAt != nil || round.ExpiresAt != nil {
		return out, refuse(CodeReviewClosed, "this review round is closed")
	}
	if claims.Username == round.RequestedBy || claims.Username == rounds[0].RequestedBy ||
		claims.Username == evidence.Subject.Owner || claims.Username == evidence.Subject.Publisher ||
		slices.ContainsFunc(round.Votes, func(v promotionVote) bool { return v.Principal == claims.Username }) {
		return out, refuse(CodeIndependentReview, "each reviewer must be distinct from the requesters, owner, publisher, and other reviewers")
	}
	reviewer := PromotionSession{Principal: claims.Username, Sid: string(claims.SessionID)}
	sessions := []PromotionSession{reviewer}
	for _, vote := range round.Votes {
		sessions = append(sessions, vote.PromotionSession)
	}
	if api.PromotionStanding == nil || api.PromotionStanding.CheckIntentReviewers(ctx, sessions) != nil {
		return out, refuse(CodeInvalidStanding, "the reviewers' current standing could not be confirmed")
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
		if !now.Before(round.ReviewBy) {
			return refuse(CodeReviewClosed, "this review round has expired")
		}
		if !auth.StepUpFresh(claims, auth.StepUp{MaxAge: approval.MaxStepUpAge}, now) {
			return refuse(CodeInvalidStanding, "the second factor is no longer recent")
		}
		round.Votes = append(round.Votes, promotionVote{PromotionSession: reviewer, At: now.UTC(), StepUpAt: claims.MfaTime.Time.UTC()})
		if int32(len(round.Votes)) >= subject.RequiredApprovals {
			expires := now.Add(promotionLife).UTC()
			if expires.After(rounds[0].RequestedAt.Add(approval.MaxStandingLifetime)) {
				return refuse(CodeReviewClosed, "the approval would exceed the 90-day limit")
			}
			round.ExpiresAt = &expires
		}
		if err := savePromotionReviews(tx, &current, rounds, false); err != nil {
			return err
		}
		out = promotionReceipt(current, evidence, rounds, now)
		return nil
	})
	return out, err
}

// RevokeIntentApproval revokes the pinned review regardless of current journal retention.
func (api *Api) RevokeIntentApproval(ctx context.Context, token, digest, actor string) (IntentPromotion, error) {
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
		out = promotionReceipt(row, evidence, rounds, now)
		return nil
	})
	return out, err
}
