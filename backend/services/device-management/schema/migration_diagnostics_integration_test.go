// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticsPostgresReplayOldWriterAndPurge(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	checkDiagnosticsOldDeviceDelete(t, db)
	ctx := core.WithSystemContext(t.Context())
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	for _, table := range diagnosticTables {
		require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "device-management", Name: table},
			Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
	require.NoError(t, db.Exec(insertDiagnostic, "west", 0, "offer").Error)
	_, err = tenantpurge.Sweep(ctx, db, plan, "east", time.Now(), nil)
	require.NoError(t, err)
	for _, table := range diagnosticTables {
		var count int64
		require.NoError(t, db.Table(table).Where("tenant_id = ?", "east").Count(&count).Error)
		require.Zero(t, count)
	}
	var remaining int64
	require.NoError(t, db.Table("diagnostic_requests").Where("tenant_id = ?", "west").Count(&remaining).Error)
	require.EqualValues(t, 1, remaining)
}
