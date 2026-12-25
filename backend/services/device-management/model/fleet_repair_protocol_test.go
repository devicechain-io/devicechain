// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFleetRepairFiltersEachOperationProtocol(t *testing.T) {
	api, ctx := fleetFixture(t, 0)
	tokens := []string{"supported", "future", "unknown-kind"}
	for _, token := range tokens {
		op := seedExpiryOperation(t, api, ctx, token, "RUNNING", time.Now())
		require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).
			Updates(map[string]any{"target_id": 999, "target_key": "gone"}).Error)
		if token == "future" {
			require.NoError(t, api.RDB.DB(ctx).Model(op).Update("driver_protocol", newerConfigProtocol()).Error)
		}
		if token == "unknown-kind" {
			require.NoError(t, api.RDB.DB(ctx).Model(op).Update("kind", FleetKindFacetsSet).Error)
		}
	}
	require.NoError(t, api.RepairFleetErasure(ctx))
	for _, token := range tokens {
		op, err := api.fleetOperationByToken(ctx, token)
		require.NoError(t, err)
		var line FleetOperationLine
		require.NoError(t, api.RDB.DB(ctx).Where("operation_id = ?", op.ID).First(&line).Error)
		require.Equal(t, token == "supported", line.RedactedAt.Valid)
	}
	// An unresolved input has no device id and must never be mistaken for an orphan.
	var line FleetOperationLine
	line.OperationId = 1
	line.Ordinal = 2
	line.Posting = "REFUSED"
	line.TargetId = sql.NullInt64{}
	require.NoError(t, api.RDB.DB(ctx).Create(&line).Error)
	require.NoError(t, api.RepairFleetErasure(ctx))
	require.NoError(t, api.RDB.DB(ctx).First(&line, line.ID).Error)
	require.False(t, line.RedactedAt.Valid)
}
