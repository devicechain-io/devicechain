// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DeviceID zero is the tenant switch. A new physical unit starts off even
// when it inherits the same device row and token.
type DiagnosticConsent struct {
	TenantId       string    `gorm:"primaryKey;not null;size:128"`
	DeviceID       uint      `gorm:"primaryKey;autoIncrement:false;not null"`
	TenantEpoch    time.Time `gorm:"not null"`
	UnitGeneration uint      `gorm:"not null"`
	Enabled        bool      `gorm:"not null"`
}

func (c DiagnosticConsent) AuditLabel() string {
	if c.DeviceID == 0 {
		return fmt.Sprintf("tenant crash files enabled=%t", c.Enabled)
	}
	return fmt.Sprintf("device=%d unit=%d crash files enabled=%t", c.DeviceID, c.UnitGeneration, c.Enabled)
}

func diagnosticEpoch(ctx context.Context, db *gorm.DB) (time.Time, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return time.Time{}, core.ErrNoTenant
	}
	observe, live := rdb.ObserveFreshTenantIncarnation(ctx)
	if err := rdb.CheckTenantFence(observe, db, tenant); err != nil {
		return time.Time{}, err
	}
	if !live.Known {
		return time.Time{}, rdb.ErrTenantPurged
	}
	return live.Epoch, nil
}

func (c DiagnosticConsent) allowed(db *gorm.DB) (bool, error) {
	var n int64
	err := db.Model(&DiagnosticConsent{}).
		Where("device_id = ? AND tenant_epoch = ? AND unit_generation = ? AND enabled = ?",
			c.DeviceID, c.TenantEpoch, c.UnitGeneration, true).Count(&n).Error
	return n == 1, err
}

// CrashConsent reads one switch, or sets it when enabled is supplied.
// The quota lock orders withdrawals against both reservation and publication.
func (api *Api) CrashConsent(ctx context.Context, deviceToken *string, enabled *bool) (bool, error) {
	var extra []auth.Authority
	if enabled != nil {
		extra = append(extra, auth.DeviceWrite)
	}
	if !api.DiagnosticsPreview.CrashFiles || !api.diagnosticStanding(ctx, auth.DiagnosticRead, extra...) {
		return false, auth.ErrForbidden
	}
	db := api.RDB.DB(ctx)
	epoch, err := diagnosticEpoch(ctx, db)
	if err != nil {
		return false, err
	}
	tenant, _ := core.TenantFromContext(ctx)
	c := DiagnosticConsent{TenantId: tenant, TenantEpoch: epoch}
	if deviceToken != nil {
		unit, err := deviceUnit(db, *deviceToken)
		if err != nil {
			return false, err
		}
		if unit.ID == 0 || unit.Token != *deviceToken {
			return false, auth.ErrForbidden
		}
		c.DeviceID, c.UnitGeneration = unit.ID, unit.UnitGeneration
	}
	if enabled == nil {
		return c.allowed(db)
	}
	c.Enabled = *enabled
	write := rdb.WithAuditReadAuthority(ctx, auth.DiagnosticRead)
	err = diagnosticTx(db.WithContext(write), epoch, c.DeviceID, func(tx *gorm.DB, _ *DiagnosticQuota, _ time.Time) error {
		if c.DeviceID != 0 {
			if err := admitLockedUnit(tx, c.DeviceID, c.UnitGeneration); err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "device_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"tenant_epoch", "unit_generation", "enabled"}),
		}).Create(&c).Error
	})
	return c.Enabled, err
}
