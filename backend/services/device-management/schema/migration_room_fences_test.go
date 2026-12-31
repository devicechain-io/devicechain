// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestRoomFenceReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	for range 2 {
		require.NoError(t, NewRoomFencesSchema().Migrate(db))
	}
	row := roomFence{TenantId: "tenant", BuildingId: new(uint(1)), SpaceKey: "a", FenceId: new(uint(2)), Token: "room-a"}
	require.NoError(t, db.Create(&row).Error)
	row.Token, row.FenceId = "room-b", new(uint(3))
	require.Error(t, db.Create(&row).Error)
	row.SpaceKey, row.FenceId = "b", new(uint(2))
	require.Error(t, db.Create(&row).Error)
}
