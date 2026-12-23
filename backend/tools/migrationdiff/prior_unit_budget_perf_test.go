// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && perf

package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The published eight-second per-attempt rollout pause allowance from
// upgrade-write-stall.md. The shared DDL helper enforces its own budget; this
// judges the row DML that follows it. The nightly perf lane runs it on a
// PostgreSQL service, where a timing verdict is meaningful.
const priorUnitWriterBudget = 8 * time.Second

func TestUpgradePriorUnitWriterBudget(t *testing.T) {
	longest := checkPriorUnitBudget(t, 10_000, false)
	t.Logf("longest sampled writer wait: %s (budget %s)", longest, priorUnitWriterBudget)
	require.LessOrEqual(t, longest, priorUnitWriterBudget, "writer pause over budget")
}
