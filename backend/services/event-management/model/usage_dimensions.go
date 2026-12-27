// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	registeredDevices = "registered_devices"
	commandsAccepted  = "commands_accepted"
)

type tenantUsageDimension struct {
	TenantId string    `gorm:"primaryKey"`
	Day      time.Time `gorm:"primaryKey;type:date"`
	Kind     string    `gorm:"primaryKey"`
	Epoch    time.Time
	Count    int64
}

func (tenantUsageDimension) TableName() string { return "tenant_usage_dimensions" }
func (tenantUsageDimension) AuditExempt() bool { return true }

// RefreshUsageDimensions pulls only dimensions selected by the operator. A peer that
// is unavailable during the roll leaves its days unknown until a later read succeeds. It
// reports whether every peer asked has answered.
func (a *Api) RefreshUsageDimensions(ctx context.Context, tenant string, from, to time.Time, inventory, commands bool) bool {
	if core.ValidateToken(tenant) != nil || ValidateUsageRange(from, to) != nil {
		return false
	}
	lastClosedDay := usageDayStart(time.Now()).AddDate(0, 0, -1)
	if lastClosedDay.Before(to) {
		to = lastClosedDay
	}
	if to.Before(from) {
		return true
	}
	var work sync.WaitGroup
	var failed atomic.Bool
	for _, source := range []struct {
		enabled bool
		kind    string
		read    usagefeed.Reader
	}{
		{inventory, registeredDevices, a.UsageInventory},
		{commands, commandsAccepted, a.UsageCommands},
	} {
		if !source.enabled || source.read == nil {
			continue
		}
		work.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			report, err := source.read(ctx, tenant, from, to)
			if err == nil {
				err = a.importUsageDimensions(ctx, source.kind, tenant, from, to, report)
			}
			if err != nil && !errors.Is(err, rdb.ErrTenantPurged) {
				failed.Store(true)
				log.Warn().Err(err).Str("dimension", source.kind).Msg("Daily usage source unavailable")
			}
		})
	}
	work.Wait()
	return !failed.Load()
}

func (a *Api) importUsageDimensions(ctx context.Context, kind, tenant string, from, to time.Time, report usagefeed.Report) error {
	measure := usagefeed.Flow
	if kind == registeredDevices {
		measure = usagefeed.Balance
	}
	if err := report.Validate(tenant, measure, from, to); err != nil || len(report.Days) == 0 {
		return err
	}
	var rows []tenantUsageDimension
	for _, value := range report.Days {
		day, _ := time.Parse(usagefeed.DayLayout, value.Day) // validated above
		rows = append(rows, tenantUsageDimension{TenantId: tenant, Day: day, Kind: kind, Epoch: *report.Epoch, Count: *value.Count})
	}
	return a.RDB.DB(core.WithTenant(ctx, tenant)).Transaction(func(tx *gorm.DB) error {
		// Serialize erasure fence planting/lifting against this bounded import. The
		// epoch check under the lock rejects a delayed response from a purged tenant.
		if err := tx.Exec(`LOCK TABLE "event-management".purged_tenants IN SHARE MODE`).Error; err != nil {
			return err
		}
		current, err := usagefeed.Incarnation(tx, tenant)
		if err != nil {
			return err
		}
		// The epoch is the purge cut every area's fence carries, so equality means the source
		// sealed these days for the incarnation this area serves. Which days that incarnation
		// owns is the SOURCE's to bound, by its own fence's completion: this area's fence
		// completes at a different moment, and bounding by it would drop a day-end balance the
		// source proved (a purge that completes on one side of midnight here and the other
		// side there). Validate has already refused any day before the epoch's own bound.
		if !current.Epoch.Equal(*report.Epoch) {
			return fmt.Errorf("usage source report belongs to a different tenant incarnation")
		}
		// Replays of a sealed day cannot increment or replace it.
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
	})
}

func readUsageDimensions(tx *gorm.DB, tenant string, from, to time.Time) ([]tenantUsageDimension, error) {
	current, err := usagefeed.Incarnation(tx, tenant)
	if errors.Is(err, rdb.ErrTenantPurged) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rows []tenantUsageDimension
	err = tx.Where("day BETWEEN ? AND ? AND epoch = ?", from.Format(usagefeed.DayLayout), to.Format(usagefeed.DayLayout), current.Epoch).
		Find(&rows).Error
	return rows, err
}
