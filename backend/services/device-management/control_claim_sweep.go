// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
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
// controlClaimSweepPass is the task's pass: the store's all-tenant sweep, then the desired
// publish read-back. Both run every time, and both errors are reported.
func controlClaimSweepPass(sweep, recoverPublishes func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		return errors.Join(sweep(ctx), recoverPublishes(ctx))
	}
}

func initControlClaimSweep() error {
	// Bound once, here, like the method value this closure replaced: the pass runs on another
	// goroutine and must not read the package globals, which a restart or a test rewrites while
	// it is running. The broker manager exists from service.New, before its connection does, so
	// the pointer taken here is the one the service keeps; the pass asks it for the connection
	// each time and refuses to run without one.
	api := Api
	var broker *messaging.NatsManager
	if Svc != nil {
		broker = Svc.Nats
	}
	pass := controlClaimSweepPass(api.SweepAllExpiredControlClaims, func(ctx context.Context) error {
		return api.SweepDesiredPublishObligations(ctx, broker)
	})
	ControlClaimSweep = newControlClaimSweep(Microservice, controlClaimSweepInterval, pass)
	return ControlClaimSweep.Initialize(context.Background())
}
