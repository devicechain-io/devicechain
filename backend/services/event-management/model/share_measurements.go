// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"gorm.io/gorm"
)

const shareBucketSQL = "CAST(floor(extract(epoch FROM occurred_time) / ?) AS bigint)"

// ShareMeasurements projects only timestamps and numeric values, grouped in
// request order. Both latest and history use the same authorized raw relation.
func (api *Api) ShareMeasurements(ctx context.Context, input sharelink.Read) ([][]sharelink.Point, error) {
	if !input.Valid() {
		return nil, errors.New("invalid share measurement read")
	}
	ctx, cancel := context.WithTimeout(ctx, sharelink.PeerTimeout)
	defer cancel()
	var output [][]sharelink.Point
	now := time.Now().UTC()
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Bound work at the server even if the caller loses its connection.
		if err := tx.Exec("SET LOCAL statement_timeout = '2500ms'").Error; err != nil {
			return err
		}
		var err error
		output, err = shareMeasurements(tx, input, now, shareBucketSQL)
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return output, err
}

func shareMeasurements(db *gorm.DB, input sharelink.Read, now time.Time, bucketSQL string) ([][]sharelink.Point, error) {
	length, width, _ := input.Preset.Window()
	output := make([][]sharelink.Point, len(input.Series))
	for i, series := range input.Series {
		rows := shareMeasurementRows(db, input.Customer, series, now.Add(-length), now)
		var err error
		if input.Preset == sharelink.Latest {
			output[i], err = shareLatest(rows)
		} else {
			output[i], err = shareHistory(rows, int64(width/time.Second), bucketSQL)
		}
		if err != nil {
			return nil, err
		}
	}
	return output, nil
}

func shareMeasurementRows(db *gorm.DB, customer sharelink.Identity, series sharelink.Series,
	start, end time.Time) *gorm.DB {
	// An anchor's instant is the parent event's instant. Buffered readings
	// have their own instants, so the payload joins to the content-derived ID,
	// while the anchor matches the parent's full key. Bound both hypertables
	// explicitly so their chunks can be pruned before the join.
	anchor := db.Model(&EventAnchor{}).Select("1").
		Where("event_anchors.tenant_id = events.tenant_id AND event_anchors.event_id = events.event_id").
		Where("event_anchors.occurred_time = events.occurred_time AND event_anchors.occurred_time BETWEEN ? AND ?", start, end).
		Where("event_anchors.device_token = events.device_token").
		Where("anchor_type = ? AND anchor_token = ?", auth.AnchorKindCustomer, customer.Token).
		Where("share_device_id = ?", series.Device.ID).
		Where("share_customer_id = ?", customer.ID)
	parent := db.Model(&Event{}).Select("1").
		Where("events.tenant_id = measurement_events.tenant_id AND events.event_id = measurement_events.event_id").
		Where("events.occurred_time BETWEEN ? AND ?", start, end).
		Where("events.device_token = ?", series.Device.Token).Where("EXISTS (?)", anchor)
	return db.Model(&MeasurementEvent{}).
		Where("device_token = ? AND name = ?", series.Device.Token, series.Measurement).
		Where("occurred_time >= ? AND occurred_time <= ?", start, end).
		Where("data_type IN ? AND value IS NOT NULL", []string{"DOUBLE", "INT"}).
		Where("EXISTS (?)", parent)
}

func shareLatest(db *gorm.DB) ([]sharelink.Point, error) {
	var rows []struct {
		OccurredTime time.Time
		Value        float64
	}
	err := db.Select("occurred_time", "value").Order("occurred_time DESC, payload_id DESC").Limit(1).Find(&rows).Error
	points := make([]sharelink.Point, 0, len(rows))
	for _, row := range rows {
		points = append(points, sharelink.Point{Time: row.OccurredTime.UTC(), Value: row.Value})
	}
	return points, err
}

func shareHistory(db *gorm.DB, width int64, bucketSQL string) ([]sharelink.Point, error) {
	var rows []struct {
		Bucket int64
		Value  float64
	}
	err := db.Select(bucketSQL+" AS bucket, avg(value) AS value", width).
		Group("bucket").Order("bucket").Limit(sharelink.MaxBuckets + 1).Find(&rows).Error
	if len(rows) > sharelink.MaxBuckets {
		return nil, errors.New("share history exceeded its bucket limit")
	}
	points := make([]sharelink.Point, 0, len(rows))
	for _, row := range rows {
		points = append(points, sharelink.Point{Time: time.Unix(row.Bucket*width, 0).UTC(), Value: row.Value})
	}
	return points, err
}
