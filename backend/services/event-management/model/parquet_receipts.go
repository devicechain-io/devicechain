// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

// PartCursor is exclusive. Ordinals start at one and can tie across runs.
type PartCursor struct {
	Ordinal int64
	RunID   string
}

const MaxReceiptParts = 32

// PublishedParts reads one page of immutable DATA descriptors. The active
// tenant slot excludes any later publication. idx_parquet_parts_receipts
// bounds the search by UTC day and time, parquet_runs_pkey pins membership.
// Unlike FindKeysetPage this needs a caller-owned tuple after each file.
func (c ParquetClaims) PublishedParts(pin ParquetRun, first, last MeasurementKey, after PartCursor, limit int) ([]ParquetPart, error) {
	ctx := c.DB.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || tenant != pin.TenantId || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	if limit <= 0 || limit > MaxReceiptParts || first.compare(last) > 0 {
		return nil, ErrParquetPart
	}
	start := usageDayStart(first.OccurredTime).Format(time.DateOnly)
	end := usageDayStart(last.OccurredTime).AddDate(0, 0, 1).Format(time.DateOnly)
	var parts []ParquetPart
	err := c.DB.Joins(`JOIN parquet_runs r ON r.tenant_id = parquet_parts.tenant_id AND r.run_id = parquet_parts.run_id`).
		Where("parquet_parts.tenant_id = ? AND r.incarnation = ? AND r.export_id = ?", tenant, pin.Incarnation, pin.ExportID).
		Where("r.state = ? AND r.run_id <> ?", ParquetRunPublished, pin.RunID).
		Where("kind = 'DATA' AND parquet_parts.state = 'VERIFIED'").
		Where("day >= ? AND day < ?", start, end).
		Where("(last_occurred_time, last_payload_id) >= (?, ?)", first.OccurredTime.UTC(), first.PayloadID).
		Where("(first_occurred_time, first_payload_id) <= (?, ?)", last.OccurredTime.UTC(), last.PayloadID).
		Where("(ordinal, parquet_parts.run_id) > (?, ?)", after.Ordinal, after.RunID).
		Order("ordinal, parquet_parts.run_id").Limit(limit).Find(&parts).Error
	return parts, err
}

// CompareKey uses the source seek order for the historical merge.
func (m ParquetMeasurement) CompareKey(k MeasurementKey) int {
	return m.compare(k)
}
