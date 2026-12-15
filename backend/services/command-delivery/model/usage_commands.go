// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

type usageCommandCoverage struct {
	FirstDay      time.Time
	SealedThrough *time.Time
}

func (usageCommandCoverage) TableName() string { return "usage_command_coverage" }

type usageCommandCount struct {
	TenantId string    `gorm:"primaryKey;size:128"`
	Day      time.Time `gorm:"primaryKey;type:date"`
	Count    int64
}

func (usageCommandCount) TableName() string { return "tenant_usage_commands" }

// ReadUsageCommands serves each tenant's accepted-command counts for the SEALED days in
// range. Sealing drains writers after the cutoff and folds their counts in
// batches. Reading the published history takes no lock on commands.
// A day not yet sealed is simply absent: unavailable, never a guess.
func ReadUsageCommands(ctx context.Context, mgr *rdb.RdbManager, tenant string, from, to time.Time) (usagefeed.Report, error) {
	// Keep at least half of a short caller deadline for the history read.
	budget := 1500 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	sealCtx, cancel := context.WithTimeout(ctx, budget)
	err := sealUsageCommands(sealCtx, mgr)
	cancel()
	if err != nil {
		log.Debug().Err(err).Msg("Accepted-command seal not advanced; serving the days already sealed")
	}
	report := usagefeed.Report{Tenant: tenant}
	err = mgr.DB(core.WithTenant(ctx, tenant)).Transaction(func(tx *gorm.DB) error {
		incarnation, err := usagefeed.Incarnation(tx, tenant)
		if err != nil {
			return err
		}
		report.Epoch = &incarnation.Epoch
		var coverage usageCommandCoverage
		if err := tx.Take(&coverage).Error; err != nil {
			return err
		}
		if coverage.SealedThrough == nil {
			return nil
		}
		first, last := usageCommandBounds(from, to, incarnation.CompletedAt, coverage.FirstDay, *coverage.SealedThrough)
		if last.Before(first) {
			return nil
		}
		var counts []usageCommandCount
		if err := tx.Where("day BETWEEN ? AND ?", first.Format(usagefeed.DayLayout), last.Format(usagefeed.DayLayout)).
			Find(&counts).Error; err != nil {
			return err
		}
		byDay := make(map[string]int64, len(counts))
		for _, count := range counts {
			byDay[count.Day.Format(usagefeed.DayLayout)] = count.Count
		}
		for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
			key := day.Format(usagefeed.DayLayout)
			count := byDay[key]
			report.Days = append(report.Days, usagefeed.Day{Day: key, Count: &count})
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return report, err
}

// Drain pre-midnight writers once. Only this transaction takes SHARE.
// A committed drain can be resumed after cancellation, even on another pod.
// Old sealers use the same advisory lock and their trigger still folds any
// remaining stripes before publishing coverage.
func sealUsageCommands(ctx context.Context, mgr *rdb.RdbManager) error {
	db := mgr.DB(core.WithSystemContext(ctx))
	opts := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	var fold bool
	err := db.Transaction(func(tx *gorm.DB) error {
		var due bool
		if err := tx.Raw(`SELECT sealed_through IS NULL OR sealed_through < (clock_timestamp() AT TIME ZONE 'UTC')::date - 1
			FROM "command-delivery".usage_command_coverage`).Scan(&due).Error; err != nil || !due {
			return err
		}
		won, err := claimUsageSeal(tx)
		if err != nil || !won {
			return err
		}
		fold = true
		// Recheck after election. Finish the prior drain before moving the
		// target again so a growing backlog cannot starve publication.
		return tx.Exec(`DO $seal$
		BEGIN
			IF NOT EXISTS (SELECT 1 FROM "command-delivery".usage_command_coverage
				WHERE (sealed_through IS NULL OR sealed_through < (clock_timestamp() AT TIME ZONE 'UTC')::date - 1)
				AND (drained_through IS NULL OR drained_through <= sealed_through))
			THEN RETURN; END IF;
			LOCK TABLE "command-delivery".commands IN SHARE MODE;
			UPDATE "command-delivery".usage_command_coverage
			SET drained_through = (clock_timestamp() AT TIME ZONE 'UTC')::date - 1;
		END
		$seal$`).Error
	}, opts)
	for err == nil && fold {
		fold = false
		err = db.Transaction(func(tx *gorm.DB) error {
			won, err := claimUsageSeal(tx)
			if err != nil || !won {
				return err
			}
			fold, err = foldUsageCommands(tx)
			return err
		}, opts)
	}
	return err
}

func claimUsageSeal(tx *gorm.DB) (bool, error) {
	var won bool
	if err := tx.Raw(`SELECT pg_try_advisory_xact_lock(hashtextextended('command-delivery:usage-seal', 0))`).
		Scan(&won).Error; err != nil || !won {
		return false, err
	}
	return true, setUsageTimeouts(tx)
}

// Each batch atomically trades stripes for totals. A failed batch restores
// its stripes, while earlier commits remain invisible to sealed-day readers.
// An empty batch proves the legacy coverage trigger has no work left.
func foldUsageCommands(tx *gorm.DB) (bool, error) {
	result := tx.Exec(`WITH batch AS (
		SELECT ctid FROM "command-delivery".tenant_usage_command_stripes
		WHERE day <= (SELECT drained_through FROM "command-delivery".usage_command_coverage)
		ORDER BY day LIMIT 512 FOR UPDATE
	), closed AS (
		DELETE FROM "command-delivery".tenant_usage_command_stripes s USING batch b
		WHERE s.ctid = b.ctid RETURNING s.tenant_id, s.day, s.count
	)
	INSERT INTO "command-delivery".tenant_usage_commands AS totals (tenant_id, day, count)
	SELECT tenant_id, day, sum(count) FROM closed GROUP BY tenant_id, day
	ON CONFLICT (tenant_id, day) DO UPDATE SET count = totals.count + EXCLUDED.count`)
	if result.Error != nil || result.RowsAffected != 0 {
		return result.RowsAffected != 0, result.Error
	}
	return false, tx.Exec(`UPDATE "command-delivery".usage_command_coverage
		SET sealed_through = drained_through
		WHERE drained_through IS NOT NULL AND (sealed_through IS NULL OR sealed_through < drained_through)`).Error
}

func usageCommandBounds(from, to time.Time, completedAt *time.Time, coverage, sealedThrough time.Time) (time.Time, time.Time) {
	first := coverage
	if from.After(first) {
		first = from
	}
	// Admissions are a flow over the day, so a day the previous incarnation shared is
	// never served: the first day is the first FULL day after the purge completed.
	if completedAt != nil && first.Before(usagefeed.FirstFullDay(*completedAt)) {
		first = usagefeed.FirstFullDay(*completedAt)
	}
	last := sealedThrough
	if to.Before(last) {
		last = to
	}
	return first, last
}
