// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Run with the existing DC_IT_PG* TimescaleDB harness and -tags integration.
// mcp-gate's fixed, untagged gates cannot execute these Postgres checks.
func TestIntegrationAnalyticsGenerationConcurrentReconcilers(t *testing.T) {
	mgr := newPostgresManager(t, "dcanalyticsgenerationraceit")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db := mgr.DB(core.WithSystemContext(ctx))
	for _, firstGeneration := range []int{2, 1} {
		t.Run(fmt.Sprintf("generation_%d_first", firstGeneration), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			require.NoError(t, db.Exec(`UPDATE "event-management".analytics_surface_generation SET generation = 0 WHERE id = 1`).Error)
			require.NoError(t, db.Exec(`DROP VIEW IF EXISTS analytics.generation_probe`).Error)
			entered, release := make(chan struct{}), make(chan struct{})
			writeSurface := func(tx *gorm.DB, generation int) error {
				// Both versions can replace this view. The view and function must
				// both finish at generation 2 even when the older version runs last.
				if err := tx.Exec(fmt.Sprintf(`CREATE OR REPLACE VIEW analytics.generation_probe AS SELECT %d AS generation`, generation)).Error; err != nil {
					return err
				}
				return tx.Exec(fmt.Sprintf(`CREATE OR REPLACE FUNCTION analytics.generation_probe() RETURNS integer LANGUAGE sql AS 'SELECT %d'`, generation)).Error
			}
			first, second := make(chan error, 1), make(chan error, 1)
			firstDone, secondDone := make(chan struct{}), make(chan struct{})
			defer func() {
				cancel()
				select {
				case <-release:
				default:
					close(release)
				}
				<-firstDone
				<-secondDone
			}()
			go func() {
				defer close(firstDone)
				first <- withAnalyticsGeneration(ctx, mgr, firstGeneration, newTestAnalyticsMetrics(), func(tx *gorm.DB) error {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return ctx.Err()
					}
					return writeSurface(tx, firstGeneration)
				})
			}()
			metrics := newTestAnalyticsMetrics()
			go func() {
				defer close(secondDone)
				// The first callback must enter before the second even tries.
				select {
				case <-entered:
				case <-ctx.Done():
					second <- ctx.Err()
					return
				}
				second <- withAnalyticsGeneration(ctx, mgr, 3-firstGeneration, metrics, func(tx *gorm.DB) error {
					return writeSurface(tx, 3-firstGeneration)
				})
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// Observe real contention, rather than assuming that starting a
			// goroutine means it reached the lock before the first was released.
			// The waiter polls pg_try_advisory_lock rather than queueing in pg_locks, so the
			// evidence is a session other than the holder's whose last statement was that poll.
			key := uint64(rdb.AdvisoryLockKey(analyticsLockName))
			require.Eventually(t, func() bool {
				var waiting int64
				err := db.Raw(`SELECT count(*) FROM pg_stat_activity a
					WHERE a.datname = current_database() AND a.query = 'SELECT pg_try_advisory_lock($1)'
					AND a.pid NOT IN (SELECT pid FROM pg_locks WHERE locktype = 'advisory'
						AND classid = ? AND objid = ? AND objsubid = 1 AND granted)`,
					int64(key>>32), int64(key&0xffffffff)).Scan(&waiting).Error
				return err == nil && waiting > 0
			}, 5*time.Second, 10*time.Millisecond, "the competing reconciler must wait on the production lock")
			close(release)
			require.NoError(t, <-first)
			require.NoError(t, <-second)
			var stored, view, function int
			require.NoError(t, db.Raw(`SELECT generation FROM "event-management".analytics_surface_generation WHERE id = 1`).Scan(&stored).Error)
			require.NoError(t, db.Raw(`SELECT generation FROM analytics.generation_probe`).Scan(&view).Error)
			require.NoError(t, db.Raw(`SELECT analytics.generation_probe()`).Scan(&function).Error)
			require.Equal(t, 2, stored)
			require.Equal(t, 2, view)
			require.Equal(t, 2, function)
			wantSkips := float64(0)
			if firstGeneration == 2 {
				wantSkips = 1
			}
			require.Equal(t, wantSkips, testutil.ToFloat64(metrics.NewerSurfaceSkips))
		})
	}
}

func TestIntegrationAnalyticsNewerGenerationPreservesActualSurface(t *testing.T) {
	mgr := newPostgresManager(t, "dcanalyticsgenerationfutureit")
	ctx := context.Background()
	db := mgr.DB(core.WithSystemContext(ctx))
	t.Cleanup(func() {
		// Restore the original projection so the fixed-name harness can rerun.
		require.NoError(t, db.Exec(`DROP VIEW IF EXISTS analytics.events`).Error)
		require.NoError(t, execAnalyticsSurface(db))
		require.NoError(t, db.Exec(`UPDATE "event-management".analytics_surface_generation SET generation = 0 WHERE id = 1`).Error)
	})
	require.NoError(t, db.Exec(`UPDATE "event-management".analytics_surface_generation SET generation = 0 WHERE id = 1`).Error)
	require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))
	// Simulate a later release widening events, without introducing text_value.
	view := analyticsViews[0]
	view.columns = append(append([]string{}, view.columns...), "future_column")
	stmt := view.createViewStmt()
	// The future column need not exist in the event store for this fixture.
	stmt = strings.Replace(stmt, `"future_column"`, `'future'::text AS "future_column"`, 1)
	require.NoError(t, db.Exec(stmt).Error)
	require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION analytics.reader_tenant() RETURNS text LANGUAGE sql STABLE AS 'SELECT ''future''::text'`).Error)
	require.NoError(t, storeAnalyticsGeneration(db, AnalyticsSurfaceGeneration+1))
	var beforeView, beforeFunction string
	require.NoError(t, db.Raw(`SELECT pg_get_viewdef('analytics.events'::regclass)`).Scan(&beforeView).Error)
	require.NoError(t, db.Raw(`SELECT pg_get_functiondef('analytics.reader_tenant()'::regprocedure)`).Scan(&beforeFunction).Error)
	metrics := newTestAnalyticsMetrics()
	require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, metrics))
	var afterView, afterFunction string
	require.NoError(t, db.Raw(`SELECT pg_get_viewdef('analytics.events'::regclass)`).Scan(&afterView).Error)
	require.NoError(t, db.Raw(`SELECT pg_get_functiondef('analytics.reader_tenant()'::regprocedure)`).Scan(&afterFunction).Error)
	require.Equal(t, beforeView, afterView)
	require.Equal(t, beforeFunction, afterFunction)
	require.Equal(t, float64(1), testutil.ToFloat64(metrics.NewerSurfaceSkips))
}

func TestIntegrationAnalyticsEqualLowerGenerationRepairsAndStores(t *testing.T) {
	mgr := newPostgresManager(t, "dcanalyticsgenerationrepairit")
	ctx := context.Background()
	db := mgr.DB(core.WithSystemContext(ctx))
	for _, stored := range []int{0, AnalyticsSurfaceGeneration} {
		require.NoError(t, db.Exec(`UPDATE "event-management".analytics_surface_generation SET generation = ? WHERE id = 1`, stored).Error)
		require.NoError(t, db.Exec(`ALTER VIEW analytics.events RESET (security_barrier)`).Error)
		require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION analytics.reader_tenant() RETURNS text LANGUAGE sql STABLE AS 'SELECT ''drift''::text'`).Error)
		metrics := newTestAnalyticsMetrics()
		require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, metrics))
		intact, reason, err := analyticsSurfaceIntact(db)
		require.NoError(t, err)
		require.True(t, intact, reason)
		var generation int
		require.NoError(t, db.Raw(`SELECT generation FROM "event-management".analytics_surface_generation WHERE id = 1`).Scan(&generation).Error)
		require.Equal(t, AnalyticsSurfaceGeneration, generation)
		require.Zero(t, testutil.ToFloat64(metrics.NewerSurfaceSkips))
	}
}

// A reconcile that fails AFTER applying a repair refuses the boot without
// advertising its generation, and without undoing the repair: an unfiltered view
// that was rebuilt, or a stray grant that was revoked, must stay fixed while the
// pods crash-loop on the later failure. A transaction around the reconcile rolled
// the probe below back with the injected failure.
func TestIntegrationAnalyticsGenerationFailureKeepsAppliedRepairs(t *testing.T) {
	mgr := newPostgresManager(t, "dcanalyticsgenerationfailureit")
	ctx := context.Background()
	db := mgr.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec(`UPDATE "event-management".analytics_surface_generation SET generation = 0 WHERE id = 1`).Error)
	require.NoError(t, db.Exec(`DROP VIEW IF EXISTS analytics.generation_failure_probe`).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Exec(`DROP VIEW IF EXISTS analytics.generation_failure_probe`).Error)
	})
	failure := fmt.Errorf("injected later failure")
	err := withAnalyticsGeneration(ctx, mgr, AnalyticsSurfaceGeneration, newTestAnalyticsMetrics(), func(db *gorm.DB) error {
		if err := db.Exec(`CREATE VIEW analytics.generation_failure_probe AS SELECT 1 AS repaired`).Error; err != nil {
			return err
		}
		return failure
	})
	require.ErrorIs(t, err, failure)
	var repaired int
	require.NoError(t, db.Raw(`SELECT repaired FROM analytics.generation_failure_probe`).Scan(&repaired).Error,
		"the repair applied before the failure must survive it")
	require.Equal(t, 1, repaired)
	var stored int
	require.NoError(t, db.Raw(`SELECT generation FROM "event-management".analytics_surface_generation WHERE id = 1`).Scan(&stored).Error)
	require.Zero(t, stored, "a failed reconciliation must not advertise its generation")
}

// Generation 2 widens measurement_events with text_value. A STRING reading is
// visible through the new view, and a generation-1 pod (the v1.10 surface, whose
// view had no text_value) that boots afterwards leaves the wider view alone.
func TestIntegrationAnalyticsTextValueGeneration(t *testing.T) {
	mgr := newPostgresManager(t, "dcanalyticstextvalueit")
	ctx := context.Background()
	db := mgr.DB(core.WithSystemContext(ctx))
	require.Equal(t, 2, AnalyticsSurfaceGeneration, "text_value is generation 2; a later change must keep it")
	require.NoError(t, db.Exec(`UPDATE "event-management".analytics_surface_generation SET generation = 1 WHERE id = 1`).Error)
	require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))

	var stored int
	require.NoError(t, db.Raw(`SELECT generation FROM "event-management".analytics_surface_generation WHERE id = 1`).Scan(&stored).Error)
	require.Equal(t, AnalyticsSurfaceGeneration, stored)

	// A real STRING reading, with the tenant the view's predicate selects.
	require.NoError(t, db.Exec(`DELETE FROM "event-management".measurement_events WHERE tenant_id = 'textvaluetenant'`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "event-management".measurement_events
		(tenant_id, event_id, payload_id, device_token, event_type, occurred_time, name, text_value, data_type)
		VALUES ('textvaluetenant', ?, ?, 'd', 1, now(), 'mode', 'heating', 'STRING')`,
		[]byte("text-event"), []byte("text-payload")).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Exec(`DELETE FROM "event-management".measurement_events WHERE tenant_id = 'textvaluetenant'`).Error)
	})
	var cols string
	require.NoError(t, db.Raw(`SELECT string_agg(attname, ',' ORDER BY attnum) FROM pg_attribute
		WHERE attrelid = 'analytics.measurement_events'::regclass AND attnum > 0 AND NOT attisdropped`).Scan(&cols).Error)
	require.True(t, strings.HasSuffix(cols, ",data_type,text_value"), cols)

	// The owner reads through the view with the predicate pinned to the tenant.
	var seen string
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`CREATE OR REPLACE FUNCTION analytics.reader_tenant() RETURNS text LANGUAGE sql STABLE AS 'SELECT ''textvaluetenant''::text'`).Error; err != nil {
			return err
		}
		return tx.Raw(`SELECT text_value FROM analytics.measurement_events WHERE name = 'mode'`).Scan(&seen).Error
	}))
	require.Equal(t, "heating", seen)
	// Restore the real function.
	require.NoError(t, ReconcileAnalyticsSurface(ctx, mgr, newTestAnalyticsMetrics()))

	// A generation-1 pod: its reconcile would rebuild the view without text_value.
	var before string
	require.NoError(t, db.Raw(`SELECT pg_get_viewdef('analytics.measurement_events'::regclass)`).Scan(&before).Error)
	metrics := newTestAnalyticsMetrics()
	ran := false
	require.NoError(t, withAnalyticsGeneration(ctx, mgr, 1, metrics, func(db *gorm.DB) error {
		ran = true
		return db.Exec(`DROP VIEW analytics.measurement_events`).Error
	}))
	require.False(t, ran, "a generation-1 pod must not reconcile a generation-2 surface")
	var after string
	require.NoError(t, db.Raw(`SELECT pg_get_viewdef('analytics.measurement_events'::regclass)`).Scan(&after).Error)
	require.Equal(t, before, after)
	require.Contains(t, after, "text_value")
	require.Equal(t, float64(1), testutil.ToFloat64(metrics.NewerSurfaceSkips))
	require.NoError(t, db.Raw(`SELECT generation FROM "event-management".analytics_surface_generation WHERE id = 1`).Scan(&stored).Error)
	require.Equal(t, 2, stored)
}
