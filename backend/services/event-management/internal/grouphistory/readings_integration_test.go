// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package grouphistory

import (
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/test"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// Run the same identity and expiry witnesses against the migrated hypertables.
func TestIntegrationGroupHistory(t *testing.T) {
	manager := test.HistoryStore(t, "itgrouphistory")
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	for _, tc := range []struct {
		name  string
		check func(*testing.T, *rdb.RdbManager)
	}{
		{"tenant", checkTenantJoin},
		{"reused token", checkRecreatedDevice},
		{"expiry", checkHistoryGrid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Exec(`TRUNCATE "event-management".events, "event-management".measurement_events,
				"event-management".entity_deletion_watermarks, "event-management".device_token_holders`).Error)
			tc.check(t, manager)
		})
	}
	chunks, err := model.NewApi(manager).MeasurementChunks(core.WithTenant(t.Context(), "sample"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(chunks), 2)
}
