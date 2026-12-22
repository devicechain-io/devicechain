// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// Criteria used when searching for events of any type. The same criteria is
// shared by the base-event and typed-event reads. Time range is applied to the
// occurred_time column; the optional relationship anchor filters on the uniform
// (anchor_type, anchor_token) columns (ADR-013/044) — the type names an entity
// class (e.g. "customer") and the token is that entity's stable per-tenant token.
// The device is likewise named by its token, not a device-management row id.
type EventSearchCriteria struct {
	IncludeTotal *bool
	rdb.Pagination
	DeviceToken *string
	EventTypes  []eventtype.EventType
	StartTime   *time.Time
	EndTime     *time.Time
	AnchorType  *string
	AnchorToken *string

	// After is a keyset boundary for Events and StateChangeEvents. In the
	// state-change read, an empty string starts at the newest row.
	After *string
}

// Search results returned from a base event query.
type EventSearchResults struct {
	Results    []Event
	Pagination rdb.SearchResultsPagination
	EndCursor  *string
}

// Search results returned from a location event query.
type LocationEventSearchResults struct {
	Results    []LocationEvent
	Pagination rdb.SearchResultsPagination
}

// Search results returned from a measurement event query.
type MeasurementEventSearchResults struct {
	Results    []MeasurementEvent
	Pagination rdb.SearchResultsPagination
}

// Search results returned from an alert event query.
type AlertEventSearchResults struct {
	Results    []AlertEvent
	Pagination rdb.SearchResultsPagination
}

// Search results returned from a state change (presence transition) query.
type StateChangeEventSearchResults struct {
	Results    []StateChangeEvent
	Pagination rdb.SearchResultsPagination
	EndCursor  *string
}

// IsAnchorType reports whether t is a recognized entity (anchor) type. The read
// path drops an unrecognized anchor (no filter), so callers must reject an
// unknown type up front rather than silently returning unfiltered results.
func IsAnchorType(t string) bool {
	return entity.Type(t).Valid()
}

// MeasurementAggregationCriteria selects measurement rows for a time-bucketed
// aggregation. It reuses the same device / event-type / time-range / anchor
// filters as EventSearchCriteria, adds an optional measurement-name filter, and
// requires a bucket width in seconds (IntervalSeconds, the TimescaleDB
// time_bucket interval). Unlike a paginated read it returns every matching
// bucket, so callers should always bound it with a time range.
type MeasurementAggregationCriteria struct {
	DeviceToken     *string
	Name            *string
	EventTypes      []eventtype.EventType
	StartTime       *time.Time
	EndTime         *time.Time
	AnchorType      *string
	AnchorToken     *string
	IntervalSeconds int64
}

// MeasurementBucket is one time bucket of aggregated measurement values for a
// single measurement name (the (time_bucket, name) grouping key). Every standard
// aggregate is computed per bucket so one query can drive a chart under any
// aggregation without a refetch. Avg/Min/Max/Sum are null only for an all-null
// bucket; Count is the number of non-null values.
type MeasurementBucket struct {
	BucketStart time.Time
	Name        string
	Avg         sql.NullFloat64
	Min         sql.NullFloat64
	Max         sql.NullFloat64
	Sum         sql.NullFloat64
	Count       int64
}
