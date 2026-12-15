// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestFleetScalePacingReplayKeepsBothOwners(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	migration := NewFleetScalePacingSchema()
	require.Equal(t, "20270311120001", migration.ID)
	for _, step := range Migrations {
		if step.ID != migration.ID {
			continue
		}
		require.NoError(t, step.Migrate(db))
		require.NoError(t, db.Exec(`INSERT INTO fleet_scale_pace_windows (scope, tenant_id, issued)
			VALUES ('tenant', 'a', 4), ('tenant', 'b', 7), ('instance', '', 11)`).Error)
		require.NoError(t, step.Migrate(db))
		var windows []fleetScalePaceWindow
		require.NoError(t, db.Order("issued").Find(&windows).Error)
		require.Equal(t, []fleetScalePaceWindow{
			{Scope: "tenant", TenantID: "a", Issued: 4},
			{Scope: "tenant", TenantID: "b", Issued: 7},
			{Scope: "instance", Issued: 11},
		}, windows)
		require.Error(t, db.Exec(`INSERT INTO fleet_scale_pace_windows (scope, tenant_id) VALUES ('tenant', 'a')`).Error)
		require.Error(t, step.Rollback(db))
		return
	}
	t.Fatal("missing fleet pacing migration")
}
