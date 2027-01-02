// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func partFixture(t *testing.T, db *gorm.DB) (ParquetClaims, ParquetRun, PartInput) {
	t.Helper()
	c := seedClaim(t, db, "a", 1, 2)
	require.NoError(t, db.Model(&ParquetMarker{}).Where("tenant_id = ? AND batch_id = ?", "a", 1).Update("count", 2).Error)
	r := firstClaim(t, c)
	require.NoError(t, NewParquetPartsSchema().Migrate(db)) // old writer's run
	// The claim above cached its plans for the narrower tables. Go on with new
	// connections, as the new pods do.
	pool, err := db.DB()
	require.NoError(t, err)
	if db.Dialector.Name() == "postgres" {
		pool.SetMaxIdleConns(0)
		pool.SetMaxIdleConns(2)
	}
	at := r.Cycle.Add(time.Second)
	return c, r, PartInput{
		Window: ChunkRange{at, at.Add(time.Minute)},
		First:  MeasurementKey{at, []byte{1}}, Last: MeasurementKey{at, []byte{2}},
		EncoderVersion: "v1", Length: 100, Digest: sha256.Sum256([]byte("part")), Counts: map[int64]int64{1: 2},
	}
}

func TestParquetPartPinnedExport(t *testing.T) {
	c, pin, in := partFixture(t, claimDB(t))
	require.NoError(t, c.DB.Model(&ParquetRunMarker{}).Where("run_id = ?", pin.RunID).Update("export_id", "other").Error)
	_, err := c.FreezePart(pin, in)
	require.ErrorIs(t, err, ErrParquetPart)
}

func checkPartOwners(t *testing.T, db *gorm.DB) {
	c, old, in := partFixture(t, db)
	require.NoError(t, db.Model(&old).Update("lease_until", old.Cycle).Error)
	next, err := c.Claim("two")
	require.NoError(t, err)
	require.NotNil(t, next)
	_, err = c.FreezePart(old, in)
	require.ErrorIs(t, err, ErrParquetLeaseLost)
	p, err := c.FreezePart(*next, in)
	require.NoError(t, err)
	require.NoError(t, db.Model(next).Update("lease_until", old.Cycle).Error)
	back := firstClaim(t, c)
	require.ErrorIs(t, c.CheckpointPart(*next, *p), ErrParquetLeaseLost)
	require.ErrorIs(t, c.AbandonPart(*next, *p), ErrParquetLeaseLost)
	require.NoError(t, c.CheckpointPart(back, *p))
}

func TestParquetPartOwners(t *testing.T) { checkPartOwners(t, claimDB(t)) }

func TestParquetPartOnce(t *testing.T) {
	c, r, in := partFixture(t, claimDB(t))
	p, err := c.FreezePart(r, in)
	require.NoError(t, err)
	wrong := *p
	wrong.Length++
	require.Error(t, c.CheckpointPart(r, wrong))
	require.NoError(t, c.CheckpointPart(r, *p))
	require.NoError(t, c.CheckpointPart(r, *p))
	var link ParquetResult
	require.NoError(t, c.DB.First(&link).Error)
	require.EqualValues(t, 2, link.Found)
	require.Equal(t, link.Found, link.NewRows)
	require.Zero(t, link.AlreadyPublished)
	var progress ParquetProgress
	require.NoError(t, c.DB.First(&progress).Error)
	require.Zero(t, progress.Seek.compare(in.Last))
	var saved ParquetPart
	require.NoError(t, c.DB.First(&saved).Error)
	require.Equal(t, "VERIFIED", saved.State)
	require.Empty(t, saved.Deltas)
	require.NoError(t, c.CheckpointEmpty(r, in.Window, &in.Last, true))
	require.NoError(t, c.CheckpointPart(r, *p))
	require.Error(t, c.AbandonPart(r, *p))
	_, err = c.FreezePart(r, in)
	require.Error(t, err)
}

func TestParquetAbandonedOrdinal(t *testing.T) {
	c, r, in := partFixture(t, claimDB(t))
	p, err := c.FreezePart(r, in)
	require.NoError(t, err)
	require.NoError(t, c.AbandonPart(r, *p))
	require.Error(t, c.CheckpointPart(r, *p))
	next, err := c.FreezePart(r, in)
	require.NoError(t, err)
	require.Greater(t, next.Ordinal, p.Ordinal)
	require.NotEqual(t, p.ObjectKey, next.ObjectKey)
}

func TestParquetFrozenCursor(t *testing.T) {
	c, r, in := partFixture(t, claimDB(t))
	in.Counts = map[int64]int64{2: 2} // outside this run
	_, err := c.FreezePart(r, in)
	require.Error(t, err)
	in.Counts = map[int64]int64{1: 2}
	p, err := c.FreezePart(r, in)
	require.NoError(t, err)
	_, err = c.FreezePart(r, in)
	require.Error(t, err)
	require.Error(t, c.CheckpointEmpty(r, in.Window, nil, true))
	var progress ParquetProgress
	require.NoError(t, c.DB.First(&progress).Error)
	require.Zero(t, progress.Seek)
	var link ParquetResult
	require.NoError(t, c.DB.First(&link).Error)
	require.Zero(t, link.Found)
	require.NoError(t, c.AbandonPart(r, *p))
	require.NoError(t, c.CheckpointEmpty(r, in.Window, nil, true))
	require.NoError(t, c.DB.First(&progress).Error)
	require.True(t, progress.ScanComplete)
	require.True(t, progress.WindowEnd.Equal(in.Window.End))
}

func checkPartReplay(t *testing.T, db *gorm.DB) {
	c, r, in := partFixture(t, db)
	p, err := c.FreezePart(r, in)
	require.NoError(t, err)
	require.NoError(t, NewParquetPartsSchema().Migrate(db))
	duplicate := *p
	duplicate.State = "ABANDONED"
	requireParquetConflict(t, c.DB, c.DB.Create(&duplicate).Error)
	var got ParquetPart
	require.NoError(t, c.DB.First(&got).Error)
	require.Equal(t, p.ObjectKey, got.ObjectKey)
	require.Equal(t, p.Deltas, got.Deltas)
	require.Equal(t, "FROZEN", got.State)
	require.Equal(t, in.Digest[:], got.SHA256)
	require.NoError(t, c.CheckpointPart(r, got))
}

func TestParquetPartReplay(t *testing.T) {
	require.Equal(t, "20270622000404", Migrations[migrationPosition(t, NewParquetPartsSchema().ID)].ID)
	checkPartReplay(t, claimDB(t))
}

func TestParquetCheckpointSplitRemainder(t *testing.T) {
	c, pin, in := partFixture(t, claimDB(t))
	in.Last.OccurredTime = in.Window.Start.Add(45 * time.Second)
	p, err := c.FreezePart(pin, in)
	require.NoError(t, err)
	require.NoError(t, c.CheckpointPart(pin, *p))
	var r ParquetProgress
	require.NoError(t, c.DB.Take(&r).Error)
	w := MeasurementWindow{ChunkRange: in.Window}
	left, right, ok := w.Halve(&r.Seek)
	require.True(t, ok)
	jump := left.ChunkRange
	jump.Start = r.Seek.OccurredTime.Add(time.Microsecond)
	require.ErrorIs(t, c.CheckpointEmpty(pin, jump, &r.Seek, false), ErrParquetPart)
	wrong := MeasurementKey{r.Seek.OccurredTime, []byte{3}}
	require.ErrorIs(t, c.CheckpointEmpty(pin, left.ChunkRange, &wrong, false), ErrParquetPart)
	require.NoError(t, c.CheckpointEmpty(pin, left.ChunkRange, &r.Seek, false))
	require.True(t, left.Start.Equal(in.Last.OccurredTime))
	require.True(t, left.End.Equal(in.Last.OccurredTime.Add(7500*time.Millisecond)))
	require.NoError(t, c.CheckpointEmpty(pin, right.ChunkRange, nil, true))
}
