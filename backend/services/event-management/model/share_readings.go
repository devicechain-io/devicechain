// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/sharelink"
	"gorm.io/gorm"
)

// ShareReadings answers dashboard-management's readings question for a public dashboard share
// link (Preview): for each series, the latest numeric reading, or the per-bucket mean over the
// preset, from the series' ReadableFrom on.
//
// 🔴 EVERY READ IS ONE INDEX RANGE AND NOTHING ELSE. Each series is (tenant, device token,
// measurement name, occurred_time in [from, now]), which idx_measurement_tenant_device_name_time
// serves directly and which prunes to the chunks the window overlaps: at most a day. There is no
// join to the base events or the anchors, so the cost is the window's rows whatever the device's
// retained history is, and a reading can only appear if it is this tenant's, this device
// token's, this name's, and dated at or after the instant device-management said the link's
// customer came to own the device (sharelink.ReadableFrom). The rollup is never read: its
// one-minute buckets would carry readings from before that instant into the first bucket.
func (api *Api) ShareReadings(ctx context.Context, in sharelink.ReadingsInput) ([][]sharelink.Point, error) {
	if !in.Valid() {
		return nil, errors.New("invalid share readings question")
	}
	length, width, _ := in.Preset.Window()
	now := time.Now().UTC()
	out := make([][]sharelink.Point, len(in.Series))
	for i, s := range in.Series {
		from := now.Add(-length)
		if s.ReadableFrom.After(from) {
			from = s.ReadableFrom.UTC()
		}
		out[i] = []sharelink.Point{}
		if from.After(now) {
			continue
		}
		var (
			points []sharelink.Point
			err    error
		)
		if width == 0 {
			points, err = api.shareLatest(ctx, s, from, now)
		} else {
			points, err = api.shareBuckets(ctx, s, from, now, width)
		}
		if err != nil {
			return nil, err
		}
		out[i] = points
	}
	return out, nil
}

// shareSeriesScope is one series' rows in [from, to], numeric readings only.
func (api *Api) shareSeriesScope(ctx context.Context, s sharelink.SeriesRead, from, to time.Time) *gorm.DB {
	return api.RDB.DB(ctx).Model(&MeasurementEvent{}).
		Where("device_token = ? AND name = ?", s.DeviceToken, s.Measurement).
		Where("occurred_time >= ? AND occurred_time <= ?", from, to).
		Where("value IS NOT NULL")
}

func (api *Api) shareLatest(ctx context.Context, s sharelink.SeriesRead, from, to time.Time) ([]sharelink.Point, error) {
	var rows []struct {
		OccurredTime time.Time
		Value        sql.NullFloat64
	}
	if err := api.shareSeriesScope(ctx, s, from, to).Select("occurred_time", "value").
		Order("occurred_time DESC").Limit(1).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 || !rows[0].Value.Valid {
		return []sharelink.Point{}, nil
	}
	return []sharelink.Point{{Time: rows[0].OccurredTime.UTC(), Value: rows[0].Value.Float64}}, nil
}

// shareBuckets is the mean per bucket of width, buckets aligned to the epoch as time_bucket
// aligns them. The first bucket is partial when from falls inside it; it still holds only rows
// at or after from, because the range is filtered before anything is grouped.
func (api *Api) shareBuckets(ctx context.Context, s sharelink.SeriesRead, from, to time.Time, width time.Duration) ([]sharelink.Point, error) {
	seconds := int64(width / time.Second)
	db := api.shareSeriesScope(ctx, s, from, to)
	bucket := "CAST(floor(extract(epoch FROM occurred_time) / ?) AS bigint)"
	if db.Dialector.Name() == "sqlite" {
		bucket = "CAST(strftime('%s', occurred_time) AS INTEGER) / ?"
	}
	var rows []struct {
		Bucket int64
		Mean   sql.NullFloat64
	}
	if err := db.Select(bucket+" AS bucket, avg(value) AS mean", seconds).
		Group("bucket").Order("bucket ASC").Limit(sharelink.MaxBuckets + 1).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) > sharelink.MaxBuckets {
		return nil, errors.New("share readings: more buckets than the preset allows")
	}
	points := make([]sharelink.Point, 0, len(rows))
	for _, r := range rows {
		if !r.Mean.Valid {
			continue
		}
		points = append(points, sharelink.Point{Time: time.Unix(r.Bucket*seconds, 0).UTC(), Value: r.Mean.Float64})
	}
	return points, nil
}
