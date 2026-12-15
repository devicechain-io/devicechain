// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type erasureReceipt struct {
	TenantId string `gorm:"size:128;primaryKey"`
	Key      string `gorm:"size:128;primaryKey"`
}

func (erasureReceipt) TableName() string { return "erasure_usage_receipts" }

// erasureArea is a service-shaped SQLite handle: tenant scope and erasure fence registered, the
// fence table and a receipt table created.
func erasureArea(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	require.NoError(t, db.WithContext(core.WithSystemContext(context.Background())).
		AutoMigrate(&rdb.PurgedTenant{}, &erasureReceipt{}))
	return db
}

// erasureStore writes receipts the way the services' stores do: one transaction, the admission
// check first.
func erasureStore(db *gorm.DB) Store {
	return StoreFunc(func(ctx context.Context, keys []string) error {
		tenant, _ := core.TenantFromContext(ctx)
		rows := make([]erasureReceipt, 0, len(keys))
		for _, k := range keys {
			rows = append(rows, erasureReceipt{TenantId: tenant, Key: k})
		}
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := RefuseErasedSinceAdmission(tx); err != nil {
				return err
			}
			return tx.Create(&rows).Error
		})
	})
}

func erase(t *testing.T, db *gorm.DB, tenant string, epoch time.Time, completed *time.Time) {
	t.Helper()
	require.NoError(t, db.WithContext(core.WithSystemContext(context.Background())).
		Create(&rdb.PurgedTenant{Token: tenant, Epoch: epoch, PlantedAt: epoch, CompletedAt: completed}).Error)
}

func written(t *testing.T, db *gorm.DB, tenant string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.WithContext(core.WithSystemContext(context.Background())).
		Model(&erasureReceipt{}).Where("tenant_id = ?", tenant).Count(&n).Error)
	return n
}

// TestAReceiptAdmittedBeforeAnErasureIsNotWrittenAfterIt is the resurrection the admission
// instant exists to stop: a receipt admitted, then an erasure of its tenant planted AND
// completed (the fence lifted, the token free for a successor), then the delayed write. The
// ordinary fence no longer stands, so only the admission binding can refuse it; the receipt is
// counted as tenant_purged and nothing is written for the token.
func TestAReceiptAdmittedBeforeAnErasureIsNotWrittenAfterIt(t *testing.T) {
	db := erasureArea(t)
	lost := &lossCount{}
	b := NewBatcher(erasureStore(db), lost.record, "test")
	b.SetLinger(time.Hour) // nothing is written until Flush, after the erasure

	b.Admit("acme", "before-erasure")
	epoch := time.Now()
	completed := epoch.Add(time.Millisecond)
	erase(t, db, "acme", epoch, &completed)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.Flush(ctx)
	require.Zero(t, written(t, db, "acme"), "a receipt admitted before the erasure was written after it")
	require.Equal(t, 1, lost.get(LostTenantPurged))
	require.Zero(t, lost.get(LostWriteFailed))
}

// TestRefuseErasedSinceAdmission walks each side of the boundary, so the refusal above is
// shown to come from the erasure and not from a check that refuses everything.
func TestRefuseErasedSinceAdmission(t *testing.T) {
	now := time.Now().UTC()
	longAgo := now.Add(-time.Hour)
	recent := now.Add(-ErasureSkew / 2)
	cases := []struct {
		name      string
		completed *time.Time // nil with erased=true: still running
		erased    bool
		admitted  time.Time
		refused   bool
	}{
		{name: "never erased", admitted: now},
		{name: "erasure running", erased: true, admitted: now, refused: true},
		{name: "erased before admission (successor)", erased: true, completed: &longAgo, admitted: now},
		{name: "erased after admission", erased: true, completed: &now, admitted: longAgo, refused: true},
		{name: "admitted inside the clock-skew margin", erased: true, completed: &recent, admitted: now, refused: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := erasureArea(t)
			if tc.erased {
				erase(t, db, "acme", longAgo.Add(-time.Minute), tc.completed)
			}
			ctx := WithAdmittedAt(core.WithTenant(context.Background(), "acme"), tc.admitted)
			err := erasureStore(db).WriteReceipts(ctx, []string{"k"})
			if tc.refused {
				require.ErrorIs(t, err, rdb.ErrTenantPurged)
				require.Zero(t, written(t, db, "acme"))
				return
			}
			require.NoError(t, err)
			require.EqualValues(t, 1, written(t, db, "acme"))
		})
	}
	t.Run("no admission instant", func(t *testing.T) {
		db := erasureArea(t)
		err := erasureStore(db).WriteReceipts(core.WithTenant(context.Background(), "acme"), []string{"k"})
		require.ErrorIs(t, err, ErrNoAdmission)
		require.Zero(t, written(t, db, "acme"))
	})
}

func TestReceiptUsesNewestCompletedErasure(t *testing.T) {
	db := erasureArea(t)
	tenant := core.WithTenant(t.Context(), "reused")
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	firstCompleted := first.Add(time.Second)
	admittedBetween := firstCompleted.Add(ErasureSkew + time.Second)
	second := admittedBetween.Add(time.Second)
	secondCompleted := second.Add(time.Second)
	erase(t, db, "reused", first, &firstCompleted)
	erase(t, db, "reused", second, &secondCompleted)

	store := erasureStore(db)
	err := store.WriteReceipts(WithAdmittedAt(tenant, admittedBetween), []string{"old"})
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	require.Zero(t, written(t, db, "reused"))

	admittedAfter := secondCompleted.Add(ErasureSkew + time.Second)
	require.NoError(t, store.WriteReceipts(WithAdmittedAt(tenant, admittedAfter), []string{"new"}))
	require.EqualValues(t, 1, written(t, db, "reused"))
}

// TestAShareIsCheckedAgainstItsEarliestAdmission pins that a tenant's share of a batch carries
// the earliest admission of its receipts, so a later receipt cannot carry an older one past an
// erasure that completed between them.
func TestAShareIsCheckedAgainstItsEarliestAdmission(t *testing.T) {
	b := NewBatcher(StoreFunc(func(context.Context, []string) error { return nil }), nil, "test")
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tick := first
	b.now = func() time.Time { t := tick; tick = tick.Add(time.Minute); return t }
	b.SetLinger(time.Hour)
	b.Admit("acme", "a")
	b.Admit("acme", "b")
	b.Admit("acme", "a") // a duplicate keeps its first admission
	b.mu.Lock()
	batch, _ := b.takeLocked(BatchMax)
	if b.timer != nil {
		b.timer.Stop()
	}
	b.mu.Unlock()
	require.Len(t, batch["acme"].keys, 2)
	require.Equal(t, first, batch["acme"].admitted)
}

func TestReceiptErasureLookupIsTenantLocal(t *testing.T) {
	now := time.Now().UTC()
	old, recent := now.Add(-time.Hour), now.Add(-ErasureSkew/2)
	for _, tc := range []struct {
		eligible, blocked string
		completed         *time.Time
	}{
		{"acme", "beta", nil},
		{"acme", "beta", &recent},
		{"beta", "acme", nil},
		{"beta", "acme", &recent},
	} {
		state := "unfinished"
		if tc.completed != nil {
			state = "recent"
		}
		t.Run(tc.blocked+"/"+state, func(t *testing.T) {
			db := erasureArea(t)
			erase(t, db, tc.eligible, old.Add(-time.Minute), &old)
			erase(t, db, tc.blocked, recent.Add(-time.Minute), tc.completed)
			store := erasureStore(db)
			write := func(tenant string) error {
				ctx := WithAdmittedAt(core.WithTenant(t.Context(), tenant), now)
				return store.WriteReceipts(ctx, []string{"same-key"})
			}
			require.NoError(t, write(tc.eligible))
			require.ErrorIs(t, write(tc.blocked), rdb.ErrTenantPurged)
			require.EqualValues(t, 1, written(t, db, tc.eligible))
			require.Zero(t, written(t, db, tc.blocked))
		})
	}
}
