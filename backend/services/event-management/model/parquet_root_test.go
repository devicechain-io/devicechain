// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetmanifest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func rootFixture(t *testing.T, db *gorm.DB) (ParquetClaims, ParquetRun) {
	t.Helper()
	require.NoError(t, NewParquetPartsSchema().Migrate(db))
	require.NoError(t, NewParquetGapsSchema().Migrate(db))
	require.NoError(t, NewParquetDestinationSchema().Migrate(db))
	c := seedClaim(t, db, "a", 1, 2)
	token := strings.Repeat("b", 32)
	require.NoError(t, c.DB.Model(&ParquetExport{}).Where("token = ?", "x").Update("token", token).Error)
	require.NoError(t, c.DB.Model(&ParquetJob{}).Where("export_id = ?", "x").Update("export_id", token).Error)
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("export_id = ?", "x").Update("export_id", token).Error)
	require.NoError(t, c.DB.Create(&ParquetDestination{TenantId: "a", DestinationID: "dest", Generation: 7}).Error)
	c.page = 2
	r := firstClaim(t, c)
	require.NoError(t, c.DB.Model(&ParquetProgress{}).Where("run_id = ?", r.RunID).
		Updates(map[string]any{"scan_complete": true, "encoder_version": "1"}).Error)
	require.NoError(t, c.DB.Model(&ParquetResult{}).Where("batch_id = ?", 1).
		Updates(map[string]any{"found": 1, "already_published": 1}).Error)
	require.NoError(t, c.DB.Create(&ParquetGap{TenantId: "a", RunID: r.RunID, BatchID: 2,
		Expected: 1, Missing: 1, Reason: parquetSourceMissing}).Error)
	return c, r
}

// Rotate after the input transaction releases the job, before the commit
// transaction acquires it. Both transactions use the real database locks.
type rotatePool struct {
	*sql.DB
	begins int
	rotate func()
}

func (p *rotatePool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	p.begins++
	if p.begins == 2 {
		p.rotate()
	}
	return p.DB.BeginTx(ctx, opts)
}

func checkRootRotation(t *testing.T, db *gorm.DB) {
	c, old := rootFixture(t, db)
	s := destinations(t, db, old.TenantId)
	d := ParquetDestination{TenantId: old.TenantId, DestinationID: old.DestinationID, Generation: 7,
		ParquetTarget: target, CredentialRef: "parquet/dest/7"}
	require.NoError(t, s.DB.Model(&d).Updates(&d).Error)
	require.NoError(t, s.Store.Put(s.DB.Statement.Context, d.ref(), []byte("first")))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	former := ParquetClaims{DB: c.DB.WithContext(c.DB.Statement.Context)}
	former.DB.Statement.ConnPool = &rotatePool{DB: sqlDB, rotate: func() {
		_, err := s.SaveDestination(d.Incarnation, 7, target, []byte("next"))
		require.NoError(t, err)
	}}
	_, _, err = former.FreezeRoot(old, 1)
	require.ErrorIs(t, err, ErrParquetLeaseLost)
	var fenced ParquetRun
	require.NoError(t, c.DB.Take(&fenced).Error)
	require.Equal(t, old.Epoch+1, fenced.Epoch)
	require.Empty(t, fenced.LeaseOwner)
	require.Equal(t, ParquetRunActive, fenced.State)
	next := firstClaim(t, c)
	require.Equal(t, old.RunID, next.RunID)
	root, _, err := c.FreezeRoot(next, 1)
	require.NoError(t, err)
	got, err := parquetmanifest.Decode(root.RootBytes, nil)
	require.NoError(t, err)
	require.EqualValues(t, 8, got.Generation)
	require.NoError(t, c.Settle(next, root.RootKey, sha256.Sum256(root.RootBytes), root.RootLength))
}

func TestParquetRootRotation(t *testing.T) { checkRootRotation(t, claimDB(t)) }

func checkRootReplay(t *testing.T, db *gorm.DB) {
	c, r := rootFixture(t, db)
	root, page, err := c.FreezeRoot(r, 1)
	require.NoError(t, err)
	require.Nil(t, page)
	require.NotNil(t, root)
	got, err := parquetmanifest.Decode(root.RootBytes, nil)
	require.NoError(t, err)
	require.Empty(t, got.Files)
	require.EqualValues(t, 7, got.Generation)
	require.EqualValues(t, 1, got.Batches[1].Gap.Missing)
	var saved ParquetProgress
	require.NoError(t, c.DB.First(&saved).Error)
	sum := sha256.Sum256(root.RootBytes)
	require.Equal(t, sum[:], saved.RootSHA256)
	require.Equal(t, root.RootBytes, saved.RootBytes)
	require.EqualValues(t, len(root.RootBytes), saved.RootLength)
	require.Equal(t, got.RootKey(), saved.RootKey)
	require.EqualValues(t, 2, saved.MarkerCount)
	require.EqualValues(t, 1, saved.AlreadyPublished)
	require.EqualValues(t, 1, saved.Missing)

	require.NoError(t, c.DB.Model(&ParquetDestination{}).Where("tenant_id = ?", "a").Update("generation", 8).Error)
	require.NoError(t, db.Model(&r).Update("lease_until", r.Cycle).Error)
	next := firstClaim(t, c)
	again, _, err := c.FreezeRoot(next, 2)
	require.NoError(t, err)
	require.Equal(t, root.RootBytes, again.RootBytes)
}

func TestParquetRootReplay(t *testing.T) { checkRootReplay(t, claimDB(t)) }

func TestParquetRootPinnedExport(t *testing.T) {
	c, pin := rootFixture(t, claimDB(t))
	require.NoError(t, c.DB.Create(&ParquetRunMarker{TenantId: pin.TenantId, ExportID: "old", BatchID: 3, RunID: pin.RunID}).Error)
	root, _, err := c.FreezeRoot(pin, 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, root.MarkerCount)
}

func TestParquetRootFormerOwner(t *testing.T) {
	c, old := rootFixture(t, claimDB(t))
	require.NoError(t, c.DB.Model(&old).Update("lease_until", old.Cycle).Error)
	firstClaim(t, c)
	root, _, err := c.FreezeRoot(old, 1)
	require.ErrorIs(t, err, ErrParquetLeaseLost)
	require.Nil(t, root)
}

func TestParquetRootBalance(t *testing.T) {
	c, r := rootFixture(t, claimDB(t))
	// Aggregate still balances. The claimed duplicate is in the wrong batch.
	for id, n := range map[int]int{1: 0, 2: 1} {
		require.NoError(t, c.DB.Model(&ParquetResult{}).Where("batch_id = ?", id).
			Updates(map[string]any{"found": n, "already_published": n}).Error)
	}
	_, _, err := c.FreezeRoot(r, 1)
	require.ErrorIs(t, err, ErrParquetBalanceConflict)

	// Two complete batches in the manifest, one duplicate too many on
	// the second result and one too few on the first. Encode sees only totals.
	require.NoError(t, c.DB.Where("run_id = ?", r.RunID).Delete(&ParquetGap{}).Error)
	require.NoError(t, c.DB.Model(&ParquetResult{}).Where("batch_id = ?", 1).Update("found", 1).Error)
	require.NoError(t, c.DB.Model(&ParquetResult{}).Where("batch_id = ?", 2).Update("already_published", 2).Error)
	root, _, err := c.FreezeRoot(r, 1)
	require.Nil(t, root, "aggregate balance hid contradictory batches")
	require.ErrorIs(t, err, ErrParquetBalanceConflict)
}

func TestParquetRootScan(t *testing.T) {
	c, r := rootFixture(t, claimDB(t))
	for _, version := range []string{"v1", "0", "-1", "1.2", "9223372036854775808"} {
		require.NoError(t, c.DB.Model(&ParquetProgress{}).Where("run_id = ?", r.RunID).Update("encoder_version", version).Error)
		_, _, err := c.FreezeRoot(r, 1)
		require.Error(t, err)
	}
	require.NoError(t, c.DB.Model(&ParquetProgress{}).Where("run_id = ?", r.RunID).
		Updates(map[string]any{"encoder_version": nil, "scan_complete": false}).Error)
	_, _, err := c.FreezeRoot(r, 1)
	require.Error(t, err)
	require.NoError(t, c.DB.Model(&ParquetProgress{}).Where("run_id = ?", r.RunID).Update("scan_complete", true).Error)
	root, _, err := c.FreezeRoot(r, 1)
	require.NoError(t, err)
	require.NotEmpty(t, root.RootBytes)
}

func rootFiles(t *testing.T, c ParquetClaims, r ParquetRun, n int) {
	t.Helper()
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 1).Update("count", n).Error)
	require.NoError(t, c.DB.Model(&ParquetResult{}).Where("batch_id = ?", 1).
		Updates(map[string]any{"found": n, "new_rows": n, "already_published": 0}).Error)
	parts := make([]ParquetPart, n+1)
	for i := range parts {
		key := MeasurementKey{r.Cycle, fmt.Appendf(nil, "%032d", i)}
		hash := sha256.Sum256(key.PayloadID)
		p := &parts[i]
		*p = ParquetPart{TenantId: "a", RunID: r.RunID, Kind: "DATA", Ordinal: int64(i + 1), State: "VERIFIED",
			Day: r.Cycle, First: key, Last: key, EncoderVersion: "1", Length: 99, RowCount: 1, SHA256: hash[:]}
		p.ObjectKey = (parquetmanifest.File{Day: r.Cycle.Format(time.DateOnly), Ordinal: parquetmanifest.Int(p.Ordinal),
			SHA256: fmt.Sprintf("%x", hash)}).Path(r.RunID)
	}
	parts[0].State = "ABANDONED"
	require.NoError(t, c.DB.CreateInBatches(parts, rdb.KeyBatchSize).Error)
}

func TestParquetRootAbandoned(t *testing.T) {
	c, r := rootFixture(t, claimDB(t))
	rootFiles(t, c, r, 1)
	root, _, err := c.FreezeRoot(r, 1)
	require.NoError(t, err)
	got, err := parquetmanifest.Decode(root.RootBytes, nil)
	require.NoError(t, err)
	require.Len(t, got.Files, 1)
	require.EqualValues(t, 2, got.Files[0].Ordinal)
}

func TestParquetRootPendingPage(t *testing.T) { checkRootPages(t, claimDB(t)) }

func checkRootPages(t *testing.T, db *gorm.DB) {
	c, r := rootFixture(t, db)
	rootFiles(t, c, r, 6500)
	pages := make(map[string][]byte)
	for _, ordinal := range []int64{2, 1} {
		root, page, err := c.FreezeRoot(r, 1)
		require.NoError(t, err)
		require.Nil(t, root)
		require.NotNil(t, page)
		require.Contains(t, page.Key, fmt.Sprintf("/%d-", ordinal))
		again, pending, err := c.FreezeRoot(r, 1)
		require.NoError(t, err)
		require.Nil(t, again, "root beside a frozen index")
		require.Equal(t, page, pending)
		var saved ParquetProgress
		require.NoError(t, c.DB.First(&saved).Error)
		require.Empty(t, saved.RootKey)
		pages[page.Key] = page.Data
		wrong := *page
		wrong.Data = []byte("wrong")
		require.Error(t, c.CheckpointIndex(r, wrong))
		require.NoError(t, c.CheckpointIndex(r, *page))
	}
	root, page, err := c.FreezeRoot(r, 1)
	require.NoError(t, err)
	require.Nil(t, page)
	got, err := parquetmanifest.Decode(root.RootBytes, func(key string, _ int64) ([]byte, error) { return pages[key], nil })
	require.NoError(t, err)
	require.Len(t, got.Files, 6500)
}
