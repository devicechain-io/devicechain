// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// minuteMaterialization names the one-minute aggregate's materialization hypertable. A check of
// what the aggregate STORES reads this, not the view: with real-time aggregation the view
// recomputes from raw rows above its watermark, so it answers about the raw rows as well.
func minuteMaterialization(t *testing.T, sys *gorm.DB) string {
	t.Helper()
	var name string
	require.NoError(t, sys.Raw(`SELECT format('%I.%I', materialization_hypertable_schema, materialization_hypertable_name)
 FROM timescaledb_information.continuous_aggregates
 WHERE view_schema = 'event-management' AND view_name = 'measurement_rollups'`).Scan(&name).Error)
	require.NotEmpty(t, name, "the minute aggregate does not exist")
	return name
}

// A STRING reading is stored by the minute aggregate as a group with a zero count and NULL
// partials, one per device x key x minute; and a named bucketed read refuses a text measurement
// with NOT_AGGREGATABLE whether or not the aggregate keeps those groups. The second half is
// what lets a later release build the aggregate without them: the groups are removed from the
// materialization here, which is exactly what an aggregate filtered on value IS NOT NULL would
// store, and the refusal must not move.
func TestIntegrationTextRefusalDoesNotDependOnZeroCountRollupGroups(t *testing.T) {
	inst := freshInstance(t, "ittextgroups")
	mgr := newPostgresManager(t, inst)
	sys := systemDB(mgr)

	now := time.Now().UTC()
	from := now.Truncate(time.Minute).Add(-10 * time.Minute)
	to := from.Add(5 * time.Minute)
	require.NoError(t, sys.Exec(`INSERT INTO "event-management".measurement_events
  (tenant_id, event_id, payload_id, device_token, event_type, occurred_time, name, value, unit, data_type, text_value)
 SELECT 'acme', sha256(convert_to(n || ts::text, 'UTF8')), sha256(convert_to('p' || n || ts::text, 'UTF8')),
        'meter-1', 2, ts, n,
        CASE WHEN n = 'kw' THEN 41.5 END,
        CASE WHEN n = 'kw' THEN 'kW' END,
        CASE WHEN n = 'kw' THEN 'DOUBLE' ELSE 'STRING' END,
        CASE WHEN n = 'mode' THEN 'AUTO' END
 FROM generate_series(?::timestamptz + interval '20 seconds', ?::timestamptz, interval '1 minute') ts,
      unnest(ARRAY['kw', 'mode']) AS n`, from, to).Error)
	refreshRollupsNow(t, sys, RollupAggregate)

	// What the aggregate stores today: one zero-count, all-NULL group per text minute.
	mat := minuteMaterialization(t, sys)
	var textGroups, numericGroups int64
	require.NoError(t, sys.Table(mat).Where("name = 'mode' AND count_value = 0 AND sum_value IS NULL").
		Count(&textGroups).Error)
	require.NoError(t, sys.Table(mat).Where("name = 'kw' AND count_value > 0").Count(&numericGroups).Error)
	assert.EqualValues(t, 5, textGroups, "one stored group per minute of text readings")
	assert.EqualValues(t, 5, numericGroups)

	api := NewApi(mgr)
	ctx := core.WithTenant(context.Background(), "acme")
	dev, mode, kw, absent := "meter-1", "mode", "kw", "absent"
	start, end := now.Add(-time.Hour), now.Add(time.Minute)
	read := func(name *string) ([]MeasurementBucket, error) {
		return api.BucketedMeasurements(ctx, MeasurementAggregationCriteria{
			DeviceToken: &dev, Name: name, IntervalSeconds: 60, StartTime: &start, EndTime: &end})
	}
	refused := func(label string) {
		t.Helper()
		_, err := read(&mode)
		var na *NotAggregatableError
		require.Truef(t, errors.As(err, &na), "%s: a named text measurement must be refused, got %v", label, err)
		assert.Equal(t, "mode", na.Name)
	}
	refused("with the zero-count groups stored")

	// Store what a filtered aggregate would: no group for a minute with no numeric value.
	require.NoError(t, sys.Exec(`DELETE FROM `+mat+` WHERE count_value = 0`).Error)
	var viewed int64
	require.NoError(t, sys.Table(`"event-management".measurement_rollups`).Where("name = 'mode'").
		Count(&viewed).Error)
	require.Zero(t, viewed, "the text minutes are below the watermark, so the view must now return none of them; "+
		"otherwise the read below would still see zero-count groups and prove nothing")
	refused("without them")

	// Bystanders: an empty named read of a name with no readings is no data, not a refusal, and
	// the numeric measurement beside the text one aggregates as before.
	none, err := read(&absent)
	require.NoError(t, err)
	assert.Empty(t, none)
	got, err := read(&kw)
	require.NoError(t, err)
	assert.Len(t, got, 5)
	all, err := read(nil)
	require.NoError(t, err)
	require.Len(t, all, 5, "every-name read: only the numeric measurement")
	for _, b := range all {
		assert.Equal(t, "kw", b.Name)
	}
}
