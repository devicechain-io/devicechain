// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AverageUsage is a replaceable projection. It holds no device identity or readings.
// A tenant with no window and no refusal has no row. Tenant purge deletes every partition by tenant_id.
type AverageUsage struct {
	TenantId    string    `gorm:"type:varchar(256);primaryKey;not null"`
	PartitionId string    `gorm:"type:varchar(128);primaryKey;not null"`
	Readings    int       `gorm:"not null"`
	Windows     int       `gorm:"not null"`
	Late        uint64    `gorm:"type:bigint;not null"`
	TooOld      uint64    `gorm:"type:bigint;not null"`
	OverLimit   uint64    `gorm:"type:bigint;not null"`
	NoRoom      uint64    `gorm:"type:bigint;not null"`
	SampledAt   time.Time `gorm:"not null"`
}

func (AverageUsage) TableName() string { return "average_usage" }
func (AverageUsage) AuditExempt() bool { return true }

// AverageWriter belongs to one partition for one term. Only its worker touches previous.
type AverageWriter struct {
	DB        *rdb.RdbManager
	Partition string
	previous  map[string]averages.Usage
	resume    string // the first tenant the last pass had no time for
}

// Refresh reconciles a complete sample. Rediscover rows on takeover or ambiguous failure.
// An idle tenant loses its row. One refused its very first window keeps it, to see the refusals.
func (w *AverageWriter) Refresh(ctx context.Context, at time.Time, sample []averages.TenantUsage) error {
	if w.previous == nil {
		ids, err := w.DB.TenantsWithMatching(ctx, &AverageUsage{}, func(db *gorm.DB) *gorm.DB {
			return db.Where("partition_id = ?", w.Partition)
		})
		if err != nil {
			return err
		}
		w.previous = make(map[string]averages.Usage, len(ids))
		for _, id := range ids {
			w.previous[id] = averages.Usage{}
		}
	}
	current := make(map[string]averages.Usage, len(sample))
	changed := make([]string, 0)
	for _, row := range sample {
		if row.Windows > 0 || row.NoRoom > 0 {
			current[row.Tenant] = row.Usage
			if w.previous[row.Tenant] != row.Usage {
				changed = append(changed, row.Tenant)
			}
		}
	}
	for tenant := range w.previous {
		if _, ok := current[tenant]; !ok {
			changed = append(changed, tenant)
		}
	}
	slices.Sort(changed)
	// Start where the last pass ran out of time, so that no tenant is always the one left out.
	first, _ := slices.BinarySearch(changed, w.resume)
	changed = slices.Concat(changed[first:], changed[:first])
	// A failed commit may have landed. Recheck only uncertain tenants next time.
	sweep, err := core.ForEachTenant(ctx, changed, func(ctx context.Context, tenant string) error {
		err := w.store(ctx, tenant, current, at)
		if err != nil {
			current[tenant] = averages.Usage{}
		}
		return err
	})
	w.resume = ""
	if ctx.Err() != nil {
		current = nil // look at the stored rows again
		if sweep.Visited < len(changed) {
			w.resume = changed[sweep.Visited]
		}
	}
	w.previous = current
	return err
}

func (w *AverageWriter) store(ctx context.Context, tenant string, current map[string]averages.Usage, at time.Time) error {
	db := w.DB.DB(ctx)
	u, ok := current[tenant]
	if !ok {
		return db.Where("partition_id = ? AND sampled_at <= ?", w.Partition, at).Delete(&AverageUsage{}).Error
	}
	row := AverageUsage{tenant, w.Partition, u.Readings, u.Windows, u.Late, u.TooOld, u.OverLimit, u.NoRoom, at}
	// A former leader's write can arrive after its successor's: the newer sample stays.
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "partition_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"readings", "windows", "late", "too_old", "over_limit", "no_room", "sampled_at"}),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "average_usage.sampled_at <= excluded.sampled_at"}}},
	}).Create(&row)
	if result.Error == nil && result.RowsAffected == 0 {
		current[tenant] = averages.Usage{} // not stored: look again at the next sample
	}
	return result.Error
}

// LoadAverageUsage reads every partition under the caller's storage scope in one statement.
func LoadAverageUsage(ctx context.Context, db *rdb.RdbManager) ([]AverageUsage, error) {
	var rows []AverageUsage
	err := db.DB(core.WithoutSystemContext(ctx)).Find(&rows).Error
	return rows, err
}
