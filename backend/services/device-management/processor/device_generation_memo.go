// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
)

// deviceGenerationRead reads what a device's incarnation row says about it (Api.DeviceTokenGeneration).
type deviceGenerationRead func(context.Context, *model.Device) (model.DeviceGeneration, error)

// Defaults for a memo built without explicit bounds. Production passes the per-device
// in-memory cache bounds (main.go), so this memo is sized and timed like the device lookup it
// sits behind.
const (
	defaultDeviceGenerationEntries = 131072
	defaultDeviceGenerationTTL     = 5 * time.Minute
)

// deviceGenerationMemo keeps the SETTLED incarnation answer of each (tenant, token, device ID),
// so resolution reads the incarnation row once per device rather than once per event.
//
// The key carries the token because a device whose token changes moves to another row; it
// carries the device ID because a reuse of the token always opens a new device row, so the
// row can only name this device again through this device's own withdrawal. A settled answer
// is therefore stale only after the device it names has been deleted or re-tokened, and
// resolution reaches it then only through a device lookup that is itself stale: the by-token
// and credential caches are evicted on every replica by that same delete. The time to live is
// the backstop for an eviction that was lost, as it is for those caches, and it is theirs.
//
// An unsettled answer (refused, or a generation not yet opened) is never kept: it is the rare
// path, and the one that changes.
type deviceGenerationMemo struct {
	read    deviceGenerationRead
	ttl     time.Duration
	now     func() time.Time
	entries *lruSet[cachedDeviceGeneration]
}

type cachedDeviceGeneration struct {
	generation model.DeviceGeneration
	readAt     time.Time
}

func newDeviceGenerationMemo(read deviceGenerationRead, capacity int, ttl time.Duration) *deviceGenerationMemo {
	if capacity <= 0 {
		capacity = defaultDeviceGenerationEntries
	}
	if ttl <= 0 {
		ttl = defaultDeviceGenerationTTL
	}
	return &deviceGenerationMemo{read: read, ttl: ttl, now: time.Now, entries: newLruSet[cachedDeviceGeneration](capacity)}
}

func deviceGenerationKey(device *model.Device) string {
	return device.TenantId + "\x00" + device.Token + "\x00" + strconv.FormatUint(uint64(device.ID), 10)
}

// check answers whether an event admitted at the given instant belongs to the device.
func (m *deviceGenerationMemo) check(ctx context.Context, device *model.Device, admitted time.Time) (bool, error) {
	key := deviceGenerationKey(device)
	now := m.now()
	if cached, ok := m.entries.get(key); ok && now.Sub(cached.readAt) < m.ttl {
		return cached.generation.Admits(admitted), nil
	}
	generation, err := m.read(ctx, device)
	if err != nil {
		return false, err
	}
	if generation.Settled {
		m.entries.put(key, cachedDeviceGeneration{generation: generation, readAt: now})
	}
	return generation.Admits(admitted), nil
}
