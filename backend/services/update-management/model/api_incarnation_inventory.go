// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
)

// VerdictStaleIncarnation is an inventory report the broker appended before the device that now
// holds its token claimed it: it was sent for the deleted device the token belonged to before.
const VerdictStaleIncarnation ota.Verdict = "STALE_INCARNATION"

// ErrInventoryIncarnationUnavailable means the report's token claim could not be established.
var ErrInventoryIncarnationUnavailable = errors.New("inventory report incarnation is unavailable")

func (api *Api) tokenQuarantineRolloutFenceRaised() bool {
	if api.tokenQuarantineFenceForTest {
		return true
	}
	// TODO: Read the shared rollout fence.
	return false
}

// TokenIncarnationLookup reads when a device's claim on its token opened (device-management's
// Device.tokenIncarnationOpenedAt). opened is nil when every message for the token belongs to the
// device. incarnation is the device row the answer describes, so a caller can tell an answer about
// the device it already holds facts for from one about a device that replaced it in between.
type TokenIncarnationLookup interface {
	TokenIncarnationOpened(ctx context.Context, tenant, deviceToken string) (incarnation uint64, opened *time.Time, found bool, err error)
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
	// A device can change its token and later reclaim it under the same row ID.
	incarnation, opened, found, err := lookup.TokenIncarnationOpened(ctx, tenant, deviceToken)
	if err != nil {
		return false, fmt.Errorf("%w for device %q: %w", ErrInventoryIncarnationUnavailable, deviceToken, err)
	}
	if !found || incarnation != facts.Incarnation {
		return false, fmt.Errorf("%w: device %q changed while its inventory report was applied", ErrInventoryIncarnationUnavailable, deviceToken)
	}
	// PostgreSQL clock_timestamp() stamps the claim and NATS stamps the append.
	// Ordering the two across services depends on synchronized server clocks.
	return opened != nil && !appended.After(*opened), nil
}
