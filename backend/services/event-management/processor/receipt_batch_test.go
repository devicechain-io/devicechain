// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// trackedBatch is n device events of tenant with a recovery source each, from a payload decoder:
// the only events that claim a receipt when they are stored live.
func trackedBatch(tenant string, n int) []pendingEvent {
	return trackedBatchFrom("integration-uplinks", tenant, n)
}

func trackedBatchFrom(route, tenant string, n int) []pendingEvent {
	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	ctx := core.WithTenant(context.Background(), tenant)
	batch := make([]pendingEvent, n)
	for i := range batch {
		event := batchEvent(i+1, false, batchT0)
		event.DeviceIncarnation, event.SenderPrincipalKind = 7, &direct
		event.RecoverySource = fmt.Sprintf("%s:1:%x:0", route, i+1)
		batch[i] = pendingEvent{ctx: ctx, tenant: tenant, event: &event}
	}
	return batch
}

func writeTracked(t *testing.T, worker *EventPersistenceWorker, batch []pendingEvent) error {
	t.Helper()
	return worker.Api.PersistInTx(context.Background(), func(tx *gorm.DB) error {
		_, err := worker.writeGrouped(tx, batch)
		return err
	})
}

func countReceipts(t *testing.T, db *gorm.DB, tenant string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, sysDB(db).Model(&model.ReplayReceipt{}).Where("tenant_id = ?", tenant).Count(&n).Error)
	return n
}

func changeReading(batch []pendingEvent) {
	for i := range batch {
		batch[i].event.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = "42"
	}
}

func TestReceiptBatchCostDoesNotGrowWithTheBatch(t *testing.T) {
	cost := func(n int, on bool) int64 {
		worker, db, statements := newFencedPersistenceWorker(t)
		require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}, &model.ReplayBudget{}))
		worker.replayEnabled = on
		statements.Arm(true)
		require.NoError(t, writeTracked(t, worker, trackedBatch("acme", n)))
		statements.Arm(false)
		total, _ := statements.Counts()
		if on {
			require.EqualValues(t, n, countReceipts(t, db, "acme"))
		}
		return total
	}
	require.Equal(t, cost(2, true), cost(64, true), "receipts are claimed per batch, not per event")
	// SQLite has no savepoint pass, so it always reads which sources are held, then inserts.
	require.Equal(t, cost(64, false)+2, cost(64, true))
}

func TestReceiptBatchSkipsClaimedSources(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}, &model.ReplayBudget{}))
	worker.replayEnabled = true
	require.NoError(t, writeTracked(t, worker, trackedBatch("acme", 3)))

	// The same sources resolve to other readings: content identity no longer matches, the
	// receipt does. Two are new, one of them twice in this batch.
	again := trackedBatch("acme", 5)
	twice := trackedBatch("acme", 5)[4:]
	again = append(again, twice...)
	changeReading(again)
	again[5].event.OccurredTime = again[5].event.OccurredTime.Add(1)
	require.NoError(t, writeTracked(t, worker, again))
	require.EqualValues(t, 5, tenantEvents(t, db, "acme"))
	require.EqualValues(t, 5, countReceipts(t, db, "acme"))

	// Another tenant's equal source is its own.
	require.NoError(t, writeTracked(t, worker, append(trackedBatch("beta", 2), trackedBatch("acme", 1)...)))
	require.EqualValues(t, 2, tenantEvents(t, db, "beta"))
	require.EqualValues(t, 2, countReceipts(t, db, "beta"))
}

func TestReceiptBatchBlamesTheMessageWithABadSource(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}, &model.ReplayBudget{}))
	worker.replayEnabled = true
	batch := trackedBatch("acme", 3)
	batch[1].event.RecoverySource = "elsewhere:1:2:0"
	require.NoError(t, worker.Api.PersistInTx(context.Background(), func(tx *gorm.DB) error {
		failedAt, err := worker.writeGrouped(tx, batch)
		require.ErrorIs(t, err, ErrDeterministic)
		require.Equal(t, 1, failedAt)
		return nil
	}))
	require.Zero(t, countReceipts(t, db, "acme"))
}

// An ordinary reading stores no receipt. It asks once per batch whether its tenant ever
// replayed, and only then which of its sources a replay has written.
func TestOrdinaryReadingsOnlyLookForAReplay(t *testing.T) {
	cost := func(n int, on, replayed bool) int64 {
		worker, db, statements := newFencedPersistenceWorker(t)
		require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}, &model.ReplayBudget{}))
		worker.replayEnabled = on
		batch := trackedBatchFrom("inbound-events", "acme", n)
		if replayed {
			require.NoError(t, db.WithContext(batch[0].ctx).Create(&model.ReplayBudget{TenantId: "acme"}).Error)
		}
		statements.Reset()
		statements.Arm(true)
		require.NoError(t, writeTracked(t, worker, batch))
		statements.Arm(false)
		require.Zero(t, countReceipts(t, db, "acme"))
		require.EqualValues(t, n, tenantEvents(t, db, "acme"))
		total, _ := statements.Counts()
		return total
	}
	off := cost(64, false, false)
	require.Equal(t, off+1, cost(64, true, false))
	require.Equal(t, off+2, cost(64, true, true))
	require.Equal(t, off+2, cost(2, true, true), "the lookup is per batch, not per event")
}
