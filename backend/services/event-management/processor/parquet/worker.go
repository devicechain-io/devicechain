// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetfile"
	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type Worker struct {
	*core.PeriodicTask
	api          *model.Api
	pod          *Pod
	Pressure     func() bool
	Destinations model.ParquetDestinations
	open         func(model.ParquetDestinations, model.ParquetDestination) (*parquetstore.Client, error)
	store        objectStore
}

// retryStep waits two minutes, plus jitter, after every failed turn.
const retryStep = 2

var errRetry = errors.New("Parquet turn deferred")

type export struct {
	*Turn
	model.ParquetClaims
	api     *model.Api
	pin     model.ParquetRun
	store   objectStore
	prefix  string
	markers []model.ParquetMarker
	replay  model.ParquetReplay
}

func (x *export) park(cause error) error {
	var large *model.MeasurementTooLarge
	var invalid *parquetfile.ReadingError
	if errors.Is(cause, ErrHold) || errors.Is(cause, model.ErrParquetPart) || errors.As(cause, &large) || errors.As(cause, &invalid) {
		if err := x.Transition(x.pin, model.ParquetRunHold, nil, "CONFLICT"); err != nil {
			return err
		}
		return ErrHold
	}
	now, err := rdb.WallNow(x.DB, time.Now)
	if err != nil {
		return err
	}
	// Epoch also counts healthy turns, so it cannot serve as a failure step.
	retry := now.UTC().Add(RetryDelay(retryStep, rand.Float64()))
	if err := x.Transition(x.pin, model.ParquetRunActive, &retry, "TRANSIENT"); err != nil {
		return err
	}
	return cause
}

func (x *export) loadMarkers() error {
	var loaded []model.ParquetMarker
	var after *int64
	for {
		var ids []int64
		err := x.State(func(context.Context) error {
			return x.pin.BatchPage(x.DB, after).Pluck("batch_id", &ids).Error
		})
		if err != nil {
			return err
		}
		err = rdb.ForEachKeyBatch(ids, func(batch []int64) error {
			return x.State(func(context.Context) error {
				var markers []model.ParquetMarker
				q := x.DB.Where("tenant_id = ? AND export_id = ?", x.tenant, x.pin.ExportID)
				if err := model.ParquetBatchKeys(q, batch).Order("batch_id").Find(&markers).Error; err != nil {
					return err
				}
				if len(markers) != len(batch) {
					return ErrHold
				}
				loaded = append(loaded, markers...)
				return nil
			})
		})
		if err != nil {
			return err
		}
		if len(ids) < rdb.KeyBatchSize {
			break
		}
		after = &ids[len(ids)-1]
	}
	if len(loaded) == 0 {
		return ErrHold
	}
	x.markers = loaded
	return nil
}

func (x *export) runDB() *gorm.DB {
	return x.DB.Where("tenant_id = ? AND run_id = ?", x.tenant, x.pin.RunID)
}

// Pages are detached before yield. Keep only batch IDs until the encoder
// reports the accepted prefix, which may end in the middle of a page.
func (x *export) encode(win model.MeasurementWindow, after *model.MeasurementKey, frozen *model.ParquetPart) (parquetfile.Part, map[int64]int64, error) {
	var batches []int64
	skipped := x.replay.Skipped
	deadline, _ := x.ctx.Deadline()
	part, err := parquetfile.EncodePart(func(yield func([]model.ParquetMeasurement, error) bool) {
		var pending []model.MeasurementWindow
		for {
			limit := 2000
			if frozen != nil {
				left := int(frozen.RowCount) - len(batches)
				if left == 0 {
					return
				}
				limit = min(limit, left+len(skipped))
			} else if len(batches) > 0 && time.Until(deadline) < partReserve {
				return
			}
			var rows []model.ParquetMeasurement
			err := x.Read(func(ctx context.Context) (err error) {
				rows, err = x.api.ReadMeasurementPage(ctx, win, after, limit, parquetfile.MaxPartBytes)
				return err
			})
			if x.ctx.Err() != nil || time.Until(deadline) <= 0 {
				err = ErrYield
			}
			if frozen != nil && errors.Is(err, model.ErrMeasurementTimeout) {
				// Replay both halves into one encoder, left first, preserving
				// the strict seek only on the unread left edge.
				if left, right, ok := win.Halve(after); ok {
					pending = append(pending, right)
					win = left
					continue
				}
			}
			if err != nil {
				yield(nil, err)
				return
			}
			// The next page starts after the last row read, kept or skipped.
			var end model.MeasurementKey
			if len(rows) > 0 {
				end = rows[len(rows)-1].MeasurementKey
			}
			if frozen == nil {
				// A page that skipped rows closes this part, so the list of
				// skipped rows stays bounded by one page.
				rows, err = x.filterPage(rows, win.ChunkRange, after, &x.replay, len(batches) > 0)
				if err != nil {
					yield(nil, err)
					return
				}
			} else {
				rows = slices.DeleteFunc(rows, func(row model.ParquetMeasurement) bool {
					for len(skipped) > 0 && row.CompareKey(skipped[0].MeasurementKey) > 0 {
						skipped = skipped[1:]
					}
					return len(skipped) > 0 && row.CompareKey(skipped[0].MeasurementKey) == 0
				})
				if len(end.PayloadID) > 0 && len(rows) == 0 {
					after = &end
					continue
				}
			}
			for i, r := range rows {
				if frozen != nil && r.OccurredTime.Equal(frozen.Last.OccurredTime) && bytes.Compare(r.PayloadID, frozen.Last.PayloadID) > 0 {
					rows = rows[:i]
					break
				}
				batches = append(batches, r.BatchID)
			}
			if len(rows) == 0 {
				if len(pending) == 0 {
					return
				}
				last := len(pending) - 1
				win, after = pending[last], nil
				pending = pending[:last]
				continue
			}
			if !yield(rows, nil) || frozen == nil && len(x.replay.Skipped) > 0 {
				return
			}
			after = &end
		}
	})
	if err != nil {
		return part, nil, err
	}
	if frozen == nil && part.Count > 0 && part.Count < len(batches) {
		x.replay.Skipped = slices.DeleteFunc(x.replay.Skipped, func(row model.PublishedReading) bool {
			return row.CompareKey(part.Last) > 0
		})
	}
	counts := make(map[int64]int64)
	for _, id := range batches[:part.Count] {
		counts[id]++
	}
	return part, counts, nil
}

func (x *export) deliverPart(p model.ParquetPart, data []byte) error {
	if p.RowCount <= 0 || p.EncoderVersion != strconv.Itoa(parquetfile.EncoderVersion) {
		return errRetry
	}
	err := x.Deliver(x.store, x.prefix+p.ObjectKey, p.Length, p.SHA256, func(context.Context) ([]byte, bool, error) {
		if data != nil {
			return data, false, nil
		}
		bounds := model.ChunkRange{Start: p.WindowStart, End: p.Last.OccurredTime.Add(time.Microsecond)}
		windows, err := model.PlanWindows(x.markers, []model.ChunkRange{bounds})
		if err != nil || len(windows) != 1 {
			return nil, false, ErrHold
		}
		after := p.After
		if after != nil && len(after.PayloadID) == 0 {
			after = nil
		}
		part, _, err := x.encode(windows[0], after, &p)
		return part.Data, int64(part.Count) < p.RowCount, err
	})
	if errors.Is(err, ErrSourceLost) {
		return x.AbandonPart(x.pin, p)
	}
	if err != nil {
		return err
	}
	return x.CheckpointPart(x.pin, p)
}

func (x *export) publish(p model.ParquetProgress) error {
	if p.RootKey == "" {
		if err := x.Read(func(ctx context.Context) error { return x.api.BalanceParquet(ctx, x.pin) }); err != nil {
			return err
		}
	}
	for {
		root, index, err := x.FreezeRoot(x.pin, parquetfile.EncoderVersion)
		if errors.Is(err, model.ErrParquetBalanceConflict) {
			return ErrHold
		}
		if err != nil {
			return err
		}
		if index == nil {
			err := x.Deliver(x.store, x.prefix+root.RootKey, root.RootLength, root.RootSHA256,
				func(context.Context) ([]byte, bool, error) { return root.RootBytes, false, nil })
			if err != nil {
				return err
			}
			err = x.Settle(x.pin, root.RootKey, sha256.Sum256(root.RootBytes), root.RootLength)
			if errors.Is(err, model.ErrParquetBalanceConflict) {
				return ErrHold
			}
			return err
		}
		sum := sha256.Sum256(index.Data)
		if err := x.Deliver(x.store, x.prefix+index.Key, int64(len(index.Data)), sum[:],
			func(context.Context) ([]byte, bool, error) { return index.Data, false, nil }); err != nil {
			return err
		}
		if err := x.CheckpointIndex(x.pin, *index); err != nil {
			return err
		}
	}
}
