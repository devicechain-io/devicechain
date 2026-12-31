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
	testExportRetry(t, "on")
}

func TestIntegrationMarkerRetry(t *testing.T) {
	testExportRetry(t, "marker")
}

func TestIntegrationMarkerOff(t *testing.T) {
	testExportRetry(t, "off")
}

func testExportRetry(t *testing.T, mode string) {
	r := newPgBatchRig(t, "emexportcost"+mode, 8)
	truncateEvents(t, r.mgr)
	const tenant = "enrolled"
	check := model.SetupExportCost(t, r.mgr.Database, tenant, mode)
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
	send(0, 5) // grouped plain insert
	check(6)
	// The first tenant gets through capture before the second forces rollback.
	r.run([]messaging.Message{
		consumed(t, r.acks, 0, tenant, 1, batchEvent(1, false, at)),
		consumed(t, r.acks, 1, "absent", 1, batchEvent(2, false, at)),
		consumed(t, r.acks, 2, "absent", 1, batchEvent(2, false, at)),
	})
	require.Equal(t, int64(2), r.api.txs.Load())
	check(9)
	send(0, 3) // duplicate parent aborts the plain pass, retry inserts only event 3
	require.Equal(t, int64(3), r.api.txs.Load())
	check(12)

	var row model.MeasurementEvent
	require.NoError(t, db.Take(&row).Error)
	row.PayloadId = []byte("derived")
	row.Name = "derived"
	for _, want := range []int64{1, 0} {
		n, err := model.InsertDerivedMeasurementRows(db, []*model.MeasurementEvent{&row})
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	check(13)
	if mode == "off" {
		return
	}
	if mode == "marker" {
		// Grouped, post-savepoint retry, conflict retry and derived. No empty marker.
		var sizes []int
		require.NoError(t, db.Raw(`SELECT n FROM export_markers WHERE tenant_id = ? ORDER BY batch_id`, tenant).Scan(&sizes).Error)
		require.Equal(t, []int{6, 3, 3, 1}, sizes)
		r.api.failCommit.Store(1) // roll back the whole group, commit each message separately
		send(6, 7)
		check(19)
		require.Equal(t, int64(6), r.api.txs.Load())
		return
	}

	var different int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM (
		(SELECT tenant_id, event_id, payload_id, device_token, event_type, occurred_time,
		 name, value, classifier, unit, data_type, text_value FROM measurement_events WHERE tenant_id = ?
		 EXCEPT ALL SELECT tenant_id, event_id, payload_id, device_token, event_type, occurred_time,
		 name, value, classifier, unit, data_type, text_value FROM export_queue WHERE tenant_id = ?)
	) missing`, tenant, tenant).Scan(&different).Error)
	require.Zero(t, different)

	// A previous delivery can predate enrollment and have no receipt at all.
	require.NoError(t, db.Exec("UPDATE export_enrollment SET tenant_id = 'away' WHERE tenant_id = ?", tenant).Error)
	send(4)
	require.NoError(t, db.Exec("UPDATE export_enrollment SET tenant_id = ? WHERE tenant_id = 'away'", tenant).Error)
	send(4)
	require.Equal(t, int64(5), r.count(t, tenant, ""))
	var queued int
	require.NoError(t, db.Raw("SELECT count(*) FROM export_queue WHERE tenant_id = ?", tenant).Scan(&queued).Error)
	require.Equal(t, 13, queued)
}
