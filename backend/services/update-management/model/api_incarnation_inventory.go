// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
)

// VerdictStaleIncarnation is an inventory report the broker appended before the device that now
// holds its token claimed it: it was sent for the deleted device the token belonged to before.
const VerdictStaleIncarnation ota.Verdict = "STALE_INCARNATION"

// ErrInventoryIncarnationUnavailable holds the report for redelivery when its incarnation
// cannot be established.
var ErrInventoryIncarnationUnavailable = errors.New("inventory report incarnation is unavailable")

func (api *Api) tokenQuarantineRolloutFenceRaised() bool {
	if api.tokenQuarantineFenceForTest {
		return true
	}
	// TODO: Read the shared rollout fence in D:/dc-lanes/plan-premise/v113-design-rollout-fence.md.
	return false
}

// TokenIncarnationLookup reads when a device's claim on its token opened (device-management's
// Device.tokenIncarnationOpenedAt). opened is nil when every message for the token belongs to the
// device. incarnation is the device row the answer describes, so a caller can tell an answer about
// the device it already holds facts for from one about a device that replaced it in between.
type TokenIncarnationLookup interface {
	TokenIncarnationOpened(ctx context.Context, tenant, deviceToken string) (incarnation uint64, opened *time.Time, found bool, err error)
}

// incarnationOpenings keeps each (tenant, token, incarnation)'s opening. It cannot change while
// that device row exists: a reuse of the token is always a NEW device row, a new key.
type incarnationOpenings struct {
	mu      sync.Mutex
	entries map[string]*time.Time
}

// maxIncarnationOpenings bounds the memory; a full map is cleared and refilled, which costs one
// lookup per device again and nothing else.
const maxIncarnationOpenings = 50_000

func (c *incarnationOpenings) get(key string) (*time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	opened, ok := c.entries[key]
	return opened, ok
}

func (c *incarnationOpenings) put(key string, opened *time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= maxIncarnationOpenings {
		c.entries = make(map[string]*time.Time)
	}
	c.entries[key] = opened
}

// inventoryPredatesIncarnation reports whether an inventory report appended at the given instant
// was sent for the token's previous device rather than the one facts describe: the rule
// device-management applies to configuration reports. Only a report the stream stamped is judged;
// the device's own clock never decides. A lookup that is not wired, or an answer about another
// device row, refuses (the report is retried), never admits.
func (api *Api) inventoryPredatesIncarnation(ctx context.Context, deviceToken string, facts DeviceFacts, appended time.Time) (bool, error) {
	lookup, ok := api.Devices.(TokenIncarnationLookup)
	if !ok {
		return false, ErrInventoryIncarnationUnavailable
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return false, errors.New("an inventory report requires a tenant")
	}
	key := tenant + "\x00" + deviceToken + "\x00" + strconv.FormatUint(facts.Incarnation, 10)
	opened, hit := api.openings.get(key)
	if !hit {
		incarnation, read, found, err := lookup.TokenIncarnationOpened(ctx, tenant, deviceToken)
		if err != nil {
			return false, fmt.Errorf("%w for device %q: %w", ErrInventoryIncarnationUnavailable, deviceToken, err)
		}
		if !found || incarnation != facts.Incarnation {
			return false, fmt.Errorf("%w: device %q changed while its inventory report was applied", ErrInventoryIncarnationUnavailable, deviceToken)
		}
		api.openings.put(key, read)
		opened = read
	}
	return opened != nil && !appended.After(*opened), nil
}
