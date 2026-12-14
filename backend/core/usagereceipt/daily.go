// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm/schema"
)

// MaxUsageRangeDays bounds a single inclusive read.
const MaxUsageRangeDays = 366

// ErrUsageRange indicates missing, inverted or too widely separated dates.
var ErrUsageRange = errors.New("invalid receipt usage range")

// LowerBound applies even to old or empty days. Neither a silent loss counter
// nor the event rollup ledger can certify that every receipt was written.
const LowerBound = "LOWER_BOUND"

// UsageDay counts receipts first written on one UTC day.
type UsageDay struct {
	TenantId string
	Day      time.Time // midnight UTC
	Count    int64
	Quality  string
}

// ReadDaily returns every UTC day from..to inclusive, oldest first. The model
// selects the service's receipt table and supplies the tenant field to GORM.
func ReadDaily(ctx context.Context, live *rdb.RdbManager, model schema.Tabler, tenant string, from, to time.Time) ([]UsageDay, error) {
	if tenant == "" {
		return nil, core.ErrNoTenant
	}
	if bound, ok := core.TenantFromContext(ctx); ok && bound != tenant {
		return nil, errors.New("receipt tenant differs from context tenant")
	}
	start := from.UTC().Truncate(24 * time.Hour)
	last := to.UTC().Truncate(24 * time.Hour)
	if from.IsZero() || to.IsZero() || last.Before(start) || last.Sub(start) >= MaxUsageRangeDays*24*time.Hour {
		return nil, ErrUsageRange
	}
	if live == nil {
		return nil, ErrUnavailable
	}

	db := live.DB(core.WithTenant(core.WithoutSystemContext(ctx), tenant))
	end := last.AddDate(0, 0, 1)
	// Keep the range predicate on the stored instant. Bucket independently of
	// the PostgreSQL session time zone, using only the database write stamp.
	day := "to_char(admitted_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')"
	var lower, upper any = start, end
	if db.Dialector.Name() == "sqlite" {
		// SQLite's CURRENT_TIMESTAMP writes UTC text without an offset.
		day = "substr(admitted_at, 1, 10)"
		lower, upper = start.Format(time.DateOnly), end.Format(time.DateOnly)
	}
	var rows []struct {
		Day   string
		Count int64
	}
	if err := db.Model(model).Select(day+" AS day, COUNT(*) AS count").
		Where("admitted_at >= ? AND admitted_at < ?", lower, upper).
		Group("day").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("reading daily usage receipts: %w", err)
	}

	days := make([]UsageDay, int(end.Sub(start)/(24*time.Hour)))
	for i := range days {
		days[i] = UsageDay{TenantId: tenant, Day: start.AddDate(0, 0, i), Quality: LowerBound}
	}
	for _, row := range rows {
		d, err := time.Parse(time.DateOnly, row.Day)
		if err != nil || d.Before(start) || !d.Before(end) {
			return nil, fmt.Errorf("unexpected receipt day %q", row.Day)
		}
		days[int(d.Sub(start)/(24*time.Hour))].Count = row.Count
	}
	return days, nil
}
