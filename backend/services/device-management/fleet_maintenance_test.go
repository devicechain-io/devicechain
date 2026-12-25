// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFleetMaintenanceLifecycle(t *testing.T) {
	require.Equal(t, time.Minute, fleetMaintenanceInterval)
	source, err := os.ReadFile("main.go")
	require.NoError(t, err)
	for _, call := range []string{"initFleetMaintenance()", "FleetMaintenance.Start(ctx)", "FleetMaintenance.Stop(ctx)", "FleetMaintenance.Terminate(ctx)"} {
		require.Contains(t, string(source), call)
	}
	source, err = os.ReadFile("fleet_maintenance.go")
	require.NoError(t, err)
	require.Contains(t, string(source), "core.WithImmediateFirstPass()")
	source, err = os.ReadFile("model/api_fleet_retention.go")
	require.NoError(t, err)
	require.Contains(t, string(source), `api.runSingletonPass(ctx, "device-management-bulk-change-maintenance", pass)`)
	source, err = os.ReadFile("model/background_pass.go")
	require.NoError(t, err)
	require.Contains(t, string(source), "api.RDB.SingletonPassSession(ctx, name,")
}
