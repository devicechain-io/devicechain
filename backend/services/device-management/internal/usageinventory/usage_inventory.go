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

// outsideCutoffState is raised by the seal block below when it runs outside the
// inventory cutoff window or wakes before the cutoff; the pass is skipped and
// retried on the next tick.
const outsideCutoffState = "DC001"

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
	// PostgreSQL 16 has no transaction_timeout. Run the entire fence under
	// one statement timeout, then allow at most one idle second for COMMIT.
	if err := tx.Exec(`SET LOCAL idle_in_transaction_session_timeout = '1s'`).Error; err != nil {
		return err
	}
	if err := tx.Exec(`SELECT set_config('devicechain.inventory_cutoff', ?, true)`, cutoff.Format(time.RFC3339)).Error; err != nil {
		return err
	}
	// SHARE drains writers from every release. In READ COMMITTED the INSERT
	// sees their commits, and no new writer can cross the cutoff until commit.
	err := tx.Exec(`DO $seal$
	DECLARE
		cutoff timestamptz := current_setting('devicechain.inventory_cutoff')::timestamptz;
		seal_day date := (cutoff AT TIME ZONE 'UTC')::date - 1;
	BEGIN
		LOCK TABLE "device-management".devices IN SHARE MODE;
		IF clock_timestamp() >= cutoff OR clock_timestamp() < cutoff - interval '3 seconds' THEN
			RAISE SQLSTATE 'DC001' USING MESSAGE = 'outside inventory cutoff window';
		END IF;
		PERFORM pg_sleep_until(cutoff);
		IF clock_timestamp() < cutoff THEN
			RAISE SQLSTATE 'DC001' USING MESSAGE = 'inventory cutoff not reached';
		END IF;
		INSERT INTO "device-management".usage_inventory_seals (day)
			VALUES (seal_day) ON CONFLICT DO NOTHING;
		IF FOUND THEN
			INSERT INTO "device-management".tenant_usage_inventory (tenant_id, day, count)
			SELECT d.tenant_id, seal_day, count(*) FROM "device-management".devices d
			WHERE d.deleted_at IS NULL AND NOT EXISTS (
				SELECT 1 FROM "device-management".purged_tenants p
				WHERE p.token = d.tenant_id AND p.completed_at IS NULL
			)
			GROUP BY d.tenant_id;
		END IF;
	END
	$seal$`).Error
	if rdb.SQLState(err) == outsideCutoffState {
		return core.ErrPassSkipped
	}
	return err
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
