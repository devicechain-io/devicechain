// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type scalePrimaryReader struct {
	unavailable atomic.Bool
	shadowReads atomic.Int64
	parkedReads atomic.Int64
}

func (r *scalePrimaryReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	tenant, _ := core.TenantFromContext(ctx)
	if tenant == "acme" && r.unavailable.Load() {
		return control.ClaimFloor{}, errors.New("injected floor read outage")
	}
	if tenant == "B-active-000" {
		timer := time.NewTimer(40 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return control.ClaimFloor{}, ctx.Err()
		}
	}
	return control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 7,
		CoverageEpoch: 4, ObservedAt: time.Now()}, nil
}

func (r *scalePrimaryReader) ReadControlEvidence(ctx context.Context, devices []string, _ string, _ ControlEffect) (ControlEvidenceAnswer, error) {
	tenant, _ := core.TenantFromContext(ctx)
	switch tenant {
	case "A-shadow-000":
		<-ctx.Done()
		return ControlEvidenceAnswer{}, ctx.Err()
	case "A-shadow-001":
		r.shadowReads.Add(1)
	case "parked-only":
		r.parkedReads.Add(int64(len(devices)))
	}
	at := time.Now()
	until, generation, floorCoverage := at.Add(dispatchVerdictFreshness), int64(7), int64(4)
	decisions := make(map[string]control.Decision, len(devices))
	for i, device := range devices {
		decisions[device] = control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone,
			Generation: &generation, ObservedAt: &at, ValidUntil: &until, FloorCoverageEpoch: &floorCoverage,
			DeviceCoverage: &control.DeviceCoverageVersion{Device: uint64(i + 1), Generation: 1}, CoverageEpoch: "scale"}
	}
	return ControlEvidenceAnswer{Decisions: decisions}, nil
}

// Run on each supported PostgreSQL major. The evidence reader injects latency
// and an outage while the actual workers compete on PostgreSQL connections.
// Final transport and hold coordination need the integrated handoff rigs.
func TestPostgresSchedulerConcurrentScale(t *testing.T) {
	first := newPostgresApiOn(t, "dcdispatchscheduler")
	ctx := t.Context()
	db := first.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec(`TRUNCATE control_admission_policies, command_control_floors,
		command_control_verdicts, control_admission_journal, control_activation_identities, control_activation_releases`).Error)
	for i := range 199 {
		tenant := fmt.Sprintf("A-shadow-%03d", i)
		tenantDB := first.RDB.DB(core.WithTenant(ctx, tenant))
		require.NoError(t, tenantDB.Create(&controljournal.Policy{TenantId: tenant, Requested: control.ModeShadow,
			Effective: control.ModeShadow, Revision: 1}).Error)
		// A slow reader and an independent tenant both have active verdict work.
		status := CommandSuccessful
		if i < 2 {
			status = CommandQueued
		}
		scaleCommands(t, first, tenant, 1, status)
	}
	parked := scaleCommands(t, first, "parked-only", 5000, CommandParked)
	parkedDB := first.RDB.DB(core.WithTenant(ctx, "parked-only"))
	require.NoError(t, parkedDB.Create(&controljournal.Policy{TenantId: "parked-only", Requested: control.ModeShadow,
		Effective: control.ModeShadow, Revision: 1}).Error)
	require.NoError(t, parkedDB.Model(&Command{}).Where("id = ?", parked[0].ID).UpdateColumn("control_kind", nil).Error)
	active := scaleCommands(t, first, "acme", 1, CommandQueued)[0]
	activeCtx := core.WithTenant(ctx, "acme")
	// Dispatch judges the stored row. PostgreSQL rounds created_at to the
	// microsecond, so the in-memory copy would never match its own verdict.
	require.NoError(t, first.RDB.DB(activeCtx).Take(&active, active.ID).Error)
	installReleasedCommandOwner(t, first.RDB.DB(activeCtx), 17, 3)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		// Fixture projection only. The transaction-local setting leaves the
		// installed bridge and successor guards in place for all worker traffic.
		if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch)
			VALUES ('acme', 'ENFORCE', 'ENFORCE', 3, 17)`).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch)
			SELECT 'B-active-' || lpad(n::text, 3, '0'), 'ENFORCE', 'ENFORCE', 3, 17 FROM generate_series(0, 128) n`).Error
	}))

	reader := &scalePrimaryReader{}
	start := func(api *Api) func() {
		scaleJournal(t, api)
		api.ControlEvidence = reader
		api.commandBoundary = func(row *controljournal.Row, _ control.Activation, _ control.PolicyStamp) control.Action {
			if row.Decision.Result == control.OutcomeAdmitted {
				return control.ActionContinue
			}
			return control.ActionDefer
		}
		ms := &core.Microservice{FunctionalArea: "command-delivery"}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		stop := api.StartDispatchEvidence(ctx, NewDispatchFloorMetrics(ms))
		t.Cleanup(stop)
		return stop
	}
	start(first)
	stopPeer := start(NewApi(first.RDB))

	type sample struct {
		Count int64
		Age   float64
	}
	current := func(includeUnavailable bool) (sample, error) {
		var result sample
		sampleCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		err := db.WithContext(core.WithSystemContext(sampleCtx)).Raw(`SELECT count(f.synced_at) AS count,
			COALESCE(EXTRACT(EPOCH FROM statement_timestamp() - min(least(f.synced_at, f.observed_at))), 0) AS age
			FROM control_admission_policies p LEFT JOIN command_control_floors f
			ON f.tenant_id = p.tenant_id AND f.incarnation = 0 AND f.placement_epoch = 0
			WHERE p.effective = 'ENFORCE' AND (? OR p.tenant_id <> 'acme')`, includeUnavailable).Scan(&result).Error
		return result, err
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		floor, err := current(true)
		if assert.NoError(c, err) {
			assert.EqualValues(c, 130, floor.Count)
			assert.Less(c, floor.Age, dispatchFloorFreshness.Seconds())
			assert.Positive(c, reader.shadowReads.Load())
		}
		// Establish that the active command can pass admission before we
		// test whether the outage makes the same command defer.
		err = first.RDB.DB(activeCtx).Transaction(func(tx *gorm.DB) error {
			activation, err := first.commandActivation(tx)
			if err != nil {
				return err
			}
			if !activation.Verified {
				return errors.New("the fixture has no verified activation")
			}
			_, err = first.dispatchAdmission(tx, &active, activation, nil)
			return err
		})
		assert.NoError(c, err)
	}, 8*time.Second, 20*time.Millisecond)

	baseline := reader.shadowReads.Load()
	reader.unavailable.Store(true)
	samples := time.NewTicker(20 * time.Millisecond)
	defer samples.Stop()
	started := time.Now()
	var turnedOver, deferred, recovered bool
	var maxAge float64
	for sampleAt := range samples.C {
		floor, err := current(false)
		require.NoError(t, err)
		require.EqualValues(t, 129, floor.Count)
		maxAge = max(maxAge, floor.Age)
		require.Less(t, maxAge, dispatchFloorFreshness.Seconds(), "healthy floor exceeded its freshness budget")
		elapsed := sampleAt.Sub(started)
		if !turnedOver && elapsed >= 700*time.Millisecond {
			start(NewApi(first.RDB))
			stopPeer()
			turnedOver = true
		}
		if !deferred && elapsed >= dispatchFloorFreshness+100*time.Millisecond {
			_, won, err := first.MarkSent(activeCtx, active.ID)
			require.ErrorIs(t, err, errControlDeferred)
			require.False(t, won, "an unavailable primary cannot leave a stale authorization usable")
			reader.unavailable.Store(false)
			deferred = true
		}
		if deferred {
			all, err := current(true)
			require.NoError(t, err)
			recovered = recovered || (all.Count == 130 && all.Age < dispatchFloorFreshness.Seconds())
		}
		if elapsed >= 5*time.Second {
			break
		}
	}
	require.True(t, recovered, "the affected tenant must recover on a fresh floor")
	require.Greater(t, reader.shadowReads.Load(), baseline, "the independent SHADOW tenant must keep progressing")
	require.Zero(t, reader.parkedReads.Load())
	t.Logf("maximum healthy observed/synchronized floor age %.3fs", maxAge)
}

func TestPostgresReplicaVerdictClaimsPartitionWork(t *testing.T) {
	first := newPostgresApiOn(t, "dcdispatchverdictclaims")
	second := NewApi(first.RDB)
	scaleJournal(t, first)
	scaleJournal(t, second)
	cmds := scaleCommands(t, first, "acme", 2, CommandQueued)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "acme"), time.Second)
	defer cancel()
	prepared, release := make(chan []uint, 1), make(chan struct{})
	var stop sync.Once
	finish := func() { stop.Do(func() { close(release) }) }
	defer finish()
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- first.ControlJournal.WithDispatchRefresh(ctx, 0, []uint{cmds[0].ID}, func(ids []uint) {
			prepared <- ids
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
	}()
	select {
	case got := <-prepared:
		require.Equal(t, []uint{cmds[0].ID}, got)
	case err := <-firstDone:
		t.Fatalf("first replica did not claim its command: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var other []uint
	require.NoError(t, second.ControlJournal.WithDispatchRefresh(ctx, 0, []uint{cmds[0].ID, cmds[1].ID}, func(ids []uint) {
		other = ids
	}))
	require.Equal(t, []uint{cmds[1].ID}, other)
	finish()
	require.NoError(t, <-firstDone)
	require.NoError(t, second.ControlJournal.WithDispatchRefresh(ctx, 0, []uint{cmds[0].ID}, func(ids []uint) {
		other = ids
	}))
	require.Equal(t, []uint{cmds[0].ID}, other, "a completed transaction releases the replica work claim")
}
