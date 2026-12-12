// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/stretchr/testify/require"
)

// Only a definite answer may drop a queued record: user-management says the tenant has
// no active incarnation, or a LATER one than the record's. Everything else is retried.
func TestCheckHandoffIncarnation(t *testing.T) {
	recorded := time.Date(2026, 12, 1, 0, 0, 0, 123, time.UTC)
	down := errors.New("user-management unreachable")
	for name, c := range map[string]struct {
		current time.Time
		err     error
		stale   bool
		ok      bool
	}{
		"same incarnation":         {current: recorded, ok: true},
		"tenant gone":              {err: governance.ErrNoTenantIncarnation, stale: true},
		"tenant recreated":         {current: recorded.Add(time.Nanosecond), stale: true},
		"lookup failed":            {err: down},
		"current earlier":          {current: recorded.Add(-time.Nanosecond)},
		"incomplete, zero current": {current: time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkHandoffIncarnation(recorded, c.current, c.err)
			if c.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Equal(t, c.stale, errors.Is(err, frontend.ErrStaleTenantIncarnation))
		})
	}
}
