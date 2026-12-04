// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// DeviceTokenIncarnation survives quarantine expiry. A gateway can reconnect
// and keep publishing for a child while the child is absent, so the cutoff
// belongs to the child's new incarnation and does not disturb its siblings.
type DeviceTokenIncarnation struct {
	TenantId   string `gorm:"primaryKey;size:128;not null"`
	Token      string `gorm:"primaryKey;size:128;not null"`
	Generation int64  `gorm:"not null"`
	DeviceId   *uint
	OpenedAt   *time.Time
}

func (DeviceTokenIncarnation) AuditExempt() bool { return true }

func (api *Api) GatewayEventInDeviceGeneration(ctx context.Context, child *Device, captured time.Time) (bool, error) {
	return api.eventInDeviceGeneration(ctx, child.TenantId, child.Token, child.ID, captured)
}

func (api *Api) eventInDeviceGeneration(ctx context.Context, tenant, token string, deviceID uint, captured time.Time) (bool, error) {
	db := api.RDB.DB(ctx)
	var row DeviceTokenIncarnation
	err := tokenTombstone(db, tenant, token).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if row.Generation == 0 {
		return true, nil
	}
	if row.DeviceId == nil || *row.DeviceId != deviceID {
		return false, nil
	}
	if row.OpenedAt == nil {
		// Observe the insert after commit. Using the time in the insert
		// trigger would admit predecessor traffic published during an open transaction.
		err := tokenTombstone(db.Model(&DeviceTokenIncarnation{}), tenant, token).
			Where("generation = ? AND device_id = ? AND opened_at IS NULL", row.Generation, deviceID).
			UpdateColumn("opened_at", gorm.Expr("clock_timestamp()")).Error
		return false, err
	}
	return captured.After(row.OpenedAt.Add(quarantineClockAllowance)), nil
}
