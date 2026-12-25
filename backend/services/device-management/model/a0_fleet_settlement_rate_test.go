// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// settlementRateFloor is the instance post ceiling the reconciler is built to
// keep up with. TestSettlementRateWindow checks the rate arithmetic against it
// on a virtual clock.
const settlementRateFloor = 500.0

const (
	settlementThroughputFloor = 0.85
	settlementSamplePairs     = 2
	settlementCollapseFloor   = 200.0 // lines/s, either path; see checkSettlementRatePG
)

type settlementRate struct {
	api     *Api
	decided int64
	busy    time.Duration
}

func newSettlementRate(t *testing.T, api *Api, ctx context.Context) *settlementRate {
	t.Helper()
	// A fresh instance has no statistics for the 10,000 seeded lines. Until
	// autoanalyze runs, Postgres can rescan the recent reports once per line
	// (250,000 pairs for the first 250 decisions). Finish that setup before
	// ingestion starts, so the first tick already has the tenant cardinalities.
	db := api.RDB.DB(core.WithSystemContext(ctx))
	analyze := "ANALYZE " + fleetSettlementTable(db, "FleetOperationLine")
	require.NoError(t, db.Exec(analyze).Error)
	return &settlementRate{api: api}
}

func (r *settlementRate) reconcile(ctx context.Context) error {
	began := time.Now()
	n, err := r.api.ReconcileFleetLines(ctx, true)
	r.busy += time.Since(began)
	r.decided += n
	return err
}

func (r *settlementRate) perSecond() float64 {
	if r.busy <= 0 {
		return 0
	}
	return float64(r.decided) / r.busy.Seconds()
}

func settlementThroughputRatio(candidate, reference settlementRate) (float64, bool) {
	if candidate.decided <= 0 || candidate.decided != reference.decided || candidate.busy <= 0 || reference.busy <= 0 {
		return 0, false
	}
	// The sample counts match, so the throughput ratio is the inverse of
	// the busy-time ratio.
	ratio := float64(reference.busy) / float64(candidate.busy)
	return ratio, ratio > settlementThroughputFloor
}

func TestSettlementThroughputRatio(t *testing.T) {
	for _, tc := range []struct {
		name      string
		candidate time.Duration
		reference time.Duration
		ratio     float64
		pass      bool
	}{
		{"unchanged", 17 * time.Millisecond, 17 * time.Millisecond, 1, true},
		{"slower runner", 34 * time.Millisecond, 34 * time.Millisecond, 1, true},
		{"small regression", 18 * time.Millisecond, 17 * time.Millisecond, 17.0 / 18, true},
		{"15 percent regression", 20 * time.Millisecond, 17 * time.Millisecond, 0.85, false},
		{"both slow", 40 * time.Millisecond, 34 * time.Millisecond, 0.85, false},
		{"missing candidate", 0, 17 * time.Millisecond, 0, false},
		{"missing reference", 17 * time.Millisecond, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := settlementRate{decided: 10, busy: tc.candidate}
			reference := settlementRate{decided: 10, busy: tc.reference}
			ratio, pass := settlementThroughputRatio(candidate, reference)
			require.InDelta(t, tc.ratio, ratio, 0.000001)
			require.Equal(t, tc.pass, pass)
		})
	}
	for _, counts := range [][2]int64{{0, 0}, {9, 10}} {
		candidate := settlementRate{decided: counts[0], busy: time.Second}
		reference := settlementRate{decided: counts[1], busy: time.Second}
		_, pass := settlementThroughputRatio(candidate, reference)
		require.False(t, pass, "both samples must account for the same nonzero work")
	}
}

// Alternate which binary goes first so neither always gets the warm end of
// a pair. A subtest cleans up its sample database before the next sample.
func runSettlementRounds(t *testing.T, measure func(t *testing.T, reference bool)) {
	t.Helper()
	for pair := range settlementSamplePairs {
		referenceFirst := pair%2 == 0
		for index, reference := range []bool{referenceFirst, !referenceFirst} {
			t.Run(fmt.Sprintf("pair-%d/sample-%d", pair+1, index+1), func(t *testing.T) {
				measure(t, reference)
			})
		}
	}
}

func TestSettlementRoundSchedule(t *testing.T) {
	var reference []bool
	runSettlementRounds(t, func(_ *testing.T, useReference bool) {
		reference = append(reference, useReference)
	})
	require.Equal(t, []bool{true, false, false, true}, reference)
}

// Use the real fast path with a virtual clock. At 2 ms per decision we
// exactly meet the ceiling. Both a 1 ms slowdown and half throughput must fail.
func TestSettlementRateWindow(t *testing.T) {
	for _, delay := range []time.Duration{2 * time.Millisecond, 3 * time.Millisecond, 4 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			rate := measureSettlementOnClock(t, delay)
			require.Equal(t, 500.0, settlementRateFloor)
			if delay == 2*time.Millisecond {
				require.GreaterOrEqual(t, rate.perSecond(), settlementRateFloor)
			} else {
				require.Less(t, rate.perSecond(), settlementRateFloor)
			}
			if delay == 4*time.Millisecond {
				require.Equal(t, 250.0, rate.perSecond())
			}
		})
	}
}

func TestSettlementThroughputControls(t *testing.T) {
	for _, tc := range []struct {
		name      string
		candidate time.Duration
		reference time.Duration
		pass      bool
	}{
		{"normal", 2 * time.Millisecond, 2 * time.Millisecond, true},
		{"both slowed", 4 * time.Millisecond, 4 * time.Millisecond, true},
		{"settlement slowed", 2400 * time.Microsecond, 2 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reference := measureSettlementOnClock(t, tc.reference)
			candidate := measureSettlementOnClock(t, tc.candidate)
			ratio, pass := settlementThroughputRatio(candidate, reference)
			t.Logf("settlement %.2f lines/s, reference %.2f lines/s, throughput ratio %.3f", candidate.perSecond(), reference.perSecond(), ratio)
			require.Equal(t, tc.pass, pass)
		})
	}
}

func measureSettlementOnClock(t *testing.T, delay time.Duration) settlementRate {
	t.Helper()
	var sample settlementRate
	synctest.Test(t, func(t *testing.T) {
		api, ctx, line := settlementFixture(t)
		db := api.RDB.DB(ctx)
		rate := newSettlementRate(t, api, ctx)
		var stats int
		require.NoError(t, db.Raw("SELECT count(*) FROM sqlite_stat1 WHERE tbl = 'fleet_operation_lines'").Scan(&stats).Error)
		require.Positive(t, stats, "seeded lines must have planner statistics before the first pass")
		time.Sleep(5 * time.Second)
		settlementReport(t, db, line, 5, "APPLIED", "REPORT")
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:slow_decision", func(tx *gorm.DB) {
			if tx.Statement.Table == "fleet_operation_lines" {
				time.Sleep(delay)
			}
		}))
		require.NoError(t, rate.reconcile(ctx))
		require.EqualValues(t, 1, rate.decided)
		require.Equal(t, delay, rate.busy)
		sample = *rate
	})
	return sample
}
