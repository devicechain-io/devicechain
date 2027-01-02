// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package trial

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/test"
	"github.com/devicechain-io/dc-microservice/comparison"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestIntegrationComparison(t *testing.T) {
	manager := test.HistoryStore(t, "itcomparison")
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	ctx := test.Viewer(t)
	ran, err := manager.TryAdvisoryLock(ctx, rdb.AdvisoryLockKey("comparison:sample"), func() error {
		got, err := Read(ctx, manager, frozen(), comparison.Window{Start: time.Unix(0, 0).UTC()}, metric, Retention{})
		require.ErrorContains(t, err, "already in progress")
		require.Zero(t, got)
		return nil
	})
	require.NoError(t, err)
	require.True(t, ran)
	for name, check := range map[string]func(*testing.T, *rdb.RdbManager){
		"window": checkWindow,
		"limit":  checkLimit,
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, db.Exec(`TRUNCATE "event-management".events, "event-management".measurement_events,
				"event-management".entity_deletion_watermarks, "event-management".device_token_holders`).Error)
			check(t, manager)
		})
	}
}
