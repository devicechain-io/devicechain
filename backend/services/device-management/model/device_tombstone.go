// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// DeviceTombstone records a token's deleted incarnation. Tenant purge finds
// this table by tenant_id. DeviceId is the deleted row's ID and has no foreign key.
type DeviceTombstone struct {
	DeviceId    uint       `gorm:"primaryKey;autoIncrement:false"`
	TenantId    string     `gorm:"not null;size:128;index:idx_device_tombstones_capture,priority:1"`
	DeviceToken string     `gorm:"column:token;not null;size:128;index:idx_device_tombstones_capture,priority:2"`
	DeletedAt   time.Time  `gorm:"not null;index:idx_device_tombstones_capture,priority:3;index:idx_device_tombstones_unmarked,where:prune_after IS NULL"`
	PruneAfter  *time.Time `gorm:"index:idx_device_tombstones_prune,where:prune_after IS NOT NULL"`
}

// AuditExempt avoids duplicating the device deletion in the audit journal.
func (DeviceTombstone) AuditExempt() bool { return true }

// HasDeviceDeletionSince checks the current tenant's deletion history. The
// tenant predicate is applied by the RDB tenant callback to DeviceTombstone.
func (api *Api) HasDeviceDeletionSince(ctx context.Context, token string, cutoff time.Time) (bool, error) {
	if _, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) {
		return false, core.ErrNoTenant
	}
	var ids []uint
	err := api.RDB.DB(ctx).Model(&DeviceTombstone{}).
		Where("token = ? AND deleted_at >= ?", token, cutoff).
		Limit(1).Pluck("device_id", &ids).Error
	return len(ids) != 0, err
}

// PruneDeviceTombstones marks deletions once neither capture stream could still
// deliver a matching capture. It then waits out both the inbound stream and a
// possible split-to-retry on inbound-events, which renews the message's max age.
// oldestStoreCapture is the broker's oldest retained MQTT store append time,
// or zero if that store is absent or empty. A read error must skip this pass.
func (api *Api) PruneDeviceTombstones(ctx context.Context, now, oldestStoreCapture time.Time) error {
	const clockMargin = config.MaxCaptureClockSkewSeconds * time.Second
	const pageSize = 1000
	cutoff := now.Add(-messaging.StreamMaxAge - clockMargin)
	if !oldestStoreCapture.IsZero() && oldestStoreCapture.Add(-clockMargin).Before(cutoff) {
		cutoff = oldestStoreCapture.Add(-clockMargin)
	}
	db := api.RDB.DB(core.WithSystemContext(ctx))
	tombstones := db.Model(&DeviceTombstone{})
	unmarked := tombstones.Where("prune_after IS NULL AND deleted_at < ?", cutoff)
	ids := unmarked.Select("device_id").Order("deleted_at, device_id").Limit(pageSize)
	if err := db.Model(&DeviceTombstone{}).Where("prune_after IS NULL AND device_id IN (?)", ids).
		UpdateColumn("prune_after", now.Add(2*messaging.StreamMaxAge+clockMargin)).Error; err != nil {
		return err
	}
	expired := db.Model(&DeviceTombstone{}).Where("prune_after < ?", now).
		Select("device_id").Order("prune_after, device_id").Limit(pageSize)
	return db.Where("prune_after < ? AND device_id IN (?)", now, expired).Delete(&DeviceTombstone{}).Error
}
