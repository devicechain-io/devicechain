// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-device-state/config"
	"github.com/devicechain-io/dc-device-state/model"
	util "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
)

// --------------------
// Device state resolver
// --------------------

type DeviceStateResolver struct {
	M model.DeviceState
	S *SchemaResolver
	C context.Context
}

func (r *DeviceStateResolver) Id() gql.ID {
	return gql.ID(fmt.Sprint(r.M.ID))
}

func (r *DeviceStateResolver) CreatedAt() *string {
	return util.FormatTime(r.M.CreatedAt)
}

func (r *DeviceStateResolver) UpdatedAt() *string {
	return util.FormatTime(r.M.UpdatedAt)
}

func (r *DeviceStateResolver) DeletedAt() *string {
	return util.FormatTime(r.M.DeletedAt.Time)
}

func (r *DeviceStateResolver) DeviceToken() string {
	return r.M.DeviceToken
}

func (r *DeviceStateResolver) Active() bool {
	return r.M.Active
}

func (r *DeviceStateResolver) LastConnectTime() *string {
	if r.M.LastConnectTime.Valid {
		return util.FormatTime(r.M.LastConnectTime.Time)
	}
	return nil
}

func (r *DeviceStateResolver) LastDisconnectTime() *string {
	if r.M.LastDisconnectTime.Valid {
		return util.FormatTime(r.M.LastDisconnectTime.Time)
	}
	return nil
}

func (r *DeviceStateResolver) LastActivityTime() *string {
	if r.M.LastActivityTime.Valid {
		return util.FormatTime(r.M.LastActivityTime.Time)
	}
	return nil
}

// InactivityAlarmTime is deprecated but served exactly as it was in v1.0: the instant the
// inactivity sweep marked the device inactive, from the stored column. The sweep sets it and
// an active device has it cleared, so a device that went offline by a DISCONNECTED transition
// (or was demoted to INFERRED afterwards) answers null, as it always did.
//
// It is not derived from lastDisconnectTime in general. That was tried in v1.1 and answered a time
// for a device no sweep ever marked inactive (CONNECTED, DISCONNECTED, then demoted to INFERRED).
// The !Active guard, and the requirement that the value not predate the last connect, cover a row
// a v1.1 pod resurrected or reconnected without clearing the column. v1.0 stamps the value after
// the last activity, so for a v1.0 row neither changes the answer.
//
// ONE SHAPE IS READ FROM lastDisconnectTime: the row a v1.1 pod's sweep leaves. That sweep stamped
// last_disconnect_time and not the column, and v1.1 pods keep sweeping for as long as a rolling
// upgrade lasts, so such rows appear after any one-time repair has run. The sweep stamps both
// columns with one instant, so the row is recognized as the repair recognizes it (sweptByV11): an
// inactive INFERRED row with no stored value whose last_disconnect_time is later than its
// presence_time, because a disconnect REPORT, the shape v1.0 answered null for, leaves
// presence_time at or after it. The answer is then the instant v1.0 would have stored.
func (r *DeviceStateResolver) InactivityAlarmTime() *string {
	m := r.M
	if m.Active {
		return nil
	}
	at := m.InactivityAlarmTime
	if !at.Valid && sweptByV11(m) {
		at = m.LastDisconnectTime
	}
	if at.Valid && !(m.LastConnectTime.Valid && at.Time.Before(m.LastConnectTime.Time)) {
		return util.FormatTime(at.Time)
	}
	return nil
}

// sweptByV11 reports whether an inactive row with no stored inactivity alarm time is the one a
// v1.1 sweep leaves. It states the same predicate as the repair migration's third statement
// (model.NewInactivityAlarmTimeRestoreSchema), and the two move together.
//
// It is a fingerprint, not a record: no column says a sweep wrote the disconnect, so the order of
// two timestamps stands in for it. A device whose reports arrive with a higher session and an
// EARLIER time than its last disconnect (a late echo over a clock step back) can match without
// ever having been swept, and then answers that disconnect time where v1.0 answered null. The
// field is deprecated, the case needs out-of-order presence reports, and the answer is a real
// disconnect instant of an inactive device.
func sweptByV11(m model.DeviceState) bool {
	return !m.Active && m.PresenceSource != model.PresenceSourceAsserted && !m.InactivityAlarmTime.Valid &&
		m.LastDisconnectTime.Valid && (!m.PresenceTime.Valid || m.LastDisconnectTime.Time.After(m.PresenceTime.Time))
}

// InactivityTimeout is the platform-wide window the inactivity sweep applies to every
// INFERRED device. It is a constant of the platform, not a stored value of the row.
func (r *DeviceStateResolver) InactivityTimeout() int32 {
	return int32(config.InactivityTimeout)
}

// ExternalId is the device's transport-native identity, denormalized (ADR-049); nil
// when the device has no external id.
func (r *DeviceStateResolver) ExternalId() *string {
	if r.M.ExternalId == "" {
		return nil
	}
	return &r.M.ExternalId
}

// Source is the event source that last drove this device. Null rather than empty when
// unset, matching ExternalId: both are denormalized from events, so a device that has not
// yet produced one has no answer rather than a blank one.
func (r *DeviceStateResolver) Source() *string {
	if r.M.Source == "" {
		return nil
	}
	return &r.M.Source
}

// PresenceSource is INFERRED or ASSERTED (ADR-067).
func (r *DeviceStateResolver) PresenceSource() string {
	return r.M.PresenceSource
}

// SessionId is the last-applied presence transition's ordering epoch, returned as a
// String because it is a UnixNano value that overflows a 32-bit GraphQL Int.
func (r *DeviceStateResolver) SessionId() string {
	return strconv.FormatUint(r.M.SessionId, 10)
}

// PresenceTime is the last-applied presence transition's time; nil until the first.
func (r *DeviceStateResolver) PresenceTime() *string {
	if r.M.PresenceTime.Valid {
		return util.FormatTime(r.M.PresenceTime.Time)
	}
	return nil
}

// DroppedMeasurementCount is the number of (key, reason) rows in the device's drop record. It
// asks the database only when the field is selected, once per resolver, under the caller's own
// tenant and scope. The count of one device is far below a GraphQL Int.
func (r *DeviceStateResolver) DroppedMeasurementCount() (int32, error) {
	n, err := r.S.GetApi(r.C).DroppedMeasurementCount(r.C, r.M.DeviceToken)
	if err != nil {
		return 0, err
	}
	return int32(n), nil
}

// --------------------------
// Latest measurement resolver
// --------------------------

type LatestMeasurementResolver struct {
	M model.LatestMeasurement
	S *SchemaResolver
	C context.Context
}

func (r *LatestMeasurementResolver) Id() gql.ID {
	return gql.ID(fmt.Sprint(r.M.ID))
}

func (r *LatestMeasurementResolver) CreatedAt() *string {
	return util.FormatTime(r.M.CreatedAt)
}

func (r *LatestMeasurementResolver) UpdatedAt() *string {
	return util.FormatTime(r.M.UpdatedAt)
}

func (r *LatestMeasurementResolver) DeletedAt() *string {
	return util.FormatTime(r.M.DeletedAt.Time)
}

func (r *LatestMeasurementResolver) DeviceToken() string {
	return r.M.DeviceToken
}

func (r *LatestMeasurementResolver) Name() string {
	return r.M.Name
}

// TextValue is a STRING reading's value; null for a numeric one.
func (r *LatestMeasurementResolver) TextValue() *string {
	return r.M.TextValue
}

func (r *LatestMeasurementResolver) Value() *float64 {
	if r.M.Value.Valid {
		return &r.M.Value.Float64
	}
	return nil
}

// Classifier is the id of the metric definition the reading was bound to. It is refused,
// not wrapped, once that id no longer fits a GraphQL Int — which the normal path reaches
// once metric-definition ids pass 2147483647. The field is nullable, so on the wire only
// it goes null and the reading's value still resolves.
func (r *LatestMeasurementResolver) Classifier() (*int32, error) {
	return util.StoredInt32Ptr("classifier", r.M.Classifier)
}

// Unit is the bound metric definition's unit, denormalized (ADR-016); nil for an
// undeclared measurement.
func (r *LatestMeasurementResolver) Unit() *string {
	return r.M.Unit
}

// DataType is the bound metric definition's data type, denormalized so a reader can
// interpret the value (e.g. render a 0/1 BOOLEAN as false/true); nil when unbound.
func (r *LatestMeasurementResolver) DataType() *string {
	return r.M.DataType
}

// OccurredTime is the reading's timestamp; it is a required field and always set.
func (r *LatestMeasurementResolver) OccurredTime() string {
	if s := util.FormatTime(r.M.OccurredTime); s != nil {
		return *s
	}
	return ""
}

// ---------------------------
// Dropped measurement resolver
// ---------------------------

type DroppedMeasurementResolver struct {
	M model.DroppedMeasurement
	S *SchemaResolver
	C context.Context
}

func (r *DroppedMeasurementResolver) Id() gql.ID {
	return gql.ID(fmt.Sprint(r.M.ID))
}

func (r *DroppedMeasurementResolver) CreatedAt() *string {
	return util.FormatTime(r.M.CreatedAt)
}

func (r *DroppedMeasurementResolver) UpdatedAt() *string {
	return util.FormatTime(r.M.UpdatedAt)
}

// DeletedAt is always null: nothing soft-deletes a drop row (the Model interface carries it).
func (r *DroppedMeasurementResolver) DeletedAt() *string {
	return nil
}

func (r *DroppedMeasurementResolver) DeviceToken() string {
	return r.M.DeviceToken
}

func (r *DroppedMeasurementResolver) Name() string {
	return r.M.Name
}

// Reason is the enum value of the stored reason (see droppedReasonEnum).
func (r *DroppedMeasurementResolver) Reason() string {
	return droppedReasonEnum(r.M.Reason)
}

func (r *DroppedMeasurementResolver) LastValue() string {
	return r.M.LastValue
}

// Count saturates at the largest GraphQL Int rather than being refused: the field is non-null
// inside a non-null list, so a refusal would blank the whole record for a device that has been
// sending one text key long enough, and "more than two billion" is the true answer.
func (r *DroppedMeasurementResolver) Count() int32 {
	if r.M.Count > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(r.M.Count)
}

func (r *DroppedMeasurementResolver) FirstTime() string {
	if s := util.FormatTime(r.M.FirstTime); s != nil {
		return *s
	}
	return ""
}

func (r *DroppedMeasurementResolver) LastTime() string {
	if s := util.FormatTime(r.M.LastTime); s != nil {
		return *s
	}
	return ""
}

// droppedReasonEnum maps a reason of the shared vocabulary (resolvedevent.DroppedReasons) to its
// GraphQL enum value. The enum is the vocabulary upper-cased, and dropped_reason_test.go pins
// that the schema declares exactly those values, so a reason added to the vocabulary without the
// enum fails the build.
func droppedReasonEnum(reason string) string {
	return strings.ToUpper(reason)
}

// -----------------------
// Latest location resolver
// -----------------------

type LatestLocationResolver struct {
	M model.LatestLocation
	S *SchemaResolver
	C context.Context
}

func (r *LatestLocationResolver) Id() gql.ID {
	return gql.ID(fmt.Sprint(r.M.ID))
}

func (r *LatestLocationResolver) CreatedAt() *string {
	return util.FormatTime(r.M.CreatedAt)
}

func (r *LatestLocationResolver) UpdatedAt() *string {
	return util.FormatTime(r.M.UpdatedAt)
}

func (r *LatestLocationResolver) DeletedAt() *string {
	return util.FormatTime(r.M.DeletedAt.Time)
}

func (r *LatestLocationResolver) DeviceToken() string {
	return r.M.DeviceToken
}

// The coordinates are nullable end to end: a fix reports only what its sensor
// produced, and null must stay null rather than surfacing as 0 — the equator, sea
// level, stationary and due north are all real values a consumer would believe.
func (r *LatestLocationResolver) Latitude() *float64  { return nullFloat(r.M.Latitude) }
func (r *LatestLocationResolver) Longitude() *float64 { return nullFloat(r.M.Longitude) }
func (r *LatestLocationResolver) Elevation() *float64 { return nullFloat(r.M.Elevation) }
func (r *LatestLocationResolver) Accuracy() *float64  { return nullFloat(r.M.Accuracy) }
func (r *LatestLocationResolver) VerticalAccuracy() *float64 {
	return nullFloat(r.M.ReportedVerticalAccuracy())
}
func (r *LatestLocationResolver) Speed() *float64   { return nullFloat(r.M.Speed) }
func (r *LatestLocationResolver) Heading() *float64 { return nullFloat(r.M.Heading) }

// OccurredTime is the fix's timestamp; it is a required field and always set.
func (r *LatestLocationResolver) OccurredTime() string {
	if s := util.FormatTime(r.M.OccurredTime); s != nil {
		return *s
	}
	return ""
}

// nullFloat maps a nullable column to a nullable GraphQL Float. It returns a pointer
// into a COPY, never into r.M — taking the address of a struct field here would let a
// consumer's write reach the resolver's model.
func nullFloat(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

// ------------------------------------
// Device state search results resolver
// ------------------------------------

type DeviceStateSearchResultsResolver struct {
	M model.DeviceStateSearchResults
	S *SchemaResolver
	C context.Context
}

func (r *DeviceStateSearchResultsResolver) Results() []*DeviceStateResolver {
	resolvers := make([]*DeviceStateResolver, 0)
	for _, current := range r.M.Results {
		resolvers = append(resolvers,
			&DeviceStateResolver{
				M: current,
				S: r.S,
				C: r.C,
			})
	}
	return resolvers
}

func (r *DeviceStateSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{
		M: r.M.Pagination,
		S: r.S,
		C: r.C,
	}
}
