// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// AlarmState is the lifecycle state of a raised alarm (ADR-041). Combined with the
// Acknowledged flag it yields the four-state model {ACTIVE,CLEARED}×{ACK,UNACK}:
// ACTIVE means the condition is currently met, CLEARED means it has resolved. A
// single alarm row transitions between these in place — a re-raise flips a CLEARED
// row back to ACTIVE rather than spawning a new row (dedup by construction).
type AlarmState string

const (
	AlarmStateActive  AlarmState = "ACTIVE"
	AlarmStateCleared AlarmState = "CLEARED"
)

// Valid reports whether the state names one of the known alarm states.
func (s AlarmState) Valid() bool {
	switch s {
	case AlarmStateActive, AlarmStateCleared:
		return true
	default:
		return false
	}
}

// String returns the underlying string value.
func (s AlarmState) String() string { return string(s) }

// Alarm is a first-class, raised alarm (ADR-041) — the operational alarm object. A
// DETECT rule raises one (ADR-057, via the contributor-set integrator) when its
// condition fires, keyed by (originator, AlarmKey): there is at most one
// live Alarm per that key, so re-crossings dedup into the same row and severity
// escalates in place (ADR-041 dec 3/4). Alarm history is the re-emitted state-change
// event stream (a later slice), NOT one row per occurrence.
//
// The originator is addressed uniformly by (OriginatorType, OriginatorId) — the same
// ADR-013 entity addressing used by EntityAttribute and EntityRelationship — so an
// alarm can in principle be raised on any entity (today alarms are raised on the
// device); referential integrity for that reference is app-layer (the delete cascade
// removes an entity's alarms).
type Alarm struct {
	gorm.Model
	rdb.TenantScoped
	rdb.TokenReference
	rdb.MetadataEntity

	OriginatorType string // entity.Type of the originator (today: "device")
	OriginatorId   uint   // resolved id of the originator within the tenant

	AlarmKey  string // the alarm key the raising rule targets (ADR-041 dec 3)
	MetricKey string // the watched measurement, denormalized for display

	State        string // one of AlarmState (ACTIVE | CLEARED)
	Acknowledged bool   // an operator has acknowledged the alarm
	Severity     string // one of AlarmSeverity; escalates in place to the highest satisfied tier

	RaisedTime       time.Time      // when the alarm first went (or most recently returned to) ACTIVE
	ClearedTime      sql.NullTime   // when the condition last resolved; set while CLEARED
	AcknowledgedTime sql.NullTime   // when an operator acknowledged
	AcknowledgedBy   sql.NullString // identity that acknowledged (opaque operator reference)
	// LastValue is the reading that most recently RAISED a contribution to this alarm. There is no
	// per-sample evaluation any more (that was the retired measurement evaluator), so it is stamped
	// only from a value-bearing edge and only ever moves forward: an edge with no value — every
	// resolve, and any silence-driven raise from an absence/duration rule — deliberately leaves the
	// column as it was rather than NULLing it, so one contributor resolving does not erase a
	// co-contributor's real reading.
	LastValue sql.NullFloat64

	// Contributors is the ADR-057 contributor set: the JSON-encoded {ruleID → AlarmContributor} map
	// the DETECT+REACT integrator reference-counts to derive State + Severity (raise adds/updates a
	// contributor, resolve tombstones it, the alarm clears when no contributor is active). NULL/empty
	// for a legacy measurement-evaluator-raised alarm (the evaluator is retired at slice 6); the
	// integrator populates it. See alarm_contributor.go for the reduction.
	Contributors datatypes.JSON `gorm:"type:jsonb"`
	// ContributorVersion is the optimistic-concurrency guard for the contributor set: the integrator
	// bumps it on every fold and CAS-writes on the value it read, so a concurrent fold (two HA replicas
	// share the raise-alarm durable consumer) that raced in between fails the predicate and the edge is
	// re-read + re-folded rather than clobbered. Unlike the retired evaluator's self-healing scalar
	// columns, the contributor set is an ACCUMULATOR — a lost write is permanent state divergence, not
	// a transient skew — so it needs a real CAS. Untouched by the operator ack/clear paths (a state
	// change there is caught by the co-predicated `state`).
	ContributorVersion uint `gorm:"not null;default:0"`

	// ScopeAnchors are the device's anchors ("customer:acme", one per tracked relationship)
	// when the alarm was raised — stamped at its first raise and again whenever it is
	// re-raised after clearing, so each alarm cycle carries the owner the device had when
	// that cycle began (ADR-081). It is what a member whose access is limited to some
	// customers is matched against (Alarm.ScopedBy): NULL or empty matches no scope, so an
	// alarm raised before the stamp existed is invisible to them. Only the raise path writes
	// it; a scoped caller's acknowledge or clear may never touch it.
	ScopeAnchors rdb.Anchors `gorm:"type:text[]"`

	// PositionDerived is true once a rule that tests geofence containment has contributed to the
	// alarm (RaiseAlarmRequest.RequiresPosition). Such an alarm says when its device entered or
	// left a fence, so a caller without location:read never reads it (position_withholding.go),
	// exactly as it never receives the rule's live detections. true is sticky: once set it is never
	// cleared, because the alarm's history already carries the position. false is "no such rule
	// has contributed". NULL is "not classified yet": an alarm written by a replica older than the
	// column, or folded from an edge whose producer predates the flag. NULL is withheld like true
	// and classified by position_classify.go. Only the integrator and the classifier write it.
	PositionDerived *bool

	// PositionClassifiedVersion is the ContributorVersion at which PositionDerived was last
	// decided. false is a verdict about a contributor SET, so it holds only while the set it was
	// decided for is the set the row carries: a fold that bumps the version without carrying the
	// stamp forward (a replica older than this column, during a rolling upgrade) leaves a false
	// that is no longer known to be right. The database turns such a false back into NULL in the
	// same write (trigger alarm_position_stale, schema/migration_alarm_position_stamp.go), and
	// the classifier decides it again. NULL is "never stamped". Only the integrator and the
	// classifier write it.
	PositionClassifiedVersion *uint
}

// DefaultOrder implements rdb.Sortable. An alarm does not follow the registry default:
// created_at records when the ROW was first inserted, but a re-raise flips a CLEARED
// row back to ACTIVE in place, so the row's age stops tracking the alarm's age the
// moment it cycles. raised_time is the column an operator means by "newest".
//
// The clause used to live in the AlarmSearch filters closure, which is why it reads
// familiar; it belongs here so one place per model says what the order is. Its reason
// is unchanged: the heap order shifts under every in-place UPDATE (ack, escalation, a
// last-value write on each contributing edge), so an unordered read would reshuffle
// rows and move page boundaries under a console that reconciles by re-querying.
// raised_time is not unique — a burst of contributors can share an instant — so the
// monotonic id is the total tiebreak.
func (Alarm) DefaultOrder() string {
	return "alarms.raised_time DESC, alarms.id DESC"
}

// Search criteria for locating alarms. All facets are optional and AND together;
// OriginatorToken restricts to a single entity by its (type, token).
type AlarmSearchCriteria struct {
	Owner                   *AlarmOwnerFilter
	RaisedDuringSuppression *bool
	rdb.Pagination
	OriginatorType  *string // entity type of the originator (e.g. "device")
	OriginatorToken *string // originator entity token (resolved to OriginatorId)
	State           *string // ACTIVE | CLEARED
	Severity        *string
	Acknowledged    *bool
	AlarmKey        *string
	// DeviceType restricts to alarms raised on a device of this type, by the type's token. An
	// unknown token finds nothing, as an unknown originator does. Which devices count is the
	// caller's own device read: a member whose access is limited to some customers reaches only
	// the devices its scope owns, so an alarm it can see on a device it no longer owns is under no
	// type (see AlarmCountsByDeviceType, which classifies by the same read).
	DeviceType *string
	// StartTime and EndTime (RFC 3339, each optional, both inclusive) keep the alarms whose span
	// OVERLAPS the range: raised at or before EndTime, and still active or cleared at or after
	// StartTime. An alarm raised before StartTime that was still active during the range counts,
	// which is what a chart drawing alarms as spans over a time axis needs. The span is the alarm's
	// CURRENT cycle: a re-raise reuses the row and sets raised_time to the new event time, so a prior
	// cycle of the same alarm is no longer a row. A value that is not RFC 3339 is an error.
	StartTime *string
	EndTime   *string
	// Anchor restricts to alarms stamped with this customer, area or asset: where the device
	// was when the alarm cycle began, not where it is now. For a caller limited to part of the
	// tenant the result is also limited to its own scope (see ResolveAlarmAnchor).
	Anchor *AlarmAnchor
	After  *string // nil uses page numbers; an empty string starts a cursor walk
	// SkipCursorTotal omits the count when the caller does not select totalRecords.
	SkipCursorTotal bool
}

// Criteria for counting alarms by their originating device's type. The facets are the alarm
// search's (minus paging and the type itself, which is the grouping) and AND together.
type AlarmCountCriteria struct {
	Owner           *AlarmOwnerFilter
	OriginatorType  *string
	OriginatorToken *string
	State           *string
	Severity        *string
	Acknowledged    *bool
	AlarmKey        *string
	// Anchor is as on AlarmSearchCriteria.
	Anchor *AlarmAnchor
}

// AlarmDeviceTypeCount is how many matching alarms are raised on devices of one type at one
// severity. A caller folds the severities of a type into its total and its worst.
type AlarmDeviceTypeCount struct {
	DeviceType *DeviceType
	Severity   string
	Count      int
}

// AlarmSeverityCount is how many matching alarms are at one severity.
type AlarmSeverityCount struct {
	Severity string
	Count    int
}

// Results for an alarm search.
type AlarmSearchResults struct {
	Results    []Alarm
	Pagination rdb.SearchResultsPagination
	EndCursor  *string
}
