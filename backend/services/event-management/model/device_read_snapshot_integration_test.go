// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationDeviceReadsKeepOneGeneration(t *testing.T) {
	if os.Getenv("DC_IT_PGHOST") == "" && os.Getenv("DC_IT_PGPORT") == "" {
		t.Skip("requires the TimescaleDB integration fixture")
	}
	api := newPostgresApi(t, freshInstance(t, "itreadsnapshot"))
	const tenant = "acme"
	ctx := core.WithTenant(t.Context(), tenant)
	// Keep both readings in the leading, real-time bucket of the rollup.
	deleted := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	start, end := deleted.Add(-time.Minute), deleted.Add(time.Minute)
	noTotal := false

	events := func(t *testing.T, c EventSearchCriteria) int {
		got, err := api.Events(ctx, c)
		require.NoError(t, err)
		return len(got.Results)
	}
	changes := func(t *testing.T, c EventSearchCriteria) int {
		got, err := api.StateChangeEvents(ctx, c)
		require.NoError(t, err)
		return len(got.Results)
	}
	bucketed := func(t *testing.T, c EventSearchCriteria) int {
		interval := int64(60)
		if *c.DeviceToken == "bucketed-hourly" {
			interval = rollupHourSeconds
		}
		got, err := api.BucketedMeasurements(ctx, MeasurementAggregationCriteria{
			DeviceToken: c.DeviceToken, StartTime: c.StartTime, EndTime: c.EndTime, IntervalSeconds: interval,
		})
		require.NoError(t, err)
		var count int
		for _, b := range got {
			count += int(b.Count)
		}
		return count
	}
	for _, path := range []struct {
		name string
		read func(*testing.T, EventSearchCriteria) int
	}{
		{"events-offset", events},
		{"events-count-free", events},
		{"events-cursor", events},
		{"locations", func(t *testing.T, c EventSearchCriteria) int {
			got, err := api.LocationEvents(ctx, c)
			require.NoError(t, err)
			return len(got.Results)
		}},
		{"measurements", func(t *testing.T, c EventSearchCriteria) int {
			got, err := api.MeasurementEvents(ctx, c)
			require.NoError(t, err)
			return len(got.Results)
		}},
		{"alerts", func(t *testing.T, c EventSearchCriteria) int {
			got, err := api.AlertEvents(ctx, c)
			require.NoError(t, err)
			return len(got.Results)
		}},
		{"state-offset", changes},
		{"state-keyset", changes},
		{"bucketed-raw", bucketed},
		{"bucketed-rollup", bucketed},
		{"bucketed-hourly", bucketed},
		{"calculated", func(t *testing.T, c EventSearchCriteria) int {
			got, err := api.CalculatedEvents(ctx, CalculatedEventsRequest{
				DeviceToken: *c.DeviceToken, From: *c.StartTime, To: *c.EndTime,
				Expression: "temp * 2", DataType: "DOUBLE", Inputs: []CalculatedInput{{Key: "temp", DataType: "DOUBLE"}},
			})
			require.NoError(t, err)
			return len(got.Samples)
		}},
	} {
		t.Run(path.name, func(t *testing.T) {
			token := path.name
			c := EventSearchCriteria{DeviceToken: &token, StartTime: &start,
				EndTime: &end, Pagination: rdb.Pagination{PageSize: 10}}
			old := Event{DeviceToken: token, EventType: eventtype.Measurement, Source: "mqtt",
				OccurredTime: deleted.Add(-40 * time.Second), ProcessedTime: deleted.Add(-40 * time.Second)}
			old.EventId = DeriveEventId(tenant, &old, []byte("old"))
			require.NoError(t, storeSnapshotEvent(api.RDB.DB(ctx), old))
			_, err := api.DeleteAnchorsForEntity(ctx, "device", token, deleted)
			require.NoError(t, err)

			switch path.name {
			case "events-count-free":
				c.IncludeTotal = &noTotal
			case "events-cursor":
				boundary := old
				boundary.OccurredTime = deleted.Add(-10 * time.Second)
				boundary.EventId = DeriveEventId(tenant, &boundary, []byte("boundary"))
				require.NoError(t, api.RDB.DB(ctx).Create(&boundary).Error)
				c.After, err = eventEndCursor([]Event{boundary})
				require.NoError(t, err)
			case "state-keyset":
				c.After = new(string)
			case "bucketed-hourly":
				from := start.Truncate(time.Hour)
				to := from.Add(59 * time.Minute)
				c.StartTime, c.EndTime = &from, &to
				setHourlyMarker(t, systemDB(api.RDB), from)
			case "bucketed-raw":
				api.RollupReadsDisabled = true
				t.Cleanup(func() { api.RollupReadsDisabled = false })
			}

			// A second connection commits the holder and the new event after
			// the reader has observed the missing holder. The replacement sends
			// a buffered reading dated before the cursor boundary.
			inserted := false
			query := api.RDB.Database.Callback().Query()
			const checkpoint = "test:recreate_after_holder_read"
			require.NoError(t, query.After("gorm:query").Register(checkpoint, func(db *gorm.DB) {
				if db.Statement.Table != "device_token_holders" || inserted {
					return
				}
				require.NoError(t, db.Error)
				require.Zero(t, db.RowsAffected, "no replacement was visible at the holder lookup")
				inserted = true
				next := old
				next.OccurredTime = deleted.Add(-20 * time.Second)
				next.ProcessedTime = deleted.Add(time.Second)
				next.EventId = DeriveEventId(tenant, &next, []byte("new"))
				require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
					if err := tx.Create(&DeviceTokenHolder{DeviceToken: token, HeldSince: deleted.Add(time.Second)}).Error; err != nil {
						return err
					}
					return storeSnapshotEvent(tx, next)
				}))
			}))
			t.Cleanup(func() { require.NoError(t, query.Remove(checkpoint)) })
			count := path.read(t, c)
			require.True(t, inserted, "replacement committed between the holder and data reads")
			require.Equal(t, 1, count, "the in-flight read must see only the original generation")
		})
	}
}

func storeSnapshotEvent(tx *gorm.DB, e Event) error {
	id, token, at := e.EventId, e.DeviceToken, e.OccurredTime
	for _, row := range []any{
		&e,
		&LocationEvent{EventId: id, PayloadId: id, DeviceToken: token, EventType: e.EventType, OccurredTime: at},
		&MeasurementEvent{EventId: id, PayloadId: id, DeviceToken: token, EventType: e.EventType, OccurredTime: at,
			Name: "temp", Value: sql.NullFloat64{Float64: 10, Valid: true}},
		&AlertEvent{EventId: id, PayloadId: id, DeviceToken: token, EventType: e.EventType, OccurredTime: at, Type: "overheat"},
		&StateChangeEvent{EventId: id, DeviceToken: token, EventType: e.EventType, OccurredTime: at, State: "connected"},
	} {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
	}
	return nil
}
