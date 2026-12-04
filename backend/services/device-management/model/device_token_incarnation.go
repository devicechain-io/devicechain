// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// DeviceTokenIncarnation survives quarantine expiry. Its cutoff belongs to the
// device whose token was reused, including when a gateway publishes for that device.
type DeviceTokenIncarnation struct {
	TenantId   string `gorm:"primaryKey;size:128;not null"`
	Token      string `gorm:"primaryKey;size:128;not null"`
	Generation int64  `gorm:"not null"`
	DeviceId   *uint
	OpenedAt   *time.Time
}

func (DeviceTokenIncarnation) AuditExempt() bool { return true }

func (api *Api) EventInDeviceGeneration(ctx context.Context, device *Device, admitted time.Time) (bool, error) {
	return api.eventInDeviceGeneration(ctx, device.TenantId, device.Token, device.ID, admitted)
}

func (api *Api) eventInDeviceGeneration(ctx context.Context, tenant, token string, deviceID uint, admitted time.Time) (bool, error) {
	var row DeviceTokenIncarnation
	err := tokenTombstone(api.RDB.DB(ctx), tenant, token).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if row.Generation == 0 {
		return true, nil
	}
	return row.DeviceId != nil && *row.DeviceId == deviceID &&
		row.OpenedAt != nil && admitted.After(*row.OpenedAt), nil
}
