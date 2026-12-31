// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"time"

	pm "github.com/devicechain-io/dc-event-management/internal/parquetmanifest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

func manifestTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000Z") }

func manifestKey(k MeasurementKey) string {
	return fmt.Sprintf("%s/%x", manifestTime(k.OccurredTime), k.PayloadID)
}

// A completed scan seals the data prefix. A credential rotation can still
// advance generation under the job lock. Export revision is independent.
func rootInputs(tx *gorm.DB, pin ParquetRun, progress ParquetProgress, emptyEncoder int) (pm.Run, error) {
	var d ParquetDestination
	err := tx.Select("generation").Where("tenant_id = ? AND destination_id = ? AND incarnation = ?",
		pin.TenantId, pin.DestinationID, pin.Incarnation).Take(&d).Error
	if err != nil {
		return pm.Run{}, err
	}
	encoder := int64(emptyEncoder)
	if progress.EncoderVersion != "" {
		encoder, err = strconv.ParseInt(progress.EncoderVersion, 10, 64)
		if err != nil || strconv.FormatInt(encoder, 10) != progress.EncoderVersion {
			return pm.Run{}, ErrParquetPart
		}
	}
	if !progress.ScanComplete || encoder <= 0 {
		return pm.Run{}, ErrParquetPart
	}
	r := pm.Run{Incarnation: strconv.FormatInt(pin.Incarnation.UnixMicro(), 10), ExportID: pin.ExportID,
		DestinationID: pin.DestinationID, Generation: pm.Int(d.Generation), RunID: pin.RunID,
		Cycle: manifestTime(pin.Cycle), Part: pm.Int(pin.Part), Encoder: pm.Int(encoder)}
	if err := rootBatches(tx, pin, &r); err != nil {
		return pm.Run{}, err
	}
	var after int64 = -1
	for {
		var parts []ParquetPart
		err := tx.Where("tenant_id = ? AND run_id = ? AND kind = 'DATA' AND ordinal > ?", pin.TenantId, pin.RunID, after).
			Order("ordinal").Limit(rdb.KeyBatchSize).Find(&parts).Error
		if err != nil {
			return pm.Run{}, err
		}
		for _, p := range parts {
			after = p.Ordinal
			if p.State == "ABANDONED" {
				continue
			}
			if p.State != "VERIFIED" || p.Ordinal <= 0 || p.EncoderVersion != progress.EncoderVersion {
				return pm.Run{}, ErrParquetPart
			}
			r.Files = append(r.Files, pm.File{Ordinal: pm.Int(p.Ordinal), Key: p.ObjectKey,
				Day: p.Day.Format(time.DateOnly), First: manifestKey(p.First), Last: manifestKey(p.Last),
				Rows: pm.Int(p.RowCount), Bytes: pm.Int(p.Length), SHA256: fmt.Sprintf("%x", p.SHA256)})
			r.TotalBytes += pm.Int(p.Length)
		}
		if len(parts) < rdb.KeyBatchSize {
			return r, nil
		}
	}
}

func rootBatches(tx *gorm.DB, pin ParquetRun, r *pm.Run) error {
	var after int64
	var used int64
	for {
		var links []ParquetResult
		q := tx.Where("tenant_id = ? AND export_id = ? AND run_id = ? AND batch_id > ?", pin.TenantId, pin.ExportID, pin.RunID, after)
		if err := q.Order("batch_id").Limit(rdb.KeyBatchSize).Find(&links).Error; err != nil {
			return err
		}
		if len(links) == 0 {
			break
		}
		ids := make([]int64, len(links))
		for i, l := range links {
			ids[i] = l.BatchID
		}
		var markers []ParquetMarker
		var gaps []ParquetGap
		m := tx.Where("tenant_id = ? AND export_id = ?", pin.TenantId, pin.ExportID).Order("batch_id")
		if err := rdb.FindByKeys(m, &markers, "batch_id", ids); err != nil {
			return err
		}
		if len(markers) != len(ids) {
			return ErrParquetBalanceConflict
		}
		g := tx.Where("tenant_id = ? AND run_id = ?", pin.TenantId, pin.RunID)
		if err := rdb.FindByKeys(g, &gaps, "batch_id", ids); err != nil {
			return err
		}
		saved := make(map[int64]ParquetGap, len(gaps))
		for _, gap := range gaps {
			saved[gap.BatchID] = gap
		}
		for i, link := range links {
			marker := markers[i]
			gap, present := saved[link.BatchID]
			if link.ExportID != pin.ExportID || marker.BatchID != link.BatchID || marker.Count <= 0 ||
				link.Found < 0 || link.Found > marker.Count || link.NewRows < 0 || link.NewRows > link.Found ||
				link.AlreadyPublished != link.Found-link.NewRows || marker.Count > math.MaxInt64-int64(r.Expected) {
				return ErrParquetBalanceConflict
			}
			missing := marker.Count - link.Found
			if missing != gap.Missing || present && (missing == 0 || gap.Reason != parquetSourceMissing ||
				gap.Expected != marker.Count || gap.NewRows != link.NewRows || gap.AlreadyPublished != link.AlreadyPublished ||
				!gap.Earliest.Equal(marker.Earliest) || !gap.Latest.Equal(marker.Latest)) {
				return ErrParquetBalanceConflict
			}
			b := pm.Batch{ID: pm.Int(link.BatchID)}
			if present {
				used++
				b.Gap = &pm.Gap{Earliest: manifestTime(gap.Earliest), Latest: manifestTime(gap.Latest),
					Expected: pm.Int(gap.Expected), New: pm.Int(gap.NewRows), Already: pm.Int(gap.AlreadyPublished),
					Missing: pm.Int(missing), Reason: 1}
			}
			r.Batches = append(r.Batches, b)
			r.Expected += pm.Int(marker.Count)
			r.New += pm.Int(link.NewRows)
			r.Already += pm.Int(link.AlreadyPublished)
			r.Missing += pm.Int(missing)
			after = link.BatchID
		}
		if len(links) < rdb.KeyBatchSize {
			break
		}
	}
	var total int64
	if err := tx.Model(&ParquetGap{}).Where("tenant_id = ? AND run_id = ?", pin.TenantId, pin.RunID).Count(&total).Error; err != nil {
		return err
	}
	if used != total {
		return ErrParquetBalanceConflict
	}
	return nil
}

// FreezeRoot returns one committed intent. A non-nil page requires a
// conditional PUT and verified GET before CheckpointIndex and another call.
// Pass parquetfile.EncoderVersion for a scan which never pinned an encoder.
func (c ParquetClaims) FreezeRoot(pin ParquetRun, emptyEncoder int) (*ParquetProgress, *pm.Object, error) {
	if _, nested := c.DB.Statement.ConnPool.(gorm.TxCommitter); nested {
		return nil, nil, ErrParquetPart
	}
	var input pm.Run
	var root *ParquetProgress
	var page *pm.Object
	var data []byte
	var pages []pm.Object
	// Writers share the job lock. Compare the actual inputs after encoding:
	// neither the cursor nor the ordinal alone covers gaps or rotation.
	freeze := func(tx *gorm.DB, _ ParquetJob, run *ParquetRun, _ time.Time) error {
		var p ParquetProgress
		if err := tx.Where("tenant_id = ? AND run_id = ?", run.TenantId, run.RunID).Take(&p).Error; err != nil {
			return err
		}
		if p.RootKey != "" {
			sum := sha256.Sum256(p.RootBytes)
			if p.RootKey != (pm.Run{RunID: run.RunID}).RootKey() || p.RootLength != int64(len(p.RootBytes)) ||
				p.RootLength <= 0 || !bytes.Equal(sum[:], p.RootSHA256) {
				return ErrParquetPart
			}
			root = &p
			return nil
		}
		current, err := rootInputs(tx, *run, p, emptyEncoder)
		if err != nil {
			return err
		}
		if data == nil {
			input = current
			return nil
		}
		if !reflect.DeepEqual(current, input) {
			return ErrParquetPart
		}
		page, err = p.freezeIndex(tx, pages)
		if err != nil || page != nil {
			return err
		}
		sum := sha256.Sum256(data)
		p.RootKey, p.RootBytes, p.RootSHA256 = input.RootKey(), data, sum[:]
		p.RootLength, p.MarkerCount = int64(len(data)), int64(len(input.Batches))
		p.NewRows, p.AlreadyPublished, p.Missing = int64(input.New), int64(input.Already), int64(input.Missing)
		root = &p
		return p.saveProgress(tx.Where("root_key IS NULL"), map[string]any{
			"root_key": p.RootKey, "root_bytes": data, "root_sha256": sum[:], "root_length": p.RootLength,
			"marker_count": p.MarkerCount, "new_rows": p.NewRows, "already_published": p.AlreadyPublished, "missing": p.Missing,
		})
	}
	if err := c.locked(&pin, freeze); err != nil {
		return nil, nil, err
	}
	if root == nil {
		var err error
		data, pages, err = pm.Encode(input)
		if err != nil {
			return nil, nil, ErrParquetPart
		}
		if err := c.locked(&pin, freeze); err != nil {
			return nil, nil, err
		}
	}
	return root, page, nil
}

// Pages are deterministic. A verified suffix must match every regenerated
// link exactly. A pending child can be retried but never skipped.
func (r ParquetProgress) freezeIndex(tx *gorm.DB, pages []pm.Object) (*pm.Object, error) {
	var saved []ParquetPart
	err := tx.Select("ordinal", "state", "object_key", "length", "sha256").
		Where("tenant_id = ? AND run_id = ? AND kind = 'INDEX'", r.TenantId, r.RunID).
		Order("ordinal DESC").Limit(len(pages) + 1).Find(&saved).Error
	if err != nil {
		return nil, err
	}
	if len(saved) > len(pages) {
		return nil, ErrParquetPart
	}
	for i, obj := range pages {
		ordinal := int64(len(pages) - i)
		sum := sha256.Sum256(obj.Data)
		if i == len(saved) {
			p := ParquetPart{TenantId: r.TenantId, RunID: r.RunID, Kind: "INDEX", Ordinal: ordinal,
				State: "FROZEN", ObjectKey: obj.Key, Length: int64(len(obj.Data)), SHA256: sum[:],
				First: MeasurementKey{PayloadID: []byte{}}, Last: MeasurementKey{PayloadID: []byte{}}}
			if err := wroteOne(tx.Create(&p)); err != nil {
				return nil, err
			}
			return &obj, nil
		}
		p := saved[i]
		if p.Ordinal != ordinal || p.ObjectKey != obj.Key || p.Length != int64(len(obj.Data)) || !bytes.Equal(p.SHA256, sum[:]) {
			return nil, ErrParquetPart
		}
		if p.State == "FROZEN" && i == len(saved)-1 {
			return &obj, nil
		}
		if p.State != "VERIFIED" {
			return nil, ErrParquetPart
		}
	}
	return nil, nil
}

// CheckpointIndex takes the bounded GET result after any PUT outcome.
func (c ParquetClaims) CheckpointIndex(pin ParquetRun, got pm.Object) error {
	sum := sha256.Sum256(got.Data)
	return c.partTxn(pin, func(tx *gorm.DB, r *ParquetProgress) error {
		var p ParquetPart
		err := tx.Where("tenant_id = ? AND run_id = ? AND kind = 'INDEX' AND object_key = ?",
			r.TenantId, r.RunID, got.Key).Take(&p).Error
		if err != nil {
			return err
		}
		if !r.ScanComplete || p.Length != int64(len(got.Data)) || !bytes.Equal(p.SHA256, sum[:]) {
			return ErrParquetPart
		}
		if p.State == "VERIFIED" {
			return nil
		}
		return wroteOne(tx.Model(&p).Where("state = 'FROZEN'").Update("state", "VERIFIED"))
	})
}
