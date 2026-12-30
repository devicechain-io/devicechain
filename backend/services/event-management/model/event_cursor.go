// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var errInvalidEventCursor = errors.New("invalid after cursor")

// eventCursor is an opaque, versioned boundary, not an authorization capability.
// Validation checks both its tenant and its exact key against a real row under
// the request's filters and scope. No process-local secret is needed, so cursors
// survive rolling upgrades and work across replicas. A deleted or newly hidden
// boundary is refused; it never silently restarts the search.
type eventCursor struct {
	Version      int       `json:"version"`
	Tenant       string    `json:"tenant"`
	OccurredTime time.Time `json:"occurredTime"`
	EventID      []byte    `json:"eventId"`
}

func eventEndCursor(rows []Event) (*string, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	last := rows[len(rows)-1]
	encoded, err := json.Marshal(eventCursor{Version: 1, Tenant: last.TenantId,
		OccurredTime: last.OccurredTime.UTC(), EventID: last.EventId})
	if err != nil {
		return nil, err
	}
	cursor := base64.RawURLEncoding.EncodeToString(encoded)
	return &cursor, nil
}

func decodeEventCursor(ctx context.Context, after string) (eventCursor, error) {
	var cursor eventCursor
	// Bound work before decoding untrusted input. Even a maximum-length tenant
	// and event identity fit comfortably within this envelope.
	if len(after) == 0 || len(after) > 2048 {
		return cursor, errInvalidEventCursor
	}
	encoded, err := base64.RawURLEncoding.Strict().DecodeString(after)
	if err != nil {
		return cursor, errInvalidEventCursor
	}
	if err := json.Unmarshal(encoded, &cursor); err != nil {
		return cursor, errInvalidEventCursor
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || cursor.Tenant != tenant {
		return cursor, fmt.Errorf("%w: tenant does not match", errInvalidEventCursor)
	}
	if cursor.Version != 1 || cursor.OccurredTime.IsZero() || len(cursor.EventID) == 0 || len(cursor.EventID) > 64 {
		return cursor, errInvalidEventCursor
	}
	// Reject unknown/duplicate fields, trailing content and noncanonical forms.
	canonical, err := json.Marshal(cursor)
	if err != nil || !bytes.Equal(encoded, canonical) || base64.RawURLEncoding.EncodeToString(encoded) != after {
		return cursor, errInvalidEventCursor
	}
	return cursor, nil
}

// readCursorEventPage keeps the exact total on the original filtered query, then
// seeks only the DATA query past the boundary. A lookahead determines hasMore in
// both count modes. Positions describe this continuation's window (1..len(rows));
// pageNumber is deliberately ignored when after is supplied.
func readCursorEventPage(ctx context.Context, manager *rdb.RdbManager,
	filters func(*gorm.DB) *gorm.DB, criteria EventSearchCriteria) ([]Event, rdb.SearchResultsPagination, error) {
	cursor, err := decodeEventCursor(ctx, *criteria.After)
	if err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	var boundary []Event
	if err := filters(manager.DB(ctx).Model(&Event{})).
		Where("events.occurred_time = ? AND events.event_id = ?", cursor.OccurredTime, cursor.EventID).
		Limit(1).Find(&boundary).Error; err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	if len(boundary) != 1 {
		return nil, rdb.SearchResultsPagination{}, fmt.Errorf("%w: boundary is not visible with these filters", errInvalidEventCursor)
	}
	size := criteria.Pagination.EffectivePageSize()
	page := rdb.Pagination{PageNumber: 1, PageSize: size}
	var db *gorm.DB
	var pag rdb.SearchResultsPagination
	if criteria.IncludeTotal != nil && !*criteria.IncludeTotal {
		db, _ = manager.ListPageOf(ctx, &Event{}, filters, page)
		pag.TotalRecordsAbsent = true
	} else {
		db, pag = manager.ListOf(ctx, &Event{}, filters, page)
	}
	rows := make([]Event, 0)
	// The DESC order is the primary key read backwards: both key components
	// participate, with a STRICT comparison so the boundary itself cannot repeat.
	// Apply lookahead as a scope after the queued Paginate scope; a plain Limit
	// here would be overwritten when GORM executes Paginate during Find.
	db = db.Where("(?, ?) > (events.occurred_time, events.event_id)", cursor.OccurredTime, cursor.EventID).
		Scopes(func(db *gorm.DB) *gorm.DB { return db.Limit(int(size) + 1) })
	err = seekDeviceEvents(db, &Event{}, criteria).Find(&rows).Error
	if err != nil {
		return nil, pag, err
	}
	more := len(rows) > int(size)
	if more {
		rows = rows[:size]
	}
	pag.PageStart, pag.PageEnd, pag.HasMore = 1, int32(len(rows)), &more
	return rows, pag, nil
}
