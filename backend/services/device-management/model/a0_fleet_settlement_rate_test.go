// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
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

// scalarSettlementWallFloor is the wall-clock backstop for the scalar path on
// a shared CI runner. It catches gross regressions only. A floor at 500/s sat on
// the runners' own mean (495.8, 497.1, 498.6 and 498.8/s in the runs before this
// change) and failed most runs without any change in the code. The floor is
// those runs less about 10%. Small regressions are caught deterministically by
// TestSettlementWritesPerLineOnPostgres, which counts statements and row writes
// per settled line.
const scalarSettlementWallFloor = 450.0

// keyedSettlementRateFloor gates the dormant keyed (snapshot) settlement path.
// Its target is the same 500/s instance post ceiling, and it does not meet it
// yet: CI runners measured 427-430/s over three runs. Every keyed line is a
// protocol-2 line, so each settlement UPDATE also fires the counter trigger,
// which rewrites the operation's counter row and its wave row. That is three
// row writes per settled line against the scalar path's one, plus the
// multi-key image and claim verdict compared in the conditional UPDATE. The
// floor is the measured baseline less about 10%, a gross-regression backstop;
// TestSettlementWritesPerLineOnPostgres pins its three row writes per line. Raising it to 500/s is tracked for the bulk-change release
// gate (v1.17 F6-L slice 12 / v1.18). It is never a reason to lower the scalar floor.
const keyedSettlementRateFloor = 380.0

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

// The 20 s tick is the drain. A free-running ticker can race the end of
// ingestion and charge a fifth round of tenant queries to the same workload.
func runSettlementRounds(t *testing.T, ingest func(time.Time) error, round func() error) {
	t.Helper()
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		for tick := 1; tick <= 3; tick++ {
			time.Sleep(time.Until(start.Add(time.Duration(tick) * 5 * time.Second)))
			if err := round(); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	err := ingest(start)
	elapsed := time.Since(start)
	backgroundErr := <-done
	require.NoError(t, err)
	require.LessOrEqual(t, elapsed, 21*time.Second, "ingestion must sustain 50 reports/s for each of 10 tenants")
	require.NoError(t, backgroundErr)
	require.NoError(t, round())
}

func TestSettlementRoundSchedule(t *testing.T) {
	for _, third := range []time.Duration{time.Second, 6 * time.Second} {
		t.Run(third.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				const ingestion = 20500 * time.Millisecond // finishes just after the old fourth tick
				var starts []time.Duration
				runSettlementRounds(t, func(time.Time) error {
					time.Sleep(ingestion)
					return nil
				}, func() error {
					starts = append(starts, time.Since(start))
					if len(starts) == 3 {
						time.Sleep(third)
					}
					return nil
				})
				require.Equal(t, []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second,
					max(ingestion, 15*time.Second+third)}, starts)
			})
		})
	}
}

// Use the real fast path with a virtual clock. At 2 ms per decision we
// exactly meet the ceiling. Both a 1 ms slowdown and half throughput must fail.
func TestSettlementRateWindow(t *testing.T) {
	for _, delay := range []time.Duration{2 * time.Millisecond, 3 * time.Millisecond, 4 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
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
				require.Equal(t, 500.0, settlementRateFloor)
				if delay == 2*time.Millisecond {
					require.GreaterOrEqual(t, rate.perSecond(), settlementRateFloor)
				} else {
					require.Less(t, rate.perSecond(), settlementRateFloor)
				}
				if delay == 4*time.Millisecond {
					require.Equal(t, 250.0, rate.perSecond())
				}
				require.Equal(t, delay, rate.busy)
			})
		})
	}
}
