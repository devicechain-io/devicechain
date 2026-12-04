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

// DeviceGeneration is what the incarnation row says about ONE device holding ONE token: which
// admissions belong to it.
//
// Settled marks an answer that cannot change while that device still holds that token. Only
// the device's own withdrawal (a delete or a token change) rewrites the row: a reuse of the
// token always opens a NEW device row, so it can only ever name a different device ID. That is
// what lets a caller keep a settled answer keyed by (tenant, token, device ID) for as long as
// it trusts that the device is live, which is exactly as long as it trusts the device lookup
// that handed it the device. An unsettled answer (the device no longer holds the generation,
// or its generation has not been opened yet) is never kept.
type DeviceGeneration struct {
	Settled bool
	// Refused: no admission belongs to this device.
	Refused bool
	// OpenedAt, when set, admits only what was admitted after it.
	OpenedAt *time.Time
}

// Admits reports whether something admitted at the given instant belongs to the device.
func (g DeviceGeneration) Admits(admitted time.Time) bool {
	if g.Refused {
		return false
	}
	return g.OpenedAt == nil || admitted.After(*g.OpenedAt)
}

// DeviceTokenGeneration reads the device's incarnation row, uncached.
func (api *Api) DeviceTokenGeneration(ctx context.Context, device *Device) (DeviceGeneration, error) {
	return api.deviceTokenGeneration(ctx, device.TenantId, device.Token, device.ID)
}

func (api *Api) EventInDeviceGeneration(ctx context.Context, device *Device, admitted time.Time) (bool, error) {
	return api.eventInDeviceGeneration(ctx, device.TenantId, device.Token, device.ID, admitted)
}

func (api *Api) eventInDeviceGeneration(ctx context.Context, tenant, token string, deviceID uint, admitted time.Time) (bool, error) {
	generation, err := api.deviceTokenGeneration(ctx, tenant, token, deviceID)
	if err != nil {
		return false, err
	}
	return generation.Admits(admitted), nil
}

func (api *Api) deviceTokenGeneration(ctx context.Context, tenant, token string, deviceID uint) (DeviceGeneration, error) {
	var row DeviceTokenIncarnation
	err := tokenTombstone(api.RDB.DB(ctx), tenant, token).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// A token with no row was never withdrawn since the incarnation record began. A row
		// appears only when a device's token is withdrawn, and this device's own withdrawal
		// is the one thing a keeper of this answer already depends on not having happened.
		return DeviceGeneration{Settled: true}, nil
	}
	if err != nil {
		return DeviceGeneration{}, err
	}
	if row.Generation == 0 {
		return DeviceGeneration{Settled: true}, nil
	}
	if row.DeviceId == nil || *row.DeviceId != deviceID || row.OpenedAt == nil {
		return DeviceGeneration{Refused: true}, nil
	}
	opened := *row.OpenedAt
	return DeviceGeneration{Settled: true, OpenedAt: &opened}, nil
}
