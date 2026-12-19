// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && perf

package model

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The perf workflow builds the same measurement harness against a pinned revision.
// Its separate binary runs on the same host and Postgres with a fresh instance
// database for each sample. A settlement code change can only affect the
// candidate binary. TestSettlementWritesPerLineOnPostgres guards the work per line.
var settlementReferenceMode = "0" // set to "1" at link time for the reference binary

const (
	settlementTenants        = 10
	settlementReportBatch    = 250
	settlementReportBatches  = 4
	settlementReports        = settlementReportBatch * settlementReportBatches
	settlementLinesPerSample = settlementTenants * settlementReports
	settlementReceipt        = "settlement sample "
)

func TestSettlementSustainsFiveHundredPerSecondOnPostgres(t *testing.T) {
	t.Run("scalar", func(t *testing.T) { checkSettlementRatePG(t, false) })
	t.Run("keyed", func(t *testing.T) { checkSettlementRatePG(t, true) })
}

func checkSettlementRatePG(t *testing.T, keyed bool) {
	t.Helper()
	if settlementReferenceMode == "1" {
		sample := measureSettlementPG(t, keyed)
		fmt.Printf("%s%d %d\n", settlementReceipt, sample.decided, sample.busy.Nanoseconds())
		return
	}

	referenceBinary := os.Getenv("DC_SETTLEMENT_PERF_REFERENCE")
	require.NotEmpty(t, referenceBinary, "the settlement perf workflow must supply the pinned reference binary")
	test, mode, _ := strings.Cut(t.Name(), "/")
	pattern := "^" + test + "$/^" + mode + "$"
	var candidate, reference settlementRate
	runSettlementRounds(t, func(t *testing.T, useReference bool) {
		var sample settlementRate
		total, name := &candidate, "candidate"
		if useReference {
			total, name = &reference, "reference"
			sample = readSettlementReference(t, referenceBinary, pattern)
		} else {
			sample = measureSettlementPG(t, keyed)
		}
		require.EqualValues(t, settlementLinesPerSample, sample.decided)
		require.Positive(t, sample.busy)
		t.Logf("%s decided %d lines in %v (%.2f/s)", name, sample.decided, sample.busy, sample.perSecond())
		total.decided += sample.decided
		total.busy += sample.busy
	})
	require.EqualValues(t, settlementSamplePairs*settlementLinesPerSample, candidate.decided)
	require.EqualValues(t, candidate.decided, reference.decided)
	ratio, pass := settlementThroughputRatio(candidate, reference)
	t.Logf("settlement %.2f lines/s, reference %.2f lines/s, throughput ratio %.3f", candidate.perSecond(), reference.perSecond(), ratio)
	require.True(t, pass, "throughput ratio %.3f must exceed %.2f", ratio, settlementThroughputFloor)
	// The ratio cannot see a slowdown both binaries share (a slow database, a throttled
	// host). This absolute floor is deliberately far below any runner noise seen so far
	// (a slow hosted runner measured 424/s against a 450/s floor): it only catches a
	// collapse the ratio is blind to, and is never a place to tune against noise.
	require.GreaterOrEqual(t, candidate.perSecond(), settlementCollapseFloor, "settlement throughput collapsed")
}

func readSettlementReference(t *testing.T, binary, pattern string) settlementRate {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, "-test.run", pattern, "-test.count=1", "-test.timeout=3m")
	// A reference built without its link-time marker must fail without
	// launching another reference process.
	cmd.Env = append(os.Environ(), "DC_SETTLEMENT_PERF_REFERENCE=")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "settlement reference failed:\n%s", out)
	var sample settlementRate
	found := false
	for line := range strings.SplitSeq(string(out), "\n") {
		receipt, ok := strings.CutPrefix(line, settlementReceipt)
		if !ok {
			continue
		}
		require.False(t, found, "duplicate settlement reference sample")
		_, err := fmt.Sscanf(receipt, "%d %d", &sample.decided, &sample.busy)
		require.NoError(t, err, "invalid settlement reference sample: %q", receipt)
		found = true
	}
	require.True(t, found, "missing settlement reference sample:\n%s", out)
	return sample
}

func measureSettlementPG(t *testing.T, keyed bool) settlementRate {
	t.Helper()
	api := NewApi(driverPGManager(t))
	base, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	var contexts [settlementTenants]context.Context
	var reports [settlementTenants][]DeviceConfigurationReport
	for tenant := range contexts {
		ctx := core.WithTenant(base, fmt.Sprintf("settlerate-%02d", tenant))
		contexts[tenant] = ctx
		reports[tenant] = seedSettlementRatePG(t, api, ctx, tenant, keyed)
	}
	// Ingest one tick's reports just before each tenant's pass. Both binaries
	// see the same batch sizes, with no wall-clock ingestion target or idle waits.
	rate := newSettlementRate(t, api, base)
	for batch := range settlementReportBatches {
		for i, ctx := range contexts {
			rows := reports[i][batch*settlementReportBatch : (batch+1)*settlementReportBatch]
			for j := range rows {
				rows[j].CreatedAt = time.Now()
			}
			require.NoError(t, api.RDB.DB(ctx).Create(&rows).Error)
			require.NoError(t, rate.reconcile(ctx))
		}
	}
	require.EqualValues(t, settlementLinesPerSample, rate.decided)
	require.Positive(t, rate.busy)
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
			require.EqualValues(t, settlementReports, confirmed)
			want := FleetOperationCountBuckets{Posted: confirmed}
			require.Equal(t, want, op.FleetOperationCountBuckets)
			require.Equal(t, want, wave.FleetOperationCountBuckets)
		}
	}
	return *rate
}
