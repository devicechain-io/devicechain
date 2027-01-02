// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

var ErrParquetPart = errors.New("invalid Parquet part or progress")

// Narrow projections keep the claim and marker insert shapes compatible.
type ParquetProgress struct {
	TenantId                           string `gorm:"primaryKey"`
	RunID                              string `gorm:"primaryKey"`
	WindowStart, WindowEnd             time.Time
	Seek                               MeasurementKey `gorm:"embedded;embeddedPrefix:seek_"`
	ScanComplete                       bool
	NextOrdinal                        int64
	EncoderVersion                     string
	RootKey                            string
	RootBytes                          []byte
	Replay                             []byte
	RootSHA256                         []byte `gorm:"column:root_sha256"`
	RootLength, MarkerCount            int64
	NewRows, AlreadyPublished, Missing int64
}

type ParquetResult struct {
	ParquetRunMarker                 `gorm:"embedded"`
	Found, NewRows, AlreadyPublished int64
}

func (ParquetProgress) TableName(n schema.Namer) string { return n.TableName("parquet_runs") }
func (ParquetResult) TableName(n schema.Namer) string   { return n.TableName("parquet_run_markers") }

type PartInput struct {
	Window         ChunkRange
	After          *MeasurementKey
	First, Last    MeasurementKey
	EncoderVersion string
	Length         int64
	Digest         [sha256.Size]byte
	Counts         map[int64]int64
	Skipped        []PublishedReading
}

type ParquetPart struct {
	TenantId                  string `gorm:"primaryKey"`
	RunID                     string `gorm:"primaryKey"`
	Kind                      string `gorm:"primaryKey"`
	Ordinal                   int64  `gorm:"primaryKey;autoIncrement:false"`
	State                     string
	Day                       time.Time
	WindowStart, WindowEnd    time.Time
	After                     *MeasurementKey `gorm:"embedded;embeddedPrefix:after_"`
	First                     MeasurementKey  `gorm:"embedded;embeddedPrefix:first_"`
	Last                      MeasurementKey  `gorm:"embedded;embeddedPrefix:last_"`
	EncoderVersion, ObjectKey string
	Length                    int64
	SHA256                    []byte `gorm:"column:sha256"`
	RowCount                  int64
	Deltas                    []byte
}

func (ParquetPart) AuditExempt() bool { return true }

// Serialize every decision with takeover. Only return a sendable intent
// after commit, including the lease check after the last blocking statement.
func (c ParquetClaims) partTxn(pin ParquetRun, fn func(*gorm.DB, *ParquetProgress) error) error {
	// A nested transaction could release a savepoint before the caller commits.
	if _, nested := c.DB.Statement.ConnPool.(gorm.TxCommitter); nested {
		return ErrParquetPart
	}
	return c.locked(&pin, func(tx *gorm.DB, _ ParquetJob, run *ParquetRun, _ time.Time) error {
		var progress ParquetProgress
		if err := tx.Where("tenant_id = ? AND run_id = ?", run.TenantId, run.RunID).Take(&progress).Error; err != nil {
			return err
		}
		if progress.RootKey != "" {
			return ErrParquetPart
		}
		return fn(tx, &progress)
	})
}

func (r *ParquetProgress) saveProgress(tx *gorm.DB, values map[string]any) error {
	return wroteOne(tx.Model(r).Updates(values))
}

// wroteOne keeps a database error, which can be retried, apart from a wrong part.
func wroteOne(res *gorm.DB) error {
	if res.Error == nil && res.RowsAffected != 1 {
		return ErrParquetPart
	}
	return res.Error
}

// A split can shorten a window. Only an exhausted window permits a jump.
func (r ParquetProgress) canRead(tx *gorm.DB, w ChunkRange, after *MeasurementKey) error {
	if r.ScanComplete || !w.Start.Before(w.End) || !w.Start.Equal(w.Start.Truncate(time.Microsecond)) || !w.End.Equal(w.End.Truncate(time.Microsecond)) {
		return ErrParquetPart
	}
	if after == nil {
		if w.Start.Before(r.WindowEnd) || len(r.Seek.PayloadID) != 0 {
			return ErrParquetPart
		}
	} else if len(r.Seek.PayloadID) == 0 || after.compare(r.Seek) != 0 ||
		w.Start.Before(r.WindowStart) || w.Start.After(r.Seek.OccurredTime) ||
		w.End.After(r.WindowEnd) || !r.Seek.OccurredTime.Before(w.End) {
		return ErrParquetPart
	}
	return r.noFrozenPart(tx)
}

func (r ParquetProgress) noFrozenPart(tx *gorm.DB) error {
	var pending ParquetPart
	res := tx.Where("tenant_id = ? AND run_id = ? AND state = 'FROZEN'", r.TenantId, r.RunID).Limit(1).Find(&pending)
	if res.RowsAffected != 0 {
		return ErrParquetPart
	}
	return res.Error
}

// Check membership before freezing. Group equal increments
// (usually one) so a page spanning many batches needs bounded statements.
func (r ParquetProgress) batches(tx *gorm.DB, export string, counts map[int64]int64, column string) error {
	groups := make(map[int64][]int64)
	for id, n := range counts {
		groups[n] = append(groups[n], id)
	}
	for n, ids := range groups {
		err := rdb.ForEachKeyBatch(ids, func(batch []int64) error {
			q := tx.Model(&ParquetResult{}).Where("tenant_id = ? AND export_id = ? AND run_id = ? AND batch_id IN ?", r.TenantId, export, r.RunID, batch)
			var affected int64
			if column != "" {
				res := q.Updates(map[string]any{"found": gorm.Expr("found + ?", n), column: gorm.Expr(column+" + ?", n)})
				if res.Error != nil {
					return res.Error
				}
				affected = res.RowsAffected
			} else if err := q.Count(&affected).Error; err != nil {
				return err
			}
			if affected != int64(len(batch)) {
				return ErrParquetPart
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// FreezePart returns a key relative to the pinned export prefix. A lost
// reply requires reloading the frozen row before any object operation.
func (c ParquetClaims) FreezePart(pin ParquetRun, in PartInput) (*ParquetPart, error) {
	var p ParquetPart
	err := c.partTxn(pin, func(tx *gorm.DB, r *ParquetProgress) error {
		if err := r.canRead(tx, in.Window, in.After); err != nil {
			return err
		}
		day := usageDayStart(in.First.OccurredTime)
		if len(in.First.PayloadID) == 0 || len(in.Last.PayloadID) == 0 || in.First.compare(in.Last) > 0 ||
			in.First.OccurredTime.Before(in.Window.Start) || !in.Last.OccurredTime.Before(in.Window.End) ||
			!usageDayStart(in.Last.OccurredTime).Equal(day) ||
			in.First.OccurredTime.Nanosecond()%1000 != 0 || in.Last.OccurredTime.Nanosecond()%1000 != 0 ||
			in.After != nil && in.After.compare(in.First) >= 0 ||
			in.Length <= 0 || in.EncoderVersion == "" || r.EncoderVersion != "" && r.EncoderVersion != in.EncoderVersion ||
			len(in.Counts) == 0 || in.Digest == [sha256.Size]byte{} {
			return ErrParquetPart
		}
		var rows int64
		for _, n := range in.Counts {
			if n <= 0 || rows+n <= rows {
				return ErrParquetPart
			}
			rows += n
		}
		if err := r.batches(tx, pin.ExportID, in.Counts, ""); err != nil {
			return err
		}
		deltas, err := json.Marshal(in.Counts)
		if err != nil {
			return err
		}
		r.NextOrdinal++
		p = ParquetPart{TenantId: r.TenantId, RunID: r.RunID, Kind: "DATA", Ordinal: r.NextOrdinal, State: "FROZEN",
			Day: day, WindowStart: in.Window.Start, WindowEnd: in.Window.End, After: in.After, First: in.First, Last: in.Last,
			EncoderVersion: in.EncoderVersion, Length: in.Length, SHA256: in.Digest[:], RowCount: rows, Deltas: deltas}
		p.ObjectKey = fmt.Sprintf("measurements/v1/day=%s/%s/%d-%x.parquet", day.Format(time.DateOnly), r.RunID, p.Ordinal, in.Digest)
		if err := wroteOne(tx.Create(&p)); err != nil {
			return err
		}
		values := map[string]any{"next_ordinal": r.NextOrdinal, "encoder_version": p.EncoderVersion}
		if len(in.Skipped) > 0 || len(r.Replay) > 0 {
			values["replay"], err = json.Marshal(ParquetReplay{Skipped: in.Skipped})
			if err != nil {
				return err
			}
		}
		return r.saveProgress(tx, values)
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// CheckpointPart requires a verified GET. Trust only the stored interval
// and counts, even when the current owner also froze the bytes.
func (c ParquetClaims) CheckpointPart(pin ParquetRun, part ParquetPart) error {
	return c.finishPart(pin, part, "VERIFIED")
}

// AbandonPart requires authoritative absence and proven source loss.
func (c ParquetClaims) AbandonPart(pin ParquetRun, part ParquetPart) error {
	return c.finishPart(pin, part, "ABANDONED")
}

func (c ParquetClaims) finishPart(pin ParquetRun, part ParquetPart, state string) error {
	return c.partTxn(pin, func(tx *gorm.DB, r *ParquetProgress) error {
		var p ParquetPart
		if err := tx.Where("tenant_id = ? AND run_id = ? AND kind = 'DATA' AND ordinal = ?", r.TenantId, r.RunID, part.Ordinal).Take(&p).Error; err != nil {
			return err
		}
		if part.TenantId != r.TenantId || part.RunID != r.RunID || part.Kind != p.Kind ||
			p.ObjectKey != part.ObjectKey || p.Length != part.Length || !slices.Equal(p.SHA256, part.SHA256) {
			return ErrParquetPart
		}
		if p.State == state {
			return nil
		}
		if r.ScanComplete || p.State != "FROZEN" || p.Ordinal != r.NextOrdinal {
			return ErrParquetPart
		}
		var replay ParquetReplay
		if len(r.Replay) > 0 {
			if json.Unmarshal(r.Replay, &replay) != nil || replay.Matches != nil {
				return ErrParquetPart
			}
			if state != "VERIFIED" {
				if err := r.saveProgress(tx, map[string]any{"replay": nil}); err != nil {
					return err
				}
			}
		}
		if state == "VERIFIED" {
			var counts map[int64]int64
			if json.Unmarshal(p.Deltas, &counts) != nil || len(counts) == 0 {
				return ErrParquetPart
			}
			if err := r.batches(tx, pin.ExportID, counts, "new_rows"); err != nil {
				return err
			}
			if err := r.advancePage(tx, pin.ExportID, ChunkRange{p.WindowStart, p.WindowEnd}, p.Last, replay.Skipped); err != nil {
				return err
			}
		}
		return wroteOne(tx.Model(&p).Where("state = 'FROZEN'").Updates(map[string]any{"state": state, "deltas": nil}))
	})
}

// CheckpointEmpty consumes the remainder of a window after an empty read.
func (c ParquetClaims) CheckpointEmpty(pin ParquetRun, window ChunkRange, after *MeasurementKey, done bool) error {
	return c.partTxn(pin, func(tx *gorm.DB, r *ParquetProgress) error {
		if err := r.canRead(tx, window, after); err != nil {
			return err
		}
		values := map[string]any{"window_start": window.Start, "window_end": window.End,
			"seek_occurred_time": nil, "seek_payload_id": nil, "scan_complete": done}
		if len(r.Replay) > 0 { // retention emptied the page it was about
			values["replay"] = nil
		}
		return r.saveProgress(tx, values)
	})
}
