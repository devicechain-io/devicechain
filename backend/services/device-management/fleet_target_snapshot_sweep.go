// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

// A target snapshot lives for a day, so deleting expired ones once a minute is prompt enough.
// This is a service constant, so an existing instance configuration needs no new key during a
// rolling upgrade.
const fleetTargetSnapshotSweepInterval = time.Minute

var FleetTargetSnapshotSweep *core.PeriodicTask

func newFleetTargetSnapshotSweep(ms *core.Microservice, interval time.Duration, pass func(context.Context) error) *core.PeriodicTask {
	return core.NewPeriodicTask(ms.FunctionalArea, "fleet-target-snapshot-sweep", interval, pass,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("fleet_target_snapshot_sweep"),
		core.WithImmediateFirstPass())
}

// Only deletion of expired snapshots: this task walks no group and starts nothing.
func initFleetTargetSnapshotSweep() error {
	FleetTargetSnapshotSweep = newFleetTargetSnapshotSweep(Microservice, fleetTargetSnapshotSweepInterval, Api.SweepExpiredFleetTargetSnapshots)
	return FleetTargetSnapshotSweep.Initialize(context.Background())
}
