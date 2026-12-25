// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

const (
	fleetDriverOperationsPerPass = 10
	fleetDriverPostsPerReplica   = 4
	fleetDriverPassTimeout       = 45 * time.Second

	// A scale pass reads and charges at most one batch per operation. At
	// 400/s a batch is 80 ms of permits. Keep a second operation's worth
	// of slots available and measure each attempt with bulkMetrics.post.
	fleetScaleBatch           = 32
	fleetScaleWorkers         = 8
	fleetScalePostsPerReplica = 16
)

// State belongs to this Api (one service replica), never to the cluster or a tenant.
type fleetDriverState struct {
	sync.Mutex
	after string
	posts chan struct{}

	// Immutable for the replica lifetime: EnableSnapshotScalePreview sets it on an
	// opted-in replica, before the driver is built.
	scale bool
	// inventory replaces the census membership in tests that drive selection
	// without a census. Production leaves it nil.
	inventory fleetPostingInventory
	steals    map[fleetStealKey]fleetStealCursor
}

// FleetScalePacing keeps the service cadence and permit path on the same
// side of the rolling-upgrade boundary. A tier grant cannot enable it. On an
// opted-in install it follows the writer census, so the scale accounting only
// runs while every device-management pod is this build with the opt-in, and
// DriveFleetOperation holds an opted-in replica whose census is not open, so it
// never counts permits the earlier way beside peers that count them the scale way.
func (api *Api) FleetScalePacing() bool { return api.fleetScaleMode().on }

// fleetScaleMode is one pass's accounting rule, decided once and pinned to the census
// lease it was decided under, so a pass that sampled the scale rule cannot go on
// charging scale permits, or posting under them, after the census withdrew it.
type fleetScaleMode struct {
	on bool
	// held is nil where no census can change the rule mid-pass.
	held func() bool
	// pods is the census membership the pass schedules by, read in the lease's own
	// generation; nil leaves selection on the whole active wave.
	pods fleetPostingInventory
}

func (m fleetScaleMode) holds() bool { return m.held == nil || m.held() }

func (api *Api) fleetScaleMode() fleetScaleMode {
	if !api.fleetDriver.scale {
		return fleetScaleMode{}
	}
	c := api.snapshotScale
	if c == nil {
		return fleetScaleMode{on: true, pods: api.fleetDriver.inventory}
	}
	l, ok := c.snapshotLease()
	if !ok {
		return fleetScaleMode{held: func() bool { return false }}
	}
	pods := c.postingMembers(l)
	if api.fleetDriver.inventory != nil {
		pods = api.fleetDriver.inventory
	}
	return fleetScaleMode{on: true, held: func() bool { return c.holdsSnapshotLease(l) }, pods: pods}
}

type fleetDriverCandidate struct {
	TenantID string `gorm:"column:tenant_id"`
	Token    string
}

// fleetDriverCandidatesQuery is the statement fleetDriverCandidates sends, built on db (system scope).
func (api *Api) fleetDriverCandidatesQuery(db *gorm.DB, after string) *gorm.DB {
	ranking := "row_number() OVER (PARTITION BY fleet_operations.tenant_id ORDER BY runtime.driver_seen_at NULLS FIRST, fleet_operations.id) AS tenant_rank"
	running := db.Model(&FleetOperation{}).Scopes(api.fleetDriverScope).Select("fleet_operations.tenant_id, token, " + ranking).Joins("LEFT JOIN fleet_operation_runtime AS runtime ON runtime.operation_id = fleet_operations.id AND runtime.tenant_id = fleet_operations.tenant_id")
	if api.OTAHandoff != nil {
		// Firmware operations are found by a query of their own: one OR'd predicate over every
		// kind would cost every ordinary pass a read of the retained headers.
		pick := "fleet_operations.tenant_id, token, runtime.driver_seen_at, fleet_operations.id AS operation_id"
		ordinary := db.Model(&FleetOperation{}).Scopes(api.fleetOrdinaryDriverScope).Select(pick).Joins("LEFT JOIN fleet_operation_runtime AS runtime ON runtime.operation_id = fleet_operations.id AND runtime.tenant_id = fleet_operations.tenant_id")
		firmware := db.Model(&FleetOperation{}).Scopes(api.fleetOTAOnlyDriverScope).Select(pick).Joins("LEFT JOIN fleet_operation_runtime AS runtime ON runtime.operation_id = fleet_operations.id AND runtime.tenant_id = fleet_operations.tenant_id")
		running = db.Raw("SELECT tenant_id, token, row_number() OVER (PARTITION BY tenant_id ORDER BY driver_seen_at NULLS FIRST, operation_id) AS tenant_rank FROM (? UNION ALL ?) AS picked",
			ordinary, firmware)
	}
	// The outer query is literal SQL over the ranked subquery, which the model builds (and scopes).
	return db.Raw("SELECT tenant_id, token FROM (?) AS runnable ORDER BY tenant_rank, CASE WHEN tenant_id > ? THEN 0 ELSE 1 END, tenant_id LIMIT ?",
		running, after, fleetDriverOperationsPerPass)
}

// Rank each tenant's operations before ordering tenants after the cursor. A tenant with many
// operations cannot fill the bounded list ahead of another tenant's first operation.
// Only tenant/token hints cross the system scope (a declared isolation bypass, core/test
// sanctionedSystemContexts); Drive rechecks each header and writes only in tenant scope.
func (api *Api) fleetDriverCandidates(ctx context.Context) ([]fleetDriverCandidate, error) {
	state := &api.fleetDriver
	state.Lock()
	defer state.Unlock()
	var candidates []fleetDriverCandidate
	err := api.fleetDriverCandidatesQuery(api.RDB.DB(core.WithSystemContext(ctx)), state.after).Scan(&candidates).Error
	if err == nil && len(candidates) > 0 {
		state.after = candidates[len(candidates)-1].TenantID
	}
	return candidates, err
}

// fleetDriverSlotHook, when set by a test, runs as a worker starts waiting for a slot.
var fleetDriverSlotHook func()

// acquireFleetDriverPost shares slots across every operation and overlapping pass on a replica.
func (api *Api) acquireFleetDriverPost(ctx context.Context) (func(), error) {
	state := &api.fleetDriver
	state.Lock()
	if state.posts == nil {
		slots := fleetDriverPostsPerReplica
		if state.scale {
			slots = fleetScalePostsPerReplica
		}
		state.posts = make(chan struct{}, slots)
	}
	posts := state.posts
	state.Unlock()
	if fleetDriverSlotHook != nil {
		fleetDriverSlotHook()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case posts <- struct{}{}:
		return func() { <-posts }, nil
	}
}

// RunFleetDriver runs one bounded pass on every replica. No singleton: the durable claims and
// pacer already arbitrate replicas. Independent operations run together so a large operation
// cannot consume the whole pass before another tenant starts. Shutdown cancels discovery,
// standing requests, slot waits and all posts, then waits for their workers to return.
func (api *Api) RunFleetDriver(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, fleetDriverPassTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	candidates, err := api.fleetDriverCandidates(ctx)
	if err != nil {
		return err
	}
	// Each pass visits each selected operation once, even when it still
	// has permits. Rotate tenants before returning for another batch.
	caps := DefaultFleetCaps
	errs := make([]error, len(candidates))
	var wg sync.WaitGroup
	for i, candidate := range candidates {
		run := func() {
			_, errs[i] = api.DriveFleetOperation(core.WithTenant(ctx, candidate.TenantID), candidate.Token, caps)
		}
		if api.RDB.Database.Dialector.Name() != "postgres" {
			run() // SQLite fixtures allow one writer at a time.
			continue
		}
		wg.Add(1)
		go func() { defer wg.Done(); run() }()
	}
	wg.Wait()
	if ctx.Err() == nil {
		// The pass ran to its end: a per-operation error is that operation's, not the driver's. A pass
		// cut short by shutdown or its own timeout is not recorded, and neither is one that could not
		// list its work (returned above). This is a per-pod liveness stamp compared with the monitoring
		// server's clock, not a shared-state decision.
		bulkMetrics.lastPass.Set(float64(time.Now().UnixNano()) / 1e9)
		api.maybeRefreshFleetMetrics(ctx)
	}
	return errors.Join(append(errs, ctx.Err())...)
}
