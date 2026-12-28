// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/limit"
)

const (
	maxDwellDevices = 8
	maxDwellRows    = 20_000
	maxDwellSpan    = 24 * time.Hour
)

type DwellQuery struct {
	DeviceTokens []string
	Start, End   time.Time
	Grid         DwellGrid
}

// LocalDwellGrid reads all devices in one event snapshot. The first token selects
// readDeviceEvents' snapshot path. Each token needs its own receipt-time bound.
func (api *Api) LocalDwellGrid(ctx context.Context, q DwellQuery) (*DwellResult, error) {
	if len(q.DeviceTokens) > maxDwellDevices {
		return nil, limit.Exceeded("devices", len(q.DeviceTokens), maxDwellDevices)
	}
	if len(q.DeviceTokens) == 0 {
		return nil, errors.New("a dwell grid needs at least one device")
	}
	for i, token := range q.DeviceTokens {
		if token == "" || slices.Contains(q.DeviceTokens[:i], token) {
			return nil, errors.New("dwell device tokens must be nonempty and distinct")
		}
	}
	span := q.End.Sub(q.Start)
	if span <= 0 || span > maxDwellSpan {
		return nil, errors.New("dwell window must be positive and at most 24 hours")
	}
	if err := q.Grid.validate(); err != nil {
		return nil, err
	}

	return readDeviceEvents(ctx, api, &q.DeviceTokens[0], nil, func(ctx context.Context) (*DwellResult, error) {
		total := &DwellResult{Cells: make(map[DwellCell]time.Duration)}
		remaining := maxDwellRows
		for _, token := range q.DeviceTokens {
			bound, err := api.deviceIncarnationBound(ctx, &token)
			if err != nil {
				return nil, err
			}
			criteria := EventSearchCriteria{DeviceToken: &token, StartTime: &q.Start, EndTime: &q.End}
			db := commonEventFilters(criteria)(api.RDB.DB(ctx).Model(&LocationEvent{}))
			db = api.payloadRows(ctx, bound, "location_events", db)
			// A NULL coordinate breaks both adjacent intervals. Even at zero
			// remaining, probe for one more row before accepting the result.
			var fixes []LocationEvent
			err = db.Select("occurred_time, latitude, longitude, elevation").
				Order(pathEvent{}.DefaultOrder()).Limit(remaining + 1).Find(&fixes).Error
			if err != nil {
				return nil, err
			}
			if len(fixes) > remaining {
				return nil, limit.Exceeded("location rows", maxDwellRows+1, maxDwellRows)
			}
			remaining -= len(fixes)
			part, err := q.Grid.Calculate(fixes, q.Start, q.End)
			if err != nil {
				return nil, err
			}
			for cell, duration := range part.Cells {
				total.Cells[cell] += duration
			}
			total.Credited += part.Credited
			total.Excluded.Unsupported += part.Excluded.Unsupported
			total.Excluded.LongGap += part.Excluded.LongGap
			total.Excluded.InvalidFix += part.Excluded.InvalidFix
			total.Excluded.OutsideXY += part.Excluded.OutsideXY
			total.Excluded.OutsideZ += part.Excluded.OutsideZ
		}
		total.Coverage = float64(total.Credited) / float64(span*time.Duration(len(q.DeviceTokens)))
		return total, ctx.Err()
	})
}
