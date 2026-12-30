// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Presence-source discriminator values (ADR-067 decision 3). A DeviceState is
// INFERRED until a presence-asserting transport (Sparkplug, real-MQTT LWT) first
// produces for it, after which it is ASSERTED. Any value that is not exactly
// ASSERTED is treated as inferred (fail-safe toward today's behavior).
const (
	PresenceSourceInferred = "INFERRED"
	PresenceSourceAsserted = "ASSERTED"
)

// MaxAssertedPageSize is the largest page AssertedDeviceStates will serve.
//
// It is a REFUSAL threshold, not a clamp: a caller asking for more is answered with an
// error rather than a quietly smaller page. Callers walk this query until a page comes
// back shorter than the one they asked for, so a silently reduced page would be read as
// the end of the set — and the walk would stop with most of the fleet unread, which for
// a presence reconciler means treating connected devices as absent.
//
// 1000 sits an order of magnitude below where a page could threaten the caller's read
// limit even with the longest legal device tokens, which leaves the bound about memory
// and round trips rather than about being just barely safe.
const MaxAssertedPageSize = 1000

// DeviceState is the live current-state projection for one device (ADR-012):
// connectivity + activity timestamps, distinct from the
// append-only event history. One row per device.
//
// TODO(next MAJOR release): the device_states columns inactivity_timeout (NOT NULL DEFAULT 600)
// and inactivity_alarm_time are no longer read or written by this release, and stay only
// because dropping them would break a rolling upgrade (older pods still write them; the
// bridge triggers mirror inactivity_alarm_time into
// inactivity_alarm_time_v2 for them). Drop both columns, the triggers and their function in one
// appended migration in the next MAJOR release (expand/contract).
type DeviceState struct {
	gorm.Model
	// TenantId is spelled out rather than embedded from rdb.TenantScoped (the tenant-scope
	// callback finds it by name either way) so it can LEAD the unique index the projection's
	// upserts arbitrate on: a device token is unique only per tenant. Production never
	// AutoMigrates this struct — the migrations create that index from their own snapshots —
	// so the tag is for the databases tests build from the live model, where without it
	// `ON CONFLICT (tenant_id, device_token)` has no arbiter and is refused.
	TenantId    string `gorm:"uniqueIndex:idx_device_state_tenant_token,priority:1;index;not null;size:128"`
	DeviceToken string `gorm:"uniqueIndex:idx_device_state_tenant_token,priority:2"`
	// Incarnation is the device-management row id, learned at creation from the event.
	// Pre-existing NULL rows are stamped only by the orphan sweep.
	Incarnation sql.NullInt64 `gorm:"type:bigint"`
	// ExternalId denormalizes the device's external id (ADR-049) from the resolved
	// event so the projection is queryable by transport-native identity (ADR-067 SP4b
	// failover reconciliation enumerates asserted-active devices by their Sparkplug
	// "{group}/{node}[/{device}]" external id). Empty when the device has no external id.
	ExternalId string `gorm:"type:text"`
	// Source denormalizes the event Source that last drove this device (e.g.
	// "sparkplug:{hostId}"). SP4b failover reconciliation scopes its asserted-active
	// enumeration to its OWN source, so two Sparkplug sources on one tenant (distinct
	// brokers) can never cross-disconnect each other's devices (ADR-067 SP4b). Empty for
	// a device that has never produced an event carrying a source.
	Source             string `gorm:"type:text"`
	Active             bool
	LastConnectTime    sql.NullTime
	LastDisconnectTime sql.NullTime
	LastActivityTime   sql.NullTime
	// InactivityAlarmTime is when the inactivity sweep marked the device inactive for going
	// silent. Set by the sweep alone, cleared when the device becomes active again, and
	// served as the deprecated GraphQL inactivityAlarmTime. A DISCONNECTED transition, a
	// demotion or any other change of lastDisconnectTime never touches it.
	InactivityAlarmTime sql.NullTime `gorm:"column:inactivity_alarm_time_v2"`
	// PresenceSource discriminates authoritative from inferred presence (ADR-067
	// decision 3): INFERRED (default) derives Active from activity + the inactivity
	// sweep, unchanged; ASSERTED takes Active ONLY from a StateChange — a data event
	// advances LastActivityTime but never flips Active, and the sweep skips it (its
	// offline is a DEATH/LWT, not a data-silence timeout).
	//
	// The value moves in BOTH directions. A source that is releasing custody — because
	// its presence tap is being disabled, or because an operator said so — sends a
	// DEMOTED claim, which returns the row to INFERRED so the two repair mechanisms the
	// asserted path suppresses (the sweep, the implicit heartbeat) can reach it again.
	// Without that, a row frozen at whatever it last held stays frozen for as long as
	// nothing asserts about it, which is indefinitely.
	PresenceSource string `gorm:"type:varchar(16);not null;default:INFERRED"`
	// SessionId + PresenceTime are the last-applied presence transition's ordering key
	// (ADR-067 decision 4): a StateChange is applied only when it is not older than
	// this by (SessionId, PresenceTime), DISCONNECTED winning an equal stamp. Zero /
	// NULL until the first presence claim of any kind.
	//
	// They are NOT "unused for INFERRED devices": a demoted row is INFERRED and still
	// carries the stamp of the demotion, which is precisely what stops a late echo from
	// the released session re-asserting it. Read PresenceTime.Valid, never
	// PresenceSource, to ask whether any source has ever spoken for this device.
	SessionId    uint64 `gorm:"not null;default:0"`
	PresenceTime sql.NullTime
	// ScopeAnchors are the device's owners ("customer:acme", one per tracked relationship)
	// as the live view last learned them: what a member limited to some customers is
	// matched against (ADR-081), here and — through HeldAnchors — on the device's latest
	// readings and position. NULL until the first event or ownership fact that carries
	// them; NULL and empty both match no scope.
	//
	// Two writers stamp it, the resolved event (its anchors) and the device ownership-changed
	// fact (the device's whole current set), and nothing orders one stream against the
	// other. ScopeAnchorsAt is what does: see ownershipPrecedence.
	ScopeAnchors rdb.Anchors `gorm:"type:text[]"`
	// ScopeAnchorsAt is the PRECEDENCE of the stamp in ScopeAnchors: a stamp replaces it only
	// when strictly later. An event's stamp is its receipt time; a fact's is the moment of the
	// change plus ownershipSettle. NULL until the first stamp.
	ScopeAnchorsAt sql.NullTime
}

// ScopedBy implements rdb.ScopedModel (ADR-081): a member limited to some customers sees
// the live state of the devices those customers currently own, by the stamp the row
// carries. Scoped writes are refused; only the projection writes this table.
func (DeviceState) ScopedBy() rdb.ScopeRule { return rdb.AnchorColumn("scope_anchors") }

// deviceOwners is the rule of a row that belongs to one device's live view — a latest
// reading, a last-known position — and so is visible exactly when the device's state row
// is: its owners are held ONCE, on that row, and never copied, so an ownership change moves
// every row of the device in one write.
var deviceOwners = rdb.HeldAnchors(rdb.AnchorHolder{
	Model:  &DeviceState{},
	Keys:   []rdb.KeyPair{{Set: "device_token", Row: "device_token"}},
	Column: "scope_anchors",
})

// DefaultOrder implements rdb.Sortable: newest projection row first, tiebroken on the
// row id.
//
// The tiebreak is id rather than a token because this table has no registry token —
// device_token names the DEVICE, and it is unique only together with the tenant, so it
// is not the column to hang a total order on. id is both unique and monotonic, which
// makes it a truthful tiebreak for "newest" as well as a correct one.
//
// 🔴 This is the order for the PAGED search only (DeviceStates). AssertedDeviceStates
// walks a keyset cursor with its own `id ASC` and does not go through ListOf — its
// order IS its cursor, and it must stay ascending on id.
func (DeviceState) DefaultOrder() string {
	return "device_states.created_at DESC, device_states.id DESC"
}

// AuditExempt opts the device-state projection out of the audit journal
// (ADR-019): it is high-volume derived connectivity/activity state recomputed
// from the event stream, not a control-plane entity mutation.
func (DeviceState) AuditExempt() bool { return true }

// LatestMeasurement is the current (most-recent) value of one named measurement
// for one device — the O(1) "what is it right now?" projection beside the
// append-only measurement history in event-management. One row per
// (tenant, device, name). Value holds numeric readings; STRING readings use inline
// TextValue or a digest-linked LatestMeasurementText, hydrated before serving.
// A reading that is neither is skipped upstream. Position has its own sibling
// projection, LatestLocation. Bounded by (devices × metrics-per-device), so it
// never grows with history.
type LatestMeasurement struct {
	gorm.Model
	// TenantId is spelled out rather than embedded from rdb.TenantScoped (the tenant-scope
	// callback finds it by name either way) so it can LEAD the unique index the projection's
	// upserts arbitrate on: a device token is unique only per tenant. Production never
	// AutoMigrates this struct — the migrations create that index from their own snapshots —
	// so the tag is for the databases tests build from the live model, where without it
	// `ON CONFLICT (tenant_id, device_token, name)` has no arbiter and is refused.
	TenantId    string `gorm:"uniqueIndex:idx_latest_measurement_tenant_device_name,priority:1;index;not null;size:128"`
	DeviceToken string `gorm:"uniqueIndex:idx_latest_measurement_tenant_device_name,priority:2"`
	Name        string `gorm:"uniqueIndex:idx_latest_measurement_tenant_device_name,priority:3"`
	Value       sql.NullFloat64
	// TextValue is inline STRING text on disk and the full text after API hydration.
	// It is kept apart from Value because a string is not a number. Nullable with no default,
	// so rows written before the column existed, and by pods that predate it, read NULL (see
	// NewLatestMeasurementTextValueSchema). During a rolling upgrade a row can briefly hold both:
	// an unchanged v1.9 pod parses a numeric-looking STRING into Value and leaves the old text in
	// place until a newer pod writes the row again.
	TextValue *string `gorm:"type:text"`
	// TextDigest points at the long-text sibling; nil for short text or numbers.
	// Text longer than latestTextInlineBytes is stored off-row: TextValue is NULL on disk and
	// the sibling holds the text under this digest. Rows the previous release wrote may still
	// hold long text inline (with a digest), so reads always prefer a non-NULL TextValue and
	// hydrate from the sibling only when it is NULL.
	TextDigest []byte `gorm:"type:bytea"`
	Classifier *uint
	// Unit + DataType are denormalized from the bound metric definition (ADR-016),
	// mirroring the measurement_events history projection, so the last-known value is
	// self-describing without a cross-service hop into device-management. Both are
	// null for an undeclared (unbound) measurement. Unit is unbounded text to match
	// the source column; DataType is a closed enum.
	Unit         *string `gorm:"type:text"`
	DataType     *string `gorm:"type:varchar(32)"`
	OccurredTime time.Time
}

// AuditExempt: a high-volume derived telemetry projection, not a control-plane
// mutation (ADR-019) — same rationale as DeviceState.
func (LatestMeasurement) AuditExempt() bool { return true }

// ScopedBy implements rdb.ScopedModel: a latest reading is visible when its device's live
// state is (deviceOwners).
func (LatestMeasurement) ScopedBy() rdb.ScopeRule { return deviceOwners }

// LatestMeasurementInput is one (name, value, occurredAt) reading to upsert into
// the latest-value projection.
type LatestMeasurementInput struct {
	Name  string
	Value sql.NullFloat64
	// TextValue is a STRING reading's value; Value is not Valid when it is set.
	TextValue    *string
	Classifier   *uint
	Unit         *string
	DataType     *string
	OccurredTime time.Time
}

// LatestLocation is the current (most-recent) position of one device — the O(1)
// "where is it right now?" projection beside the append-only location history in
// event-management. One row per (tenant, device): a device has exactly one current
// position, so unlike LatestMeasurement there is no per-name dimension. Bounded by
// the device count, so it never grows with history.
//
// The coordinate contract is fixed platform-wide and is NOT restated per row: WGS84 /
// EPSG:4326 decimal degrees, elevation and accuracy in metres (elevation above the
// ELLIPSOID, not mean sea level), speed in metres per second, heading in degrees
// clockwise from true north in [0, 360). Values arrive already range-checked at decode.
//
// 🔴 The column widths are the ones event-management's LocationEvent uses, deliberately
// and not by coincidence: this projection and that history are two views of the same
// fix, so a fix that round-trips into the history must round-trip into here at the same
// precision. Widening or narrowing one without the other makes the "current" position
// disagree with the most recent historical one.
//
// Every coordinate is nullable. A fix is not required to carry elevation, accuracy,
// speed or heading — most do not — and NULL says "not reported", which zero does not.
type LatestLocation struct {
	gorm.Model
	// TenantId is spelled out rather than embedded from rdb.TenantScoped (the tenant-scope
	// callback finds it by name either way) so it can LEAD the unique index the projection's
	// upserts arbitrate on: a device token is unique only per tenant. Production never
	// AutoMigrates this struct — the migrations create that index from their own snapshots —
	// so the tag is for the databases tests build from the live model, where without it
	// `ON CONFLICT (tenant_id, device_token)` has no arbiter and is refused.
	TenantId    string          `gorm:"uniqueIndex:idx_latest_location_tenant_device,priority:1;index;not null;size:128"`
	DeviceToken string          `gorm:"uniqueIndex:idx_latest_location_tenant_device,priority:2"`
	Latitude    sql.NullFloat64 `gorm:"type:decimal(10,8)"`
	Longitude   sql.NullFloat64 `gorm:"type:decimal(11,8)"`
	Elevation   sql.NullFloat64 `gorm:"type:decimal(12,4)"`
	Accuracy    sql.NullFloat64 `gorm:"type:decimal(12,4)"`
	Speed       sql.NullFloat64 `gorm:"type:decimal(12,4)"`
	Heading     sql.NullFloat64 `gorm:"type:decimal(7,4)"`
	// VerticalAccuracy is the stated error of Elevation in metres. VerticalAccuracyAt is the
	// OccurredTime of the fix that stated it: a pod of an older release replaces the fix
	// without touching either column, so read it through ReportedVerticalAccuracy.
	VerticalAccuracy   sql.NullFloat64 `gorm:"type:decimal(12,4)"`
	VerticalAccuracyAt sql.NullTime
	// OccurredTime is the fix's own event time, and it is the projection's ORDERING
	// KEY, not decoration: the merge only advances a row when the incoming fix is
	// strictly newer, so a redelivered or out-of-order fix can never move a device
	// backwards to a position it has already left.
	OccurredTime time.Time
}

// ReportedVerticalAccuracy is the vertical error of this fix, NULL when the stored one
// belongs to an earlier fix.
func (l *LatestLocation) ReportedVerticalAccuracy() sql.NullFloat64 {
	if !l.VerticalAccuracyAt.Valid || !l.VerticalAccuracyAt.Time.Equal(l.OccurredTime) {
		return sql.NullFloat64{}
	}
	return l.VerticalAccuracy
}

// AuditExempt: a high-volume derived position projection, not a control-plane
// mutation (ADR-019) — same rationale as DeviceState.
func (LatestLocation) AuditExempt() bool { return true }

// ScopedBy implements rdb.ScopedModel: a last-known position is visible when its device's
// live state is (deviceOwners). The position doors also require location:read, which is
// outside the read-only baseline for scoped members as for everyone else.
func (LatestLocation) ScopedBy() rdb.ScopeRule { return deviceOwners }

// LatestLocationInput is one positional fix to upsert into the last-known-position
// projection. Every coordinate is a nullable float because a fix reports only what
// its sensor produced.
type LatestLocationInput struct {
	Latitude     sql.NullFloat64
	Longitude    sql.NullFloat64
	Elevation    sql.NullFloat64
	Accuracy     sql.NullFloat64
	Speed        sql.NullFloat64
	Heading      sql.NullFloat64
	OccurredTime time.Time
	// VerticalAccuracy is the stated error of Elevation in metres.
	VerticalAccuracy sql.NullFloat64
}

// Search criteria for locating device states. Note: DeviceToken is filterable via
// the API but is not exposed in the GraphQL criteria; use deviceStatesByDeviceToken
// for token lookups.
type DeviceStateSearchCriteria struct {
	rdb.Pagination
	Active *bool
	// PresenceSource, when set, keeps only rows whose presence source is exactly this value
	// (ASSERTED or INFERRED). Together with Active=false it separates a reported disconnect
	// from mere silence. Any other value is refused rather than matched to nothing.
	PresenceSource *string
}

// Results for device state search.
type DeviceStateSearchResults struct {
	Results    []DeviceState
	Pagination rdb.SearchResultsPagination
}
