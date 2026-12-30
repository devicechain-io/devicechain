// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func Refusal(code string) error { return &model.FleetOperationError{Code: code, Message: code} }

func Offer(ctx context.Context, api *model.Api, o outcome.Offer) (string, error) {
	if !api.OutcomePreview {
		return "", Refusal(model.OutcomePreviewOff)
	}
	return offerOrStart(ctx, api, o, nil, "")
}

func Start(ctx context.Context, api *model.Api, digest, terms string) error {
	if !api.OutcomePreview {
		return Refusal(model.OutcomePreviewOff)
	}
	claims, err := api.IntentStarter(ctx)
	if err != nil {
		return err
	}
	var row model.OutcomeOffer
	var reviewers []outcome.Reviewer
	if core.IsSystemContext(ctx) || api.RDB.DB(ctx).Where("review_digest = ?", digest).Take(&row).Error != nil ||
		row.TermsDigest != terms || !outcome.Decode(row.Reviewers, &reviewers) {
		return Refusal(model.IntentExecutionTermsChanged)
	}
	o := outcome.Offer{Review: row.Review, ReviewDigest: digest, Reviewers: reviewers, ExpiresAt: row.ExpiresAt}
	_, err = offerOrStart(ctx, api, o, claims, terms)
	return err
}

func offerOrStart(ctx context.Context, api *model.Api, o outcome.Offer, starter *auth.Claims, terms string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, intentseam.PreviewTimeout)
	defer cancel()
	tenant, ok := core.TenantFromContext(ctx)
	r, err := outcome.ParseReview([]byte(o.Review), o.ReviewDigest)
	floor := outcome.ReviewFloor()
	if err != nil || !ok || core.IsSystemContext(ctx) || tenant != r.Tenant || intent.ValidateToken("token", r.Token) != nil ||
		r.Version < 1 || r.CompilerBuild != intent.CompilerBuild || r.RequiredApprovals != int32(floor) || len(o.Reviewers) != floor {
		return "", Refusal("INVALID_REVIEW")
	}
	if starter != nil && !api.OutcomeApproved(r.Spec.ProfileVersion) {
		return "", Refusal("PROFILE_NOT_APPROVED")
	}
	if !api.OutcomeStanding(ctx, r.Publisher, o.Reviewers) {
		return "", Refusal("INVALID_STANDING")
	}
	if starter != nil {
		pair := model.PrincipalSession{Principal: starter.Username, Sid: string(starter.SessionID)}
		required := []string{string(auth.IntentActuationPolicy), string(auth.DeviceWrite), string(auth.FleetOperate)}
		if allowed, _ := api.OutcomeStarterStanding(ctx, pair, required); !allowed {
			return "", Refusal("INVALID_STANDING")
		}
	}
	digest, err := o.TermsDigest()
	if err != nil || starter != nil && digest != terms {
		return "", Refusal("INVALID_REVIEW")
	}
	// Pin outside the transaction, before Start can commit. An empty
	// stream still has a subject and generation, even at sequence zero.
	var observation string
	if starter != nil {
		target, err := r.Target()
		if err != nil || api.OutcomeObserver == nil {
			return "", Refusal(string(outcome.Unavailable))
		}
		head := api.OutcomeObserver(ctx, outcome.Batch{Epoch: r.Epoch, Targets: []outcome.Target{target}})
		if head.Complete && len(head.Rows) == 1 && head.Rows[0].Reason != "" {
			return "", Refusal(string(head.Rows[0].Reason))
		}
		if !head.Complete || len(head.Rows) != 1 || head.Position.Generation.IsZero() {
			return "", Refusal(string(outcome.Unavailable))
		}
		wire, err := json.Marshal(head)
		if err != nil {
			return "", err
		}
		observation = string(wire)
	}
	reviewers, _ := json.Marshal(o.Reviewers)
	row := model.OutcomeOffer{ReviewDigest: o.ReviewDigest, Token: r.Token, Version: r.Version, TermsDigest: digest,
		Review: o.Review, Reviewers: string(reviewers), ExpiresAt: o.ExpiresAt.UTC()}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		c, inc := rdb.ObserveFreshTenantIncarnation(ctx)
		if controljournal.LockCaptureFence(tx) != nil || rdb.CheckTenantFence(c, tx, tenant) != nil || !inc.Known || !inc.Epoch.Equal(r.Epoch) {
			return Refusal("TENANT_CHANGED")
		}
		if code := api.LockOutcomeRoute(tx, tenant, r); code != "" {
			return Refusal(code)
		}
		f, err := model.OutcomeFacts(tx, r.Rule())
		if errors.Is(err, model.ErrOutcomeBaseline) {
			return Refusal(string(outcome.BaselineChanged))
		}
		if err != nil || f.Incarnation != r.Incarnation || f.Generation != r.Generation ||
			model.OutcomeActivation(f) != model.OutcomeActivation(r.Baseline) {
			return Refusal(string(outcome.TargetChanged))
		}
		f.ReportedAt = f.ReportedAt.UTC()
		r.Baseline.ReportedAt = r.Baseline.ReportedAt.UTC()
		row.CreatedAt, err = rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		// With no samples the rule waits only after checking bounds and APPLIED.
		if f != r.Baseline || outcome.Evaluate(r.Rule(), f.Value, outcome.Evidence{BaselineAppliedAt: f.AppliedAt()}, nil, row.CreatedAt).Action == outcome.Refuse {
			return Refusal(string(outcome.BaselineChanged))
		}
		// Both the permanent review key and the live publication key must agree.
		if starter == nil {
			expired := tx.Where("token = ? AND version = ? AND review_digest <> ? AND revoked_at IS NULL AND permit_id IS NULL AND expires_at <= ?",
				r.Token, r.Version, o.ReviewDigest, row.CreatedAt.UTC())
			if err := model.CloseOutcomePermits(tx, expired, model.IntentExecutionExpired); err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		var live model.OutcomeOffer
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND review_digest = ? AND revoked_at IS NULL", tenant, o.ReviewDigest).Limit(1).Find(&live).Error; err != nil {
			return err
		}
		// A live start checks inside OpenOutcomePermit. A retry of a closed
		// review should get the same refusal even though its live row is gone.
		if starter == nil || live.ReviewDigest == "" {
			if err := model.CheckOutcomeReview(tx, r); err != nil {
				return err
			}
		}
		if live.TermsDigest != digest || live.Token != r.Token || live.Version != r.Version || !live.ExpiresAt.Equal(o.ExpiresAt) || live.Review != o.Review || live.Reviewers != row.Reviewers {
			return Refusal(model.IntentExecutionTermsChanged)
		}
		if starter != nil {
			live.Observation = &observation
			return live.OpenOutcomePermit(tx, r, starter)
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil || !now.Before(live.ExpiresAt) {
			return Refusal(model.IntentExecutionExpired)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		var refusal *model.FleetOperationError
		if errors.As(err, &refusal) {
			return "", refusal
		}
		if starter != nil && rdb.IsUniqueViolation(err) {
			return "", Refusal("SETTING_RESERVED")
		}
		return "", Refusal("OFFER_UNAVAILABLE")
	}
	return digest, nil
}

func Revoke(ctx context.Context, api *model.Api, digest string) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || digest == "" {
		return Refusal("INVALID_REVIEW")
	}
	db := api.RDB.DB(ctx)
	if err := db.Transaction(func(tx *gorm.DB) error {
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		// Only the digest is known here. The store refuses a row without a token.
		tombstone := model.OutcomeOffer{ReviewDigest: digest, Token: "withdrawn", RevokedAt: &now, ExpiresAt: now}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&tombstone).Error; err != nil {
			return err
		}
		return model.CloseOutcomePermits(tx, tx.Where("tenant_id = ? AND review_digest = ? AND revoked_at IS NULL", tenant, digest), model.IntentExecutionWithdrawn)
	}); err != nil {
		return Refusal("OFFER_UNAVAILABLE")
	}
	return nil
}
