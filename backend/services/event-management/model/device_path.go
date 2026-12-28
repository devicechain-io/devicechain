// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// DevicePathQuery asks for the positions one device reported in a span, both ends included.
type DevicePathQuery struct {
	DeviceToken string
	Start, End  time.Time
	PageSize    int32
	After       string
}

// DevicePathPage is one page of positions, oldest first.
type DevicePathPage struct {
	Points    []LocationEvent
	HasMore   bool
	EndCursor *string
}

// pathEvent is the location row read in the order it happened.
type pathEvent struct{ LocationEvent }

// TableName implements gorm's namer-aware tabler: the same table as LocationEvent.
func (pathEvent) TableName(namer schema.Namer) string { return namer.TableName("LocationEvent") }

// DefaultOrder implements rdb.Sortable: oldest first, along the (tenant, occurred_time, payload_id)
// key.
func (pathEvent) DefaultOrder() string {
	return "location_events.occurred_time ASC, location_events.payload_id ASC"
}

type pathPageKey struct {
	OccurredTime time.Time `json:"occurredTime"`
	PayloadID    []byte    `json:"payloadId"`
}

// DevicePath reads where a device was, in order. Rows without a latitude and longitude are not
// part of a path.
func (api *Api) DevicePath(ctx context.Context, q DevicePathQuery) (*DevicePathPage, error) {
	if q.DeviceToken == "" {
		return nil, errors.New("a path needs a device")
	}
	if q.End.Before(q.Start) {
		return nil, errors.New("the end of the span is before its start")
	}
	return readDeviceEvents(ctx, api, &q.DeviceToken, nil, func(ctx context.Context) (*DevicePathPage, error) {
		incarnation, err := api.deviceIncarnationBound(ctx, &q.DeviceToken)
		if err != nil {
			return nil, err
		}
		criteria := EventSearchCriteria{DeviceToken: &q.DeviceToken, StartTime: &q.Start, EndTime: &q.End}
		rows, pag, next, err := rdb.FindKeysetPage(ctx, api.RDB, &pathEvent{}, func(db *gorm.DB) *gorm.DB {
			db = commonEventFilters(criteria)(db).Where("latitude IS NOT NULL AND longitude IS NOT NULL")
			return api.payloadRows(ctx, incarnation, "location_events", db)
		}, rdb.KeysetPage{After: q.After, Feed: "devicePath", PageSize: q.PageSize,
			Filters: stateChangeCursorFilters(criteria, incarnation),
		}, func(row pathEvent) pathPageKey {
			return pathPageKey{row.OccurredTime.UTC(), row.PayloadId}
		}, func(db *gorm.DB, key pathPageKey) *gorm.DB {
			return db.Where("(location_events.occurred_time, location_events.payload_id) > (?, ?)",
				key.OccurredTime, key.PayloadID)
		})
		if err != nil {
			return nil, err
		}
		page := &DevicePathPage{Points: make([]LocationEvent, 0, len(rows)), EndCursor: next,
			HasMore: pag.HasMore != nil && *pag.HasMore}
		for _, row := range rows {
			page.Points = append(page.Points, row.LocationEvent)
		}
		return page, nil
	})
}
