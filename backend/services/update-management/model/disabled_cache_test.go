// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

// invalidationBookkeepingSize counts retained invalidation slots independently of
// whether they are per-key map entries or a single scalar epoch.
func (c *disabledCache) invalidationBookkeepingSize() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := reflect.ValueOf(c).Elem()
	size := 0
	for i := 0; i < v.NumField(); i++ {
		switch v.Type().Field(i).Name {
		case "mu", "m":
			continue
		}
		if v.Field(i).Kind() == reflect.Map {
			size += v.Field(i).Len()
		} else {
			size++
		}
	}
	return size
}

func TestDisabledCacheInvalidationBookkeepingIsBounded(t *testing.T) {
	var c disabledCache
	for i := range 2 * maxDisabledCache {
		c.forget(fmt.Sprintf("tenant-%d/device-%d", i, i))
	}
	require.LessOrEqual(t, c.invalidationBookkeepingSize(), 1,
		"distinct invalidations must retain at most one bookkeeping slot")
	require.Empty(t, c.m, "forget must not retain facts for unseen devices")
}

func TestUnrelatedRosterChurnDoesNotRetryInventoryLookup(t *testing.T) {
	e := newUpdateEnv(t)
	other := tenantCtx("globex")
	e.api.Devices = deviceLookupFunc(func(ctx context.Context, tenant, device string) (DeviceFacts, bool, error) {
		for range 1_000 {
			require.NoError(t, e.api.DeviceRosterChanged(other, device, false))
			require.NoError(t, e.api.DeviceRosterChanged(ctx, "dev-2", false))
		}
		return e.devices.DeviceOf(ctx, tenant, device)
	})
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)
	require.Equal(t, 1, e.devices.lookups)
}
