// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

func TestIntegrationExportRetry(t *testing.T) {
	r := newPgBatchRig(t, "emexportcost", 8)
	truncateEvents(t, r.mgr)
	const tenant = "enrolled"
	check := model.SetupExportCost(t, r.mgr.Database, tenant, "on")
	ctx := core.WithTenant(context.Background(), tenant)
	db := r.mgr.DB(ctx)
	at := time.Now().UTC().Truncate(time.Hour)
	send := func(ids ...int) {
		var msgs []messaging.Message
		for i, id := range ids {
			msgs = append(msgs, consumed(t, r.acks, i, tenant, 1, batchEvent(id, false, at)))
		}
		r.run(msgs)
		require.Empty(t, r.failures)
	}
	send(0)
	check(3)
	// The first tenant gets through capture before the second forces rollback.
	r.run([]messaging.Message{
		consumed(t, r.acks, 0, tenant, 1, batchEvent(1, false, at)),
		consumed(t, r.acks, 1, "absent", 1, batchEvent(2, false, at)),
		consumed(t, r.acks, 2, "absent", 1, batchEvent(2, false, at)),
	})
	require.Equal(t, int64(2), r.api.txs.Load())
	check(6)
	send(0, 3) // duplicate parent aborts the plain pass, retry inserts only event 3
	require.Equal(t, int64(3), r.api.txs.Load())
	check(9)

	var row model.MeasurementEvent
	require.NoError(t, db.Take(&row).Error)
	row.PayloadId = []byte("derived")
	row.Name = "derived"
	for _, want := range []int64{1, 0} {
		n, err := model.InsertDerivedMeasurementRows(db, []*model.MeasurementEvent{&row})
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	check(10)

	var different int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM (
		(SELECT * FROM measurement_events WHERE tenant_id = ?
		 EXCEPT ALL SELECT tenant_id, event_id, payload_id, device_token, event_type, occurred_time,
		 name, value, classifier, unit, data_type, text_value FROM export_queue WHERE tenant_id = ?)
	) missing`, tenant, tenant).Scan(&different).Error)
	require.Zero(t, different)

	// A previous delivery can predate enrollment and have no receipt at all.
	require.NoError(t, db.Exec("UPDATE export_enrollment SET tenant_id = 'away' WHERE tenant_id = ?", tenant).Error)
	send(4)
	require.NoError(t, db.Exec("UPDATE export_enrollment SET tenant_id = ? WHERE tenant_id = 'away'", tenant).Error)
	send(4)
	require.Equal(t, int64(4), r.count(t, tenant, ""))
	var queued int
	require.NoError(t, db.Raw("SELECT count(*) FROM export_queue WHERE tenant_id = ?", tenant).Scan(&queued).Error)
	require.Equal(t, 10, queued)
}
