// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationShareHistoryPrunesOldEventChunks(t *testing.T) {
	mgr := newPostgresManager(t, freshInstance(t, "itsharehistory"))
	sys := systemDB(mgr)
	ctx := core.WithTenant(context.Background(), "acme")
	api := NewApi(mgr)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	var major int
	require.NoError(t, sys.Raw("SELECT current_setting('server_version_num')::int / 10000").Scan(&major).Error)
	t.Logf("PostgreSQL major %d", major)
	require.NoError(t, sys.Exec(`INSERT INTO events
		(tenant_id, event_id, device_token, event_type, occurred_time, source)
		SELECT 'acme', decode(md5(n::text), 'hex'), 'pump', ?, ?::timestamptz - n * interval '1 hour', 'mqtt'
		FROM generate_series(48, 2160) AS n`, eventtype.Measurement, now).Error)
	// Make the in-window device probe selective even on a fresh hypertable.
	require.NoError(t, sys.Exec(`INSERT INTO events
		(tenant_id, event_id, device_token, event_type, occurred_time, source)
		SELECT 'acme', decode(md5(n::text), 'hex'), 'other', ?, ?::timestamptz - n * interval '1 second', 'mqtt'
		FROM generate_series(1, 4000) AS n`, eventtype.Measurement, now).Error)
	parent := Event{EventId: []byte{1}, DeviceToken: "pump", EventType: eventtype.Measurement,
		OccurredTime: now.Add(-time.Minute), Source: "mqtt", ProcessedTime: now}
	device, customer := sharelink.Identity{ID: 21, Token: "pump"}, sharelink.Identity{ID: 11, Token: "works"}
	series := sharelink.Series{Device: device, Measurement: "flow"}
	at := now.Add(-2 * time.Minute)
	value, kind := 6.0, "DOUBLE"
	_, err := api.CreateMeasurementEvents(ctx, mgr.DB(ctx), []*MeasurementEventCreateRequest{
		{Event: parent, EntryOccurredTime: at, Name: series.Measurement, Value: &value, DataType: &kind},
	})
	require.NoError(t, err)
	require.NoError(t, api.CreateEventAnchors(ctx, mgr.DB(ctx), []*EventAnchor{{
		EventId: parent.EventId, OccurredTime: parent.OccurredTime, DeviceToken: device.Token,
		EventType: parent.EventType, AnchorType: "customer", AnchorToken: customer.Token,
		ShareDeviceID: &device.ID, ShareCustomerID: &customer.ID,
	}}))
	require.NoError(t, sys.Exec("ANALYZE events").Error)
	var oldChunks []string
	require.NoError(t, sys.Raw(`SELECT chunk_name FROM timescaledb_information.chunks
		WHERE hypertable_schema = 'event-management' AND hypertable_name = 'events' AND range_end <= ?`,
		now.Add(-24*time.Hour)).Scan(&oldChunks).Error)
	require.NotEmpty(t, oldChunks)

	db := mgr.DB(ctx)
	rows := shareMeasurementRows(db.Session(&gorm.Session{DryRun: true}), customer, series, now.Add(-24*time.Hour), now).
		Select("measurement_events.occurred_time", "measurement_events.value").Find(&[]MeasurementEvent{})
	require.NoError(t, rows.Error)
	var raw []byte
	pool, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, pool.QueryRowContext(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+rows.Statement.SQL.String(),
		rows.Statement.Vars...).Scan(&raw))
	var explained []struct {
		Plan struct {
			Rows int `json:"Actual Rows"`
		}
	}
	require.NoError(t, json.Unmarshal(raw, &explained))
	require.Len(t, explained, 1)
	require.Equal(t, 1, explained[0].Plan.Rows, string(raw))
	require.Regexp(t, `"Index Name": "[^"]*(idx_events_tenant_device_time|events_pkey)"`, string(raw))
	for _, chunk := range oldChunks {
		require.NotContains(t, string(raw), chunk, "the parent probe planned an out-of-window chunk")
	}
}
