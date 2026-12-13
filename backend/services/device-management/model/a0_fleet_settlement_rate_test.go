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

const settlementRateFloor = 500.0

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

// Use the real fast path with a virtual clock. At 2 ms per decision we
// exactly meet the ceiling. One extra millisecond inside the CAS must fail.
func TestSettlementRateWindow(t *testing.T) {
	for _, delay := range []time.Duration{2 * time.Millisecond, 3 * time.Millisecond} {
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
				if delay == 2*time.Millisecond {
					require.GreaterOrEqual(t, rate.perSecond(), settlementRateFloor)
				} else {
					require.Less(t, rate.perSecond(), settlementRateFloor)
				}
				require.Equal(t, delay, rate.busy)
			})
		})
	}
}
