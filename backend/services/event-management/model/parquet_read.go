// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// ChunkRange and all windows are [Start, End) at PostgreSQL precision.
type ChunkRange struct{ Start, End time.Time }

func (api *Api) MeasurementChunks(ctx context.Context) ([]ChunkRange, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var chunks []ChunkRange
	err := api.RDB.DB(ctx).Raw(`SELECT range_start AS "start", range_end AS "end"
		FROM timescaledb_information.chunks WHERE hypertable_schema = 'event-management'
		AND hypertable_name = 'measurement_events' ORDER BY range_start`).Scan(&chunks).Error
	return chunks, err
}

type MeasurementWindow struct {
	ChunkRange
	tenant  string
	markers []ParquetMarker
}

// PlanWindows takes the frozen membership of one run. Keep one shared copy,
// not a batch list per day per marker. Only visit days inside existing chunks.
func PlanWindows(markers []ParquetMarker, chunks []ChunkRange) ([]MeasurementWindow, error) {
	if len(markers) == 0 {
		return nil, nil
	}
	if len(markers) > 100_000 {
		return nil, errors.New("too many Parquet markers")
	}
	markers = slices.Clone(markers)
	slices.SortFunc(markers, func(a, b ParquetMarker) int { return a.Earliest.Compare(b.Earliest) })
	var spans []MeasurementWindow
	for pos, m := range markers {
		if m.TenantId != markers[0].TenantId || m.ExportID != markers[0].ExportID || m.Latest.Before(m.Earliest) {
			return nil, errors.New("inconsistent Parquet markers")
		}
		end := m.Latest.UTC().Add(time.Microsecond)
		if n := len(spans); n > 0 && m.Earliest.Before(spans[n-1].End) {
			if end.After(spans[n-1].End) {
				spans[n-1].End = end
			}
		} else {
			spans = append(spans, MeasurementWindow{ChunkRange{m.Earliest.UTC(), end}, m.TenantId, markers[pos:pos]})
		}
		// A sparse run can have 100k disjoint spans. Each page only
		// needs to filter the markers belonging to its own span.
		last := &spans[len(spans)-1]
		last.markers = last.markers[:len(last.markers)+1]
	}
	chunks = slices.Clone(chunks)
	slices.SortFunc(chunks, func(a, b ChunkRange) int { return a.Start.Compare(b.Start) })
	var out []MeasurementWindow
	i := 0
	for j, chunk := range chunks {
		if !chunk.Start.Before(chunk.End) || j > 0 && chunk.Start.Before(chunks[j-1].End) {
			return nil, errors.New("invalid measurement chunk ranges")
		}
		for i < len(spans) && spans[i].Start.Before(chunk.End) {
			span := spans[i]
			start, stop := span.Start, span.End
			if start.Before(chunk.Start) {
				start = chunk.Start.UTC()
			}
			if stop.After(chunk.End) {
				stop = chunk.End.UTC()
			}
			for start.Before(stop) {
				end := usageDayStart(start).Add(24 * time.Hour)
				if end.After(stop) {
					end = stop
				}
				span.ChunkRange = ChunkRange{start, end}
				out = append(out, span)
				start = end
			}
			if spans[i].End.After(chunk.End) {
				break
			}
			i++
		}
	}
	return out, nil
}

func (w MeasurementWindow) batches() []int64 {
	var ids []int64
	for _, m := range w.markers {
		if !m.Earliest.Before(w.End) {
			break
		}
		if !m.Latest.Before(w.Start) {
			ids = append(ids, m.BatchID)
		}
	}
	return ids
}

// Halve splits the unread suffix. Pass the same strict seek to the left
// read (including ties at its start) and nil to the right read.
func (w MeasurementWindow) Halve(after *MeasurementKey) (left, right MeasurementWindow, ok bool) {
	if after != nil {
		if after.OccurredTime.Before(w.Start) || !after.OccurredTime.Before(w.End) || len(after.PayloadID) == 0 {
			return w, w, false
		}
		w.Start = after.OccurredTime
	}
	mid := w.Start.Add(w.End.Sub(w.Start) / 2).Truncate(time.Microsecond)
	if !mid.After(w.Start) {
		return w, w, false
	}
	left, right = w, w
	left.End, right.Start = mid, mid
	return left, right, true
}

type MeasurementKey struct {
	OccurredTime time.Time
	PayloadID    []byte
}

func (k MeasurementKey) compare(other MeasurementKey) int {
	if c := k.OccurredTime.Compare(other.OccurredTime); c != 0 {
		return c
	}
	return bytes.Compare(k.PayloadID, other.PayloadID)
}

type ParquetMeasurement struct {
	MeasurementKey `gorm:"embedded"`
	BatchID        int64
	TenantID       string
	EventID        []byte
	DeviceToken    string
	EventType      int64
	Name           string
	Value          *string
	TextValue      *string
	Classifier     *int64
	Unit           *string
	DataType       *string
}

type MeasurementTooLarge struct {
	MeasurementKey
	Size int64
}

func (e *MeasurementTooLarge) Error() string {
	return fmt.Sprintf("measurement %v/%x needs %d bytes", e.OccurredTime, e.PayloadID, e.Size)
}

var (
	ErrMeasurementTimeout = errors.New("measurement page timed out")
	errMeasurementChanged = errors.New("measurement prefix changed in snapshot")
)

// Projected bytes: four 8-byte fields (time, event type, classifier, batch)
// plus actual binary and UTF-8 lengths, including the exact decimal spelling.
// This bounds transfer of readings, not decompression, sort work or Go RSS.
const measurementSizes = `occurred_time, payload_id, batch_id,
	CAST(32 AS bigint) + octet_length(tenant_id) + octet_length(payload_id) + octet_length(event_id)
	+ octet_length(device_token) + octet_length(name) + coalesce(octet_length(CAST(value AS text)),0)
	+ coalesce(octet_length(text_value),0) + coalesce(octet_length(unit),0)
	+ coalesce(octet_length(data_type),0) AS size`

const measurementValues = `occurred_time, payload_id, batch_id, tenant_id, event_id, device_token,
	event_type, name, CAST(value AS text) AS value, text_value, classifier, unit, data_type`

type measurementSize struct {
	MeasurementKey `gorm:"embedded"`
	BatchID        int64
	Size           int64
}

// ReadMeasurementPage returns a strict prefix. Resume only from the last
// successful row. An empty page exhausts this window in this snapshot.
// FindKeysetPage uses the model's default descending order and a lookahead;
// here both projections need the same ascending seek and a global byte cut.
func (api *Api) ReadMeasurementPage(ctx context.Context, w MeasurementWindow, after *MeasurementKey, limit int, budget int64) ([]ParquetMeasurement, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant != w.tenant {
		return nil, core.ErrNoTenant
	}
	if limit <= 0 || limit > 2000 || budget <= 0 || !w.Start.Before(w.End) {
		return nil, errors.New("invalid measurement page bounds")
	}
	var page []ParquetMeasurement
	opts := rdb.SnapshotOptions{StatementTimeout: 2 * time.Second}
	err := api.RDB.ReadSnapshot(core.WithoutSystemContext(ctx), opts, func(_ context.Context, tx *gorm.DB) error {
		query := func(columns string, ids []int64, through *MeasurementKey, n int, dest any) error {
			q := tx.Model(&MeasurementEvent{}).Select(columns).
				Where("tenant_id = ?", tenant).Where("batch_id IN ?", ids).
				Where("occurred_time >= ? AND occurred_time < ?", w.Start, w.End)
			if after != nil {
				// The plain bound lets the planner skip chunks; the row comparison alone does not.
				q = q.Where("occurred_time >= ?", after.OccurredTime).
					Where("(occurred_time, payload_id) > (?, ?)", after.OccurredTime, after.PayloadID)
			}
			if through != nil {
				q = q.Where("(occurred_time, payload_id) <= (?, ?)", through.OccurredTime, through.PayloadID)
			}
			return q.Order("occurred_time, payload_id").Limit(n).Find(dest).Error
		}

		// Only the first limit keys of any batch can enter the global prefix.
		// Retain at most two such lists even for a 100k-marker run.
		var keys []measurementSize
		err := rdb.ForEachKeyBatch(w.batches(), func(ids []int64) error {
			var part []measurementSize
			if err := query(measurementSizes, ids, nil, limit, &part); err != nil {
				return err
			}
			keys = append(keys, part...)
			slices.SortFunc(keys, func(a, b measurementSize) int { return a.compare(b.MeasurementKey) })
			keys = keys[:min(limit, len(keys))]
			return nil
		})
		if err != nil || len(keys) == 0 {
			return err
		}
		var batches []int64
		for _, k := range keys {
			if k.Size > budget {
				if len(batches) == 0 {
					return &MeasurementTooLarge{k.MeasurementKey, k.Size}
				}
				break
			}
			budget -= k.Size
			batches = append(batches, k.BatchID)
		}
		last := keys[len(batches)-1].MeasurementKey
		page, err = rdb.LoadByKeyBatches(batches, func(ids []int64) ([]ParquetMeasurement, error) {
			var part []ParquetMeasurement
			err := query(measurementValues, ids, &last, len(batches), &part)
			return part, err
		})
		if err != nil {
			return err
		}
		slices.SortFunc(page, func(a, b ParquetMeasurement) int { return a.compare(b.MeasurementKey) })
		if len(page) != len(batches) {
			return errMeasurementChanged
		}
		return nil
	})
	if err != nil {
		if rdb.IsStatementCanceled(err) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: %w", ErrMeasurementTimeout, err)
		}
		return nil, err
	}
	return page, nil
}
