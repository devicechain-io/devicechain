// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetfile"
	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
)

const (
	unknown byte = iota
	exported
)

type receiptPage = model.ParquetReplay

// receipts takes a strict ReadMeasurementPage and a zero page. Only nil
// makes unknown final. On ErrYield the caller can resume with the same
// candidates, matches and cursor. Commit those together under the lease.
//
// For 2,000 rows the cost is one GET per overlapping file, unbounded over
// history (60 attempts or 64 MiB per turn). No overlap costs one SELECT
// and zero GETs. Only descriptors survive the read checkout.
func (x *export) receipts(rows []model.ParquetMeasurement, page *receiptPage) error {
	if len(rows) == 0 {
		return nil
	}
	if page.Matches == nil {
		page.Matches = make([]byte, len(rows))
	}
	if len(page.Matches) != len(rows) {
		return ErrHold
	}
	deadline, _ := x.ctx.Deadline()
	start := page.After
	first, last := rows[0].MeasurementKey, rows[len(rows)-1].MeasurementKey
	for {
		var parts []model.ParquetPart
		err := x.Read(func(context.Context) (err error) {
			parts, err = x.PublishedParts(x.pin, first, last, page.After, model.MaxReceiptParts)
			return err
		})
		if err != nil {
			return err
		}
		for _, part := range parts {
			if page.After != start && time.Until(deadline) < partReserve {
				return ErrYield
			}
			// A page of late readings can span days. Fetch only a file whose
			// range really holds one of its keys.
			i, _ := slices.BinarySearchFunc(rows, part.First, model.ParquetMeasurement.CompareKey)
			if i < len(rows) && rows[i].CompareKey(part.Last) <= 0 {
				if err := x.readReceipt(part, rows, page.Matches); err != nil {
					return err
				}
			}
			page.After = model.PartCursor{Ordinal: part.Ordinal, RunID: part.RunID}
		}
		if len(parts) < model.MaxReceiptParts {
			return nil
		}
	}
}

func (x *export) readReceipt(p model.ParquetPart, rows []model.ParquetMeasurement, matches []byte) error {
	if p.ObjectKey == "" || p.RowCount <= 0 {
		return ErrHold
	}
	data, err := x.verifiedGet(x.store, x.prefix+p.ObjectKey, p.Length, p.SHA256)
	if err == parquetstore.ErrNotFound {
		return ErrHold
	}
	if err != nil {
		return err
	}
	// A turn can expire mid-file. Publish matches only at a file boundary.
	next := slices.Clone(matches)
	var count int64
	var prev model.ParquetMeasurement
	for m, err := range parquetfile.ReadPart(bytes.NewReader(data), p.Length) {
		if err != nil || m.TenantID != x.pin.TenantId {
			return ErrHold
		}
		if (count == 0 && m.CompareKey(p.First) != 0) || (count > 0 && m.CompareKey(prev.MeasurementKey) <= 0) {
			return ErrHold
		}
		count++
		prev = m
		if count%256 == 0 {
			if err := x.ready(); err != nil {
				return err
			}
		}
		// The key alone decides. A reading sent again after its stored copy
		// expired can carry a newly calculated value: the first export stands.
		if i, found := slices.BinarySearchFunc(rows, m.MeasurementKey, model.ParquetMeasurement.CompareKey); found {
			next[i] = exported
		}
	}
	if count != p.RowCount || prev.CompareKey(p.Last) != 0 {
		return ErrHold
	}
	if err := x.ready(); err != nil {
		return err
	}
	copy(matches, next)
	return nil
}

// filterPage resumes the saved history walk only for the identical page.
// When retention has removed a row since, it walks the history again.
func (x *export) filterPage(rows []model.ParquetMeasurement, win model.ChunkRange, after *model.MeasurementKey, replay *model.ParquetReplay, prefix bool) ([]model.ParquetMeasurement, error) {
	if replay.Matches != nil {
		sum, err := pageDigest(rows)
		if err != nil {
			return nil, err
		}
		if sum != replay.Source {
			*replay = model.ParquetReplay{}
		}
	}
	err := x.receipts(rows, replay)
	if err != nil {
		// Commit the fresh prefix first so the saved seek identifies this
		// page independently of the next owner's encoder and time budget.
		if prefix && errors.Is(err, ErrYield) {
			return nil, nil
		}
		if !prefix && replay.After.Ordinal > 0 && !errors.Is(err, ErrHold) {
			replay.Window = win
			sum, errHash := pageDigest(rows)
			if errHash != nil {
				return nil, errHash
			}
			replay.Source = sum
			if saveErr := x.State(func(context.Context) error {
				return x.SaveReplay(x.pin, after, *replay)
			}); saveErr != nil {
				return nil, saveErr
			}
		}
		return nil, err
	}
	out := rows[:0]
	for i, row := range rows {
		if replay.Matches[i] == unknown {
			out = append(out, row)
		} else {
			replay.Skipped = append(replay.Skipped, model.PublishedReading{MeasurementKey: row.MeasurementKey, BatchID: row.BatchID})
		}
	}
	replay.Matches, replay.After = nil, model.PartCursor{}
	return out, nil
}

func pageDigest(rows []model.ParquetMeasurement) ([sha256.Size]byte, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for i := range rows {
		if err := enc.Encode(&rows[i]); err != nil {
			return [sha256.Size]byte{}, err
		}
	}
	return [sha256.Size]byte(h.Sum(nil)), nil
}
