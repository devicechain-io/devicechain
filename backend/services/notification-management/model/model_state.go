// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// NotificationState is the per-alarm notification/escalation state (ADR-017): one
// row per RAISED alarm (keyed by its unique AlarmToken), tracking what the service
// has done about that alarm, not the alarm itself. It is deliberately a small
// upserted state row — NOT an alarm-transition history (which is owned by
// device-management/event-management, ADR-041).
//
// 🔴 A RE-RAISE IS NOT A NEW ROW. device-management reactivates the SAME alarm on a fresh
// cycle — same token, back to ACTIVE, acknowledgement reset — so one row serves every
// cycle of an alarm, and CycleRaisedAt says which cycle its per-cycle fields describe.
//
// This slice (N.B) defines the table and its read surface as the substrate the
// dispatcher (N.C) writes on each delivery and the escalation scheduler (N.D)
// reads to decide re-notification: AcknowledgedAt drives escalation stop, the
// notified timestamps drive throttle, and the escalation fields drive tiering.
// Population is intentionally deferred to N.C — the columns exist now so those
// slices are pure additions, never a schema migration on live data.
type NotificationState struct {
	gorm.Model
	rdb.TenantScoped

	// AlarmToken is the raised alarm's unique token — the natural key (one state
	// row per raised alarm). AlarmKey is the (originator, alarmKey) logical key,
	// kept for reference/grouping. Severity is the alarm's current severity.
	AlarmToken string `gorm:"not null;size:128"`
	AlarmKey   string `gorm:"not null;size:256"`
	Severity   string `gorm:"size:16"`
	// SeverityAt orders severity changes within a cycle. Held releases and
	// scheduled pages can advance LastNotifiedAt without a newer alarm event.
	SeverityAt sql.NullTime
	// Older pods can overwrite Severity without writing SeverityAt. Keep the
	// value and cycle that went with the clock so readers can detect that
	// case. A de-escalation may precede the first page of a later cycle.
	OrderedSeverity string `gorm:"size:16"`
	SeverityCycle   sql.NullTime
	// SeverityUnverified keeps the evidence of an unordered write once its trace is gone.
	// An older pod writes Severity alone (or creates the row with no clock); the next
	// ordered event would otherwise make the columns agree again and hide that the routed
	// severity was never checked. Only an owner reconciliation clears it. Older pods never
	// write it, so their rows rely on the evidence NeedsSeverityCheck reads directly.
	SeverityUnverified bool `gorm:"not null;default:false"`
	// SeverityCheckedAt is the notifier-clock time an owner lookup settled the severity of
	// SeverityCycle. It is not an event time: an event that occurred before it may or may
	// not be reflected in the owner's answer, so such an event marks the row unverified
	// instead of being ordered against it.
	SeverityCheckedAt sql.NullTime
	// PositionDerived caches the alarm's classification as a read pre-filter.
	// Device-management verifies cached false at read time. True is sticky across cycles;
	// nil is unknown (including old producers/rows) and is withheld like true.
	PositionDerived *bool

	// Notification progress (written by the N.C dispatcher).
	FirstNotifiedAt sql.NullTime
	LastNotifiedAt  sql.NullTime
	NotifyCount     int

	// Lifecycle stamps that gate escalation: once AcknowledgedAt or ClearedAt is
	// set, the N.D scheduler stops re-notifying.
	AcknowledgedAt sql.NullTime
	ClearedAt      sql.NullTime

	// Escalation tiering (written by the N.D scheduler).
	EscalationLevel   int
	LastEscalatedAt   sql.NullTime
	EscalationPending `gorm:"embedded;embeddedPrefix:pending_escalation_"`

	// EscalationBaseAt paces the next tier from the last page or escalation dead letter.
	// NULL on legacy rows and rows written by old pods during a rolling upgrade.
	EscalationBaseAt sql.NullTime `gorm:"column:escalation_base_at"`

	// CycleRaisedAt is the RaisedTime of the alarm cycle this row's per-cycle fields
	// belong to: the two terminal stamps, the escalation tier, FirstNotifiedAt and
	// NotifyCount. An event from a LATER cycle resets them before it applies (see
	// Api.RecordNotification and Api.markTerminal); an event from an EARLIER cycle is
	// stale and changes nothing. LastNotifiedAt is deliberately NOT per-cycle: it is the
	// throttle basis, and a flapping alarm's re-raise is exactly what the throttle is
	// for. NULL on a row written before the column existed; the first event that names
	// a cycle adopts it, resetting the row only when that cycle was raised after the
	// row's clear (see enterCycle).
	CycleRaisedAt sql.NullTime

	// ClearNotifiedAt is when this cycle's clear was CLAIMED for announcement to the channels
	// that paged it (see Api.ClaimClearAnnouncement). Per cycle: a new cycle resets it. NULL
	// means no clear has been announced for the cycle the row describes.
	ClearNotifiedAt sql.NullTime

	// ClearNotifiedCycle is the CYCLE (a CycleRaisedAt value) whose clear has been claimed. The
	// claim is judged by cycle, never by comparing times: see ClearAnnounced.
	ClearNotifiedCycle sql.NullTime

	// PagedTargets is a JSON array of PagedTarget: the (channel, recipients) targets that
	// actually delivered a page in this cycle, merged in as pages go out. A clear is sent only
	// to these, so it reaches what was paged and nothing else. Per cycle; NULL until a page is
	// recorded (including every row written before the column existed).
	PagedTargets *datatypes.JSON

	// PagedCycle is the cycle PagedTargets describes, as a column so SQL can match it to
	// CycleRaisedAt (see Api.PendingClearStates).
	PagedCycle sql.NullTime

	// The source of the alarm, kept so a notification rendered from this row alone (a timed
	// re-notification, a clear the scheduler picks up late) can name the device and link to it
	// the way the event-driven one does. Written from the alarm event when a page is recorded;
	// NULL means unknown (a row from before these columns, or an alarm whose originator is not a
	// device), and a renderer omits what is NULL, never invents it. Not per cycle: they describe
	// the alarm's device, and a newer event's value replaces an older one.
	OriginatorType  sql.NullString
	OriginatorId    sql.NullInt64
	DeviceToken     sql.NullString
	DeviceName      sql.NullString
	DeviceTypeToken sql.NullString

	// SourceAt orders source facts by the event occurrence time, independently of delivery.
	SourceAt sql.NullTime
}

// AlarmSource is the originator facts an alarm event carries that a state row keeps. The zero
// value is "nothing known" and changes nothing on the row.
type AlarmSource struct {
	// PositionObserved distinguishes an event with an unknown verdict from an
	// internal bookkeeping call carrying no event at all.
	PositionObserved bool
	PositionDerived  *bool
	OriginatorType   string
	OriginatorId     uint
	DeviceToken      string
	DeviceName       string
	DeviceTypeToken  string
}

// IsZero reports whether the source states no originator facts. Position
// classification is alarm-wide and must not advance the device-name clock.
func (a AlarmSource) IsZero() bool {
	a.PositionObserved, a.PositionDerived = false, nil
	return a == AlarmSource{}
}

// applySource writes the facts the source states onto the row. A field the source leaves empty keeps
// what the row has: an event from a producer that predates a field must not erase it.
// With fillOnly the row keeps what it already has and only the unknown fields are filled: an
// older event, finishing late, must not put a stale name back over a newer one.
func (s *NotificationState) applySource(a AlarmSource, fillOnly bool) {
	if a.PositionObserved || a.PositionDerived != nil {
		s.applyPosition(a.PositionDerived)
	}
	if fillOnly {
		cur := s.Source()
		if cur.OriginatorType != "" {
			a.OriginatorType = ""
		}
		if cur.OriginatorId != 0 {
			a.OriginatorId = 0
		}
		if cur.DeviceToken != "" {
			a.DeviceToken = ""
		}
		if cur.DeviceName != "" {
			a.DeviceName = ""
		}
		if cur.DeviceTypeToken != "" {
			a.DeviceTypeToken = ""
		}
	}
	if a.OriginatorType != "" {
		s.OriginatorType = sql.NullString{String: a.OriginatorType, Valid: true}
	}
	if a.OriginatorId != 0 {
		s.OriginatorId = sql.NullInt64{Int64: int64(a.OriginatorId), Valid: true}
	}
	if a.DeviceToken != "" {
		s.DeviceToken = sql.NullString{String: a.DeviceToken, Valid: true}
	}
	if a.DeviceName != "" {
		s.DeviceName = sql.NullString{String: a.DeviceName, Valid: true}
	}
	if a.DeviceTypeToken != "" {
		s.DeviceTypeToken = sql.NullString{String: a.DeviceTypeToken, Valid: true}
	}
}

// Source is what the row remembers about the alarm's source (zero when it knows nothing).
func (s *NotificationState) Source() AlarmSource {
	var a AlarmSource
	if s == nil {
		return a
	}
	if s.OriginatorType.Valid {
		a.OriginatorType = s.OriginatorType.String
	}
	if s.OriginatorId.Valid && s.OriginatorId.Int64 > 0 {
		a.OriginatorId = uint(s.OriginatorId.Int64)
	}
	if s.DeviceToken.Valid {
		a.DeviceToken = s.DeviceToken.String
	}
	if s.DeviceName.Valid {
		a.DeviceName = s.DeviceName.String
	}
	if s.DeviceTypeToken.Valid {
		a.DeviceTypeToken = s.DeviceTypeToken.String
	}
	return a
}

// PagedTarget names one destination that delivered a page: the channel by token and the
// resolved recipients, the same identity the dispatcher dedups deliveries on.
type PagedTarget struct {
	// ChannelID is the channel's stable identity: a token can be renamed between the page and
	// the clear, an id cannot. Channel is the token at the time, for reading the record.
	ChannelID  uint     `json:"channelId,omitempty"`
	Channel    string   `json:"channel"`
	Recipients []string `json:"recipients,omitempty"`
	// SMSPages records each alarm step with the original plan's rule IDs
	// when an uncertain text left siblings to retry. A nil list means no retry.
	SMSPages map[string][]uint `json:"smsPages,omitempty"`
}

// Key is the target's identity: the channel's id (its token only for a record that has no id)
// and the recipients.
func (t PagedTarget) Key() string {
	if t.ChannelID != 0 {
		return fmt.Sprintf("#%d|%s", t.ChannelID, strings.Join(t.Recipients, ","))
	}
	return t.Channel + "|" + strings.Join(t.Recipients, ",")
}

// PagedTargetSet decodes the row's paged targets; a missing or unreadable value is the empty
// set, which sends no clear (an unreadable record must not turn into a clear sent anywhere).
func (s *NotificationState) PagedTargetSet() map[string]bool {
	out := map[string]bool{}
	for _, t := range s.pagedTargets() {
		out[t.Key()] = true
	}
	return out
}

// SMSPage looks up one recorded step in this alarm cycle, across all phones.
func (s *NotificationState) SMSPage(key string) ([]uint, bool) {
	for _, t := range s.pagedTargets() {
		if rules, ok := t.SMSPages[key]; ok {
			return rules, true
		}
	}
	return nil, false
}

func (s *NotificationState) pagedTargets() []PagedTarget {
	if s == nil || s.PagedTargets == nil {
		return nil
	}
	var doc pagedDoc
	if err := json.Unmarshal(*s.PagedTargets, &doc); err != nil || doc.Cycle != cycleLabel(s.CycleRaisedAt) {
		return nil
	}
	return doc.Targets
}

// pagedDoc is the stored form of the paged set. It names the cycle it describes so that a
// value an earlier cycle left behind is never read as this one's.
type pagedDoc struct {
	Cycle   string        `json:"cycle"`
	Targets []PagedTarget `json:"targets"`
}

// cycleLabel is a cycle's stable text form ("" for none).
func cycleLabel(c sql.NullTime) string {
	if !c.Valid {
		return ""
	}
	return c.Time.UTC().Format(time.RFC3339Nano)
}

// ClearAnnounced reports whether THIS cycle's clear has been claimed: the claim names the row's
// cycle. A claim naming another cycle (left by an earlier one) is not this cycle's, whatever
// the clocks say. A row with no cycle recorded cannot name one, so any claim stands for it.
func (s *NotificationState) ClearAnnounced() bool {
	if !s.CycleRaisedAt.Valid {
		return s.ClearNotifiedAt.Valid
	}
	return s.ClearNotifiedCycle.Valid && s.ClearNotifiedCycle.Time.Equal(s.CycleRaisedAt.Time)
}

// SameCycleAs reports whether an event raised at `raised` belongs to the cycle the row
// describes. A row or an event that names no cycle cannot be ordered and is taken as the same.
func (s *NotificationState) SameCycleAs(raised time.Time) bool {
	k := cycleKey(raised)
	return !s.CycleRaisedAt.Valid || !k.Valid || s.CycleRaisedAt.Time.Equal(k.Time)
}

// DefaultOrder implements rdb.Sortable: newest first, tiebroken on the row id.
//
// The tiebreak is id rather than a token because this table has none — alarm_token
// names the ALARM this row is about, not this row, and it is a plain column rather than
// an rdb.TokenReference. It is unique per tenant in practice (one state row per raised
// alarm), but the total order rests on id, which is unique by construction. The
// timestamps that actually matter operationally (LastNotifiedAt, LastEscalatedAt) are
// nullable and would need explicit NULLS placement; created_at is not, so the registry
// default applies unchanged.
func (NotificationState) DefaultOrder() string {
	return "notification_states.created_at DESC, notification_states.id DESC"
}

// NotificationStateSearchCriteria locates per-alarm notification state by optional
// filters.
type NotificationStateSearchCriteria struct {
	rdb.Pagination
	AlarmKey *string
	Severity *string
}

// NotificationStateSearchResults is a page of notification-state search results.
type NotificationStateSearchResults struct {
	Results    []NotificationState
	Pagination rdb.SearchResultsPagination
}
