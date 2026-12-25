// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package admin

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/internal/concurrencytest"
	"github.com/devicechain-io/dc-user-management/purge"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Control only WallNow's sample on this fixture. PostgreSQL still stores,
// compares and returns both timestamps with its real microsecond precision.
func purgeClock(t *testing.T, db *gorm.DB, at time.Time) func(time.Time) {
	t.Helper()
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:purge_clock", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "SELECT clock_timestamp()" {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT $1::timestamptz")
			tx.Statement.Vars = []any{at}
		}
	}))
	return func(next time.Time) { at = next }
}

func cutAcme(t *testing.T, s *Service) *iam.TenantPurge {
	t.Helper()
	started, err := s.DeleteTenant(t.Context(), "acme")
	require.NoError(t, err)
	require.True(t, started)
	tenant := mustTenant(t, s, "acme")
	require.False(t, tenant.Enabled)
	require.Equal(t, iam.PurgePurging, tenant.PurgeState)
	require.NotNil(t, tenant.PurgeEpoch)
	rec, err := s.iam.PurgeRecordFor(t.Context(), tenant.Token, *tenant.PurgeEpoch)
	require.NoError(t, err)
	require.Nil(t, rec.CompletedAt)
	return rec
}

// Only upgraded instances can have successive tenants at a single token.
func legacyTenantReuse(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec("DROP TRIGGER IF EXISTS guard_tenant_token ON iam_tenants").Error)
}

func TestPostgresPurgeEpochReuse(t *testing.T) {
	for _, tc := range []struct {
		name        string
		shift, want time.Duration
	}{
		{"same_microsecond", 0, time.Microsecond},
		{"clock_back", -time.Hour, time.Microsecond},
		{"clock_ahead", time.Hour, time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPostgresPlaneEnv(t)
			legacyTenantReuse(t, e.db)
			base := time.Date(2026, 1, 1, 0, 0, 0, 123456000, time.UTC)
			set := purgeClock(t, e.db, base)
			first := cutAcme(t, e.s)
			require.True(t, first.Epoch.Equal(base), "first cut must use the database clock")
			completePurgeOf(t, e.s, "acme", 0)
			createTenant(t, e.s, "acme")
			// A higher epoch for another token must have no effect.
			_, err := e.s.iam.EnsurePurgeRecord(t.Context(), "other", base.Add(24*time.Hour))
			require.NoError(t, err)
			set(base.Add(tc.shift))
			second := cutAcme(t, e.s)
			require.Equal(t, tc.want, second.Epoch.Sub(first.Epoch))
			require.NotEqual(t, first.ID, second.ID)
		})
	}
}

// v1.18 updates first, then inserts its original value with ON CONFLICT DO
// NOTHING. Testing both statements catches a trigger that silently rewrites it.
func legacyCut(db *gorm.DB, tenant *iam.Tenant, epoch *time.Time) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var locked iam.Tenant
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, tenant.ID).Error; err != nil {
			return err
		}
		if err := tx.Model(&locked).Updates(map[string]any{
			"enabled": false, "purge_state": "purging", "purge_epoch": epoch,
			"revision": gorm.Expr("revision + 1"),
		}).Error; err != nil || epoch == nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&iam.TenantPurge{
			Token: locked.Token, Epoch: *epoch,
		}).Error
	})
}

func TestPostgresPurgeEpochLegacyCut(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 123456000, time.UTC)
	earlier := base.Add(-time.Hour)
	for _, tc := range []struct {
		name  string
		epoch *time.Time
	}{
		{"null", nil}, {"equal", &base}, {"backwards", &earlier},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPostgresPlaneEnv(t)
			legacyTenantReuse(t, e.db)
			ctx := t.Context()
			db := e.db.WithContext(core.WithSystemContext(ctx))
			purgeClock(t, e.db, base)
			cutAcme(t, e.s)
			completePurgeOf(t, e.s, "acme", 0)
			createTenant(t, e.s, "acme")
			before := mustTenant(t, e.s, "acme")
			err := legacyCut(db, before, tc.epoch)
			require.Equal(t, "23514", rdb.SQLState(err), "legacy cut returned %v", err)
			require.Equal(t, before, mustTenant(t, e.s, "acme"))
			_, err = e.s.iam.PurgeRecordForToken(ctx, "acme")
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			retry := cutAcme(t, e.s) // retry on an upgraded replica
			require.True(t, retry.Epoch.Equal(base.Add(time.Microsecond)))
		})
	}
}

func TestPostgresPurgeEpochLegacyNormalAndResume(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	legacyTenantReuse(t, e.db)
	ctx := t.Context()
	db := e.db.WithContext(core.WithSystemContext(ctx))
	purgeClock(t, e.db, time.Now().Add(-48*time.Hour))
	first := cutAcme(t, e.s)
	completePurgeOf(t, e.s, "acme", 0)
	createTenant(t, e.s, "acme")
	epoch := first.Epoch.Add(time.Microsecond)
	require.NoError(t, legacyCut(db, mustTenant(t, e.s, "acme"), &epoch))
	rec, err := e.s.iam.PurgeRecordFor(ctx, "acme", epoch)
	require.NoError(t, err)
	require.Nil(t, rec.CompletedAt)

	// Replay the migration over an open cut. A restored service must be
	// able to retry it and update the row while its epoch equals the maximum.
	require.NoError(t, schema.NewTenantPurgeEpochMigration().Migrate(db))
	require.NoError(t, schema.NewTenantTokenMigration().Migrate(db))
	mgr := &rdb.RdbManager{Database: e.db}
	resumed := NewService(iam.NewStore(mgr), 0, 0, nil)
	started, err := resumed.DeleteTenant(ctx, "acme")
	require.NoError(t, err)
	require.False(t, started)
	current := mustTenant(t, resumed, "acme")
	require.NotNil(t, current.PurgeEpoch)
	require.True(t, epoch.Equal(*current.PurgeEpoch))
	require.NoError(t, db.Model(current).Update("purge_state", "purging").Error)
	// Sweep the restored row through the real relational store. The first
	// pass must plant the original fence and use the original ledger ID.
	ms := &core.Microservice{FunctionalArea: "user-management"}
	stores := []purge.Store{purge.NewRelational(purge.StoreRelational, mgr, purge.StillPurging)}
	coord := purge.NewCoordinator(ms, resumed.iam, mgr, stores, time.Minute, time.Minute, time.Hour,
		core.NewNoOpLifecycleCallbacks())
	require.NoError(t, coord.RunOnce(ctx))
	line, err := resumed.iam.PurgeStore(ctx, rec.ID, purge.StoreRelational)
	require.NoError(t, err)
	require.True(t, line.Complete, "relational sweep failed: %s %s", line.Failure, line.Deferred)
	var fence rdb.PurgedTenant
	require.NoError(t, db.Where("token = ? AND epoch = ?", "acme", epoch).Take(&fence).Error)
	require.Nil(t, fence.CompletedAt)

	// Age the persisted clean observation past both windows without sleeping.
	require.NoError(t, db.Model(&line).UpdateColumn("clean_since", epoch.Add(time.Hour)).Error)
	require.NoError(t, coord.RunOnce(ctx))
	done, err := resumed.iam.PurgeRecordFor(ctx, "acme", epoch)
	require.NoError(t, err)
	require.Equal(t, rec.ID, done.ID)
	require.NotNil(t, done.CompletedAt)
	_, err = resumed.iam.TenantByToken(ctx, "acme")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	var after rdb.PurgedTenant
	require.NoError(t, db.Where("token = ? AND epoch = ?", "acme", epoch).Take(&after).Error)
	require.Equal(t, fence, after, "completion changed the standing write fence")
	require.ErrorIs(t, rdb.CheckTenantFence(ctx, db, "acme"), rdb.ErrTenantPurged)
	_, err = resumed.CreateTenant(ctx, TenantInput{Token: new("acme"), TierToken: iam.TierSilverToken})
	require.ErrorIs(t, err, ErrTenantTokenReserved)
}

func TestPostgresPurgeEpochConcurrentDeletes(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	release := concurrencytest.Park(t, e.db, false, func(tx *gorm.DB) bool {
		_, inTx := tx.Statement.ConnPool.(gorm.TxCommitter)
		return inTx && tx.Statement.Table == "iam_memberships"
	})
	type result struct {
		started bool
		err     error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			started, err := e.s.DeleteTenant(concurrencytest.Context(ctx, false), "acme")
			results <- result{started, err}
		}()
	}
	release(2)
	a, b := <-results, <-results
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	require.NotEqual(t, a.started, b.started)
	var records []iam.TenantPurge
	require.NoError(t, e.db.WithContext(core.WithSystemContext(ctx)).Where("token = ?", "acme").Find(&records).Error)
	require.Len(t, records, 1)
	require.Nil(t, records[0].CompletedAt)
	require.True(t, records[0].Epoch.Equal(*mustTenant(t, e.s, "acme").PurgeEpoch))
}

func TestPostgresPurgeEpochCollisionRollsBack(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	ctx := t.Context()
	before := mustTenant(t, e.s, "acme")
	// Force a duplicate after the BEFORE trigger has accepted the cut,
	// between the tenant UPDATE and the ledger INSERT.
	require.NoError(t, e.db.Callback().Update().After("gorm:update").Register("test:collision", func(tx *gorm.DB) {
		if tx.Statement.Table == "iam_tenants" {
			tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Exec(
				"INSERT INTO iam_tenant_purges(token, epoch) SELECT token, purge_epoch FROM iam_tenants WHERE token = 'acme'").Error)
		}
	}))
	started, err := e.s.DeleteTenant(ctx, "acme")
	require.True(t, rdb.IsUniqueViolation(err), "collision returned %v", err)
	require.False(t, started)
	require.Equal(t, before, mustTenant(t, e.s, "acme"))
	_, err = e.s.iam.PurgeRecordForToken(ctx, "acme")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestPostgresPurgeEpochBufferedReceipt(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	legacyTenantReuse(t, e.db)
	ctx := t.Context()
	plan, err := tenantpurge.Classify(ctx, e.db)
	require.NoError(t, err)
	erase := func(at time.Time) {
		t.Helper()
		rec := cutAcme(t, e.s)
		_, err := tenantpurge.PlantFence(ctx, e.db, plan, "acme", rec.Epoch, rec.Epoch, nil)
		require.NoError(t, err)
		require.NoError(t, tenantpurge.LiftFence(ctx, e.db, plan, "acme", at, nil))
		require.NoError(t, e.s.iam.CompleteTenantPurge(ctx, mustTenant(t, e.s, "acme"), rec, 0, at))
		createTenant(t, e.s, "acme")
	}

	// Keep the first completion well outside ErasureSkew. The second
	// tenant's receipt would pass if the reader still saw only that one.
	now := time.Now().UTC()
	set := purgeClock(t, e.db, now.Add(-48*time.Hour))
	erase(now.Add(-24 * time.Hour))
	require.NoError(t, e.db.Exec("CREATE TABLE test_receipts (tenant_id varchar, receipt text)").Error)
	var checked []string
	store := usagereceipt.StoreFunc(func(ctx context.Context, keys []string) error {
		return e.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			err := usagereceipt.RefuseErasedSinceAdmission(tx)
			checked = append(checked, keys...)
			if err != nil {
				return err
			}
			token, _ := core.TenantFromContext(ctx)
			return tx.Exec("INSERT INTO test_receipts VALUES (?, ?)", token, keys[0]).Error
		})
	})
	lost := map[string]int{}
	batch := usagereceipt.NewBatcher(store, func(reason string, n int) { lost[reason] += n }, "test")
	batch.SetLinger(time.Hour)
	batch.Admit("acme", "second")
	// Isolate the allocator from the old-writer guard in this test database.
	// A regressive allocator must reach the billing decision so the test
	// fails on a misbooked receipt, even with the trigger migration present.
	require.NoError(t, e.db.Exec("DROP TRIGGER IF EXISTS guard_tenant_purge_epoch ON iam_tenants").Error)
	set(now.Add(-72 * time.Hour))
	erase(time.Now().UTC())
	batch.Flush(ctx)
	require.Equal(t, []string{"second"}, checked)

	var booked int64
	require.NoError(t, e.db.Raw("SELECT count(*) FROM test_receipts").Scan(&booked).Error)
	require.Zero(t, booked, "the third tenant was billed for the second tenant's receipt")
	require.Equal(t, map[string]int{usagereceipt.LostTenantPurged: 1}, lost)
	require.NoError(t, store.WriteReceipts(usagereceipt.WithAdmittedAt(core.WithTenant(ctx, "acme"),
		time.Now().Add(usagereceipt.ErasureSkew+time.Minute)), []string{"third"}))
	var receipts []string
	require.NoError(t, e.db.Raw("SELECT receipt FROM test_receipts WHERE tenant_id = 'acme'").Scan(&receipts).Error)
	require.Equal(t, []string{"third"}, receipts)
}
