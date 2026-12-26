// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// Eight sends of one request at once, on the migrated schema: one creates, the rest replay it.
func TestStageSolutionDevicesConcurrently(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), fmt.Sprintf("solution-%d", time.Now().UnixNano())), 30*time.Second)
	defer cancel()

	const sends = 8
	replays, errs := make([]bool, sends), make([]error, sends)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range sends {
		wg.Go(func() {
			<-start
			_, replays[i], errs[i] = NewApi(mgr).StageSolutionDevices(ctx, "r1", solutionBundle)
		})
	}
	close(start)
	wg.Wait()
	created := 0
	for i := range sends {
		require.NoError(t, errs[i])
		if !replays[i] {
			created++
		}
	}
	require.Equal(t, 1, created)
	for _, table := range []any{&DeviceProfile{}, &MetricDefinition{}, &DetectionRule{}, &DeviceType{}, &SolutionReceipt{}} {
		var n int64
		require.NoError(t, mgr.DB(ctx).Model(table).Count(&n).Error)
		require.EqualValues(t, 1, n, "%T", table)
	}
	_, _, err = NewApi(mgr).StageSolutionDevices(ctx, "r2", solutionBundle)
	require.Error(t, err, "another request cannot take the same tokens")
}
