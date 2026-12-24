// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

// Once a minute, like the proposal reaper and bulk-change expiry. The pass is the scheduled
// caller of the claim store's sweep, which has two jobs:
//
//   - marking lapsed claims EXPIRED. A claim stopped being live the moment its lease ran out,
//     so a minute's delay there changes nothing anyone can observe;
//   - healing. During a rolling upgrade a pod of the previous release can tear down the
//     materialized membership of a group version a live hold still references (its refcount
//     has no hold term). The store's sweep is where that membership is asserted again, so the
//     interval is the longest a held group version stays unresolved after such a pod touched
//     it. One minute keeps that window short against a hold measured in hours or days, and a
//     tenant with nothing to do costs the pass nothing.
//
// A service constant, so an existing instance configuration needs no new key during a rolling
// upgrade.
const controlClaimSweepInterval = time.Minute

var ControlClaimSweep *core.PeriodicTask

func newControlClaimSweep(ms *core.Microservice, interval time.Duration, pass func(context.Context) error) *core.PeriodicTask {
	return core.NewPeriodicTask(ms.FunctionalArea, "control-claim-sweep", interval, pass,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("control_claim_sweep"),
		core.WithImmediateFirstPass())
}

// Every replica schedules the task. Desired publish recovery also runs here so it can
// discharge obligations independently of route settlement or the tenant lifecycle.
func initControlClaimSweep() error {
	ControlClaimSweep = newControlClaimSweep(Microservice, controlClaimSweepInterval, func(ctx context.Context) error {
		return errors.Join(Api.SweepAllExpiredControlClaims(ctx), Api.SweepDesiredPublishObligations(ctx, NatsManager))
	})
	return ControlClaimSweep.Initialize(context.Background())
}
