// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPublicReadFiltersBeforeLatestAndHistory(t *testing.T) {
	api := newPersistenceTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	now := time.Date(2026, 12, 5, 12, 4, 0, 0, time.UTC)
	input := sharelink.Read{Customer: sharelink.Identity{ID: 11, Token: "works"},
		Series: []sharelink.Series{{Device: sharelink.Identity{ID: 21, Token: "pump"}, Measurement: "flow"}}}

	number, boolean := "DOUBLE", "BOOLEAN"
	for i, row := range []struct {
		tenant, device, name, anchor, kind, dataType string
		deviceID, customerID                         int64
		age                                          time.Duration
		value                                        float64
	}{
		{"acme", "pump", "flow", "works", "customer", number, 21, 11, 3 * time.Minute, 2},
		{"acme", "pump", "flow", "works", "customer", number, 21, 11, 2 * time.Minute, 6},
		{"acme", "pump", "flow", "another", "customer", number, 21, 12, time.Minute, 100},
		{"acme", "pump", "flow", "works", "customer", number, 21, 12, time.Minute, 100},
		{"acme", "pump", "flow", "another", "customer", number, 21, 11, time.Minute, 100},
		{"acme", "pump", "flow", "works", "group", number, 21, 11, time.Minute, 100},
		{"acme", "pump", "flow", "works", "customer", number, 22, 11, time.Minute, 100},
		{"acme", "pump", "flow", "works", "customer", number, 0, 0, time.Minute, 100},
		{"acme", "pump", "flow", "", "", number, 21, 11, time.Minute, 100},
		{"acme", "pump", "flow", "works", "customer", boolean, 21, 11, time.Minute, 100},
		{"acme", "pump", "pressure", "works", "customer", number, 21, 11, time.Minute, 100},
		{"acme", "valve", "flow", "works", "customer", number, 21, 11, time.Minute, 100},
		{"other", "pump", "flow", "works", "customer", number, 21, 11, time.Minute, 100},
		{"acme", "pump", "flow", "works", "customer", number, 21, 11, 25 * time.Hour, 100},
		{"acme", "pump", "flow", "works", "customer", number, 21, 11, -time.Minute, 100},
		{"acme", "pump", "flow", "works", "customer", number, 21, 11, 10 * time.Second, 101},
	} {
		at := now.Add(-row.age)
		baseAt := at.Add(5 * time.Second)
		if row.value == 101 {
			baseAt = now.Add(-25 * time.Hour)
		}
		tenantCtx := core.WithTenant(context.Background(), row.tenant)
		parent := Event{EventId: []byte{byte(i)}, DeviceToken: row.device, EventType: eventtype.Measurement,
			OccurredTime: baseAt, Source: "mqtt", ProcessedTime: baseAt}
		_, err := api.CreateMeasurementEvents(tenantCtx, api.RDB.DB(tenantCtx), []*MeasurementEventCreateRequest{
			{Event: parent, EntryOccurredTime: at, Name: row.name, Value: &row.value, DataType: &row.dataType},
		})
		require.NoError(t, err)
		if row.anchor == "" {
			continue
		}
		anchor := &EventAnchor{EventId: parent.EventId, OccurredTime: baseAt, DeviceToken: row.device,
			EventType: parent.EventType, AnchorType: row.kind, AnchorToken: row.anchor}
		if row.deviceID > 0 {
			anchor.ShareDeviceID, anchor.ShareCustomerID = &row.deviceID, &row.customerID
		}
		require.NoError(t, api.CreateEventAnchors(tenantCtx, api.RDB.DB(tenantCtx), []*EventAnchor{anchor}))
	}

	points, err := shareMeasurements(api.RDB.DB(ctx), input, now, "")
	require.NoError(t, err)
	require.Equal(t, [][]sharelink.Point{{{Time: now.Add(-2 * time.Minute), Value: 6}}}, points)
	input.Preset = sharelink.Day
	points, err = shareMeasurements(api.RDB.DB(ctx), input, now, "CAST(strftime('%s', occurred_time) AS INTEGER) / ?")
	require.NoError(t, err)
	require.Equal(t, [][]sharelink.Point{{{Time: now.Truncate(time.Hour), Value: 4}}}, points)
	_, err = shareMeasurements(api.RDB.DB(context.Background()), input, now, "CAST(strftime('%s', occurred_time) AS INTEGER) / ?")
	require.ErrorIs(t, err, core.ErrNoTenant)
}

func TestShareHistoryBindsParentTimeForChunkPruning(t *testing.T) {
	api := newPersistenceTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	db := api.RDB.DB(ctx).Session(&gorm.Session{DryRun: true})
	end := time.Date(2026, 12, 5, 12, 4, 0, 0, time.UTC)
	start := end.Add(-24 * time.Hour)
	rows := shareMeasurementRows(db, sharelink.Identity{ID: 11, Token: "works"},
		sharelink.Series{Device: sharelink.Identity{ID: 21, Token: "pump"}, Measurement: "flow"}, start, end).
		Find(&[]MeasurementEvent{})
	require.NoError(t, rows.Error)
	require.Contains(t, rows.Statement.SQL.String(), "events.occurred_time BETWEEN ? AND ?")
}
