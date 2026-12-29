// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type OutcomeFilter struct {
	Token, ReviewDigest *string
	Version             *int32
}

type OutcomePage struct {
	Rows       []OutcomeRow
	NextCursor *string
}

type OutcomeRow struct {
	OutcomeVersion
	Trial, ReviewedEvidence *OutcomeEvidence
	Approval                *IntentPromotion
	EvidenceDigest          string
}

type OutcomeEvidence struct {
	o.Trial
	Since             time.Time
	Baseline          int64
	RequiredApprovals int32
	Counts, Fresh     bool
	OwnerQualified    *bool
	ResetReason       string
}

type outcomeKey struct {
	Token   string
	Version int32
}

func (OutcomeVersion) DefaultOrder() string {
	return "outcome_versions.token DESC, outcome_versions.version DESC"
}

type outcomePublication struct {
	OutcomeVersion
	Digest, DecisionDigest, Evidence, Reviews string
	RevokedAt                                 *time.Time
}

// A revoked review can outlive its closing decision. Rank by the identity
// frozen in evidence, filtering an exact digest before ranking.
func outcomeReviews(tx *gorm.DB, tenant string, filter OutcomeFilter) *gorm.DB {
	token, version := "json_extract(evidence, '$.Token')", "json_extract(evidence, '$.Version')"
	at := "rtrim(json_extract(reviews, '$[0].RequestedAt'), 'Z')"
	if isPostgres(tx) {
		token, version = "evidence::jsonb ->> 'Token'", "(evidence::jsonb ->> 'Version')::integer"
		at = "(reviews::jsonb -> 0 ->> 'RequestedAt')::timestamptz"
	}
	q := tx.Model(&OutcomeApproval{}).Where("tenant_id = ?", tenant)
	if filter.ReviewDigest != nil {
		q = q.Where("digest = ?", strings.TrimPrefix(*filter.ReviewDigest, "outcome:"))
	}
	return q.Select("tenant_id, digest, decision_digest, evidence, reviews, revoked_at, " + token + " AS rt, " + version + " AS rv, " +
		"row_number() OVER (PARTITION BY " + token + ", " + version + " ORDER BY " + at + " DESC, digest DESC) AS rn")
}

func (api *Api) OutcomeIntents(ctx context.Context, f OutcomeFilter, after *string, first int32) (out OutcomePage, err error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return out, err
	}
	if core.IsSystemContext(ctx) {
		return out, ErrSeamUnserved
	}
	page := rdb.KeysetPage{Feed: "outcomeIntents", Filters: f, PageSize: min(first, 100)}
	if after != nil {
		page.After = *after
	}
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{StatementTimeout: 2500 * time.Millisecond}, func(ctx context.Context, tx *gorm.DB) error {
		s, err := readTrialState(ctx, tx, tenant)
		if err != nil {
			return err
		}
		filter := func(db *gorm.DB) *gorm.DB {
			db = db.Where("outcome_versions.tenant_id = ?", tenant)
			if f.Token != nil {
				db = db.Where("token = ?", *f.Token)
			}
			if f.Version != nil {
				db = db.Where("version = ?", *f.Version)
			}
			if f.ReviewDigest != nil {
				db = db.Where("review.digest IS NOT NULL")
			}
			return db.Select("outcome_versions.*, review.digest, review.decision_digest, review.evidence, review.reviews, review.revoked_at").
				Joins("LEFT JOIN (?) AS review ON review.tenant_id = outcome_versions.tenant_id AND review.rt = outcome_versions.token AND review.rv = outcome_versions.version AND review.rn = 1", outcomeReviews(tx, tenant, f))
		}
		versions, pag, cursor, err := rdb.FindKeysetPage(ctx, api.RDB, OutcomeVersion{}, filter, page,
			func(v outcomePublication) outcomeKey { return outcomeKey{v.Token, v.Version} },
			func(db *gorm.DB, k outcomeKey) *gorm.DB {
				return db.Where("(token, version) < (?, ?)", k.Token, k.Version)
			})
		if err != nil || len(versions) == 0 {
			return err
		}
		if *pag.HasMore {
			out.NextCursor = cursor
		}
		policy, err := api.currentActuationPolicy(tx, tenant)
		if err != nil {
			return err
		}
		out.Rows = make([]OutcomeRow, len(versions))
		for i, v := range versions {
			row := &out.Rows[i]
			row.OutcomeVersion = v.OutcomeVersion
			if s.index(v.Token, v.Version) < 0 {
				continue
			}
			p := s.Published[v.Token]
			r, err := api.trialReport(ctx, v.Token, v.Version, s)
			if err != nil {
				return err
			}
			report := r.summary()
			row.Trial = &OutcomeEvidence{Trial: report, Since: p.Since, Baseline: p.Baseline.Value, RequiredApprovals: int32(o.ReviewFloor()),
				Counts: r.Counts, Fresh: r.Fresh, OwnerQualified: r.Standing.Qualifies, ResetReason: r.ResetReason}
			if !r.Counts || r.Standing.Qualifies == nil || !*r.Standing.Qualifies || !policy.Enabled {
				continue
			}
			b, spec, err := api.outcomeBinding(tx, s, tenant, v.Token, v.Version, r.Last.Digest, nil)
			if e, ok := err.(*Error); ok && e.Code == "OUTCOME_STALE_DECISION" {
				continue // Evidence aged out between the report and its binding.
			}
			if err != nil {
				return err
			}
			_, digest, err := (o.Review{Binding: b, Report: report}).Freeze(spec)
			if err != nil {
				return err
			}
			row.EvidenceDigest = "outcome:" + digest
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		for i, a := range versions {
			if a.Digest == "" {
				continue
			}
			row := &out.Rows[i]
			r, err := o.ParseReview([]byte(a.Evidence), a.Digest)
			var rounds []promotionRound
			if err != nil || r.Tenant != tenant || r.Epoch != s.Epoch || r.Report.Last.Digest != a.DecisionDigest ||
				r.Token != a.Token || r.Version != a.Version || r.SpecDigest != a.SpecDigest || r.Publisher != a.PublishedBy ||
				!o.Decode(a.Reviews, &rounds) || len(rounds) != 1 {
				return refuse(CodeStaleEvidence, "invalid stored outcome approval")
			}
			p := s.Published[r.Token]
			current := row.Trial != nil && !s.Reset && p.Refusal == "" && policy.Enabled && policy.Generation == r.PolicyGeneration &&
				p.Head == r.Head && p.Since == r.Since && p.Baseline == r.Baseline
			receipt := promotionReceipt(promotionRow{Digest: "outcome:" + a.Digest, RevokedAt: a.RevokedAt},
				PromotionEvidence{Subject: PromotionSubject{Version: r.Version}}, rounds, now, current)
			row.Approval = &receipt
			row.ReviewedEvidence = reviewedOutcome(r)
		}
		return nil
	})
	return out, err
}

// reviewedOutcome is the trial frozen in a review. A request requires the trial to count,
// to be fresh and its owner to qualify before it freezes anything, so all three are true.
func reviewedOutcome(r o.Review) *OutcomeEvidence {
	return &OutcomeEvidence{Trial: r.Report, Since: r.Since, Baseline: r.Baseline.Value,
		RequiredApprovals: r.RequiredApprovals, Counts: true, Fresh: true, OwnerQualified: new(true)}
}
