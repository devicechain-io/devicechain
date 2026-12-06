// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync/atomic"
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

// deviceCurrentWindow is the longest the memo keeps a device's "still holds its token" answer
// when nothing evicts it: the staleness bound for a withdrawal whose evictions were ALL lost.
//
// 🔴 IT IS THE ONLY STALENESS THE CHECK ADMITS, AND IT IS SHORTER THAN ANY TOKEN REUSE. The
// answer is dropped at once by every eviction of the device's device-by-token entry: the
// delete's own, on this replica, and its broadcast (and the broadcast's follow-up two seconds
// later) on every other one, wired in model.NewCachedApi. The window bounds only the case where
// all of those were lost. A kept answer was READ before the withdrawal committed (the window
// is measured from when that read started), and on an instance that ends device sessions a
// withdrawn token cannot be held again until model.TokenReuseSweepFloor after its withdrawal,
// so no kept answer can outlast the withdrawal into the next holder's tenure: a superseded
// token is refused exactly. What the window can still admit is an event of the withdrawn
// device itself, inside it, which is what an event already being resolved when the delete
// committed could always do.
//
// v1.12 did not keep this answer at all: every event read its device's row
// (DeviceTokenIsCurrent), which cost half of device-management's CPU at 14k events/s on the
// GKE r40 shape. At that load's rate of about one event every 833 ms per device, the window
// leaves one read in about seven events (BenchmarkGenerationCheckWarmResolve).
const deviceCurrentWindow = 5 * time.Second

// deviceGenerationMemo keeps one settled incarnation per tenant and token, and when the device
// was last seen to still hold that token. The stored ID binds both answers to that device.
//
// The incarnation (which admissions belong to the device) cannot change while the device holds
// its token, so it is kept for the memo's time to live. Whether the device still holds it is
// what a delete changes, so that answer is kept for deviceCurrentWindow at most, and every
// eviction of the token drops both.
type deviceGenerationMemo struct {
	read    deviceGenerationRead
	current func(context.Context, *model.Device) (bool, error)
	ttl     time.Duration
	window  time.Duration
	now     func() time.Time
	entries *lruSet[cachedDeviceGeneration]
	// epoch moves on every eviction. A check takes it before it reads and keeps what it read
	// only if it has not moved, so a read that overlapped a withdrawal and its eviction does not
	// put back what it read before the withdrawal. Any eviction counts, not only this token's:
	// they are rare, and a skipped keep costs one read on the next event, never a wrong answer.
	epoch atomic.Uint64
}

type cachedDeviceGeneration struct {
	deviceID   uint
	generation model.DeviceGeneration
	readAt     time.Time
	// currentAt is when the read that last found the device still holding its token started;
	// zero when that answer is not kept.
	currentAt time.Time
}

func newDeviceGenerationMemo(read deviceGenerationRead, current func(context.Context, *model.Device) (bool, error), capacity int, ttl time.Duration) *deviceGenerationMemo {
	if capacity <= 0 {
		capacity = defaultDeviceGenerationEntries
	}
	if ttl <= 0 {
		ttl = defaultDeviceGenerationTTL
	}
	return &deviceGenerationMemo{read: read, current: current, ttl: ttl, window: deviceCurrentWindow,
		now: time.Now, entries: newLruSet[cachedDeviceGeneration](capacity)}
}

// installDeviceGenerationMemo builds the memo over the Api's incarnation reads and installs its
// evictions on the Api, which calls them after its own commits and on every device-by-token
// eviction the cached decorator hears of (model.NewCachedApi).
func installDeviceGenerationMemo(api *model.Api, entries int, ttl time.Duration) *deviceGenerationMemo {
	memo := newDeviceGenerationMemo(api.DeviceTokenGeneration, api.DeviceTokenIsCurrent, entries, ttl)
	api.SetDeviceGenerationInvalidator(memo.evict, memo.clear)
	return memo
}

func deviceGenerationKey(tenant, token string) string {
	return tenant + "\x00" + token
}

func (m *deviceGenerationMemo) evict(tenant, token string) {
	m.epoch.Add(1)
	m.entries.remove(deviceGenerationKey(tenant, token))
}

// clear drops everything, for an eviction that names no single token: a tenant's erasure, or a
// reconnect after which evictions may have been missed.
func (m *deviceGenerationMemo) clear() {
	m.epoch.Add(1)
	m.entries.clear()
}

// check answers whether an event admitted at the given instant belongs to the device.
func (m *deviceGenerationMemo) check(ctx context.Context, device *model.Device, admitted time.Time) (bool, error) {
	key := deviceGenerationKey(device.TenantId, device.Token)
	epoch := m.epoch.Load()
	now := m.now()
	cached, hit := m.entries.get(key)
	read := !hit || cached.deviceID != device.ID || now.Sub(cached.readAt) >= m.ttl
	if read {
		generation, err := m.read(ctx, device)
		if err != nil {
			return false, err
		}
		cached = cachedDeviceGeneration{deviceID: device.ID, generation: generation, readAt: now}
	}
	if !cached.generation.Admits(admitted) {
		// The opening is kept, not the verdict: a later admission may fall after it.
		if read {
			m.keep(key, cached, epoch)
		}
		return false, nil
	}
	if !cached.currentAt.IsZero() && now.Sub(cached.currentAt) < m.window {
		return true, nil
	}
	current, err := m.current(ctx, device)
	if err != nil || !current {
		return false, err
	}
	cached.currentAt = now
	m.keep(key, cached, epoch)
	return true, nil
}

// keep stores a settled entry unless an eviction arrived since epoch was taken. An unsettled
// incarnation is never kept, and neither is the check made beside it.
func (m *deviceGenerationMemo) keep(key string, entry cachedDeviceGeneration, epoch uint64) {
	if entry.generation.Settled && m.epoch.Load() == epoch {
		m.entries.put(key, entry)
	}
}
