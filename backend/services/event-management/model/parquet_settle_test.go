// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var settlementDigest = sha256.Sum256([]byte("root"))

func freezeSettlement(t *testing.T, c ParquetClaims, pin ParquetRun, markers, fresh, prior, missing int64) ParquetProgress {
	t.Helper()
	r := ParquetProgress{TenantId: pin.TenantId, RunID: pin.RunID}
	require.NoError(t, r.saveProgress(c.DB, map[string]any{
		"scan_complete": true, "root_key": "manifest", "root_bytes": []byte("root"),
		"root_sha256": settlementDigest[:], "root_length": 4, "marker_count": markers,
		"new_rows": fresh, "already_published": prior, "missing": missing,
	}))
	require.NoError(t, c.DB.Take(&r).Error)
	return r
}

// Stand in for the verified root of a single captured row.
func settleSingleMarker(t *testing.T, c ParquetClaims, run ParquetRun) {
	t.Helper()
	var marker ParquetMarker
	require.NoError(t, c.DB.Where("export_id = ?", run.ExportID).First(&marker).Error)
	require.EqualValues(t, 1, marker.Count)
	balanceCounts(t, c, marker.BatchID, 0, 1)
	root := freezeSettlement(t, c, run, 1, 0, 1, 0)
	require.NoError(t, c.Settle(run, root.RootKey, settlementDigest, root.RootLength))
}

func settlementFixture(t *testing.T, db *gorm.DB) (ParquetClaims, ParquetRun, ParquetProgress) {
	t.Helper()
	c, pin, in := partFixture(t, db)
	require.NoError(t, NewParquetGapsSchema().Migrate(db))
	done, err := c.Assign(pin)
	require.NoError(t, err)
	require.True(t, done)
	p, err := c.FreezePart(pin, in)
	require.NoError(t, err)
	require.NoError(t, c.CheckpointPart(pin, *p))
	require.NoError(t, c.DB.Create(&ParquetGap{TenantId: pin.TenantId, RunID: pin.RunID, BatchID: 2,
		Expected: 1, Missing: 1, Reason: parquetSourceMissing}).Error)
	return c, pin, freezeSettlement(t, c, pin, 2, 2, 0, 1)
}

func TestParquetSettleMembership(t *testing.T) {
	db := claimDB(t)
	c, pin, root := settlementFixture(t, db)
	other := firstClaim(t, seedClaim(t, db, "b", 1))
	require.NoError(t, db.Create(&ParquetMarker{TenantId: "a", ExportID: "old", BatchID: 1, Count: 1}).Error)
	require.NoError(t, db.Create(&ParquetMarker{TenantId: "a", ExportID: "x", BatchID: 3, Count: 1}).Error)
	require.NoError(t, db.Create(&ParquetMarker{TenantId: "a", ExportID: "x", BatchID: 4, Count: 1}).Error)
	require.NoError(t, db.Create(&ParquetRunMarker{TenantId: "a", ExportID: "x", BatchID: 4, RunID: "other"}).Error)
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 4).Update("assigned", true).Error)
	require.NoError(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))

	var markers []ParquetMarker
	require.NoError(t, db.Order("tenant_id, export_id, batch_id").Find(&markers).Error)
	require.Equal(t, []ParquetMarker{
		{TenantId: "a", ExportID: "old", BatchID: 1, Count: 1},
		{TenantId: "a", ExportID: "x", BatchID: 3, Count: 1},
		{TenantId: "a", ExportID: "x", BatchID: 4, Count: 1},
		{TenantId: "b", ExportID: "x", BatchID: 1, Count: 1},
	}, markers)
	var links []ParquetRunMarker
	require.NoError(t, db.Order("tenant_id").Find(&links).Error)
	require.Equal(t, []ParquetRunMarker{
		{TenantId: "a", ExportID: "x", BatchID: 4, RunID: "other"},
		{TenantId: "b", ExportID: "x", BatchID: 1, RunID: other.RunID},
	}, links)
	var p ParquetPart
	require.NoError(t, c.DB.Take(&p).Error)
	require.Equal(t, "VERIFIED", p.State)
	require.Len(t, balanceGaps(t, c), 1)
	require.NoError(t, c.DB.Model(&ParquetJob{}).Where("tenant_id = ?", pin.TenantId).Update("next_cycle", pin.Cycle).Error)
	require.NotEqual(t, pin.RunID, firstClaim(t, c).RunID)
	require.NoError(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))
}

func TestParquetSettleFormerOwner(t *testing.T) {
	c, pin, root := settlementFixture(t, claimDB(t))
	require.NoError(t, c.DB.Model(&pin).Update("lease_until", pin.Cycle).Error)
	next := firstClaim(t, c) // same owner, different epoch
	require.ErrorIs(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength), ErrParquetLeaseLost)
	require.NoError(t, c.Settle(next, root.RootKey, settlementDigest, root.RootLength))
}

func TestParquetSettleRollback(t *testing.T) {
	for name, change := range map[string]func(*gorm.DB) *gorm.DB{
		"one marker missing": func(db *gorm.DB) *gorm.DB {
			return db.Where("batch_id = ?", 2).Delete(&ParquetMarker{})
		},
		"one membership missing": func(db *gorm.DB) *gorm.DB {
			return db.Where("batch_id = ?", 2).Delete(&ParquetRunMarker{})
		},
		"unassigned": func(db *gorm.DB) *gorm.DB {
			return db.Model(&ParquetMarker{}).Where("batch_id = ?", 1).Update("assigned", nil)
		},
		"unbalanced": func(db *gorm.DB) *gorm.DB {
			return db.Model(&ParquetMarker{}).Where("batch_id = ?", 1).Update("count", 3)
		},
		"missing gap": func(db *gorm.DB) *gorm.DB {
			return db.Where("batch_id = ?", 2).Delete(&ParquetGap{})
		},
		"unverified": func(db *gorm.DB) *gorm.DB {
			return db.Model(&ParquetPart{}).Where("ordinal = ?", 1).Update("state", "FROZEN")
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, pin, root := settlementFixture(t, claimDB(t))
			require.NoError(t, wroteOne(change(c.DB)))
			require.Error(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))
			require.NoError(t, c.Renew(pin))
			var saved ParquetProgress
			require.NoError(t, c.DB.Take(&saved).Error)
			require.Equal(t, root, saved)
			require.NoError(t, c.DB.Where("batch_id = ?", 1).Take(&ParquetMarker{}).Error)
			require.NoError(t, c.DB.Where("batch_id = ?", 1).Take(&ParquetRunMarker{}).Error)
		})
	}
}

func TestParquetSettleShortDelete(t *testing.T) {
	for _, table := range []string{"parquet_markers", "parquet_run_markers"} {
		t.Run(table, func(t *testing.T) {
			c, pin, root := settlementFixture(t, claimDB(t))
			// Simulate a successful DELETE that silently skipped one row.
			require.NoError(t, c.DB.Exec("CREATE TRIGGER skip_one BEFORE DELETE ON "+table+`
				WHEN OLD.batch_id = 2 BEGIN SELECT RAISE(IGNORE); END`).Error)
			require.ErrorIs(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength), ErrParquetBalanceConflict)
			require.NoError(t, c.Renew(pin))
			for _, row := range []any{&ParquetMarker{}, &ParquetRunMarker{}} {
				var n int64
				require.NoError(t, c.DB.Model(row).Count(&n).Error)
				require.EqualValues(t, 2, n)
			}
			var saved ParquetProgress
			require.NoError(t, c.DB.Take(&saved).Error)
			require.Equal(t, root, saved)
		})
	}
}

func TestParquetSettleReplay(t *testing.T) {
	c, pin, root := settlementFixture(t, claimDB(t))
	require.NoError(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))
	var got ParquetRun
	require.NoError(t, c.DB.Take(&got).Error)
	require.Equal(t, ParquetRunPublished, got.State)
	require.NotNil(t, got.FinishedAt)
	root.RootBytes = nil
	var saved ParquetProgress
	require.NoError(t, c.DB.Take(&saved).Error)
	require.Equal(t, root, saved)
	require.NoError(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))
	var again ParquetRun
	require.NoError(t, c.DB.Take(&again).Error)
	require.Equal(t, got, again)
}

func TestParquetSettleIdentity(t *testing.T) {
	c, pin, root := settlementFixture(t, claimDB(t))
	wrong := sha256.Sum256([]byte("other"))
	for range 2 {
		require.Error(t, c.Settle(pin, "wrong", settlementDigest, root.RootLength))
		require.Error(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength+1))
		require.Error(t, c.Settle(pin, root.RootKey, wrong, root.RootLength))
		require.NoError(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))
	}
}
