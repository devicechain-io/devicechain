// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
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

// deviceGenerationMemo keeps one settled incarnation per tenant and token. The stored ID
// binds the answer to that device, and a live device-row lookup fences each admission against
// a deletion or token change that a cached lookup or in-flight resolver has yet to observe.
// That lookup is never kept: in production it is deviceCurrentReads.check, which shares one
// statement among the checks waiting together and answers none from a read that began before
// it asked.
type deviceGenerationMemo struct {
	read    deviceGenerationRead
	current func(context.Context, *model.Device) (bool, string, error)
	ttl     time.Duration
	now     func() time.Time
	entries *lruSet[cachedDeviceGeneration]
}

type cachedDeviceGeneration struct {
	deviceID   uint
	generation model.DeviceGeneration
	readAt     time.Time
}

func newDeviceGenerationMemo(read deviceGenerationRead, current func(context.Context, *model.Device) (bool, string, error), capacity int, ttl time.Duration) *deviceGenerationMemo {
	if capacity <= 0 {
		capacity = defaultDeviceGenerationEntries
	}
	if ttl <= 0 {
		ttl = defaultDeviceGenerationTTL
	}
	return &deviceGenerationMemo{read: read, current: current, ttl: ttl, now: time.Now, entries: newLruSet[cachedDeviceGeneration](capacity)}
}

func deviceGenerationKey(tenant, token string) string {
	return tenant + "\x00" + token
}

func (m *deviceGenerationMemo) evict(tenant, token string) {
	m.entries.remove(deviceGenerationKey(tenant, token))
}

// check answers whether an admission belongs to the device and returns the live scope version.
func (m *deviceGenerationMemo) check(ctx context.Context, device *model.Device, admitted time.Time) (bool, string, error) {
	key := deviceGenerationKey(device.TenantId, device.Token)
	now := m.now()
	cached, hit := m.entries.get(key)
	generation := cached.generation
	if !hit || cached.deviceID != device.ID || now.Sub(cached.readAt) >= m.ttl {
		var err error
		generation, err = m.read(ctx, device)
		if err != nil {
			return false, "", err
		}
		if generation.Settled {
			m.entries.put(key, cachedDeviceGeneration{deviceID: device.ID, generation: generation, readAt: now})
		}
	}
	if !generation.Admits(admitted) {
		return false, "", nil
	}
	return m.current(ctx, device)
}
