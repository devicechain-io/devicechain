// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/devicechain-io/dc-microservice/usagereport"
)

func count(n int64) *int64 { return &n }

// openDB holds one enrolled cluster with one instance.
func openDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&Source{}, &reportRow{}, &dayRow{}, &correctionRow{}))
	for _, statement := range []string{
		`CREATE TABLE provider_clusters (id text, project_id text, enrollment_verified bool, registered_enrollment_uid text, current_enrollment_uid text, connected bool)`,
		`CREATE TABLE provider_instances (project_id text, cluster_id text, enrollment_uid text, instance_name text, instance_uid text, deleting bool)`,
		`INSERT INTO provider_clusters VALUES ('east', 'p', true, 'e1', 'e1', true)`,
		`INSERT INTO provider_instances VALUES ('p', 'east', 'e1', 'acme', 'u1', false)`,
	} {
		require.NoError(t, db.Exec(statement).Error)
	}
	return db
}

func TestApplyIsIdempotentAndRecordsCorrections(t *testing.T) {
	db := openDB(t)
	checkApply(t, db, NewStore(db))
}

// checkApply runs on SQLite here and on PostgreSQL, with the migrated schema, under fleetpg.
func checkApply(t *testing.T, db *gorm.DB, s *Store) {
	t.Helper()
	ctx := t.Context()
	sources, err := s.Sources(ctx, "p", "east")
	require.NoError(t, err)
	require.Len(t, sources, 1)
	source := sources[0]
	require.NoError(t, s.Register(ctx, source))
	require.NoError(t, s.Register(ctx, source))
	at := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	apply := func(at time.Time, tenants ...usagereport.Tenant) {
		t.Helper()
		require.NoError(t, s.Apply(ctx, source, usagereport.Report{Instance: "acme", Day: "2026-12-01", PublishedAt: at, Tenants: tenants}))
	}
	held := func(tenant string) (row dayRow) {
		t.Helper()
		require.NoError(t, db.Where("tenant = ?", tenant).Take(&row).Error)
		return row
	}
	corrections := func() (n int64) {
		t.Helper()
		require.NoError(t, db.Model(&correctionRow{}).Count(&n).Error)
		return n
	}
	apply(at, usagereport.Tenant{Token: "a", EventsIngested: count(10), RegisteredDevices: count(3)}, usagereport.Tenant{Token: "b"})
	apply(at, usagereport.Tenant{Token: "a", EventsIngested: count(99)})
	require.EqualValues(t, 10, *held("a").EventsIngested, "one publication is applied once")
	require.Nil(t, held("b").EventsIngested)

	apply(at.Add(time.Hour), usagereport.Tenant{Token: "a", EventsIngested: count(12)}, usagereport.Tenant{Token: "b", EventsIngested: count(0)})
	require.EqualValues(t, 12, *held("a").EventsIngested)
	require.EqualValues(t, 3, *held("a").RegisteredDevices, "a missing figure never replaces a sealed one")
	require.EqualValues(t, 0, *held("b").EventsIngested)
	require.EqualValues(t, 1, corrections(), "a first value is not a correction")
	apply(at, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	require.EqualValues(t, 12, *held("a").EventsIngested, "an older publication changes nothing")

	for name, report := range map[string]usagereport.Report{
		"published far ahead": {Day: "2026-12-01", PublishedAt: time.Now().Add(2 * usagereport.MaxClockSkew)},
		"a day still open":    {Day: time.Now().UTC().Format(time.DateOnly), PublishedAt: time.Now()},
	} {
		report.Tenants = []usagereport.Tenant{{Token: "a", EventsIngested: count(1)}}
		require.ErrorIs(t, s.Apply(ctx, source, report), errRefused, name)
	}
	apply(at.Add(2*time.Hour), usagereport.Tenant{Token: "a", EventsIngested: count(12)})

	require.NoError(t, s.Checked(ctx, source, ProblemNone))
	require.NoError(t, s.Checked(ctx, source, ProblemUnreachable))
	var kept Source
	require.NoError(t, db.Take(&kept).Error)
	require.Equal(t, ProblemUnreachable, kept.Problem)
	require.NotNil(t, kept.CollectedAt, "a failed check keeps the time of the last complete one")
	require.False(t, kept.CheckedAt.IsZero())

	for _, off := range []string{"UPDATE provider_clusters SET current_enrollment_uid = 'e2'", "UPDATE provider_clusters SET current_enrollment_uid = 'e1', enrollment_verified = false"} {
		require.NoError(t, db.Exec(off).Error)
		sources, err = s.Sources(ctx, "p", "east")
		require.NoError(t, err)
		require.Empty(t, sources, "only the verified, registered enrollment is read")
		require.ErrorIs(t, s.Register(ctx, source), errEnrollmentChanged)
		require.ErrorIs(t, s.Checked(ctx, source, ProblemNone), errEnrollmentChanged)
		require.ErrorIs(t, s.Apply(ctx, source, usagereport.Report{Instance: "acme", Day: "2026-12-01", PublishedAt: at.Add(9 * time.Hour),
			Tenants: []usagereport.Tenant{{Token: "a", EventsIngested: count(77)}}}), errEnrollmentChanged)
		require.EqualValues(t, 12, *held("a").EventsIngested, "a report read under a replaced enrollment is not stored")
	}
}
