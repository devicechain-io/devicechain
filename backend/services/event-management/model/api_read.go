// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// checkEventTypeFilter bounds raw entries, including duplicates, before any COUNT,
// distinct-name lookup or aggregation can expand the list into SQL.
func checkEventTypeFilter(eventTypes []eventtype.EventType) error {
	if len(eventTypes) > rdb.MaxLookupKeys {
		return limit.Exceeded("eventTypes", len(eventTypes), rdb.MaxLookupKeys)
	}
	return nil
}

// commonEventFilters applies the device, event-type and occurred-time-range
// filters that are shared by every event read. The anchor filter is applied
// separately (anchorFilter) because it joins through the event_anchors set table.
func commonEventFilters(criteria EventSearchCriteria) func(db *gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		if criteria.DeviceToken != nil {
			db = db.Where("device_token = ?", *criteria.DeviceToken)
		}
		if len(criteria.EventTypes) > 0 {
			db = db.Where("event_type IN ?", criteria.EventTypes)
		}
		if criteria.StartTime != nil {
			db = db.Where("occurred_time >= ?", *criteria.StartTime)
		}
		if criteria.EndTime != nil {
			db = db.Where("occurred_time <= ?", *criteria.EndTime)
		}
		return db
	}
}

// hasAnchor reports whether the criteria carries a usable (anchor_type, anchor_token)
// pair to filter on.
func hasAnchor(criteria EventSearchCriteria) bool {
	return criteria.AnchorType != nil && criteria.AnchorToken != nil
}

// 🔴 BOTH ANCHOR SUBQUERIES READ eventAnchorKey, NOT EventAnchor. The two are the same
// table under different scope rules (see eventAnchorKey): the subquery only selects event
// keys, so it carries the tenant's predicate alone and can find a shared area or asset
// that EventAnchor's own-anchor rule hides from a customer-scoped caller. What the caller
// may SEE is decided by the outer read's own rule, which is applied to the same statement.
// checkAnchorFilter decides, from the claims alone, which anchors a scoped caller may name.
//
// anchorKeySubquery returns the tenant-scoped set of EVENT IDS that carry the requested
// anchor, read from the event_anchors set table (ADR-013 addendum 2026-07-01). The anchor
// target is addressed by its stable per-tenant token (ADR-044). An event is found by any
// of its assignment dimensions because each is its own anchor row. Runs through DB(ctx)
// so the tenant predicate applies to the subquery too.
//
// 🔴 IT KEYS ON event_id, NOT ON (device_token, event_type, occurred_time), and the
// difference is not cosmetic on either side of it:
//
//   - The payload tables no longer share the base event's occurred_time. A reading is
//     stored at ITS OWN instant while an anchor row records the message's, so a natural-key
//     join returns NOTHING for any batched reading — an anchor-filtered search over a
//     store-and-forward fleet would come back empty and look like an absence of data.
//   - The natural key was never an identity anyway. AnchorsForEvent carries the same note
//     for the same reason: two distinct events sharing that tuple made the join return the
//     UNION of both, with nothing in the result saying which was which.
//
// occurred_time is deliberately NOT in the subquery for the PAYLOAD tables. It is the
// hypertable partition column, so dropping it costs chunk pruning on this join — but the
// caller's own occurred-time range (commonEventFilters) still prunes, and a fast wrong
// answer is not the trade to make here. The BASE event table is the exception, and uses
// anchorEventKeySubquery: an anchor row carries its event's own instant, so there the pair
// is the event's exact key rather than a guess at it.
func (api *Api) anchorKeySubquery(ctx context.Context, anchorType string, anchorToken string) *gorm.DB {
	return api.RDB.DB(ctx).Model(&eventAnchorKey{}).
		Select("event_id").
		Where("anchor_type = ? AND anchor_token = ?", anchorType, anchorToken)
}

// anchorFilter restricts a query to the events carrying the requested anchor by
// joining through the event_anchors set table. A no-op when no anchor is set.
func (api *Api) anchorFilter(ctx context.Context, criteria EventSearchCriteria, result *gorm.DB) *gorm.DB {
	if hasAnchor(criteria) {
		result = result.Where("event_id IN (?)",
			api.anchorKeySubquery(ctx, *criteria.AnchorType, *criteria.AnchorToken))
	}
	return result
}

// anchorEventKeySubquery is anchorKeySubquery for the BASE event table: it selects the
// base event's own key, (occurred_time, event_id). The event store's keys lead with
// (tenant_id, occurred_time), so an event_id alone is not a prefix that can be sought; the
// pair is, and the anchor-filtered read then probes events_pkey per anchored event instead
// of walking the tenant's range.
//
// 🔴 IT IS CORRECT ONLY BECAUSE AN ANCHOR ROW IS WRITTEN WITH ITS EVENT'S INSTANT. The one
// constructor of anchor rows (the persistence worker's anchorRows, which the grouped writer
// reuses) stamps event.OccurredTime, as the base row is stamped; AnchorsForEvent relies on
// the same fact. An anchor written at any other instant would make this filter return
// NOTHING for its event: TestAnAnchorFilteredEventIsFoundThroughTheWriter writes through
// the worker and reads through this filter so that cannot happen silently. The payload
// tables must keep anchorKeySubquery: a payload row carries its reading's instant.
func (api *Api) anchorEventKeySubquery(ctx context.Context, anchorType string, anchorToken string) *gorm.DB {
	return api.RDB.DB(ctx).Model(&eventAnchorKey{}).
		Select("occurred_time, event_id").
		Where("anchor_type = ? AND anchor_token = ?", anchorType, anchorToken)
}

// eventAnchorFilter restricts a read of the BASE event table to the events carrying the
// requested anchor. No-op when no anchor is set.
//
// An UNSCOPED caller gets the key subquery (anchorEventKeySubquery), exactly as before. A
// SCOPED caller gets the same test as a CORRELATED EXISTS on the event's full key instead,
// and the difference is a plan, not a result. The read is already limited to the caller's
// own events by the table's scope rule, and which of the two tests Postgres runs first is
// its choice; with the parameters of a prepared statement it cannot tell a customer with 50
// devices from one with 5,000, and measured on a 5,000-device shared area it started from
// the AREA side: hashed all 300,000 area rows to find a customer's 3,000 (3.9 s, against
// 0.2 s). A correlated probe of uq_event_anchors_idem (tenant, occurred_time, event_id, ...)
// has no area side to start from, so the caller's own side drives. The payload tables
// cannot take this form (their rows carry the reading's instant, not the anchor's, so no
// index serves a probe by event_id alone) and keep the key subquery.
func (api *Api) eventAnchorFilter(ctx context.Context, criteria EventSearchCriteria, result *gorm.DB) *gorm.DB {
	if !hasAnchor(criteria) {
		return result
	}
	if _, scoped := auth.ScopeFromContext(ctx); !scoped {
		return result.Where("(occurred_time, event_id) IN (?)",
			api.anchorEventKeySubquery(ctx, *criteria.AnchorType, *criteria.AnchorToken))
	}
	return result.Where("EXISTS (?)", api.anchorEventKeySubquery(ctx, *criteria.AnchorType, *criteria.AnchorToken).
		Select("1").
		Where("event_anchors.occurred_time = events.occurred_time AND event_anchors.event_id = events.event_id"))
}

// scopedAnchorReadTimeout bounds a SCOPED caller's anchor-filtered read. A customer user may
// now name a place shared with many other customers, and the payload filter then scales with
// the whole place rather than the caller's share (measured: an events page of 297k owned
// events on a 5,000-device area took 7.9 s). The bound is a context deadline, which pgx
// turns into a server-side cancel, so the query stops and the caller gets a clean error
// instead of a held connection.
var scopedAnchorReadTimeout = 15 * time.Second

// eventReadTimeout bounds every other event list read. Holding a pooled connection
// for minutes is a fault, not a contract; the exact COUNT on every page is the usual
// cause. The context deadline lets pgx cancel the statement in flight. Both bounds
// are variables only so tests can shrink them.
var eventReadTimeout = 60 * time.Second

var errEventReadTimeout = errors.New("event read bound expired")

// boundEventRead bounds every list and bucketed measurement read, keeping the
// tighter bound for scoped callers naming an anchor. An earlier caller deadline wins.
func boundEventRead(ctx context.Context, anchorType *string) (context.Context, context.CancelFunc, time.Duration) {
	bound := eventReadTimeout
	if anchorType != nil {
		if _, scoped := auth.ScopeFromContext(ctx); scoped {
			bound = scopedAnchorReadTimeout
		}
	}
	ctx, cancel := context.WithTimeoutCause(ctx, bound, errEventReadTimeout)
	return ctx, cancel, bound
}

// boundedReadError explains an expired read bound. Other errors, including a
// caller's own cancellation or earlier deadline, pass through unchanged.
func boundedReadError(ctx context.Context, err error, bound time.Duration) error {
	if err == nil {
		return nil
	}
	if errors.Is(context.Cause(ctx), errEventReadTimeout) {
		return fmt.Errorf("the read did not finish within %s; narrow the time range or filter on a device: %w",
			bound, context.DeadlineExceeded)
	}
	return err
}

// readDeviceEvents keeps the incarnation lookup and all reads that use it on
// one snapshot. Tenant-wide reads do not resolve an incarnation.
func readDeviceEvents[T any](ctx context.Context, api *Api, token, anchorType *string, read func(context.Context) (T, error)) (T, error) {
	ctx, cancel, bound := boundEventRead(ctx, anchorType)
	defer cancel()
	if token == nil {
		result, err := read(ctx)
		return result, boundedReadError(ctx, err, bound)
	}
	var result T
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{Timeout: rdb.SnapshotTimeoutForCaller(ctx)}, func(ctx context.Context, _ *gorm.DB) error {
		var err error
		result, err = read(ctx)
		return err
	})
	if err != nil {
		var zero T
		return zero, boundedReadError(ctx, err, bound)
	}
	return result, nil
}

// AnchorsForEvent returns the anchor set of one event, addressed by its EVENT ID.
// Backs the Event.anchors GraphQL field (ADR-013/044) — the tracked-relationship targets
// the event is queryable by, each as a (type, token) reference. Tenant-scoped via DB(ctx).
//
// 🔴 This took (device_token, event_type, occurred_time) and was therefore capable of
// returning the UNION of two different events' anchors whenever both shared that tuple,
// with nothing in the result marking which anchor belonged to which. occurred_time is
// still passed because it is the hypertable partition column and lets the read prune
// chunks; it is not part of the address.
func (api *Api) AnchorsForEvent(ctx context.Context, eventId []byte,
	occurredTime time.Time) ([]EventAnchor, error) {
	anchors := make([]EventAnchor, 0)
	err := api.RDB.DB(ctx).Model(&EventAnchor{}).
		Where("event_id = ? AND occurred_time = ?", eventId, occurredTime).
		Find(&anchors).Error
	if err != nil {
		return nil, err
	}
	return anchors, nil
}

// Every event read below is newest-first, tiebroken on the table's own row identity.
// That order is no longer written here: it is each model's DefaultOrder (see
// events.go), which rdb.ListOf applies to the data query, so a read cannot be added
// that forgets it.
//
// 🔴 The history is worth keeping in view. Every event read in this file once issued
// LIMIT/OFFSET with NO ORDER BY at all. Postgres row order is unspecified without one,
// so the defect was not merely "results look shuffled": pagination could repeat a row
// on one page and skip another entirely, and `pageSize: 1` — the obvious way to ask
// for the most recent reading — returned an ARBITRARY row rather than the latest. That
// made "where is this device now" silently wrong rather than slow.

// Search for base events that meet criteria. The anchor filter joins through the
// event_anchors set table (the base event no longer carries a single anchor), on the base
// event's full key (anchorEventKeySubquery).
func (api *Api) Events(ctx context.Context, criteria EventSearchCriteria) (*EventSearchResults, error) {
	if err := checkEventTypeFilter(criteria.EventTypes); err != nil {
		return nil, err
	}
	if err := checkAnchorFilter(ctx, criteria.AnchorType, criteria.AnchorToken); err != nil {
		return nil, err
	}
	return readDeviceEvents(ctx, api, criteria.DeviceToken, criteria.AnchorType, func(ctx context.Context) (*EventSearchResults, error) {
		return api.readEvents(ctx, criteria)
	})
}

func (api *Api) readEvents(ctx context.Context, criteria EventSearchCriteria) (*EventSearchResults, error) {
	incarnation, err := api.deviceIncarnationBound(ctx, criteria.DeviceToken)
	if err != nil {
		return nil, err
	}
	results := make([]Event, 0)
	filters := func(result *gorm.DB) *gorm.DB {
		result = commonEventFilters(criteria)(result)
		result = incarnation.baseEvents(result)
		return api.eventAnchorFilter(ctx, criteria, result)
	}
	var pag rdb.SearchResultsPagination
	if criteria.After != nil {
		results, pag, err = readCursorEventPage(ctx, api.RDB, filters, criteria)
	} else {
		results, pag, err = readEventPage(ctx, api.RDB, &Event{}, filters, criteria, results)
	}
	if err != nil {
		return nil, err
	}
	cursor, err := eventEndCursor(results)
	if err != nil {
		return nil, err
	}
	return &EventSearchResults{Results: results, Pagination: pag, EndCursor: cursor}, nil
}

// Search for location events that meet criteria.
func (api *Api) LocationEvents(ctx context.Context, criteria EventSearchCriteria) (*LocationEventSearchResults, error) {
	if err := checkEventTypeFilter(criteria.EventTypes); err != nil {
		return nil, err
	}
	if err := checkAnchorFilter(ctx, criteria.AnchorType, criteria.AnchorToken); err != nil {
		return nil, err
	}
	return readDeviceEvents(ctx, api, criteria.DeviceToken, criteria.AnchorType, func(ctx context.Context) (*LocationEventSearchResults, error) {
		return api.readLocationEvents(ctx, criteria)
	})
}

func (api *Api) readLocationEvents(ctx context.Context, criteria EventSearchCriteria) (*LocationEventSearchResults, error) {
	incarnation, err := api.deviceIncarnationBound(ctx, criteria.DeviceToken)
	if err != nil {
		return nil, err
	}
	results := make([]LocationEvent, 0)
	rows, pag, err := readEventPage(ctx, api.RDB, &LocationEvent{}, func(result *gorm.DB) *gorm.DB {
		result = commonEventFilters(criteria)(result)
		result = api.payloadRows(ctx, incarnation, "location_events", result)
		return api.anchorFilter(ctx, criteria, result)
	}, criteria, results)
	if err != nil {
		return nil, err
	}
	results = rows
	return &LocationEventSearchResults{Results: results, Pagination: pag}, nil
}

// Search for measurement events that meet criteria.
func (api *Api) MeasurementEvents(ctx context.Context, criteria EventSearchCriteria) (*MeasurementEventSearchResults, error) {
	if err := checkEventTypeFilter(criteria.EventTypes); err != nil {
		return nil, err
	}
	if err := checkAnchorFilter(ctx, criteria.AnchorType, criteria.AnchorToken); err != nil {
		return nil, err
	}
	return readDeviceEvents(ctx, api, criteria.DeviceToken, criteria.AnchorType, func(ctx context.Context) (*MeasurementEventSearchResults, error) {
		return api.readMeasurementEvents(ctx, criteria)
	})
}

func (api *Api) readMeasurementEvents(ctx context.Context, criteria EventSearchCriteria) (*MeasurementEventSearchResults, error) {
	incarnation, err := api.deviceIncarnationBound(ctx, criteria.DeviceToken)
	if err != nil {
		return nil, err
	}
	results := make([]MeasurementEvent, 0)
	rows, pag, err := readEventPage(ctx, api.RDB, &MeasurementEvent{}, func(result *gorm.DB) *gorm.DB {
		result = commonEventFilters(criteria)(result)
		result = api.payloadRows(ctx, incarnation, "measurement_events", result)
		return api.anchorFilter(ctx, criteria, result)
	}, criteria, results)
	if err != nil {
		return nil, err
	}
	results = rows
	return &MeasurementEventSearchResults{Results: results, Pagination: pag}, nil
}

// rollupBucketSeconds is the measurement_rollups continuous-aggregate base bucket,
// in seconds — kept in sync with MeasurementRollupBucket (1 minute). A read whose
// interval is a whole multiple of this can be served exactly from the rollup.
const rollupBucketSeconds = 60

// useMeasurementRollup reports whether a bucketed read can be served from the
// measurement_rollups continuous aggregate (ADR-026) instead of scanning raw
// measurement_events. The rollup is EXACT only when both hold:
//   - no anchor filter — the rollup pre-aggregates across all events and carries no
//     anchor dimension, so an anchor-scoped read must go to the raw path; and
//   - the requested interval is a whole number of the 1-minute base bucket, so the
//     coarser buckets tile the base buckets exactly (time_bucket shares the epoch
//     origin, so an N*60-second bucket contains an integer number of 1-minute rollup
//     buckets and re-bucketing is loss-free).
//
// Sub-minute or anchor-filtered reads fall back to the raw path.
//
// 🔴 A SCOPED caller (ADR-081) always takes the raw path too, for the same reason as an
// anchor filter: a member limited to some customers sees only the readings recorded
// while the device belonged to one of them, and the rollup cannot tell those apart from
// the rest — a device reassigned mid-bucket has both customers' readings in one row. The
// raw path is filtered by the measurement table's scope rule; the rollup declares none,
// so a scoped read that reached it would be refused rather than served.
func useMeasurementRollup(ctx context.Context, criteria MeasurementAggregationCriteria) bool {
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return false
	}
	if criteria.AnchorType != nil && criteria.AnchorToken != nil {
		return false
	}
	return criteria.IntervalSeconds >= rollupBucketSeconds &&
		criteria.IntervalSeconds%rollupBucketSeconds == 0
}

// MaxMeasurementBuckets is the most time buckets one aggregation read may produce:
// ceil((endTime - startTime) / intervalSeconds). A read that would produce more is
// refused (LIMIT_EXCEEDED) rather than truncated, so the caller narrows the range or
// widens the interval. 10,000 points is far beyond what a chart can draw.
//
// The count is ceil(range / interval). time_bucket aligns buckets to a fixed origin, not
// to startTime, so a range that straddles a bucket boundary can touch one bucket more
// than that: a read at the cap may return cap+1 buckets per measurement name. The bound
// is on cost, not an exact row count, so the extra bucket is accepted rather than
// counted.
const MaxMeasurementBuckets = 10_000

// MaxMeasurementRows is the most rows one aggregation read may return: one row per
// (bucket, measurement name), so the bound is buckets x names. The bucket cap alone
// does not bound the response, because a read with no name filter returns every
// measurement name in range for each bucket. A read whose buckets x names is over this
// is refused (LIMIT_EXCEEDED), not truncated.
//
// "names" is 1 when the read filters on a name. With no name filter it is the number of
// distinct names that match the read's filters, counted (see distinctMeasurementNames),
// not an assumed bound: nothing limits how many names a device reports, so any assumed
// count would let a device with more names than assumed straight through.
//
// Like the bucket bound, this is a bound on cost rather than an exact row count: the
// aligned extra bucket MaxMeasurementBuckets describes can add up to `names` rows.
const MaxMeasurementRows = 50_000

// errStartTimeRequired refuses an aggregation with no start of range: without one the
// read covers a tenant's whole measurement history.
var errStartTimeRequired = integrity.NewRefusal(integrity.ClassInvalid,
	"startTime is required: an aggregation must name the range it covers")

// boundBucketedRange applies the range rules to an aggregation read: startTime is
// required, endTime defaults to now, the range must not run backwards, and the number
// of buckets it produces is capped at MaxMeasurementBuckets. It returns the criteria
// with endTime filled in, and the bucket count.
func boundBucketedRange(criteria MeasurementAggregationCriteria, now time.Time) (MeasurementAggregationCriteria, int64, error) {
	if criteria.IntervalSeconds < 1 {
		return criteria, 0, integrity.NewRefusal(integrity.ClassInvalid, "intervalSeconds must be >= 1")
	}
	if criteria.StartTime == nil {
		return criteria, 0, errStartTimeRequired
	}
	if criteria.EndTime == nil {
		end := now
		criteria.EndTime = &end
	}
	if criteria.EndTime.Before(*criteria.StartTime) {
		return criteria, 0, integrity.NewRefusal(integrity.ClassInvalid, "endTime must not be before startTime")
	}
	rangeSeconds := int64(criteria.EndTime.Sub(*criteria.StartTime) / time.Second)
	buckets := rangeSeconds / criteria.IntervalSeconds
	if rangeSeconds%criteria.IntervalSeconds != 0 {
		buckets++
	}
	if buckets > MaxMeasurementBuckets {
		return criteria, buckets, limit.Exceeded("buckets", int(buckets), MaxMeasurementBuckets)
	}
	return criteria, buckets, nil
}

// rowBuckets is the bucket count the row bound multiplies by. A zero-length range
// (startTime == endTime) counts as zero buckets but still returns the one bucket that
// holds that instant, so it is counted as one: zero would make every name count pass.
func rowBuckets(buckets int64) int64 {
	return max(buckets, 1)
}

// boundBucketedRows caps the rows a read may return at MaxMeasurementRows. buckets is
// already at most MaxMeasurementBuckets, so the product cannot overflow.
func boundBucketedRows(buckets, names int64) error {
	if rows := rowBuckets(buckets) * names; rows > MaxMeasurementRows {
		return limit.Exceeded("rows", int(rows), MaxMeasurementRows)
	}
	return nil
}

// BucketedMeasurements returns measurement values aggregated into fixed-width
// time_bucket intervals (TimescaleDB), grouped by measurement name. Every
// standard aggregate (avg/min/max/sum/count) is computed per bucket so a single
// query can drive a chart under any aggregation without a refetch.
//
// It routes to the pre-aggregated measurement_rollups continuous aggregate when the
// read is rollup-eligible (see useMeasurementRollup) and the rollup path is enabled,
// otherwise it scans the raw hypertable. The two paths return identical results when
// the requested time range aligns to the rollup's base bucket; for a range whose
// edges fall mid-bucket the rollup is base-bucket-granular at those edges (it
// includes whole overlapping base buckets rather than splitting them), which is
// immaterial for charts. The rollup is a read optimization, not a separate source of
// truth — an operator who needs the exact raw path can force it with the kill-switch.
//
// The read is bounded before it runs: at most MaxMeasurementBuckets buckets, and at
// most MaxMeasurementRows rows (buckets x measurement names).
//
// Only numeric readings aggregate. A measurement whose readings are text (a STRING metric) is
// refused with NOT_AGGREGATABLE when the request names it, and left out when the request asks
// for every name (see numericBucketsOnly).
func (api *Api) BucketedMeasurements(ctx context.Context, criteria MeasurementAggregationCriteria) ([]MeasurementBucket, error) {
	if err := checkEventTypeFilter(criteria.EventTypes); err != nil {
		return nil, err
	}
	if err := checkAnchorFilter(ctx, criteria.AnchorType, criteria.AnchorToken); err != nil {
		return nil, err
	}
	criteria, buckets, err := boundBucketedRange(criteria, time.Now())
	if err != nil {
		return nil, err
	}
	return readDeviceEvents(ctx, api, criteria.DeviceToken, criteria.AnchorType, func(ctx context.Context) ([]MeasurementBucket, error) {
		return api.readBucketedMeasurements(ctx, criteria, buckets)
	})
}

func (api *Api) readBucketedMeasurements(ctx context.Context, criteria MeasurementAggregationCriteria, buckets int64) ([]MeasurementBucket, error) {
	incarnation, err := api.deviceIncarnationBound(ctx, criteria.DeviceToken)
	if err != nil {
		return nil, err
	}
	// The rollup carries no receipt time, so it cannot tell a reused token's incarnations
	// apart: a token with a recorded deletion is aggregated from the raw rows.
	rollup := !api.RollupReadsDisabled && !incarnation.active() && useMeasurementRollup(ctx, criteria)
	names := int64(1)
	if criteria.Name == nil {
		// One name more than the cap allows at this bucket count is enough to decide, so
		// the count stops there instead of reading every name in range.
		enough := MaxMeasurementRows/rowBuckets(buckets) + 1
		if names, err = api.distinctMeasurementNames(ctx, criteria, incarnation, rollup, enough); err != nil {
			return nil, err
		}
	}
	if err := boundBucketedRows(buckets, names); err != nil {
		return nil, err
	}
	var out []MeasurementBucket
	if rollup {
		out, err = api.bucketedMeasurementsFromRollup(ctx, criteria)
	} else {
		out, err = api.bucketedMeasurementsFromRaw(ctx, criteria, incarnation)
	}
	if err != nil {
		return nil, err
	}
	if out, err = numericBucketsOnly(out, criteria.Name); err != nil {
		return nil, err
	}
	if rollup && criteria.Name != nil && len(out) == 0 {
		text, err := api.namedReadingsAreText(ctx, criteria, incarnation)
		if err != nil {
			return nil, err
		}
		if text {
			return nil, &NotAggregatableError{Name: *criteria.Name}
		}
	}
	return out, nil
}

// namedReadingsAreText answers, for a named rollup read that came back empty, whether the
// name's readings in range are text. It reads the raw rows, not the rollup.
//
// 🔴 WHY THE ROLLUP ALONE IS NOT ENOUGH. Today a STRING reading still lands in the one-minute
// aggregate as a group whose count is zero and whose sum, min and max are NULL, and that group
// is what numericBucketsOnly refuses on. Those groups are pure storage cost: one per device x
// STRING key x minute, measured at a third of the aggregate's rows (and 27% of its bytes) in a
// fleet that reports two text keys beside four numeric ones. An aggregate that left them out
// (WHERE value IS NOT NULL) would return NO rows for a text measurement, and without this check
// a named read would answer "no data" where it answers NOT_AGGREGATABLE today. This makes the
// refusal independent of whether the aggregate keeps those groups, so a later release can stop
// keeping them without a served answer moving. Pods from before this check still depend on
// the groups, which is why the aggregate itself is not changed in the same release.
//
// It runs only on an empty named read, so a numeric measurement with data never pays for it,
// and an empty one is cheap to answer: the range then holds either nothing or text.
func (api *Api) namedReadingsAreText(ctx context.Context, criteria MeasurementAggregationCriteria,
	incarnation incarnationBound) (bool, error) {
	db := api.rawMeasurementScope(ctx, criteria, incarnation)
	// The probe honors the rollup read floor: raw rows older than it may still sit in a chunk
	// retention has not dropped yet, and the rollup read that came back empty was empty because
	// of the floor. Finding those rows would turn that empty answer into a refusal. A rollup
	// bucket is kept when bucket >= floor, so only a raw row whose minute bucket is at or past the
	// floor counts: the floor rounded UP to the base bucket.
	if floor, ok := api.rollupRetentionFloor(); ok {
		width := time.Duration(rollupBucketSeconds) * time.Second
		if t := floor.Truncate(width); t.Before(floor) {
			floor = t.Add(width)
		}
		db = db.Where("occurred_time >= ?", floor)
	}
	var names []string
	if err := db.Where("value IS NULL").Limit(1).Pluck("name", &names).Error; err != nil {
		return false, fmt.Errorf("checking for text readings: %w", err)
	}
	return len(names) > 0, nil
}

// distinctMeasurementNames counts the measurement names a read with no name filter will
// group by, under exactly the filters and the source (raw or rollup) the read itself
// uses, so the count is the read's real name dimension rather than an estimate. It
// counts at most `enough` names: past that the read is refused whatever the true count
// is, so reading further would only cost more. The scope keeps the model, so the
// tenant-scope callback still applies. A failed count is returned as an error, never as
// zero names: zero would let the read through unbounded.
func (api *Api) distinctMeasurementNames(ctx context.Context, criteria MeasurementAggregationCriteria,
	incarnation incarnationBound, rollup bool, enough int64) (int64, error) {
	var db *gorm.DB
	if rollup {
		db = api.rollupMeasurementScope(ctx, criteria)
	} else {
		db = api.rawMeasurementScope(ctx, criteria, incarnation)
	}
	var names []string
	if err := db.Distinct("name").Limit(int(enough)).Pluck("name", &names).Error; err != nil {
		return 0, fmt.Errorf("counting measurement names: %w", err)
	}
	return int64(len(names)), nil
}

// bucketedMeasurementsFromRaw is the exact path: it aggregates the raw
// measurement_events hypertable per time_bucket, over rawMeasurementScope.
func (api *Api) bucketedMeasurementsFromRaw(ctx context.Context, criteria MeasurementAggregationCriteria,
	incarnation incarnationBound) ([]MeasurementBucket, error) {
	results := make([]MeasurementBucket, 0)
	db := api.rawMeasurementScope(ctx, criteria, incarnation).
		Select("time_bucket(make_interval(secs => ?), occurred_time) AS bucket_start, "+
			"name, "+
			"avg(value) AS avg, min(value) AS min, max(value) AS max, "+
			"sum(value) AS sum, count(value) AS count", criteria.IntervalSeconds)
	db = db.Group("bucket_start, name").Order("bucket_start ASC, name ASC")
	if err := db.Scan(&results).Error; err != nil {
		return nil, err
	}
	return results, nil
}

// rawMeasurementScope is the filtered measurement_events relation an aggregation over
// the raw hypertable reads. It runs through DB(ctx) with the MeasurementEvent model, so
// the fail-closed tenant-scope callback injects the tenant predicate (ADR-015) just as
// it does for the paginated reads. The optional anchor filter reuses the same
// tenant-scoped event_id subquery as the typed payload reads.
func (api *Api) rawMeasurementScope(ctx context.Context, criteria MeasurementAggregationCriteria,
	incarnation incarnationBound) *gorm.DB {
	db := api.RDB.DB(ctx).Model(&MeasurementEvent{})
	if criteria.DeviceToken != nil {
		db = db.Where("device_token = ?", *criteria.DeviceToken)
	}
	db = api.payloadRows(ctx, incarnation, "measurement_events", db)
	if len(criteria.EventTypes) > 0 {
		db = db.Where("event_type IN ?", criteria.EventTypes)
	}
	if criteria.Name != nil {
		db = db.Where("name = ?", *criteria.Name)
	}
	if criteria.StartTime != nil {
		db = db.Where("occurred_time >= ?", *criteria.StartTime)
	}
	if criteria.EndTime != nil {
		db = db.Where("occurred_time <= ?", *criteria.EndTime)
	}
	if criteria.AnchorType != nil && criteria.AnchorToken != nil {
		db = db.Where("event_id IN (?)",
			api.anchorKeySubquery(ctx, *criteria.AnchorType, *criteria.AnchorToken))
	}
	return db
}

// bucketedMeasurementsFromRollup serves the read from the measurement_rollups
// continuous aggregate (rollupMeasurementScope): it re-buckets the 1-minute partial
// aggregates up to the requested interval. avg is derived as
// sum(sum_value)/sum(count_value) (an average of averages would be wrong);
// min/max/sum/count roll up directly. NULLIF guards the empty-bucket division so an
// all-NULL group yields a NULL avg, matching the raw path. The time-range filter is on
// the bucket column, so at the range edges the result is bucket-granular (an interval
// boundary that falls mid-bucket includes/excludes the whole base bucket) — immaterial
// for charts and the price of reading pre-bucketed rollups.
//
// A read whose interval is a whole number of hours takes the hour level for the hours its
// range holds whole (see rollup_hourly.go) and returns the same result.
func (api *Api) bucketedMeasurementsFromRollup(ctx context.Context, criteria MeasurementAggregationCriteria) ([]MeasurementBucket, error) {
	span, ok, err := api.hourlySpan(ctx, criteria)
	if err != nil {
		return nil, err
	}
	if ok {
		return api.bucketedMeasurementsFromHourly(ctx, criteria, span)
	}
	return api.bucketedMeasurementsFromMinuteRollup(ctx, criteria)
}

// bucketedMeasurementsFromMinuteRollup re-buckets the one-minute level alone. It is the level the
// hourly path must agree with, and the whole read when the interval is not whole hours.
func (api *Api) bucketedMeasurementsFromMinuteRollup(ctx context.Context, criteria MeasurementAggregationCriteria) ([]MeasurementBucket, error) {
	results := make([]MeasurementBucket, 0)
	db := api.rollupMeasurementScope(ctx, criteria).
		Select("time_bucket(make_interval(secs => ?), bucket) AS bucket_start, "+
			"name, "+
			"sum(sum_value) / NULLIF(sum(count_value), 0) AS avg, "+
			"min(min_value) AS min, max(max_value) AS max, "+
			// count is sum(count_value) — cast back to bigint so it scans into
			// MeasurementBucket.Count exactly like the raw path's count() does
			// (sum(bigint) is numeric in Postgres).
			"sum(sum_value) AS sum, sum(count_value)::bigint AS count", criteria.IntervalSeconds)
	db = db.Group("bucket_start, name").Order("bucket_start ASC, name ASC")
	if err := db.Scan(&results).Error; err != nil {
		return nil, err
	}
	return results, nil
}

// rollupMeasurementScope is the filtered measurement_rollups relation a rollup-served
// aggregation reads, tenant-scoped through the MeasurementRollup model like the raw path.
func (api *Api) rollupMeasurementScope(ctx context.Context, criteria MeasurementAggregationCriteria) *gorm.DB {
	floor, hasFloor := api.rollupRetentionFloor()
	db := api.rollupFilters(ctx, criteria, &MeasurementRollup{}, floor, hasFloor)
	// The rollup carries only whole base buckets, so floor the range bounds to the
	// base-bucket boundary: a mid-bucket StartTime/EndTime then includes the whole
	// overlapping base bucket rather than silently dropping its partial data. This is
	// the "base-bucket-granular edges" behavior documented on BucketedMeasurements.
	bucketWidth := time.Duration(rollupBucketSeconds) * time.Second
	if criteria.StartTime != nil {
		db = db.Where("bucket >= ?", criteria.StartTime.Truncate(bucketWidth))
	}
	if criteria.EndTime != nil {
		db = db.Where("bucket <= ?", criteria.EndTime.Truncate(bucketWidth))
	}
	return db
}

// rollupRetentionFloor is the oldest instant a rollup read may return, and false when
// retention is off. Retention jobs drop only whole chunks. New minute and hourly chunks
// can take up to seven days past expiry to become eligible for removal. Existing minute
// chunks keep their original width (normally 70 days), so the floor applies to both.
func (api *Api) rollupRetentionFloor() (time.Time, bool) {
	if api.RollupRetentionDays <= 0 {
		return time.Time{}, false
	}
	now := time.Now
	if api.now != nil {
		now = api.now
	}
	return now().Add(-time.Duration(api.RollupRetentionDays) * 24 * time.Hour), true
}

// rollupFilters is the part of a rollup read that does not depend on the level it reads: the
// model (the minute or the hour aggregate, each tenant-scoped through its own type), the
// retention floor, and the device, event-type and name filters. Time bounds are the caller's.
func (api *Api) rollupFilters(ctx context.Context, criteria MeasurementAggregationCriteria, model any,
	floor time.Time, hasFloor bool) *gorm.DB {
	db := api.RDB.DB(ctx).Model(model)
	if hasFloor {
		db = db.Where("bucket >= ?", floor)
	}
	if criteria.DeviceToken != nil {
		db = db.Where("device_token = ?", *criteria.DeviceToken)
	}
	if len(criteria.EventTypes) > 0 {
		db = db.Where("event_type IN ?", criteria.EventTypes)
	}
	if criteria.Name != nil {
		db = db.Where("name = ?", *criteria.Name)
	}
	return db
}

// Search for alert events that meet criteria.
func (api *Api) AlertEvents(ctx context.Context, criteria EventSearchCriteria) (*AlertEventSearchResults, error) {
	if err := checkEventTypeFilter(criteria.EventTypes); err != nil {
		return nil, err
	}
	if err := checkAnchorFilter(ctx, criteria.AnchorType, criteria.AnchorToken); err != nil {
		return nil, err
	}
	return readDeviceEvents(ctx, api, criteria.DeviceToken, criteria.AnchorType, func(ctx context.Context) (*AlertEventSearchResults, error) {
		return api.readAlertEvents(ctx, criteria)
	})
}

func (api *Api) readAlertEvents(ctx context.Context, criteria EventSearchCriteria) (*AlertEventSearchResults, error) {
	incarnation, err := api.deviceIncarnationBound(ctx, criteria.DeviceToken)
	if err != nil {
		return nil, err
	}
	results := make([]AlertEvent, 0)
	rows, pag, err := readEventPage(ctx, api.RDB, &AlertEvent{}, func(result *gorm.DB) *gorm.DB {
		result = commonEventFilters(criteria)(result)
		result = api.payloadRows(ctx, incarnation, "alert_events", result)
		return api.anchorFilter(ctx, criteria, result)
	}, criteria, results)
	if err != nil {
		return nil, err
	}
	results = rows
	return &AlertEventSearchResults{Results: results, Pagination: pag}, nil
}

// Search for state change (presence transition) events that meet criteria, newest first.
func (api *Api) StateChangeEvents(ctx context.Context, criteria EventSearchCriteria) (*StateChangeEventSearchResults, error) {
	if err := checkEventTypeFilter(criteria.EventTypes); err != nil {
		return nil, err
	}
	if err := checkAnchorFilter(ctx, criteria.AnchorType, criteria.AnchorToken); err != nil {
		return nil, err
	}
	return readDeviceEvents(ctx, api, criteria.DeviceToken, criteria.AnchorType, func(ctx context.Context) (*StateChangeEventSearchResults, error) {
		return api.readStateChangeEvents(ctx, criteria)
	})
}

func (api *Api) readStateChangeEvents(ctx context.Context, criteria EventSearchCriteria) (*StateChangeEventSearchResults, error) {
	incarnation, err := api.deviceIncarnationBound(ctx, criteria.DeviceToken)
	if err != nil {
		return nil, err
	}
	filters := func(result *gorm.DB) *gorm.DB {
		result = commonEventFilters(criteria)(result)
		result = api.payloadRows(ctx, incarnation, "state_change_events", result)
		return api.anchorFilter(ctx, criteria, result)
	}
	var rows []StateChangeEvent
	var pag rdb.SearchResultsPagination
	var next *string
	if criteria.After == nil {
		rows, pag, err = readEventPage(ctx, api.RDB, &StateChangeEvent{}, filters, criteria, make([]StateChangeEvent, 0))
	} else {
		rows, pag, next, err = rdb.FindKeysetPage(ctx, api.RDB, &StateChangeEvent{}, filters, rdb.KeysetPage{
			After: *criteria.After, Feed: "stateChangeEvents", PageSize: criteria.PageSize,
			Filters:      stateChangeCursorFilters(criteria, incarnation),
			IncludeTotal: criteria.IncludeTotal == nil || *criteria.IncludeTotal,
		}, func(row StateChangeEvent) stateChangePageKey {
			return stateChangePageKey{row.OccurredTime.UTC(), row.EventId, row.State, row.SessionId}
		}, func(db *gorm.DB, key stateChangePageKey) *gorm.DB {
			// The first condition repeats the row comparison's leading column as a plain
			// range: the device's time-ordered index can start at the boundary, which the
			// row comparison alone (its columns are not in index order) would not allow.
			return db.Where(`state_change_events.occurred_time <= ? AND (state_change_events.occurred_time,
				state_change_events.event_id, state_change_events.state, state_change_events.session_id) < (?, ?, ?, ?)`,
				key.OccurredTime, key.OccurredTime, key.EventID, key.State, key.SessionID)
		})
	}
	if err != nil {
		return nil, err
	}
	return &StateChangeEventSearchResults{Results: rows, Pagination: pag, EndCursor: next}, nil
}

// stateChangeCursorFilters is every facet that selects transitions, normalized
// (instants as UTC, event types sorted, nothing that pages or counts).
// The receipt floor identifies the resolved incarnation of a recreated token.
func stateChangeCursorFilters(c EventSearchCriteria, incarnation incarnationBound) any {
	utc := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		u := t.UTC()
		return &u
	}
	types := make([]string, 0, len(c.EventTypes))
	for _, t := range c.EventTypes {
		types = append(types, fmt.Sprint(t))
	}
	sort.Strings(types)
	return struct {
		Device                  *string
		IncarnationStart        time.Time
		Types                   []string
		Start, End              *time.Time
		AnchorType, AnchorToken *string
	}{c.DeviceToken, incarnation.deleted.UTC(), types, utc(c.StartTime), utc(c.EndTime), c.AnchorType, c.AnchorToken}
}

// The event ID belongs to the parent. State and session complete the same
// ordering tuple used by StateChangeEvent.DefaultOrder.
type stateChangePageKey struct {
	OccurredTime time.Time `json:"occurredTime"`
	EventID      []byte    `json:"eventId"`
	State        string    `json:"state"`
	SessionID    uint64    `json:"sessionId"`
}

// readEventPage keeps both pagination modes on the same filtered, scoped query.
func readEventPage[T any](ctx context.Context, manager *rdb.RdbManager, mdl rdb.Sortable,
	filters func(*gorm.DB) *gorm.DB, criteria EventSearchCriteria, rows []T) ([]T, rdb.SearchResultsPagination, error) {
	if criteria.IncludeTotal != nil && !*criteria.IncludeTotal {
		db, window := manager.ListPageOf(ctx, mdl, filters, criteria.Pagination)
		if err := seekDeviceEvents(db, mdl, criteria).Find(&rows).Error; err != nil {
			return nil, rdb.SearchResultsPagination{}, err
		}
		rows, window = rdb.TrimPage(rows, window)
		return rows, rdb.SearchResultsPagination{PageStart: window.PageStart, PageEnd: window.PageEnd,
			TotalRecordsAbsent: true, HasMore: &window.HasMore}, nil
	}
	db, pag := manager.ListOf(ctx, mdl, filters, criteria.Pagination)
	if err := seekDeviceEvents(db, mdl, criteria).Find(&rows).Error; err != nil {
		return nil, pag, err
	}
	// int64: a page number near MaxInt32 times the page size overflows the int32 page fields.
	more := int64(max(criteria.Pagination.PageNumber, 1))*int64(criteria.Pagination.EffectivePageSize()) < int64(pag.TotalRecords)
	pag.HasMore = &more
	return rows, pag, nil
}
