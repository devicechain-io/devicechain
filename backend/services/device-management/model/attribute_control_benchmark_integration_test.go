// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// BenchmarkFleetPostControlLockedTail requires the integration fixture's PostgreSQL server.
// Use -benchtime=1x for one verdict per scenario, based on three independent repeats.
func BenchmarkFleetPostControlLockedTail(b *testing.B) {
	for _, coverage := range []string{"never-held", "device-hold", "group-hold", "saturated", "slow-reader"} {
		for _, reversal := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/reversal=%t", coverage, reversal), func(b *testing.B) {
				benchmarkAttributeLockedTail(b, coverage, reversal)
			})
		}
	}
}

func benchmarkAttributeLockedTail(b *testing.B, coverage string, reversal bool) {
	manager := newPostgresRdbManager(b)
	previous := fleetKindExecutable
	fleetKindExecutable = func(string) bool { return true }
	b.Cleanup(func() { fleetKindExecutable = previous })
	b.Cleanup(OpenFleetActivationForTest(func(*gorm.DB) error { return nil }))
	budgets := fleetAdmissionBudgets
	fleetAdmissionBudgets.tenantEvidenceOpen = 1 << 20
	fleetAdmissionBudgets.instanceEvidenceOpen = 1 << 20
	b.Cleanup(func() { fleetAdmissionBudgets = budgets })

	if coverage == "slow-reader" {
		// Every evidence read takes half its budget. Posting does not join the read, so the
		// delay must not reach the locked tail.
		attributeControlReadHook = func() { time.Sleep(attributeControlReadBudget / 2) }
		b.Cleanup(func() { attributeControlReadHook = nil })
	}
	delay := os.Getenv("DC_S5_PLANT_LOCKED_TAIL_DELAY") == "1"
	version := measurePostgresVersion(b, NewApi(manager))
	for b.Loop() {
		var deltas [3]time.Duration
		var auditDrops, unknown float64
		for i := range deltas {
			delta, drops, undecided := sampleAttributeLockedTail(b, manager, coverage, reversal, delay, i+1)
			deltas[i] = delta
			auditDrops += drops
			unknown += undecided
		}
		delta, met := lockedTailVerdict(deltas)
		b.ReportMetric(float64(delta)/float64(time.Millisecond), "locked-median-delta-ms")
		b.ReportMetric(auditDrops, "audit-drops")
		b.ReportMetric(unknown, "unknown")
		if met {
			b.Logf("MET PostgreSQL %s locked posting budget with median delta %v across 3 repeats and limit +%v (audit drops %.0f, unknown %.0f)",
				version, delta, lockedTailBudget, auditDrops, unknown)
		} else {
			b.Errorf("MISSED PostgreSQL %s locked posting budget with median delta %v across 3 repeats and limit +%v (audit drops %.0f, unknown %.0f)",
				version, delta, lockedTailBudget, auditDrops, unknown)
		}
	}
	// The gate uses the two explicit measurements, with fixture setup and draining excluded.
	b.ReportMetric(0, "ns/op")
}

func sampleAttributeLockedTail(b *testing.B, manager *rdb.RdbManager, coverage string, reversal, delay bool,
	repeat int) (delta time.Duration, drops, unknown float64) {
	const sampleCount, warmup = 1000, 5
	createsPerSample := 1
	if reversal {
		createsPerSample++ // the forward operation and its reversal both consume admission
	}
	samplesPerTenant := min(ledger.TenantCreatesPerHour, ledger.TenantCreatesPerDay) / createsPerSample

	type arm struct {
		api    *Api
		ctx    context.Context
		device *Device
		locked []time.Duration
		total  []time.Duration
	}
	arms := [2]arm{{api: NewApi(manager)}, {api: NewApi(manager)}}
	registry := prometheus.NewRegistry()
	ms := &core.Microservice{FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(registry)
	journal := controljournal.New(ms, manager, controljournal.StageAttributeObservation, nil)
	arms[1].api.ControlJournal = journal
	var closeErr error
	closeJournal := sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		closeErr = journal.Close(ctx)
	})
	defer func() {
		closeJournal()
		for _, a := range arms {
			require.NoError(b, a.api.CloseCommandEvidence())
		}
	}()
	if coverage == "saturated" {
		for range commandEvidenceSlots {
			require.True(b, arms[1].api.commandEvidence.trySlot())
			defer arms[1].api.commandEvidence.releaseSlot()
		}
	}

	var journalTenants []string
	for round := range sampleCount + warmup {
		if round%samplesPerTenant == 0 {
			for i := range arms {
				a := &arms[i]
				a.ctx = postgresFleetTestContext(b)
				// Seed both arms with evidence disabled so setup contributes no receipts.
				a.device = seedLockedTailTenant(b, arms[0].api, a.ctx, coverage)
			}
			tenant, _ := core.TenantFromContext(arms[1].ctx)
			journalTenants = append(journalTenants, tenant)
		}
		// Alternate which arm goes first to spread cache warming and clock drift.
		for order := range arms {
			i := (round + order) % len(arms)
			a := &arms[i]
			api, ctx := a.api, a.ctx
			op, line := startS5Forward(b, api, ctx, a.device.Token, fmt.Sprintf("forward-%d", round))
			if reversal {
				original, err := api.PostFleetLine(ctx, op.ID, line.ID, s5Lease(op))
				require.NoError(b, err)
				require.Equal(b, FleetPosted, original.Outcome)
				done, err := api.finishDriven(ctx, &FleetDriveResult{}, op)
				require.NoError(b, err)
				require.True(b, done.Dispatched)
				op, err = api.ReverseFleetOperation(ctx, revReq(op.Token, fmt.Sprintf("reverse-%d", round)), "creator")
				require.NoError(b, err)
				cleanupFleetTestOperation(b, api, ctx, op.Token)
				op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
				require.NoError(b, err)
				line = FleetOperationLine{}
				require.NoError(b, api.RDB.DB(ctx).Where("operation_id = ?", op.ID).First(&line).Error)
			}
			locked, elapsed := measureLockedFleetPost(b, api, ctx, op, line, i == 1 && delay)
			if round >= warmup {
				a.locked = append(a.locked, locked)
				a.total = append(a.total, elapsed)
			}
			done, err := api.finishDriven(ctx, &FleetDriveResult{}, op)
			require.NoError(b, err)
			require.True(b, done.Dispatched)
			require.NoError(b, api.FlushControlObservations(ctx))
		}
	}

	closeJournal()
	require.NoError(b, closeErr)
	drops, unknown = lockedTailJournalCounters(b, registry)
	var stored int64
	db := manager.DB(core.WithSystemContext(context.Background()))
	require.NoError(b, db.Model(&controljournal.Row{}).Where("tenant_id IN ? AND stage = ?",
		journalTenants, controljournal.StageAttributeObservation).Count(&stored).Error)
	expected := int64((sampleCount + warmup) * createsPerSample)

	var p50, p99, apiP99 [2]time.Duration
	for i, a := range arms {
		p50[i] = lockedTailMedian(a.locked)
		slices.Sort(a.total)
		rank := (99*len(a.locked) + 99) / 100
		p99[i], apiP99[i] = a.locked[rank-1], a.total[rank-1]
	}
	delta = p50[1] - p50[0]
	b.Logf("repeat %d with %d samples per arm, evidence off/on, locked median %v/%v (delta %v), locked p99 %v/%v, API p99 %v/%v, audit drops %.0f, unknown %.0f, receipts %d/%d",
		repeat, sampleCount, p50[0], p50[1], delta, p99[0], p99[1], apiP99[0], apiP99[1], drops, unknown, stored, expected)
	return delta, drops, unknown
}

func seedLockedTailTenant(b *testing.B, api *Api, ctx context.Context, coverage string) *Device {
	dev := seedConfiguredDevice(b, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: dev.Token,
		Scope: "SHARED", AttrKey: "k", ValueType: "STRING", Value: sptr("initial")})
	require.NoError(b, err)
	switch coverage {
	case "device-hold":
		_, err := api.PlaceControlHold(ctx, pgDeviceHold(dev.Token))
		require.NoError(b, err)
	case "group-hold":
		_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: dev.Token,
			Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: sptr("arid")})
		require.NoError(b, err)
		_, version := publishAridGroup(b, api, ctx, "arid")
		hold := pgGroupHold("arid", version)
		hold.Points[0].Name = "k"
		_, err = api.PlaceControlHold(ctx, hold)
		require.NoError(b, err)
	}
	return dev
}

func measureLockedFleetPost(b *testing.B, api *Api, ctx context.Context, op *FleetOperation,
	line FleetOperationLine, delay bool) (locked, elapsed time.Duration) {
	var lockedAt time.Time
	fleetPostHook = func(stage string, _ *gorm.DB) {
		switch stage {
		case "locked":
			lockedAt = time.Now()
			if delay {
				time.Sleep(2 * time.Millisecond)
			}
		case "done":
			locked = time.Since(lockedAt)
		}
	}
	defer func() { fleetPostHook = nil }()
	started := time.Now()
	result, err := api.PostFleetLine(ctx, op.ID, line.ID, s5Lease(op))
	elapsed = time.Since(started)
	require.NoError(b, err)
	require.Equal(b, FleetPosted, result.Outcome)
	require.False(b, lockedAt.IsZero())
	require.Positive(b, locked)
	return locked, elapsed
}

func lockedTailJournalCounters(b *testing.B, registry *prometheus.Registry) (drops, unknown float64) {
	families, err := registry.Gather()
	require.NoError(b, err)
	var foundDrops, foundDecisions bool
	for _, family := range families {
		switch family.GetName() {
		case "devicechain_devicemanagement_control_admission_audit_dropped_total":
			foundDrops = true
			for _, metric := range family.GetMetric() {
				drops += metric.GetCounter().GetValue()
			}
		case "devicechain_devicemanagement_control_admission_decisions_total":
			foundDecisions = true
			for _, metric := range family.GetMetric() {
				for _, label := range metric.GetLabel() {
					if label.GetName() == "result" && label.GetValue() == string(control.OutcomeUnknown) {
						unknown += metric.GetCounter().GetValue()
					}
				}
			}
		}
	}
	require.True(b, foundDrops && foundDecisions, "journal counters must be registered")
	return drops, unknown
}
