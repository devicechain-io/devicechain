// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && perf

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The settlement THROUGHPUT backstops (450/s scalar, 380/s keyed), measured wall-clock. They run in
// the nightly and pre-tag perf workflow, not per PR. The per-PR guard is
// TestSettlementWritesPerLineOnPostgres (statements and row writes per settled line, scalar and
// keyed, plus the keyed counter and wave buckets), which fails on every run whatever the runner's speed.

func TestSettlementSustainsFiveHundredPerSecondOnPostgres(t *testing.T) {
	t.Run("scalar", func(t *testing.T) { checkSettlementRatePG(t, false) })
	t.Run("keyed", func(t *testing.T) { checkSettlementRatePG(t, true) })
}

func checkSettlementRatePG(t *testing.T, keyed bool) {
	// Its own instance database: the run ends on the reconciler lag, an instance-wide reading.
	api := NewApi(driverPGManager(t))
	base, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	contexts := make([]context.Context, 10)
	reports := make([][]DeviceConfigurationReport, 10)
	stamp := time.Now().UnixNano()
	for tenant := range contexts {
		ctx := core.WithTenant(base, fmt.Sprintf("settlerate%d-%02d", stamp, tenant))
		contexts[tenant] = ctx
		reports[tenant] = seedSettlementRatePG(t, api, ctx, tenant, keyed)
	}
	// The 500/s claim is the reconciler's throughput while it works: every decided line over
	// the time its passes take, background ticks and the final drain alike. It used to be read
	// off the final drain alone, which holds only what arrived since the last 5 s tick (a few
	// hundred lines, sometimes none) and pays ten tenants' fixed per-pass cost, so on a
	// contended runner a handful of slow round trips decided the verdict (351/s once, with
	// the reconciler keeping up throughout). The idle waits between ticks are not its work.
	rate := newSettlementRate(t, api, base)
	ingest := func(start time.Time) error {
		for batch := 0; batch < 40; batch++ {
			for tenant, ctx := range contexts {
				rows := reports[tenant][batch*25 : (batch+1)*25]
				for i := range rows {
					rows[i].CreatedAt = time.Now()
				}
				if err := api.RDB.DB(ctx).Create(&rows).Error; err != nil {
					return err
				}
			}
			time.Sleep(time.Until(start.Add(time.Duration(batch+1) * 500 * time.Millisecond)))
		}
		return nil
	}
	runSettlementRounds(t, ingest, func() error {
		decided, busy := rate.decided, rate.busy
		for _, ctx := range contexts {
			if err := rate.reconcile(ctx); err != nil {
				return err
			}
		}
		t.Logf("round decided %d lines in %v of passes", rate.decided-decided, rate.busy-busy)
		return nil
	})
	require.EqualValues(t, 10000, rate.decided)
	t.Logf("reconciler decided 10000 lines in %v of passes (%.2f/s)", rate.busy, rate.perSecond())
	floor := scalarSettlementWallFloor
	if keyed {
		floor = keyedSettlementRateFloor
	}
	require.GreaterOrEqual(t, rate.perSecond(), floor, "reconciler fell below its gross-regression backstop")
	assertReconcilerLagBound(t, api)
	if keyed {
		for _, ctx := range contexts {
			db := api.RDB.DB(ctx)
			var op FleetOperationCounter
			var wave FleetOperationWave
			require.NoError(t, db.First(&op).Error)
			require.NoError(t, db.First(&wave).Error)
			var confirmed int64
			require.NoError(t, db.Model(&FleetOperationLine{}).Where("posting = 'POSTED' AND settlement = 'CONFIRMED'").Count(&confirmed).Error)
			require.EqualValues(t, 1000, confirmed)
			want := FleetOperationCountBuckets{Posted: confirmed}
			require.Equal(t, want, op.FleetOperationCountBuckets)
			require.Equal(t, want, wave.FleetOperationCountBuckets)
		}
	}
}
