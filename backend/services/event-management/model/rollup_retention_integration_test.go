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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func rollupRetentionJobs(t *testing.T, sys *gorm.DB) []struct {
	JobID     int
	DropAfter string
} {
	t.Helper()
	var jobs []struct {
		JobID     int
		DropAfter string
	}
	require.NoError(t, sys.Raw(`SELECT job_id, config->>'drop_after' AS drop_after
 FROM timescaledb_information.jobs WHERE proc_name = 'policy_retention'
 AND hypertable_schema = 'event-management' AND hypertable_name = 'measurement_rollups'`).Scan(&jobs).Error)
	return jobs
}

func rollupMaterializationTable(t *testing.T, sys *gorm.DB) string {
	t.Helper()
	return rollupMaterializationTableOf(t, sys, "measurement_rollups")
}

// rollupMaterializationTableOf is the materialization hypertable behind one rollup level's view.
func rollupMaterializationTableOf(t *testing.T, sys *gorm.DB, view string) string {
	t.Helper()
	var relation struct {
		Schema string
		Name   string
	}
	require.NoError(t, sys.Raw(`SELECT materialization_hypertable_schema AS schema,
 materialization_hypertable_name AS name FROM timescaledb_information.continuous_aggregates
 WHERE view_schema = 'event-management' AND view_name = ?`, view).Scan(&relation).Error)
	require.NotEmpty(t, relation.Schema)
	require.NotEmpty(t, relation.Name)
	return pgx.Identifier{relation.Schema, relation.Name}.Sanitize()
}

func seedRollupRetentionReading(t *testing.T, sys *gorm.DB, id string, occurred time.Time) {
	t.Helper()
	require.NoError(t, sys.Exec(`INSERT INTO "event-management".measurement_events
 (tenant_id, event_id, payload_id, device_token, event_type, occurred_time, name, value, unit, data_type)
 VALUES ('acme', sha256(CAST(? AS text)::bytea), sha256(CAST(? AS text)::bytea),
 'meter-1', 2, ?, 'kw', 41.5, 'kW', 'DOUBLE')`, id, id+"payload", occurred).Error)
}

func refreshRetentionRollup(t *testing.T, sys *gorm.DB) {
	t.Helper()
	for attempt := 0; attempt < 5; attempt++ {
		err := sys.Exec(`CALL refresh_continuous_aggregate('event-management.measurement_rollups', NULL, NULL)`).Error
		if err == nil {
			return
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" || attempt == 4 {
			require.NoError(t, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// rollupChunkInterval reads the interval for new minute materialization chunks.
func rollupChunkInterval(t *testing.T, sys *gorm.DB) time.Duration {
	t.Helper()
	var seconds float64
	require.NoError(t, sys.Raw(`SELECT EXTRACT(EPOCH FROM d.time_interval)
 FROM timescaledb_information.dimensions d
 JOIN timescaledb_information.continuous_aggregates c
 ON d.hypertable_schema = c.materialization_hypertable_schema
 AND d.hypertable_name = c.materialization_hypertable_name
 WHERE c.view_schema = 'event-management' AND c.view_name = ?`, RollupAggregate).Scan(&seconds).Error)
	require.Positive(t, seconds, "the minute rollup has no materialization chunk interval")
	return time.Duration(seconds) * time.Second
}

// rollupChunkEndOf is the end of the materialization chunk holding a bucket.
func rollupChunkEndOf(t *testing.T, sys *gorm.DB, bucket time.Time) time.Time {
	t.Helper()
	var ends []time.Time
	require.NoError(t, sys.Raw(`SELECT c.range_end FROM timescaledb_information.chunks c
 JOIN timescaledb_information.continuous_aggregates a
 ON c.hypertable_schema = a.materialization_hypertable_schema
 AND c.hypertable_name = a.materialization_hypertable_name
 WHERE a.view_schema = 'event-management' AND a.view_name = ?
 AND c.range_start <= ? AND c.range_end > ?`, RollupAggregate, bucket, bucket).Scan(&ends).Error)
	require.Lenf(t, ends, 1, "one materialization chunk must hold the bucket at %s", bucket)
	return ends[0]
}

func TestIntegrationMinuteRollupChunkInterval(t *testing.T) {
	const id = "20270218000000"
	inst := freshInstance(t, "itminutechunk")
	before := systemDB(newPostgresManagerWith(t, inst, migrationsBefore(t, id)))
	bucket := time.Now().UTC().Truncate(time.Minute).Add(-24 * time.Hour)
	seedRollupRetentionReading(t, before, "existing", bucket)
	refreshRetentionRollup(t, before)
	end := rollupChunkEndOf(t, before, bucket)

	sys := systemDB(newPostgresManagerWith(t, inst, migrationsThrough(t, id)))
	require.Equal(t, 7*24*time.Hour, rollupChunkInterval(t, sys))
	// Replay the migration body as if startup failed before recording its ID.
	require.NoError(t, Migrations[migrationIndex(t, id)].Migrate(sys))
	require.Equal(t, 7*24*time.Hour, rollupChunkInterval(t, sys))
	require.Equal(t, end, rollupChunkEndOf(t, sys, bucket))
}

// Retention drops only whole chunks. Seed a full chunk interval past the window
// so the old bucket's chunk is eligible regardless of calendar alignment.
func TestIntegrationRetentionReachesTheRollup(t *testing.T) {
	mgr := newPostgresManager(t, freshInstance(t, "itrollupretention"))
	sys := systemDB(mgr)
	table := rollupMaterializationTable(t, sys)
	chunk := rollupChunkInterval(t, sys)
	policy := DataLifecyclePolicy{
		ChunkIntervalHours: 24, CompressAfterDays: 0, RetentionDays: 30, FailedEventRetentionDays: 7,
	}
	window := time.Duration(policy.RollupRetentionDays()) * 24 * time.Hour
	// Seed and materialize BEFORE any retention policy exists, so the background scheduler
	// cannot drop the raw seed (or its aggregate) before the precondition below is checked.
	now := time.Now().UTC().Truncate(time.Minute)
	horizon := now.Add(-window)
	// Its chunk starts at or before it and is one interval wide, so it ends a day before the horizon.
	oldAt := horizon.Add(-chunk - 24*time.Hour)
	seedRollupRetentionReading(t, sys, "old", oldAt)
	seedRollupRetentionReading(t, sys, "recent", now.Add(-time.Hour))
	refreshRetentionRollup(t, sys)
	// Inspect storage directly: the real-time view can union raw rows above its watermark.
	var oldBefore int64
	require.NoError(t, sys.Table(table).Where("bucket = ?", oldAt).Count(&oldBefore).Error)
	require.EqualValues(t, 1, oldBefore, "refresh must materialize old data before retention runs")
	require.Truef(t, rollupChunkEndOf(t, sys, oldAt).Before(horizon),
		"the old bucket's chunk must end before the %s horizon (chunk interval %s)", horizon, chunk)
	require.NoError(t, ApplyDataLifecyclePolicies(context.Background(), mgr, policy))
	jobs := rollupRetentionJobs(t, sys)
	require.Len(t, jobs, 1)
	assert.Equal(t, "31 days", jobs[0].DropAfter)
	require.NoError(t, sys.Exec(`CALL run_job(?)`, jobs[0].JobID).Error)
	var old, recent int64
	require.NoError(t, sys.Table(table).Where("bucket < ?", horizon.Add(-chunk)).Count(&old).Error)
	assert.Zero(t, old, "a bucket older than the window plus one materialization chunk outlived retention")
	require.NoError(t, sys.Table(table).Where("bucket = ?", now.Add(-time.Hour)).Count(&recent).Error)
	assert.EqualValues(t, 1, recent)
}

func TestIntegrationRetentionOffLeavesTheRollup(t *testing.T) {
	mgr := newPostgresManager(t, freshInstance(t, "itrollupretentionoff"))
	sys := systemDB(mgr)
	p := DataLifecyclePolicy{ChunkIntervalHours: 24, RetentionDays: 30, FailedEventRetentionDays: 7}
	require.NoError(t, ApplyDataLifecyclePolicies(context.Background(), mgr, p))
	require.Len(t, rollupRetentionJobs(t, sys), 1)
	p.RetentionDays = 0
	require.NoError(t, ApplyDataLifecyclePolicies(context.Background(), mgr, p))
	require.Empty(t, rollupRetentionJobs(t, sys))
	occurred := time.Now().UTC().Truncate(time.Minute).Add(-80 * 24 * time.Hour)
	seedRollupRetentionReading(t, sys, "old", occurred)
	refreshRetentionRollup(t, sys)
	var count int64
	require.NoError(t, sys.Table(rollupMaterializationTable(t, sys)).Where("bucket = ?", occurred).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestIntegrationRollupReadFloorHidesExpiredBuckets(t *testing.T) {
	mgr := newPostgresManager(t, freshInstance(t, "itrollupreadfloor"))
	sys := systemDB(mgr)
	require.Empty(t, rollupRetentionJobs(t, sys))
	now := time.Now().UTC().Truncate(time.Minute)
	seedRollupRetentionReading(t, sys, "expired", now.Add(-40*24*time.Hour))
	refreshRetentionRollup(t, sys)
	var count int64
	require.NoError(t, sys.Table(rollupMaterializationTable(t, sys)).Where("bucket = ?", now.Add(-40*24*time.Hour)).Count(&count).Error)
	require.EqualValues(t, 1, count)
	api := NewApi(mgr)
	api.now = func() time.Time { return now }
	dev, name := "meter-1", "kw"
	start := now.Add(-45 * 24 * time.Hour)
	criteria := MeasurementAggregationCriteria{DeviceToken: &dev, Name: &name,
		IntervalSeconds: 3600, StartTime: &start, EndTime: &now}
	ctx := core.WithTenant(context.Background(), "acme")
	// No anchor filter and a multiple-of-60 interval select the rollup path; an hourly
	// interval keeps 45 days under the bucket ceiling.
	api.RollupRetentionDays = 31
	buckets, err := api.BucketedMeasurements(ctx, criteria)
	require.NoError(t, err)
	assert.Empty(t, buckets)
	api.RollupRetentionDays = 0
	buckets, err = api.BucketedMeasurements(ctx, criteria)
	require.NoError(t, err)
	require.Len(t, buckets, 1)
}

func seedRollupRetentionText(t *testing.T, sys *gorm.DB, id string, occurred time.Time) {
	t.Helper()
	require.NoError(t, sys.Exec(`INSERT INTO "event-management".measurement_events
 (tenant_id, event_id, payload_id, device_token, event_type, occurred_time, name, value, unit, data_type, text_value)
 VALUES ('acme', sha256(CAST(? AS text)::bytea), sha256(CAST(? AS text)::bytea),
 'meter-1', 2, ?, 'mode', NULL, NULL, 'STRING', 'AUTO')`, id, id+"payload", occurred).Error)
}

// A text reading older than the rollup read floor is still a raw row until retention drops its
// chunk. The rollup read is empty because of the floor, and the text check that follows an empty
// named read must honor the same floor: finding the expired row would turn "no data" into
// NOT_AGGREGATABLE, which is not what the read answered before the text check existed.
func TestIntegrationRollupReadFloorHidesExpiredTextReadings(t *testing.T) {
	mgr := newPostgresManager(t, freshInstance(t, "itrollupreadfloortext"))
	sys := systemDB(mgr)
	require.Empty(t, rollupRetentionJobs(t, sys))
	now := time.Now().UTC().Truncate(time.Minute)
	seedRollupRetentionText(t, sys, "expired-text", now.Add(-40*24*time.Hour))
	seedRollupRetentionText(t, sys, "recent-text", now.Add(-time.Hour))
	refreshRetentionRollup(t, sys)
	api := NewApi(mgr)
	api.now = func() time.Time { return now }
	api.RollupRetentionDays = 31
	dev, name := "meter-1", "mode"
	ctx := core.WithTenant(context.Background(), "acme")
	read := func(start, end time.Time) ([]MeasurementBucket, error) {
		return api.BucketedMeasurements(ctx, MeasurementAggregationCriteria{DeviceToken: &dev, Name: &name,
			IntervalSeconds: 3600, StartTime: &start, EndTime: &end})
	}
	// Only the expired text reading is in range: empty, not a refusal.
	buckets, err := read(now.Add(-45*24*time.Hour), now.Add(-35*24*time.Hour))
	require.NoError(t, err)
	assert.Empty(t, buckets)
	controls := func(stage string) {
		t.Helper()
		var na *NotAggregatableError
		// Control: a text reading inside the floor is still refused.
		_, err := read(now.Add(-2*time.Hour), now)
		require.ErrorAsf(t, err, &na, "%s: the in-floor text reading", stage)
		// Control: a range spanning both is refused too, since the in-floor reading is text.
		_, err = read(now.Add(-45*24*time.Hour), now)
		require.ErrorAsf(t, err, &na, "%s: the range spanning both readings", stage)
	}
	controls("with the zero-count text groups in the rollup")
	// With those groups in the rollup, numericBucketsOnly refuses before the text check runs, so
	// a text check whose floor also hid the in-floor reading would pass the controls above
	// unseen. Empty the rollup and repeat them: the text check alone must refuse now.
	dropRollupTextGroups(t, sys, "mode")
	controls("with the rollup empty for the name")
}

// dropRollupTextGroups deletes a name's materialized groups from both rollup levels and requires
// both views to come back empty for it, as they would from an aggregate that kept no zero-count
// text groups. A named read of that name is then empty from the rollup, so the text check on the
// raw rows is what decides between "no data" and NOT_AGGREGATABLE.
func dropRollupTextGroups(t *testing.T, sys *gorm.DB, name string) {
	t.Helper()
	for _, view := range []string{"measurement_rollups", RollupAggregate1h} {
		require.NoError(t, sys.Exec(`DELETE FROM `+rollupMaterializationTableOf(t, sys, view)+` WHERE name = ?`, name).Error)
		var left int64
		require.NoError(t, sys.Table(pgx.Identifier{"event-management", view}.Sanitize()).
			Where("name = ?", name).Count(&left).Error)
		require.Zerof(t, left, "%s still serves %q after its materialized groups were deleted", view, name)
	}
}

// The text check rounds a mid-minute floor UP to the next minute: a rollup bucket is kept when
// bucket >= floor, so with the floor at :30 the minute bucket holding a :45 reading is expired
// and the next minute's is not. The other floor tests truncate now to the minute, so the floor
// they run under is already on a minute and the rounding is never exercised. The rollup is
// emptied so the text check, not numericBucketsOnly, answers both reads.
func TestIntegrationRollupTextCheckRoundsAMidMinuteFloorUp(t *testing.T) {
	mgr := newPostgresManager(t, freshInstance(t, "itrollupfloorround"))
	sys := systemDB(mgr)
	require.Empty(t, rollupRetentionJobs(t, sys))
	minute := time.Now().UTC().Truncate(time.Minute).Add(-31*24*time.Hour - 2*time.Hour)
	seedRollupRetentionText(t, sys, "mid-minute", minute.Add(45*time.Second))
	seedRollupRetentionText(t, sys, "next-minute", minute.Add(time.Minute))
	refreshRetentionRollup(t, sys)
	dropRollupTextGroups(t, sys, "mode")
	api := NewApi(mgr)
	api.RollupRetentionDays = 31
	// The floor is now - 31 days: half a minute past the minute the first reading is in.
	api.now = func() time.Time { return minute.Add(31*24*time.Hour + 30*time.Second) }
	floor, ok := api.rollupRetentionFloor()
	require.True(t, ok)
	require.Equal(t, minute.Add(30*time.Second), floor)
	dev, name := "meter-1", "mode"
	ctx := core.WithTenant(context.Background(), "acme")
	read := func(end time.Time) ([]MeasurementBucket, error) {
		start := minute.Add(-time.Minute)
		return api.BucketedMeasurements(ctx, MeasurementAggregationCriteria{DeviceToken: &dev, Name: &name,
			IntervalSeconds: 60, StartTime: &start, EndTime: &end})
	}
	// 12:00:45 is past a 12:00:30 floor, but its minute bucket (12:00) is not: empty.
	buckets, err := read(minute.Add(59 * time.Second))
	require.NoError(t, err)
	assert.Empty(t, buckets)
	// 12:01:00 is in the first minute at or past the floor: refused.
	_, err = read(minute.Add(2 * time.Minute))
	var na *NotAggregatableError
	require.ErrorAs(t, err, &na)
}
