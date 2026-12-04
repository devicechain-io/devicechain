// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// The sweep is what ends a snapshot's life: without it in the service lifecycle every snapshot
// would stay stored for ever, and nothing else would notice.
func TestFleetTargetSnapshotSweepServiceLifecycle(t *testing.T) {
	source, err := os.ReadFile("main.go")
	require.NoError(t, err)
	for _, call := range []string{"initFleetTargetSnapshotSweep()", "FleetTargetSnapshotSweep.Start(ctx)",
		"FleetTargetSnapshotSweep.Stop(ctx)", "FleetTargetSnapshotSweep.Terminate(ctx)"} {
		require.Contains(t, string(source), call, "service lifecycle is missing %s", call)
	}
	sweep, err := os.ReadFile("fleet_target_snapshot_sweep.go")
	require.NoError(t, err)
	require.Contains(t, string(sweep), "Api.SweepExpiredFleetTargetSnapshots")
	// The database primitive's contention and release semantics are tested in core. Pin its use
	// here so a SQLite run can also detect losing the one-replica-at-a-time wiring.
	pass, err := os.ReadFile("model/api_fleet_target_snapshots.go")
	require.NoError(t, err)
	require.Contains(t, string(pass), "api.RDB.SingletonPass(ctx, fleetTargetSnapshotSweepLockName, pass)")
}

func TestFleetTargetSnapshotSweepRunsAtStartupAndOnItsInterval(t *testing.T) {
	require.Equal(t, time.Minute, fleetTargetSnapshotSweepInterval)
	ms := &core.Microservice{FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ran := make(chan struct{}, 10)
	task := newFleetTargetSnapshotSweep(ms, 20*time.Millisecond, func(context.Context) error {
		ran <- struct{}{}
		return nil
	})
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	t.Cleanup(func() { _ = task.Stop(context.Background()) })
	for i := 0; i < 3; i++ {
		select {
		case <-ran:
		case <-time.After(2 * time.Second):
			t.Fatal("the sweep did not run at startup and then on its interval")
		}
	}
}
