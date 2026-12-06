// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"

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
// token always opens a new device row. A caller can keep a settled answer while it
// verifies that the device still holds the token. An unsettled answer is never kept.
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

// DeviceTokenIsCurrent verifies the memo's device with a primary-key lookup of its ID.
func (api *Api) DeviceTokenIsCurrent(ctx context.Context, device *Device) (bool, error) {
	var row Device
	err := api.RDB.DB(ctx).Select("id").Where("tenant_id = ? AND token = ?", device.TenantId, device.Token).
		Take(&row, device.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

type deviceGenerationInvalidator struct {
	evict func(tenant, token string)
	flush func()
}

// SetDeviceGenerationInvalidator installs the active resolver's eviction hooks: evict drops
// what is kept for one token, flush everything. The Api calls evict after its own commits that
// change a token's incarnation, and the cached decorator calls both for every device-by-token
// eviction it hears of, here and from other replicas (deviceByTokenEvicted).
func (api *Api) SetDeviceGenerationInvalidator(evict func(tenant, token string), flush func()) {
	api.deviceGenerationInvalidator.Store(&deviceGenerationInvalidator{evict: evict, flush: flush})
}

func (api *Api) invalidateDeviceGeneration(tenant, token string) {
	if hooks := api.deviceGenerationInvalidator.Load(); hooks != nil && hooks.evict != nil {
		hooks.evict(tenant, token)
	}
}

// deviceByTokenEvicted passes a device-by-token eviction on to the generation hooks. A device's
// entry is dropped by everything that withdraws it from its token (its delete here, and by
// broadcast on every other replica), so what the resolver keeps about that device's hold on its
// token is dropped by the same things. A tenant-wide eviction or a reconnect flush, which names
// no token, drops everything.
func (api *Api) deviceByTokenEvicted(e messaging.CacheEviction) {
	hooks := api.deviceGenerationInvalidator.Load()
	if hooks == nil {
		return
	}
	if e.All {
		if hooks.flush != nil {
			hooks.flush()
		}
		return
	}
	if hooks.evict == nil {
		return
	}
	prefix := deviceByTokenKey(e.Tenant, "")
	for _, key := range e.Keys {
		if token, ok := strings.CutPrefix(key, prefix); ok {
			hooks.evict(e.Tenant, token)
		}
	}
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
