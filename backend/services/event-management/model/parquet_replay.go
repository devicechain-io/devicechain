// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"

	"gorm.io/gorm"
)

type PublishedReading struct {
	MeasurementKey
	BatchID int64
}

// One outstanding page per run. Freeze replaces the partial history walk
// with the exact exclusions for regeneration, cleared with the intent.
type ParquetReplay struct {
	Window  ChunkRange
	Source  [32]byte
	After   PartCursor
	Matches []byte
	Skipped []PublishedReading
}

func (c ParquetClaims) SaveReplay(pin ParquetRun, after *MeasurementKey, page ParquetReplay) error {
	return c.partTxn(pin, func(tx *gorm.DB, r *ParquetProgress) error {
		if err := r.canRead(tx, page.Window, after); err != nil {
			return err
		}
		data, err := json.Marshal(page)
		if err != nil {
			return err
		}
		return r.saveProgress(tx, map[string]any{"replay": data})
	})
}

// CheckpointPublished consumes a duplicate-only page, not the rest of the window.
func (c ParquetClaims) CheckpointPublished(pin ParquetRun, window ChunkRange, after *MeasurementKey, skipped []PublishedReading) error {
	return c.partTxn(pin, func(tx *gorm.DB, r *ParquetProgress) error {
		if len(skipped) == 0 {
			return ErrParquetPart
		}
		if err := r.canRead(tx, window, after); err != nil {
			return err
		}
		return r.advancePage(tx, pin.ExportID, window, MeasurementKey{}, skipped)
	})
}

func (r *ParquetProgress) advancePage(tx *gorm.DB, export string, window ChunkRange, last MeasurementKey, skipped []PublishedReading) error {
	values := map[string]any{"window_start": window.Start, "window_end": window.End}
	if len(skipped) > 0 {
		counts := make(map[int64]int64)
		for _, row := range skipped {
			counts[row.BatchID]++
			if len(last.PayloadID) == 0 || row.MeasurementKey.compare(last) > 0 {
				last = row.MeasurementKey
			}
		}
		if err := r.batches(tx, export, counts, "already_published"); err != nil {
			return err
		}
	}
	if len(r.Replay) > 0 {
		values["replay"] = nil
	}
	values["seek_occurred_time"], values["seek_payload_id"] = last.OccurredTime, last.PayloadID
	return r.saveProgress(tx, values)
}
