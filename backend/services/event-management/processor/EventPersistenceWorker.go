// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// Worker used to persist event entities.
type EventPersistenceWorker struct {
	WorkerId    int
	Api         model.EventManagementApi
	Unpersisted <-chan messaging.Message
	Invalid     func(error, messaging.Message)

	incarnationCoverage func(context.Context, string) (bool, error)
	// Failed records a terminal failure; dedupID is the failed-events record's broker dedup id
	// ("" for none: a legacy message), which names an envelope member so a whole-envelope
	// redelivery does not record the same member twice.
	Failed func(tenant string, reason uint, event resolvedevent.ResolvedEvent, err error, correlationID, dedupID string)

	// MaxBatch is the most messages this worker commits in one transaction. 1 or less —
	// the zero value included, so a worker built by literal keeps the per-message path —
	// gives every message a transaction of its own.
	MaxBatch int
	// Linger is how long a batch that is not full waits for more messages before it is
	// committed. Zero takes only what is already waiting.
	Linger time.Duration

	// collector serializes this pod's writers' COLLECTION: one at a time holds the token
	// while it receives a batch, so a lingering writer's batch fills at the pod's whole
	// rate instead of being split among the idle writers. Nil is no token, which is what a
	// worker built by literal gets: collection then behaves as it always did.
	collector *messaging.Collector

	// raw, dones and batch are this writer's own buffers, allocated once at MaxBatch and
	// reused for every batch: the messages as received, the clock-stops started at receipt,
	// and the admitted messages. They are cleared once the batch has been settled, so no
	// reference outlives it. Only this worker's goroutine touches them. A held message is
	// copied into held BY VALUE (hold), so held never aliases batch.
	raw   []messaging.Message
	dones []func(string)
	batch []pendingEvent
	// onReceive is the received callback handed to CollectRaw, bound once.
	onReceive func(messaging.Message)

	// Halt, when closed, ends the wait for the event store to take writes (persist_hold.go).
	// Nil never closes, which is what a worker built by literal wants.
	Halt <-chan struct{}

	// held is what the store refused and this worker is waiting to write again.
	// Only this worker's goroutine touches it.
	held []pendingEvent
	// counted is how much of held the held-events gauge has been told about.
	counted int
	// holdStart is when the current hold began.
	holdStart time.Time
	// writeStart is when the store write being classified began (see outage).
	writeStart time.Time
	// hold_ is the shared hold machinery (persist_hold.go holder()).
	hold_ *storehold.Holder

	// metrics records RED-style instrumentation for each message handled by this
	// worker (ADR-022 E13) and the batch signals. Shared by reference with sibling
	// workers; may be nil in tests, so it is only ever touched via its nil-safe methods.
	metrics *PersistMetrics
}

// Results of event persistence process.
type EventPersistenceResults struct {
	Events []interface{}
	// Deduped reports that the persist was a no-op because the row already existed —
	// only the StateChange path sets it (its idempotency unique index absorbs a
	// JetStream redelivery). When true the caller skips anchor persistence, which is
	// now an optimization rather than the correctness guard it originally was:
	// uq_event_anchors_idem (tenant_id, occurred_time, event_id, anchor_type,
	// anchor_token) has since made the anchor set idempotent on its own, and
	// CreateEventAnchors upserts against exactly those columns. The older comment here
	// claimed event_anchors carried no unique index; that stopped being true when the
	// index was added, and the claim survived the change.
	//
	// The skip still matters for one case the index cannot cover: anchors are not part of
	// the event id, so a redelivery that was resolved again after its device was reassigned
	// re-presents the SAME event with a DIFFERENT anchor set, and re-running would add the
	// new set beside the old one. That is why the batch writer (persist_grouped.go) does not
	// group state changes but writes each through writeEvent, which keeps this skip.
	Deduped bool
}

// Create a new event resolver.
func NewEventPersistenceWorker(workerId int, api model.EventManagementApi,
	unpersisted <-chan messaging.Message,
	invalid func(error, messaging.Message),
	failed func(string, uint, resolvedevent.ResolvedEvent, error, string, string),
	metrics *PersistMetrics) *EventPersistenceWorker {
	return &EventPersistenceWorker{
		WorkerId:    workerId,
		Api:         api,
		Unpersisted: unpersisted,
		Invalid:     invalid,
		Failed:      failed,
		metrics:     metrics,
	}
}

// ErrDeterministic marks a persistence failure that no amount of redelivery can
// fix — bad data, such as a non-numeric measurement or location value — so the
// event is abandoned on the first failure rather than retried (left unacked) to
// the delivery cap (ADR-024). A transient failure (e.g. a DB blip) is not wrapped and
// keeps the retry path.
//
// 🔴 "ABANDONED", NOT "DEAD-LETTERED", AND THE DIFFERENCE IS THAT NOTHING WORKS
// failed-events OFF. The platform HAS a dead-letter sink — streams.DeadLetters, whose
// letters user-management stores and command-delivery reads back — and this is not
// it. streams.FailedEvents is READ, by this service, into the failed_event_records
// index a tenant's administrators query (failedEvents): a report of what was refused
// and why, with the original located on the stream until the cold tier rolls it off.
// Nothing replays it. An event that lands there is not retried or recovered, and the
// vocabulary must not suggest a queue anyone can work off.
var ErrDeterministic = model.ErrDeterministic

// classifyPersistFailure re-classifies a database error that no redelivery can fix.
//
// 🔴 This is the BACKSTOP the decode-time range check cannot be. Validation lives in
// the JSON decoder, so it covers every device-facing JSON event and NOTHING that
// reaches this service another way — lwm2m-ingest and sparkplug-ingest build their
// payload structs directly and marshal protobuf, bypassing the decoder entirely, and
// measurement values are not range-checked anywhere at all (the column is
// numeric(20,8), so "1e13" parses cleanly and overflows at the INSERT).
//
// Without this, such a value comes back from the driver unwrapped, falls to the
// dispatch default as "transient", and burns its whole MaxDeliver budget before
// being filed as a downstream API failure rather than as invalid data. That is the
// exact poison loop the location range check was written to prevent, still reachable
// on every path the decoder does not sit on.
//
// The test is SQLSTATE class 22 — "data exception" — and it is deliberately no wider.
// A class-22 error is a statement about the VALUE (out of range, bad syntax for the
// type, string too long), so the same bytes reproduce it on every delivery forever.
// Integrity-constraint classes are not included: some of those genuinely do resolve
// on retry once a concurrent writer commits, and misfiling a transient failure as
// deterministic discards data rather than merely delaying it. When in doubt this
// stays on the retry path, because that error is recoverable and the other is not.
//
// Two refusals it reclassifies are not PgErrors, because pgx raises them before anything
// is sent: a statement binding more parameters than the protocol allows
// (rdb.IsStatementTooLarge), and an argument it cannot encode for its column
// (rdb.IsEncodeRefusal). The second is reachable from this path: a state-change event's
// SessionId is a uint64 stored in a bigint, and one above the int64 range is refused by the
// driver, not the server. Both depend only on the message, so both recur on every delivery.
// The driver's remaining client-side refusal — an argument count that does not match the
// statement — is a fault in the statement gorm built, not in the data, and is left on the
// retry path with every other unrecognized error.
func classifyPersistFailure(err error) error {
	if err == nil || errors.Is(err, ErrDeterministic) {
		return err
	}
	// A payload row with no instant of its own can never acquire one on redelivery: the
	// same bytes resolve to the same zero. Retrying it burns the whole MaxDeliver budget
	// and then files it as an API failure, which is the wrong story about a message whose
	// content is the problem.
	if errors.Is(err, model.ErrZeroEntryTime) {
		return fmt.Errorf("%w: %w", ErrDeterministic, err)
	}
	// A statement over the driver's parameter limit is refused before it is sent, and the
	// same message builds the same statement on every delivery. The event store's inserts
	// are split so this cannot happen on their path (rdb.CreateChunked); this is the
	// backstop for a statement that is not, so it is given up on at once instead of being
	// retried until it is filed as a downstream failure.
	if rdb.IsStatementTooLarge(err) {
		return fmt.Errorf("%w: statement exceeds the database driver's parameter limit: %w", ErrDeterministic, err)
	}
	// A value the driver cannot encode for its column — a uint64 above a bigint's range — is
	// refused before it is sent, so it is no PgError, and the same value is refused on every
	// delivery.
	if rdb.IsEncodeRefusal(err) {
		return fmt.Errorf("%w: database driver cannot encode a value for its column: %w", ErrDeterministic, err)
	}
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) && strings.HasPrefix(pgerr.Code, "22") {
		return fmt.Errorf("%w: database rejected the value (SQLSTATE %s): %w",
			ErrDeterministic, pgerr.Code, err)
	}
	return err
}

// Parse a (possibly null) string into a float64. A non-numeric value is a
// deterministic failure (the value can never be stored in the numeric column), so
// the error is wrapped as such rather than left to retry (unacked) pointlessly.
func parseNullableFloat64(val *string) (*float64, error) { return model.ParseNullableFloat64(val) }

// errPayloadMismatch is the refusal for a location, measurement or alert event whose
// payload is not of its type (see writeEvent).
func errPayloadMismatch(kind string) error {
	return fmt.Errorf("%w: non-%s payload in %s event", ErrDeterministic, kind, kind)
}

// locationRequests maps a location payload to one create request per entry, each under
// the message's base event. A value that is not a number is refused as deterministic.
// It is the one mapping, shared by the per-message path and the grouped batch write.
func locationRequests(event model.Event, payload resolvedevent.ResolvedLocationsPayload) ([]*model.LocationEventCreateRequest, error) {
	requests := make([]*model.LocationEventCreateRequest, 0, len(payload.Entries))
	for _, location := range payload.Entries {
		lat, err := parseNullableFloat64(location.Latitude)
		if err != nil {
			return nil, err
		}
		lon, err := parseNullableFloat64(location.Longitude)
		if err != nil {
			return nil, err
		}
		ele, err := parseNullableFloat64(location.Elevation)
		if err != nil {
			return nil, err
		}
		acc, err := parseNullableFloat64(location.Accuracy)
		if err != nil {
			return nil, err
		}
		spd, err := parseNullableFloat64(location.Speed)
		if err != nil {
			return nil, err
		}
		hdg, err := parseNullableFloat64(location.Heading)
		if err != nil {
			return nil, err
		}
		requests = append(requests, &model.LocationEventCreateRequest{
			Event:             event,
			EntryOccurredTime: location.OccurredTime,
			Latitude:          lat,
			Longitude:         lon,
			Elevation:         ele,
			Accuracy:          acc,
			Speed:             spd,
			Heading:           hdg,
		})
	}
	return requests, nil
}

// measurementRequests is locationRequests for a measurement payload: one request per reading of
// every entry, each mapped by model.MeasurementRequestFor. The conversion of the wire entry to a
// model.MeasurementReading is a plain Go conversion, so it stops compiling if the two diverge.
func measurementRequests(event model.Event, payload resolvedevent.ResolvedMeasurementsPayload) ([]*model.MeasurementEventCreateRequest, error) {
	requests := make([]*model.MeasurementEventCreateRequest, 0)
	for _, mxentry := range payload.Entries {
		for _, mx := range mxentry.Entries {
			req, err := model.MeasurementRequestFor(event, mxentry.OccurredTime, model.MeasurementReading(mx))
			if err != nil {
				return nil, err
			}
			requests = append(requests, req)
		}
	}
	return requests, nil
}

// alertRequests is locationRequests for an alert payload, which has nothing to parse.
func alertRequests(event model.Event, payload resolvedevent.ResolvedAlertsPayload) []*model.AlertEventCreateRequest {
	requests := make([]*model.AlertEventCreateRequest, 0, len(payload.Entries))
	for _, alert := range payload.Entries {
		requests = append(requests, &model.AlertEventCreateRequest{
			Event:             event,
			EntryOccurredTime: alert.OccurredTime,
			Type:              alert.Type,
			Level:             alert.Level,
			Message:           alert.Message,
			Source:            alert.Source,
		})
	}
	return requests
}

// Persists a location event to the datastore. All of the message's location
// rows are inserted as a single batch on the supplied (transaction-bound) db
// handle so they commit all-or-nothing (ADR-022 E5).
func (ep *EventPersistenceWorker) PersistLocationEvents(ctx context.Context, db *gorm.DB, event model.Event,
	payload resolvedevent.ResolvedLocationsPayload) (*EventPersistenceResults, error) {
	requests, err := locationRequests(event, payload)
	if err != nil {
		return nil, err
	}
	created, err := ep.Api.CreateLocationEvents(ctx, db, requests)
	if err != nil {
		return nil, err
	}
	events := make([]interface{}, 0, len(created))
	for _, locevt := range created {
		events = append(events, locevt)
	}
	results := &EventPersistenceResults{
		Events: events,
	}
	return results, nil
}

// Persists measurement events to the datastore. All of the message's
// measurement rows are inserted as a single batch on the supplied
// (transaction-bound) db handle so they commit all-or-nothing (ADR-022 E5).
func (ep *EventPersistenceWorker) PersistMeasurementEvents(ctx context.Context, db *gorm.DB, event model.Event,
	payload resolvedevent.ResolvedMeasurementsPayload) (*EventPersistenceResults, error) {
	requests, err := measurementRequests(event, payload)
	if err != nil {
		return nil, err
	}
	created, err := ep.Api.CreateMeasurementEvents(ctx, db, requests)
	if err != nil {
		return nil, err
	}
	events := make([]interface{}, 0, len(created))
	for _, mevt := range created {
		events = append(events, mevt)
	}
	results := &EventPersistenceResults{
		Events: events,
	}
	return results, nil
}

// Persists alert events to the datastore. All of the message's alert rows are
// inserted as a single batch on the supplied (transaction-bound) db handle so
// they commit all-or-nothing (ADR-022 E5).
func (ep *EventPersistenceWorker) PersistAlertEvents(ctx context.Context, db *gorm.DB, event model.Event,
	payload resolvedevent.ResolvedAlertsPayload) (*EventPersistenceResults, error) {
	created, err := ep.Api.CreateAlertEvents(ctx, db, alertRequests(event, payload))
	if err != nil {
		return nil, err
	}
	events := make([]interface{}, 0, len(created))
	for _, aevt := range created {
		events = append(events, aevt)
	}
	results := &EventPersistenceResults{
		Events: events,
	}
	return results, nil
}

// Persists an authoritative presence transition to the append-only history hypertable
// (ADR-067 decision 5, S3). A StateChange is a single connect/disconnect edge (one
// row), not a batch. Idempotent redelivery is handled inside CreateStateChangeEvents
// (ON CONFLICT on the idempotency index — a StateChange carries no AltId so the
// base-event dedup does not engage). The live authoritative presence is written
// separately by device-state's projection; this is the queryable timeline.
func (ep *EventPersistenceWorker) PersistStateChangeEvents(ctx context.Context, db *gorm.DB, event model.Event,
	payload resolvedevent.ResolvedStateChangePayload) (*EventPersistenceResults, error) {
	created, affected, err := ep.Api.CreateStateChangeEvents(ctx, db, []*model.StateChangeEventCreateRequest{{
		Event:     event,
		State:     payload.State,
		Reason:    payload.Reason,
		SessionId: payload.SessionId,
	}})
	if err != nil {
		return nil, err
	}
	events := make([]interface{}, 0, len(created))
	for _, scevt := range created {
		events = append(events, scevt)
	}
	// A redelivery inserts nothing (the idempotency index conflicts); tell the caller to
	// skip anchors so it does not re-insert the anchor set.
	return &EventPersistenceResults{Events: events, Deduped: affected == 0}, nil
}

// PersistNewRelationshipEvent keeps the envelope only: device-management row IDs in
// the payload do not cross the storage seam. Anchors are always upserted by the caller.
func (ep *EventPersistenceWorker) PersistNewRelationshipEvent(ctx context.Context, db *gorm.DB, event model.Event) (*EventPersistenceResults, error) {
	if err := ep.Api.CreateEnvelopeEvents(ctx, db, []*model.Event{&event}); err != nil {
		return nil, err
	}
	return &EventPersistenceResults{Events: []interface{}{&event}}, nil
}

// Persists a resolved event to the datastore, in a transaction of its own. The event's
// relationship anchors (ADR-013) are stored as a set of event_anchors rows alongside the
// base event, so the same reading is queryable by each of the device's assignment
// dimensions.
func (ep *EventPersistenceWorker) PersistEvent(ctx context.Context, event resolvedevent.ResolvedEvent) (*EventPersistenceResults, error) {
	pevent, err := ep.baseEvent(ctx, event)
	if err != nil {
		return nil, err
	}
	// All of a single message's inserts run inside one transaction so the
	// message's events are persisted all-or-nothing (ADR-022 E5): a mid-message
	// failure rolls the whole message back rather than leaving some rows
	// committed while the message routes to the failed-events path. Every statement
	// writeEvent makes binds ctx itself, so the global tenant-scope create callback
	// fires on every batched insert.
	var results *EventPersistenceResults
	err = ep.Api.PersistInTx(ctx, func(tx *gorm.DB) error {
		won, err := claimTrackedSource(ctx, tx, event)
		if err != nil {
			return err
		}
		if !won {
			results = &EventPersistenceResults{Deduped: true}
			return nil
		}
		results, err = ep.writeEvent(ctx, tx, pevent, event)
		return err
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// baseEvent derives a message's base event row, including its content-derived identity,
// under the tenant in ctx.
func (ep *EventPersistenceWorker) baseEvent(ctx context.Context, event resolvedevent.ResolvedEvent) (model.Event, error) {
	pevent := model.Event{
		DeviceToken:   event.SourceDeviceToken,
		OccurredTime:  event.OccurredTime,
		Source:        event.Source,
		AltId:         rdb.NullStrOf(event.AltId),
		ProcessedTime: event.ProcessedTime,
		EventType:     event.EventType,
	}
	// Only a tracked credential-authenticated source can use an incarnation
	// in the stored key. Legacy and transport-asserted events keep their keys.
	if event.RecoverySource != "" && event.SenderPrincipalKind != nil &&
		*event.SenderPrincipalKind == resolvedevent.PrincipalKind_DEVICE_DIRECT {
		covered := true
		if ep.incarnationCoverage != nil {
			var err error
			covered, err = ep.incarnationCoverage(ctx, event.RecoverySource)
			if err != nil {
				return model.Event{}, err
			}
		}
		if covered {
			if event.DeviceIncarnation > math.MaxInt64 {
				return model.Event{}, fmt.Errorf("%w: device incarnation exceeds bigint", ErrDeterministic)
			}
			pevent.DeviceIncarnation = event.DeviceIncarnation
		}
	}
	// Give the event an identity of its own, derived from its content, BEFORE anything is
	// written — the base event, its payload rows and its anchors all key off it, so it has
	// to exist before the first insert. Deriving here rather than at ingest is what makes
	// it hold on every transport: lwm2m-ingest and sparkplug-ingest have no capture stream
	// to carry a minted id through, and a redelivery replays the raw publish, so only a
	// value computed from the content itself converges on the same row every time.
	//
	// ProcessedTime is deliberately NOT part of the identity: it is when the platform
	// received the message, which a transport with no capture stream stamps afresh on
	// every redelivery of the raw publish, so including it would make each such
	// redelivery a new event and defeat the dedup this exists to protect.
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return model.Event{}, core.ErrNoTenant
	}
	eventId, ierr := model.DeriveEventIdForPayload(tenant, &pevent, event.Payload)
	if ierr != nil {
		return model.Event{}, ierr
	}
	pevent.EventId = eventId
	return pevent, nil
}

// writeEvent runs one message's statements on tx, each bound to ctx — the MESSAGE's
// tenant-scoped context, never the transaction's. That is what lets one transaction carry
// several messages, from several tenants: tenant scope and the erasure fence both read the
// tenant from the statement, and the statement's is this message's.
//
// Every write it makes is idempotent: the event id is derived from the content and every
// insert carries an ON CONFLICT DO NOTHING arbiter, so replaying a message — a
// redelivery, or a batch that rolled back and is written again — adds nothing twice.
func (ep *EventPersistenceWorker) writeEvent(ctx context.Context, tx *gorm.DB, pevent model.Event,
	event resolvedevent.ResolvedEvent) (*EventPersistenceResults, error) {
	return ep.writeEventWithParent(ctx, tx, pevent, event, false)
}

func (ep *EventPersistenceWorker) writeEventWithParent(ctx context.Context, tx *gorm.DB, pevent model.Event,
	event resolvedevent.ResolvedEvent, parentReserved bool) (*EventPersistenceResults, error) {
	var results *EventPersistenceResults
	err := func() error {
		// Idempotent ingestion: a redelivered resolved event carrying an
		// alternateId that was already persisted is a no-op, so the at-least-once
		// consume path (ADR-022 Wave-2 redelivery) does not double-write. It is a
		// shortcut, not the guard: without an alternateId (or racing a concurrent
		// redelivery) the content-derived event id and the ON CONFLICT arbiters are
		// what keep a replay from writing twice.
		if event.AltId != nil && !parentReserved {
			var exists bool
			var err error
			if pevent.DeviceIncarnation == 0 {
				exists, err = ep.Api.EventExistsByAltId(ctx, tx, pevent.DeviceToken, *event.AltId, pevent.OccurredTime)
			} else {
				var matches []bool
				matches, err = ep.Api.EventsExistByAltId(ctx, tx, []model.AltIdKey{{
					DeviceToken: pevent.DeviceToken, DeviceIncarnation: pevent.DeviceIncarnation,
					AltId: *event.AltId, OccurredTime: pevent.OccurredTime,
				}})
				exists = err == nil && matches[0]
			}
			if err != nil {
				return err
			}
			if exists {
				log.Info().Str("altId", *event.AltId).
					Msg("Skipping already-persisted event (idempotent redelivery)")
				results = &EventPersistenceResults{}
				return nil
			}
		}

		// A payload whose Go type does not match its event type is as deterministic as
		// a failure gets — the same bytes produce the same mismatch on every delivery —
		// but these four returned a BARE error, which the dispatch below classifies by
		// its default branch as transient. So the event was redelivered until it burned
		// its whole MaxDeliver budget and was then filed as a downstream API failure
		// rather than as invalid data. Wrapping ErrDeterministic gives up on it on the
		// first delivery, with the right reason attached.
		var perr error
		switch event.EventType {
		case eventtype.NewRelationship:
			if _, ok := event.Payload.(*resolvedevent.ResolvedNewRelationshipPayload); !ok {
				return errPayloadMismatch("new relationship")
			}
			results, perr = ep.PersistNewRelationshipEvent(ctx, tx, pevent)
		case eventtype.Location:
			payload, ok := event.Payload.(*resolvedevent.ResolvedLocationsPayload)
			if !ok {
				return errPayloadMismatch("location")
			}
			results, perr = ep.PersistLocationEvents(ctx, tx, pevent, *payload)
		case eventtype.Measurement:
			payload, ok := event.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
			if !ok {
				return errPayloadMismatch("measurement")
			}
			results, perr = ep.PersistMeasurementEvents(ctx, tx, pevent, *payload)
		case eventtype.Alert:
			payload, ok := event.Payload.(*resolvedevent.ResolvedAlertsPayload)
			if !ok {
				return errPayloadMismatch("alert")
			}
			results, perr = ep.PersistAlertEvents(ctx, tx, pevent, *payload)
		case eventtype.StateChange:
			// ADR-067 presence history (S3): persist the connect/disconnect edge to the
			// append-only state_change_events hypertable, then fall through to
			// persistEventAnchors like every other event type. The live authoritative
			// presence is device-state's projection; this is the queryable timeline.
			payload, ok := event.Payload.(*resolvedevent.ResolvedStateChangePayload)
			if !ok {
				return fmt.Errorf("%w: non-state-change payload in state change event", ErrDeterministic)
			}
			results, perr = ep.PersistStateChangeEvents(ctx, tx, pevent, *payload)
		default:
			// Unknown types are refused on first delivery. During rolling upgrades, old pods
			// will dead-letter a newly added type rather than retry it onto a new pod.
			// TestEveryPublishedEventTypeIsPersistedOrRefusedDeterministically pins the supported set.
			return fmt.Errorf("%w: unhandled event type in persistence: %s", ErrDeterministic, event.EventType.String())
		}
		if perr != nil {
			return perr
		}
		// A deduped persist (a StateChange redelivery absorbed by its idempotency index)
		// skips anchor persistence. This is an optimization, NOT the correctness guard the
		// comment here used to claim: event_anchors does carry a unique index
		// (uq_event_anchors_idem) and CreateEventAnchors upserts on exactly its columns, so
		// re-running this with the SAME anchor set would be a no-op rather than a duplicate.
		// A redelivery resolved again after a reassignment carries a different set, though,
		// and the skip is what keeps that set off the stored event (see Deduped).
		if results != nil && results.Deduped {
			return nil
		}
		// Persist the event's anchor set in the same transaction, so the event and
		// its queryable dimensions commit atomically (ADR-013 addendum 2026-07-01).
		return ep.persistEventAnchors(ctx, tx, pevent.EventId, event)
	}()
	if err != nil {
		return nil, err
	}
	return results, nil
}

// persistEventAnchors writes one event_anchors row per resolved anchor, so the
// event is queryable by each of the device's tracked-relationship dimensions. An
// unassigned event carries no anchors and writes nothing.
func (ep *EventPersistenceWorker) persistEventAnchors(ctx context.Context, db *gorm.DB,
	eventId []byte, event resolvedevent.ResolvedEvent) error {
	if len(event.Anchors) == 0 {
		return nil
	}
	return ep.Api.CreateEventAnchors(ctx, db, anchorRows(eventId, event))
}

// anchorRows is an event's anchor set as event_anchors rows: one per resolved anchor,
// each under the event's id, device, type and instant.
//
// 🔴 The instant MUST be the event's own, the one its base row is stored at. The
// anchor-filtered event read (model.Api.Events, through anchorEventKeySubquery) matches an
// anchor to its event on (occurred_time, event_id), so an anchor stamped at any other
// instant — a reading's, or the time it was written — would make its event vanish from
// that read. TestAnAnchorFilteredEventIsFoundThroughTheWriter pins it.
func anchorRows(eventId []byte, event resolvedevent.ResolvedEvent) []*model.EventAnchor {
	anchors := make([]*model.EventAnchor, 0, len(event.Anchors))
	for _, a := range event.Anchors {
		anchors = append(anchors, &model.EventAnchor{
			EventId:      eventId,
			DeviceToken:  event.SourceDeviceToken,
			EventType:    event.EventType,
			OccurredTime: event.OccurredTime,
			AnchorType:   a.AnchorType,
			AnchorToken:  a.AnchorToken,
		})
	}
	return anchors
}

// Process persists what arrives on Unpersisted until the channel is closed: it collects a
// batch, commits it, and repeats. The last batch is persisted before it returns, so a
// shutdown drains the buffer rather than dropping it.
func (ep *EventPersistenceWorker) Process(ctx context.Context) {
	for {
		batch, open := ep.collect(ctx)
		if len(batch) > 0 {
			ep.persistBatch(ctx, batch)
			ep.settleHeld(ctx)
		}
		ep.clearBuffers()
		if !open {
			log.Debug().Msg("Event persister received shutdown signal.")
			return
		}
	}
}
