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
	State, Spec       string
	LastBulkChange    *string
	PendingDelivery   bool
	DeliveryStatus    *string
	UnresolvedAttempt bool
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

// Only revisions that actually carry the posted key generation count. The
// same setting or digest can recur after an independent writer takes over.
// A lost commit can leave handed_at NULL even after a successful publish.
// Recovery and the normal sender both delete proven attempts. Even after
// closure, an empty ledger cannot prove WITHHELD. Dormant sends have no ledger.
func outcomeDeliveryEvidence(db *gorm.DB) string {
	source := `v.outcome_sources @> jsonb_build_array(jsonb_build_object(
		'lineId', p.line_id, 'configKey', p.config_key, 'keyGeneration', p.key_generation))`
	if db.Dialector.Name() == "sqlite" {
		source = `EXISTS (SELECT 1 FROM json_each(v.outcome_sources) src
			WHERE json_extract(src.value, '$.lineId') = p.line_id
			AND json_extract(src.value, '$.configKey') = p.config_key
			AND json_extract(src.value, '$.keyGeneration') = p.key_generation)`
	}
	revisions := ` WHERE v.tenant_id = p.tenant_id AND v.device_id = p.incarnation
		AND ((v.revision = p.revision AND v.digest = p.digest)
			OR (v.revision > p.revision AND ` + source + `))`
	attempt := "FALSE"
	if routeFenced(db) || routeExclusionEnabled && db.Migrator().HasTable(&desiredPublishObligation{}) {
		table := desiredObligationTable
		if db.Dialector.Name() == "sqlite" {
			table = desiredPublishObligation{}.TableName()
		}
		attempt = `EXISTS (SELECT 1 FROM ` + table + ` a
			JOIN devices d ON d.tenant_id = a.tenant_id AND d.token = a.device_token
			JOIN device_configuration_revisions v ON v.tenant_id = a.tenant_id AND v.device_id = d.id
				AND v.revision = a.revision AND v.digest = a.digest` + revisions + `
			AND a.route = '` + RouteDesiredConfiguration + `' AND NOT a.cleared)`
	}
	return attempt + ` AS unresolved_attempt,
		CASE WHEN p.line_id IS NULL THEN NULL
			WHEN p.applied_at IS NOT NULL OR l.settlement = ? THEN 'APPLIED'
			ELSE COALESCE((
				SELECT CASE WHEN MAX(CASE WHEN r.status = ? OR s.reported_status = ? THEN 1 ELSE 0 END) = 1
					THEN 'APPLIED' ELSE 'REPORTED' END
				FROM device_configuration_revisions v
				LEFT JOIN device_configuration_states s ON s.tenant_id = v.tenant_id AND s.device_id = v.device_id
					AND s.reported_revision = v.revision AND s.reported_digest = v.digest
				LEFT JOIN device_configuration_reports r ON r.tenant_id = v.tenant_id AND r.device_id = v.device_id
					AND r.revision = v.revision AND r.digest = v.digest AND r.source = 'REPORT'` + revisions + `
				AND (s.reported_revision IS NOT NULL OR r.revision IS NOT NULL)
				HAVING count(*) > 0),
				CASE WHEN p.handed_at IS NOT NULL THEN 'HANDED' ELSE 'UNKNOWN' END)
		END AS delivery_status`
}

// The post survives Stop and line retention. Until we have an acknowledgement
// or a terminal line verdict, a previously posted change can still arrive.
func outcomeHistoryQuery(db *gorm.DB) *gorm.DB {
	return db.Where("outcome_offers.revoked_at IS NULL OR outcome_offers.permit_id IS NOT NULL").
		Select(`outcome_offers.token, outcome_offers.version, review_digest, terms_digest, review, outcome_offers.expires_at,
			started_by, outcome_offers.started_at, lease_until, outcome_offers.closed_at, stop_code, revoked_at, outcome_offers.permit_id,
			op.token AS last_bulk_change,
			p.line_id IS NOT NULL AND p.applied_at IS NULL AND l.settlement IS NULL AS pending_delivery, `+outcomeDeliveryEvidence(db),
			ledger.SettlementConfirmed, ConfigurationApplied, ConfigurationApplied).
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
