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
// range. A day is sealed once a pass has drained the command writers after its cutoff
// (sealUsageCommands), and sealing is instance-wide and done once per day, so history is
// read without touching the commands table's lock at all. A day not yet sealed (including
// one whose seal could not take the lock) is simply absent: unavailable, never a guess.
func ReadUsageCommands(ctx context.Context, mgr *rdb.RdbManager, tenant string, from, to time.Time) (usagefeed.Report, error) {
	if err := sealUsageCommands(ctx, mgr); err != nil {
		log.Debug().Err(err).Msg("Accepted-command seal not advanced; serving the days already sealed")
	}
	report := usagefeed.Report{Tenant: tenant}
	err := mgr.DB(core.WithTenant(ctx, tenant)).Transaction(func(tx *gorm.DB) error {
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

// sealUsageCommands advances the instance-wide sealed-through day to yesterday, at most
// once per UTC day. The trigger buckets an admission by the clock at its INSERT, but the
// row only becomes visible at COMMIT, so a transaction that inserted before midnight can
// still be adding to yesterday after midnight. Taking SHARE on commands waits for every
// such writer (from any pod, of any release) to finish; once it is held, any later INSERT
// reads a clock at or after the lock, so yesterday can no longer change.
//
// The common case reads one row and takes no lock: the lock is requested only on the
// first pass after a cutoff, bounded by a short lock_timeout, and a timeout just leaves
// the day unsealed for a later pass.
func sealUsageCommands(ctx context.Context, mgr *rdb.RdbManager) error {
	return mgr.DB(core.WithSystemContext(ctx)).Transaction(func(tx *gorm.DB) error {
		var due bool
		if err := tx.Raw(`SELECT sealed_through IS NULL OR sealed_through < (clock_timestamp() AT TIME ZONE 'UTC')::date - 1
			FROM "command-delivery".usage_command_coverage`).Scan(&due).Error; err != nil || !due {
			return err
		}
		var won bool
		if err := tx.Raw(`SELECT pg_try_advisory_xact_lock(hashtextextended('command-delivery:usage-seal', 0))`).
			Scan(&won).Error; err != nil || !won {
			return err
		}
		if err := tx.Exec(`SET LOCAL lock_timeout = '250ms'`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`SET LOCAL statement_timeout = '5s'`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`SET LOCAL idle_in_transaction_session_timeout = '1s'`).Error; err != nil {
			return err
		}
		// A reader can win after a previous winner committed. Recheck in a
		// fresh snapshot before taking SHARE. Keep the fence and the update
		// under one server statement deadline, even on PostgreSQL 16.
		return tx.Exec(`DO $seal$
		BEGIN
			IF NOT EXISTS (SELECT 1 FROM "command-delivery".usage_command_coverage
				WHERE sealed_through IS NULL OR sealed_through < (clock_timestamp() AT TIME ZONE 'UTC')::date - 1)
			THEN RETURN; END IF;
			LOCK TABLE "command-delivery".commands IN SHARE MODE;
			UPDATE "command-delivery".usage_command_coverage
			SET sealed_through = GREATEST(COALESCE(sealed_through, '-infinity'::date),
				(clock_timestamp() AT TIME ZONE 'UTC')::date - 1);
		END
		$seal$`).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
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
