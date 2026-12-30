// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Keep the old writer's prepared statement warm through both migration runs.
func TestGatewayBindingOldWriterPostgres(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE TABLE devices (id bigint PRIMARY KEY, tenant_id varchar(128), token varchar(128), gateway_id bigint)`).Error)
	require.NoError(t, db.Exec("INSERT INTO devices VALUES (1,'t','dev',NULL)").Error)
	move := func(id any) {
		require.NoError(t, db.Exec("UPDATE devices SET gateway_id = ? WHERE id = 1", id).Error)
	}
	move(2)
	for _, id := range []any{3, nil} {
		require.NoError(t, GatewayBindingsSchema.Migrate(db))
		move(id)
		move(2)
	}
	var generation int64
	require.NoError(t, db.Raw("SELECT generation FROM gateway_bindings WHERE tenant_id = 't' AND device_token = 'dev'").Scan(&generation).Error)
	require.EqualValues(t, 4, generation)
	require.NoError(t, db.Exec("DELETE FROM devices WHERE id = 1").Error)
	var count int64
	require.NoError(t, db.Table("gateway_bindings").Count(&count).Error)
	require.Zero(t, count)
}
