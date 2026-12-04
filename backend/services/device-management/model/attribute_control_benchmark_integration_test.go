// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// BenchmarkFleetPostControlLockedTail requires the integration fixture's PostgreSQL server.
// Each arm posts the same sequence of fresh lines. Fixture setup and draining are outside
// both measurements. Repeat on each supported major on a quiet host.
func BenchmarkFleetPostControlLockedTail(b *testing.B) {
	for _, coverage := range []string{"never-held", "device-hold", "group-hold", "saturated"} {
		for _, reversal := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/reversal=%t", coverage, reversal), func(b *testing.B) {
				benchmarkAttributeLockedTail(b, coverage, reversal)
			})
		}
	}
}

func benchmarkAttributeLockedTail(b *testing.B, coverage string, reversal bool) {
	b.StopTimer()
	manager := newPostgresRdbManager(b)
	previous := fleetKindExecutable
	fleetKindExecutable = func(string) bool { return true }
	b.Cleanup(func() { fleetKindExecutable = previous })
	b.Cleanup(OpenFleetActivationForTest(func(*gorm.DB) error { return nil }))
	budgets := fleetAdmissionBudgets
	fleetAdmissionBudgets.tenantEvidenceOpen = 1 << 20
	fleetAdmissionBudgets.instanceEvidenceOpen = 1 << 20
	b.Cleanup(func() { fleetAdmissionBudgets = budgets })

	type arm struct {
		locked []time.Duration
		total  []time.Duration
	}
	samples := [2]arm{}
	apis := [2]*Api{NewApi(manager), NewApi(manager)}
	ctxs := [2]context.Context{}
	devices := [2]*Device{}
	for i, api := range apis {
		ctx := postgresFleetTestContext(b)
		ctxs[i] = ctx
		devices[i] = seedConfiguredDevice(b, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
		dev := devices[i]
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
	}
	journal := enablePGAttributeJournal(b, apis[1])
	if coverage == "saturated" {
		for range commandEvidenceSlots {
			require.True(b, apis[1].commandEvidence.trySlot())
			defer apis[1].commandEvidence.releaseSlot()
		}
	}

	delay := os.Getenv("DC_S5_PLANT_LOCKED_TAIL_DELAY") == "1"
	sampleCount := max(200, b.N)
	const warmup = 5
	for round := range sampleCount + warmup {
		// Alternate which arm goes first to spread cache warming and clock drift.
		for order := range apis {
			i := (round + order) % len(apis)
			api, ctx, dev := apis[i], ctxs[i], devices[i]
			op, line := startS5Forward(b, api, ctx, dev.Token, fmt.Sprintf("forward-%d", round))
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
			var lockedAt time.Time
			var locked time.Duration
			fleetPostHook = func(stage string, _ *gorm.DB) {
				switch stage {
				case "locked":
					lockedAt = time.Now()
					if i == 1 && delay {
						time.Sleep(2 * time.Millisecond)
					}
				case "done":
					locked = time.Since(lockedAt)
				}
			}
			apiStarted := time.Now()
			result, err := api.PostFleetLine(ctx, op.ID, line.ID, s5Lease(op))
			elapsed := time.Since(apiStarted)
			fleetPostHook = nil
			require.NoError(b, err)
			require.Equal(b, FleetPosted, result.Outcome)
			require.False(b, lockedAt.IsZero())
			if round >= warmup {
				samples[i].locked = append(samples[i].locked, locked)
				samples[i].total = append(samples[i].total, elapsed)
			}
			done, err := api.finishDriven(ctx, &FleetDriveResult{}, op)
			require.NoError(b, err)
			require.True(b, done.Dispatched)
			require.NoError(b, api.FlushControlObservations(ctx))
		}
	}

	percentile := func(values []time.Duration, fraction float64) float64 {
		slices.Sort(values)
		return float64(values[int(math.Ceil(fraction*float64(len(values))))-1]) / float64(time.Millisecond)
	}
	for i, a := range samples {
		for _, p := range []int{50, 95, 99} {
			b.ReportMetric(percentile(a.locked, float64(p)/100), fmt.Sprintf("locked-arm%d-p%d-ms", i, p))
			b.ReportMetric(percentile(a.total, float64(p)/100), fmt.Sprintf("api-arm%d-p%d-ms", i, p))
		}
	}
	require.NoError(b, journal.Close(ctxs[1]))
	var stored, unknown int64
	db := apis[1].RDB.DB(ctxs[1]).Model(&controljournal.Row{})
	require.NoError(b, db.Count(&stored).Error)
	require.NoError(b, db.Where("result = ?", control.OutcomeUnknown).Count(&unknown).Error)
	expected := int64(sampleCount + warmup)
	if reversal {
		expected *= 2
	}
	b.ReportMetric(float64(unknown), "unknown")
	b.ReportMetric(float64(expected-stored), "audit-drops")
	delta := percentile(samples[1].locked, .99) - percentile(samples[0].locked, .99)
	b.ReportMetric(delta, "locked-p99-delta-ms")
	b.Logf("PostgreSQL %s, %d samples/arm, evidence-off/on p99 %.3f/%.3f ms, paired-run delta %.3f ms",
		measurePostgresVersion(b, apis[1]), sampleCount, percentile(samples[0].locked, .99), percentile(samples[1].locked, .99), delta)
	require.LessOrEqual(b, delta, .2, "added p99 locked tail in ms")
}
