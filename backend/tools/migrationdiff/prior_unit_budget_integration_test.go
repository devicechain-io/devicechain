// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Use the v1.18 fleet snapshot ceiling of 100,000 devices (Bulk changes from
// snapshots in the upgrade notes). Model 10,000 devices (10%) with a hardware
// replacement before upgrade, plus the extreme where every device was replaced.
// Each replaced device has one enabled retired credential and one replacement row
// for the backfill to update. Every device also has a current credential.
const priorUnitFleetSize = 100_000

// Apply the published eight-second per-attempt rollout pause allowance from
// upgrade-write-stall.md to the realistic case. The shared DDL helper enforces
// its own budget. This test measures the row DML that follows it. Run it on a
// quiet machine for a timing verdict.
const priorUnitWriterBudget = 8 * time.Second

func TestUpgradePriorUnitBudget(t *testing.T) {
	t.Run("realistic", func(t *testing.T) {
		checkPriorUnitBudget(t, 10_000, priorUnitWriterBudget)
	})
	t.Run("all-replaced", func(t *testing.T) {
		checkPriorUnitBudget(t, priorUnitFleetSize, 0)
	})
}

func checkPriorUnitBudget(t *testing.T, replaced int, writerBudget time.Duration) {
	t.Helper()
	const area = "device-management"
	const lastV118 = "20270315120000" // v1.18.0: NewFleetStripedAccountingSchema
	target := schema.NewDeviceCredentialPriorUnitSchema().ID
	chain := schema.Migrations
	released := slices.IndexFunc(chain, func(m *gormigrate.Migration) bool { return m.ID == lastV118 })
	backfill := slices.IndexFunc(chain, func(m *gormigrate.Migration) bool { return m.ID == target })
	require.GreaterOrEqual(t, released, 0)
	require.Greater(t, backfill, released)

	db, apply := newUpgradeDatabase(t, area)
	require.NoError(t, apply(t.Context(), chain[:released+1]))
	// Space replacements evenly through the full fleet. The final device is
	// replaced in both cases, so its retired credential can drive the report test.
	stride := priorUnitFleetSize / replaced
	require.NoError(t, db.Exec(`INSERT INTO devices(id, tenant_id, token)
		SELECT i, 'old', 'dev'||i FROM generate_series(1, ?::int) i`, priorUnitFleetSize).Error)
	require.NoError(t, db.Exec(`INSERT INTO device_credentials(id, tenant_id, device_id, token, credential_type, credential_id, created_at, enabled)
		SELECT id, 'old', i, 'c'||id, 'SECRET', 'id'||id, created_at, true
		FROM generate_series(1, ?::int) i
		CROSS JOIN LATERAL (
			SELECT 2*i AS id, TIMESTAMPTZ '2025-01-01' AS created_at
			UNION ALL
			SELECT 2*i-1, TIMESTAMPTZ '2023-01-01' WHERE i % ?::int = 0
		) credentials
		ORDER BY id`, priorUnitFleetSize, stride).Error)
	require.NoError(t, db.Exec(`INSERT INTO device_replacements(id, tenant_id, device_id, occurred_time, retired_credential_tokens, new_credential_token, new_credential_type)
		SELECT i, 'old', i, '2025-01-01', jsonb_build_array('c'||(2*i-1)), 'c'||(2*i), 'SECRET'
		FROM generate_series(?::int, ?::int, ?::int) i`, stride, priorUnitFleetSize, stride).Error)
	var devices, credentials, replacements int
	require.NoError(t, db.Raw(`SELECT
		(SELECT count(*) FROM devices),
		(SELECT count(*) FROM device_credentials),
		(SELECT count(*) FROM device_replacements)`).Row().Scan(&devices, &credentials, &replacements))
	require.Equal(t, priorUnitFleetSize, devices)
	require.Equal(t, priorUnitFleetSize+replaced, credentials)
	require.Equal(t, replaced, replacements)
	require.NoError(t, apply(t.Context(), chain[:backfill]))
	require.NoError(t, db.Exec("ANALYZE device_credentials; ANALYZE device_replacements").Error)
	t.Logf("%s fixture: %d devices, %d credentials, %d replaced devices (%.0f%%)",
		prevRelease, devices, credentials, replacements, 100*float64(replacements)/float64(devices))

	run := func(ctx context.Context) error { return apply(ctx, chain[:backfill+1]) }
	ledger := rdb.MigrationTableName(area)
	var marked, flagged, recorded int
	readBackfill := func() {
		t.Helper()
		require.NoError(t, db.Raw(`SELECT
			(SELECT count(*) FROM device_credentials WHERE prior_unit),
			(SELECT count(*) FROM device_replacements WHERE prior_unit_enabled),
			(SELECT count(*) FROM `+ledger+` WHERE id = ?)`, target).Row().Scan(&marked, &flagged, &recorded))
	}
	if writerBudget > 0 {
		interruptPriorUnitBackfill(t, db, run)
		readBackfill()
		require.Zero(t, marked, "interrupted transaction published credential marks")
		require.Zero(t, flagged, "interrupted transaction published replacement flags")
		require.Zero(t, recorded, "interrupted migration was recorded as applied")
	}

	measurePriorUnitWaits(t, db, run, replaced, stride, writerBudget)
	readBackfill()
	require.Equal(t, replaced, marked)
	require.Equal(t, replaced-1, flagged, "only device B's flag should be cleared")
	require.Equal(t, 1, recorded, "restarted migration did not record completion")
	if writerBudget > 0 {
		checkPriorUnitReport(t, db)
	}
}

func interruptPriorUnitBackfill(t *testing.T, db *gorm.DB, run func(context.Context) error) {
	t.Helper()
	// Pause after both UPDATEs have written their rows, before they can commit.
	// The DDL is already committed. Remove the pause before measuring live waits.
	require.NoError(t, db.Exec(`
		CREATE FUNCTION pause_flag() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_advisory_xact_lock(725411); RETURN NULL; END; $$;
		CREATE TRIGGER pause_flag AFTER UPDATE ON device_replacements
		FOR EACH STATEMENT EXECUTE FUNCTION pause_flag()`).Error)
	held := db.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	require.NoError(t, held.Exec("SELECT pg_advisory_xact_lock(725411)").Error)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	pid := waitForBackfill(t, held, 30*time.Second)
	var terminated bool
	require.NoError(t, held.Raw("SELECT pg_terminate_backend(?)", pid).Row().Scan(&terminated))
	require.True(t, terminated)
	require.Error(t, <-done)
	require.NoError(t, held.Commit().Error)
	require.NoError(t, db.Exec("DROP TRIGGER pause_flag ON device_replacements; DROP FUNCTION pause_flag()").Error)
}

func measurePriorUnitWaits(t *testing.T, db *gorm.DB, run func(context.Context) error, replaced, stride int, budget time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	pool, err := db.DB()
	require.NoError(t, err)
	type writer struct {
		id   int
		wait time.Duration
		err  error
	}
	targets := []int{2*stride - 1, 2*stride*(replaced/2) - 1, 2*(priorUnitFleetSize-stride) - 1}
	pids := make([]int, len(targets))
	starts := make(map[int]chan struct{}, len(targets))
	done := make(chan writer, len(targets))
	for i, id := range targets {
		start := make(chan struct{})
		starts[id] = start
		conn, err := pool.Conn(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pids[i]))
		go func() {
			defer conn.Close()
			select {
			case <-start:
			case <-ctx.Done():
				return
			}
			began := time.Now()
			_, err := conn.ExecContext(ctx, `UPDATE device_credentials SET updated_at=clock_timestamp()
				WHERE tenant_id='old' AND id=$1`, id)
			w := writer{id: id, wait: time.Since(began), err: err}
			if w.err == nil && id == targets[0] {
				// A's v1.18 edit just returned. On the same connection disable
				// B's last old credential immediately, while its grant can live on.
				_, w.err = conn.ExecContext(ctx, `UPDATE device_credentials
					SET enabled=false, updated_at=clock_timestamp() WHERE tenant_id='old' AND id=$1`, 2*priorUnitFleetSize-1)
			}
			done <- w
		}()
	}

	migrated := make(chan error, 1)
	go func() { migrated <- run(ctx) }()
	// From another session the old tuple is still visible, with xmax set to
	// the updating xid. Start each probe as soon as its row shows that xid,
	// so a probe can cover the remainder of the mark as well as the flag.
	// This adds no pauses to the replay and excludes the catalog lock waits.
	var migrator int
	var began time.Time
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var locked []struct {
			ID        int
			Backend   int
			XactStart time.Time
		}
		require.NoError(c, db.WithContext(ctx).Raw(`SELECT c.id, a.pid AS backend, a.xact_start
			FROM device_credentials c JOIN pg_stat_activity a ON a.backend_xid=c.xmax
			JOIN pg_locks l ON l.pid=a.pid AND l.relation='device_credentials'::regclass
			WHERE c.id IN (?) AND NOT c.prior_unit AND a.datname=current_database()
			AND l.granted AND l.mode='RowExclusiveLock'`, targets).Scan(&locked).Error)
		for _, row := range locked {
			if start, ok := starts[row.ID]; ok {
				require.Positive(c, row.Backend)
				if migrator == 0 {
					migrator, began = row.Backend, row.XactStart
				}
				require.Equal(c, migrator, row.Backend)
				require.True(c, began.Equal(row.XactStart), "probes must see the same backfill transaction")
				close(start)
				delete(starts, row.ID)
			}
		}
		require.Empty(c, starts)
	}, 20*time.Second, 2*time.Millisecond, "did not observe the backfill locking the sampled credentials")
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		var blocked int
		require.NoError(c, db.WithContext(ctx).Raw(`SELECT count(DISTINCT pid) FROM pg_locks
			WHERE NOT granted AND locktype IN ('tuple','transactionid') AND pid IN (?)
			AND ? = ANY(pg_blocking_pids(pid))`, pids, migrator).Row().Scan(&blocked))
		require.Equal(c, len(pids), blocked)
	}, time.Second, 2*time.Millisecond, "PostgreSQL did not witness every edit waiting on a backfill row lock")

	require.NoError(t, <-migrated)
	finished, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	elapsed := finished.Sub(began)
	rows := 2 * replaced
	t.Logf("backfill transaction start through migration completion: %s, %d updated rows (%.0f rows/s, %.0f replaced devices/s)",
		elapsed, rows, float64(rows)/elapsed.Seconds(), float64(replaced)/elapsed.Seconds())
	var longest time.Duration
	for range targets {
		w := <-done
		t.Logf("v1.18 credential %d waited %s including statement overhead", w.id, w.wait)
		assert.NoError(t, w.err)
		longest = max(longest, w.wait)
	}
	if budget > 0 {
		t.Logf("longest sampled writer wait: %s (budget %s)", longest, budget)
		assert.LessOrEqual(t, longest, budget, "writer pause over budget")
	} else {
		t.Logf("longest sampled writer wait: %s (informational)", longest)
	}
}

func checkPriorUnitReport(t *testing.T, db *gorm.DB) {
	t.Helper()
	var afterDisable, swap, released time.Time
	var enabled bool
	var replacementID uint
	require.NoError(t, db.Raw(`SELECT r.id, r.occurred_time, r.prior_unit_released_at, c.enabled, clock_timestamp()
		FROM device_replacements r JOIN device_credentials c USING (tenant_id, device_id)
		WHERE r.device_id=? AND c.id=?`, priorUnitFleetSize, 2*priorUnitFleetSize-1).
		Row().Scan(&replacementID, &swap, &released, &enabled, &afterDisable))
	require.False(t, enabled)
	require.WithinRange(t, afterDisable, released, released.Add(time.Minute))
	require.Greater(t, afterDisable.Sub(swap), 24*time.Hour, "the old swap alone would allow this report")

	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(t.Context(), "old")
	ctx = model.WithDeviceReportPublishTime(model.WithDeviceReportAppendTime(ctx, afterDisable), afterDisable)
	iccid := "8947010000123456784"
	report := model.ESIMInventory{ICCID: &iccid}
	token := fmt.Sprintf("dev%d", priorUnitFleetSize)
	var refusal *model.ConfigurationReportRefusal
	require.ErrorAs(t, api.ApplyDeviceESIMReport(ctx, token, report), &refusal,
		"the ordinary topic still represents a session that can outlive the disable")
	require.Equal(t, model.ReportRejectedReplacedUnit, refusal.Reason)
	require.NoError(t, api.ApplyDeviceESIMReport(ctx, messaging.DeviceReportSegment(token, replacementID), report),
		"the same report on the replacement-bound topic must be accepted")
}
