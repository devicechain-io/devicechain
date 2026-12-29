// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type OutcomeExecution struct {
	OutcomeOffer
	State, Spec     string
	LastBulkChange  *string
	PendingDelivery bool
}

func (o OutcomeOffer) executionState(now time.Time) string {
	switch {
	case o.ClosedAt != nil || o.RevokedAt != nil:
		return "CLOSED"
	case !now.Before(o.ExpiresAt) || o.LeaseUntil != nil && !now.Before(*o.LeaseUntil):
		return "EXPIRED"
	case o.PermitId == nil:
		return IntentExecutionOffered
	case o.LeaseUntil == nil:
		return IntentExecutionUnconfirmed
	default:
		return IntentExecutionActive
	}
}

// The post survives Stop and line retention. Until we have an acknowledgement
// or a terminal line verdict, a previously posted change can still arrive.
func outcomeHistoryQuery(db *gorm.DB) *gorm.DB {
	return db.Where("outcome_offers.revoked_at IS NULL OR outcome_offers.permit_id IS NOT NULL").
		Select(`outcome_offers.token, outcome_offers.version, review_digest, terms_digest, review, outcome_offers.expires_at,
			started_by, outcome_offers.started_at, lease_until, outcome_offers.closed_at, stop_code, revoked_at, outcome_offers.permit_id,
			op.token AS last_bulk_change,
			p.line_id IS NOT NULL AND p.applied_at IS NULL AND l.settlement IS NULL AS pending_delivery`).
		Joins(`LEFT JOIN outcome_posts p ON p.tenant_id = outcome_offers.tenant_id AND p.permit_id = outcome_offers.permit_id
			AND p.step_number = (SELECT MAX(h.step_number) FROM outcome_posts h
				WHERE h.tenant_id = outcome_offers.tenant_id AND h.permit_id = outcome_offers.permit_id)`).
		Joins("LEFT JOIN fleet_operation_lines l ON l.tenant_id = p.tenant_id AND l.id = p.line_id").
		Joins("LEFT JOIN fleet_operations op ON op.tenant_id = l.tenant_id AND op.id = l.operation_id")
}

func (api *Api) OutcomeExecutions(ctx context.Context, token, digest *string, page rdb.KeysetPage) ([]OutcomeExecution, *string, error) {
	if core.IsSystemContext(ctx) {
		return nil, nil, core.ErrNoTenant
	}
	page.Feed, page.Filters = "outcomeExecutions", []*string{token, digest}
	rows, meta, next, err := rdb.FindKeysetPage(ctx, api.RDB, &OutcomeOffer{}, func(db *gorm.DB) *gorm.DB {
		db = outcomeHistoryQuery(db)
		if token != nil {
			db = db.Where("outcome_offers.token = ?", *token)
		}
		if digest != nil {
			db = db.Where("review_digest = ?", *digest)
		}
		return db
	}, page, func(row OutcomeExecution) string { return row.ReviewDigest },
		func(db *gorm.DB, key string) *gorm.DB { return db.Where("review_digest > ?", key) })
	if err != nil || len(rows) == 0 {
		return rows, nil, err
	}
	now, err := fleetDBNow(api.RDB.DB(ctx))
	if err != nil {
		return nil, nil, err
	}
	for i, row := range rows {
		review, err := outcome.ParseReview([]byte(row.Review), row.ReviewDigest)
		if err != nil {
			return nil, nil, err
		}
		spec, err := ledger.Canonical(review.Spec)
		if err != nil {
			return nil, nil, err
		}
		rows[i].Spec = string(spec)
		rows[i].State = row.executionState(now)
	}
	if !*meta.HasMore {
		next = nil
	}
	return rows, next, nil
}

func (api *Api) OutcomeStopTargets(ctx context.Context, page rdb.KeysetPage) ([]OutcomeOffer, *string, error) {
	if core.IsSystemContext(ctx) {
		return nil, nil, core.ErrNoTenant
	}
	page.Feed = "outcomeStopTargets"
	rows, meta, next, err := rdb.FindKeysetPage(ctx, api.RDB, &OutcomeOffer{}, func(db *gorm.DB) *gorm.DB {
		return openOutcomes(db).Select("token", "version", "review_digest")
	}, page, func(row OutcomeOffer) string { return row.ReviewDigest },
		func(db *gorm.DB, key string) *gorm.DB { return db.Where("review_digest > ?", key) })
	if err != nil || !*meta.HasMore {
		next = nil
	}
	return rows, next, err
}
