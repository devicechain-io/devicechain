// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildingRowsExpectedPostgres(t *testing.T) {
	tx := integrationTx(t)
	require.NoError(t, tx.Exec(`CREATE SCHEMA "device-management"`).Error)
	require.NoError(t, tx.Exec(`CREATE TABLE "device-management".buildings (tenant_id text)`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO "device-management".buildings VALUES ('other')`).Error)
	for tenant, want := range map[string]bool{"mine": false, "other": true} {
		got, why, err := buildingRowsExpected(t.Context(), tx, tenant)
		require.NoError(t, err)
		require.Equal(t, want, got, tenant)
		require.NotEmpty(t, why)
	}
}
