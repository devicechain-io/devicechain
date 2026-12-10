// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usageinventory

import (
	"context"
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"gorm.io/gorm"
)

type usageInventorySeal struct {
	Day time.Time
}

func (usageInventorySeal) TableName() string { return "usage_inventory_seals" }

type usageInventoryCount struct {
	TenantId string    `gorm:"primaryKey;size:128"`
	Day      time.Time `gorm:"primaryKey;type:date"`
	Count    int64
}

func (usageInventoryCount) TableName() string { return "tenant_usage_inventory" }

// SealUsageInventory checks whether this pass is close enough to UTC midnight to take
// a registry snapshot. A missed cutoff leaves the day unavailable.
func SealUsageInventory(ctx context.Context, mgr *rdb.RdbManager, now time.Time) error {
	cutoff := usagefeed.FirstFullDay(now)
	if cutoff.Sub(now) > 2*time.Second {
		return core.ErrPassSkipped
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return mgr.DB(core.WithSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
		return sealUsageInventory(tx, cutoff)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func sealUsageInventory(tx *gorm.DB, cutoff time.Time) error {
	var elected bool
	if err := tx.Raw(`SELECT pg_try_advisory_xact_lock(hashtextextended('device-management:usage-inventory', 0))`).
		Scan(&elected).Error; err != nil {
		return err
	}
	if !elected {
		return core.ErrPassSkipped
	}
	if err := tx.Exec(`SET LOCAL lock_timeout = '500ms'`).Error; err != nil {
		return err
	}
	if err := tx.Exec(`SET LOCAL statement_timeout = '5s'`).Error; err != nil {
		return err
	}
	// SHARE conflicts with the lock every registry write takes, including writes from
	// old pods and purge. Acquire it before midnight, drain preceding writers, and
	// hold it until after the database clock reaches midnight. A fresh READ COMMITTED
	// snapshot is then exactly the committed registry at the cutoff.
	if err := tx.Exec(`LOCK TABLE "device-management".devices IN SHARE MODE`).Error; err != nil {
		return err
	}
	var acrossCutoff bool
	if err := tx.Raw(`SELECT clock_timestamp() < ?::timestamptz
		AND clock_timestamp() >= ?::timestamptz - interval '3 seconds'`, cutoff, cutoff).
		Scan(&acrossCutoff).Error; err != nil {
		return err
	}
	if !acrossCutoff {
		return core.ErrPassSkipped
	}
	if err := tx.Exec(`SELECT pg_sleep_until(?::timestamptz)`, cutoff).Error; err != nil {
		return err
	}
	var reached bool
	if err := tx.Raw(`SELECT clock_timestamp() >= ?::timestamptz`, cutoff).Scan(&reached).Error; err != nil {
		return err
	}
	if !reached {
		return core.ErrPassSkipped
	}
	day := cutoff.AddDate(0, 0, -1).Format(usagefeed.DayLayout)
	seal := tx.Exec(`INSERT INTO "device-management".usage_inventory_seals (day)
		VALUES (?::date) ON CONFLICT DO NOTHING`, day)
	if seal.Error != nil || seal.RowsAffected == 0 {
		return seal.Error
	}
	return tx.Exec(`INSERT INTO "device-management".tenant_usage_inventory (tenant_id, day, count)
		SELECT d.tenant_id, ?::date, count(*) FROM "device-management".devices d
		WHERE d.deleted_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM "device-management".purged_tenants p
			WHERE p.token = d.tenant_id AND p.completed_at IS NULL
		)
		GROUP BY d.tenant_id`, day).Error
}

// ReadUsageInventory returns a zero only when the registry's cutoff was sealed.
func ReadUsageInventory(ctx context.Context, mgr *rdb.RdbManager, tenant string, from, to time.Time) (usagefeed.Report, error) {
	report := usagefeed.Report{Tenant: tenant}
	err := mgr.DB(core.WithTenant(ctx, tenant)).Transaction(func(tx *gorm.DB) error {
		incarnation, err := usagefeed.Incarnation(tx, tenant)
		if err != nil {
			return err
		}
		report.Epoch = &incarnation.Epoch
		// A balance is taken at its day's END, so a day belongs to this incarnation when
		// its cutoff fell after the purge completed: the completion day itself counts.
		// The previous incarnation's devices were erased before completion, and a fenced
		// tenant is left out of the snapshot, so that day-end figure is the successor's.
		first := from
		if incarnation.CompletedAt != nil {
			if start := usagefeed.FirstDay(usagefeed.Balance, *incarnation.CompletedAt); first.Before(start) {
				first = start
			}
		}
		bounds := []any{first.Format(usagefeed.DayLayout), to.Format(usagefeed.DayLayout)}
		var seals []usageInventorySeal
		if err := tx.Where("day BETWEEN ? AND ?", bounds...).Order("day").Find(&seals).Error; err != nil {
			return err
		}
		var counts []usageInventoryCount
		if err := tx.Where("day BETWEEN ? AND ?", bounds...).Find(&counts).Error; err != nil {
			return err
		}
		byDay := make(map[string]int64, len(counts))
		for _, count := range counts {
			byDay[count.Day.Format(usagefeed.DayLayout)] = count.Count
		}
		for _, seal := range seals {
			day := seal.Day.Format(usagefeed.DayLayout)
			count := byDay[day]
			report.Days = append(report.Days, usagefeed.Day{Day: day, Count: &count})
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return report, err
}
