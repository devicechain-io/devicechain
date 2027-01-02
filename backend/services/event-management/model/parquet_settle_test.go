// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"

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

func TestParquetSettlementPages(t *testing.T) {
	// A full last page is followed by an empty one.
	t.Run("short last page", func(t *testing.T) { settlePages(t, 2500, 1000, 1000, 500) })
	t.Run("full last page", func(t *testing.T) { settlePages(t, 2000, 1000, 1000) })
}

func settlePages(t *testing.T, n int, want ...int64) {
	db := claimDB(t)
	c := seedClaim(t, db, "a")
	c.page, c.capacity = 0, 0
	require.NoError(t, NewParquetPartsSchema().Migrate(db))
	require.NoError(t, NewParquetGapsSchema().Migrate(db))
	markers := make([]ParquetMarker, n)
	for i := range markers {
		markers[i] = ParquetMarker{TenantId: "a", ExportID: "x", BatchID: int64(i + 2), Count: 1}
	}
	markers[0].BatchID = 1
	require.NoError(t, rdb.CreateChunked(c.DB, markers).Error)
	// All three are assigned, inside the first page's bounds, and unbalanced.
	others := []ParquetRunMarker{
		{TenantId: "a", ExportID: "x", BatchID: 2, RunID: "other"},
		{TenantId: "a", ExportID: "old", BatchID: 4, RunID: "other"},
		{TenantId: "b", ExportID: "x", BatchID: 4, RunID: "other"},
	}
	for _, link := range others {
		require.NoError(t, db.Create(&link).Error)
		require.NoError(t, db.Exec("INSERT INTO parquet_markers (tenant_id,export_id,batch_id,earliest,latest,count,assigned) VALUES (?,?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,7,true)",
			link.TenantId, link.ExportID, link.BatchID).Error)
	}
	pin := firstClaim(t, c)
	done, err := c.Assign(pin)
	require.NoError(t, err)
	require.True(t, done)
	require.NoError(t, c.DB.Model(&ParquetResult{}).Where("run_id = ?", pin.RunID).
		Updates(map[string]any{"found": 1, "already_published": 1}).Error)
	root := freezeSettlement(t, c, pin, int64(n), 0, int64(n), 0)
	settle := func() error { return c.Settle(pin, root.RootKey, settlementDigest, root.RootLength) }
	intact := func() {
		t.Helper()
		require.NoError(t, c.Renew(pin))
		var saved ParquetProgress
		require.NoError(t, c.DB.Take(&saved).Error)
		require.Equal(t, root, saved)
		for _, row := range []any{&ParquetMarker{}, &ParquetRunMarker{}} {
			var count int64
			require.NoError(t, db.Model(row).Count(&count).Error)
			require.EqualValues(t, n+len(others), count)
		}
	}

	// Corrupt only the final short page, keeping all run totals intact.
	require.NoError(t, wroteOne(c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", n+1).Update("count", 2)))
	require.NoError(t, wroteOne(c.DB.Model(&ParquetResult{}).Where("batch_id = ?", n+1).Update("found", 2)))
	require.ErrorIs(t, settle(), ErrParquetBalanceConflict)
	intact()
	require.NoError(t, wroteOne(c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", n+1).Update("count", 1)))
	require.NoError(t, wroteOne(c.DB.Model(&ParquetResult{}).Where("batch_id = ?", n+1).Update("found", 1)))

	// Fail after both deletes to catch any commit before publication.
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_publish BEFORE UPDATE OF state ON parquet_runs
		WHEN NEW.state = 'PUBLISHED' BEGIN SELECT RAISE(ABORT, 'publish failed'); END`).Error)
	require.ErrorContains(t, settle(), "publish failed")
	intact()
	require.NoError(t, db.Exec("DROP TRIGGER fail_publish").Error)

	var sizes []int64
	require.NoError(t, db.Callback().Delete().After("gorm:delete").Register("test:bounds", func(tx *gorm.DB) {
		if tx.Statement.Table == "parquet_markers" {
			require.Contains(t, tx.Statement.SQL.String(), "batch_id >= ?")
			require.Contains(t, tx.Statement.SQL.String(), "batch_id <= ?")
			sizes = append(sizes, tx.RowsAffected)
		}
	}))
	require.NoError(t, settle())
	require.Equal(t, want, sizes)
	for _, row := range []any{&ParquetMarker{}, &ParquetRunMarker{}} {
		var count int64
		require.NoError(t, db.Model(row).Count(&count).Error)
		require.EqualValues(t, len(others), count)
	}
	for _, link := range others {
		require.NoError(t, db.Where("tenant_id = ? AND export_id = ? AND batch_id = ? AND run_id = ?",
			link.TenantId, link.ExportID, link.BatchID, link.RunID).Take(&ParquetRunMarker{}).Error)
		require.NoError(t, db.Where("tenant_id = ? AND export_id = ? AND batch_id = ? AND assigned",
			link.TenantId, link.ExportID, link.BatchID).Take(&ParquetMarker{}).Error)
	}
}
