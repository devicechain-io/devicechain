// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/stretchr/testify/require"
)

// On PostgreSQL a batch pays one statement for its receipts, or one lock and one read on a route
// without them, and a batch that meets claimed sources stores each source once whoever wins.
func TestIntegrationReceiptBatch(t *testing.T) {
	mgr, statements := newFenceBenchManager(t, "itreceiptbatch", true)
	worker := func(on bool) *EventPersistenceWorker {
		w := &EventPersistenceWorker{Api: model.NewApi(mgr)}
		w.replayEnabled = on
		return w
	}
	name := func(prefix string) string { return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano()) }

	cost := func(route string, on bool) int64 {
		batch := trackedBatchFrom(route, name("cost"), 64)
		before, _ := statements.Counts()
		statements.Arm(true)
		require.NoError(t, writeTracked(t, worker(on), batch))
		statements.Arm(false)
		after, _ := statements.Counts()
		return after - before
	}
	const decoded, ordinary = "integration-uplinks", "inbound-events"
	cost(decoded, false) // the first write validates the column tables
	cost(decoded, true)
	require.Equal(t, cost(decoded, false)+1, cost(decoded, true), "one INSERT for 64 receipts")
	// The read needs a snapshot taken after the lock is held, so the two cannot be one statement.
	require.Equal(t, cost(ordinary, false)+2, cost(ordinary, true), "one lock and one read for a tenant that never replayed")

	tenant := name("race")
	require.NoError(t, writeTracked(t, worker(true), trackedBatch(tenant, 8)))
	errs := make(chan error, 4)
	var group sync.WaitGroup
	for range 4 {
		batch := trackedBatch(tenant, 32)
		changeReading(batch)
		group.Go(func() {
			ep := worker(true)
			err := writeTracked(t, ep, batch)
			for range 5 {
				if err == nil {
					break
				}
				// A writer that lost a race writes the batch again, as persistBatch does.
				err = writeTracked(t, ep, batch)
			}
			errs <- err
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 32, tenantEvents(t, mgr.Database, tenant))
	require.EqualValues(t, 32, countReceipts(t, mgr.Database, tenant))
}
