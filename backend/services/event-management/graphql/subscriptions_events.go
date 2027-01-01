// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/rs/zerolog/log"
	"strconv"
	"strings"
)

// Factories are test seams, replaced only before creating a hub.
var measurementLiveOpener = func(nmgr *messaging.NatsManager, suffix string) messaging.LiveOpener {
	return func(ctx context.Context, tenant string) (<-chan messaging.Message, error) {
		// Keep both broker roles visible to the catalog check.
		if suffix == streams.CalculatedAverages {
			return nmgr.SubscribeLive(ctx, tenant, streams.CalculatedAverages)
		}
		return nmgr.SubscribeLive(ctx, tenant, streams.ResolvedEvents)
	}
}
var measurementDecode = decodeMeasurements
var measurementDropHook func(string)

// InitLiveSubscriptionMetrics runs once during process initialization, never per connection.
func InitLiveSubscriptionMetrics(ms *core.Microservice) {
	counter := ms.NewCounterVec("live_subscription_dropped_total", "Live values dropped for slow subscribers.", []string{"suffix"})
	measurementDropHook = func(suffix string) { counter.WithLabelValues(suffix).Inc() }
}

func measurementHub(nmgr *messaging.NatsManager, suffix string) *messaging.LiveHub[*resolvedevent.ResolvedEvent] {
	return messaging.SharedLiveHub(nmgr, suffix, func() *messaging.LiveHub[*resolvedevent.ResolvedEvent] {
		hub := messaging.NewLiveHub(suffix, measurementLiveOpener(nmgr, suffix), measurementDecode, messaging.DefaultMaxLiveSubscribersPerTenant)
		if measurementDropHook != nil {
			hub.OnDrop(func() { measurementDropHook(suffix) })
		}
		return hub
	})
}

func decodeMeasurements(msg messaging.Message, tenant string) []messaging.Keyed[*resolvedevent.ResolvedEvent] {
	var values []messaging.Keyed[*resolvedevent.ResolvedEvent]
	average := strings.HasSuffix(msg.Subject, "."+streams.CalculatedAverages)
	for _, value := range eventValues(msg, tenant) {
		resolved, err := resolvedevent.UnmarshalResolvedEvent(value)
		if err != nil {
			log.Debug().Err(err).Msg("subscription: skipping undecodable resolved event")
			continue
		}
		if resolved.EventType == eventtype.Measurement && (resolved.AverageOf != nil) == average {
			values = append(values, messaging.Keyed[*resolvedevent.ResolvedEvent]{Key: resolved.SourceDeviceToken, Value: resolved})
		}
	}
	return values
}

// MeasurementStream shares one live feed per tenant and suffix, decoding once
// and dispatching by device before applying each caller's scope and name filters.
// The last client disconnect tears down the tenant's feed.
//
// A SCOPED caller (ADR-081) is admitted, and receives a reading only when its resolved
// event carries an anchor in the caller's scope (inScope) — the same rule the stored
// reads apply, on the anchors the resolver stamped on the event as it happened. Nothing
// here is a gorm read, so no storage callback applies the scope: this filter is the
// whole of it. There is deliberately NO subscribe-time ownership check: event-management
// cannot see a device's current owner, so a subscription naming a device outside the
// scope is accepted and simply stays silent, exactly as one naming a device that never
// reports would — which also tells the caller nothing about whether that device exists.
func (r *SchemaResolver) MeasurementStream(ctx context.Context, args struct {
	DeviceToken  *string
	DeviceTokens *[]string
	Name         *string
}) (<-chan *MeasurementEventResolver, error) {
	scope, err := auth.AuthorizeScoped(ctx, auth.EventRead)
	if err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}

	var keys []string
	if args.DeviceTokens != nil {
		if args.DeviceToken != nil {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "deviceTokens cannot be combined with deviceToken")
		}
		tokens := *args.DeviceTokens
		if len(tokens) == 0 {
			return nil, integrity.NewRefusal(integrity.ClassInvalid, "deviceTokens must not be empty")
		}
		if len(tokens) > rdb.MaxLookupKeys {
			return nil, limit.Exceeded("deviceTokens", len(tokens), rdb.MaxLookupKeys)
		}
		seen := make(map[string]struct{}, len(tokens))
		for _, token := range tokens {
			// A new argument, so its entries are held to the token grammar: a malformed token
			// can never match a device and would only make a silent subscription.
			if err := core.ValidateToken(token); err != nil {
				return nil, integrity.NewRefusal(integrity.ClassInvalid, fmt.Sprintf("deviceTokens: %v", err))
			}
			if _, ok := seen[token]; !ok {
				seen[token] = struct{}{}
				keys = append(keys, token)
			}
		}
	}
	if args.DeviceToken != nil {
		keys = []string{*args.DeviceToken}
	}
	nmgr, err := r.GetNats(ctx)
	if err != nil {
		return nil, err
	}
	live, err := measurementHub(nmgr, streams.ResolvedEvents).Subscribe(ctx, tenant, keys)
	if err != nil {
		return nil, err
	}
	// A core NATS subscription can listen before JetStream exists. Each feed
	// has its own queue and drop budget. Only the resolved feed owns the session.
	averageHub := measurementHub(nmgr, streams.CalculatedAverages)
	feedCtx, cancel := context.WithCancel(ctx)
	out := make(chan *MeasurementEventResolver)
	forward := func(feed <-chan []*resolvedevent.ResolvedEvent) {
		// Hub values, Payload and Entries are shared and must remain read-only.
		// measurementFromResolved builds fresh models; identity derivation only reads payloads.
		for {
			var batch []*resolvedevent.ResolvedEvent
			var ok bool
			select {
			case batch, ok = <-feed:
				if !ok {
					return
				}
			case <-feedCtx.Done():
				return
			}
			for _, resolved := range batch {
				if !inScope(scope, resolved) {
					continue
				}
				payload, ok := resolved.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
				if !ok {
					continue
				}
				for _, entry := range payload.Entries {
					for _, mx := range entry.Entries {
						if args.Name != nil && mx.Name != *args.Name {
							continue
						}
						me, merr := measurementFromResolved(tenant, resolved, entry, mx)
						if merr != nil {
							log.Debug().Err(merr).Msg("subscription: skipping a reading with no derivable identity")
							continue
						}
						select {
						case out <- &MeasurementEventResolver{M: me, S: r, C: ctx}:
						case <-feedCtx.Done():
							return
						}
					}
				}
			}
		}
	}
	averagesDone := make(chan struct{})
	go func() {
		defer close(averagesDone)
		averages, err := averageHub.Subscribe(feedCtx, tenant, keys)
		if err != nil {
			log.Debug().Err(err).Msg("Optional live averages unavailable")
			return
		}
		forward(averages)
	}()
	go func() {
		forward(live)
		cancel()
		<-averagesDone
		close(out)
	}()
	return out, nil
}

// eventValues is the legacy-shaped bytes of every event a live message carries: the message's
// own for a legacy message, each member's for an event envelope. A live tap acknowledges
// nothing, so an envelope it cannot read is skipped, like an event it cannot decode.
func eventValues(msg messaging.Message, tenant string) [][]byte {
	if !msg.IsEnvelope() {
		return [][]byte{msg.Value}
	}
	units, _, err := messaging.SplitEnvelope(msg, tenant, func(string) {}, nil)
	if err != nil {
		log.Debug().Err(err).Msg("subscription: skipping an unreadable event envelope")
		return nil
	}
	values := make([][]byte, len(units))
	for i, u := range units {
		values[i] = u.Msg.Value
	}
	return values
}

// inScope reports whether a resolved event may be delivered to a caller acting under
// scope: always for an unscoped caller, and for a scoped one only when one of the event's
// anchors is in the scope. An event with no anchors (an unassigned device) matches no
// scope, as its stored rows match none.
func inScope(scope auth.Scope, resolved *resolvedevent.ResolvedEvent) bool {
	if !scope.IsScoped() {
		return true
	}
	anchors := scope.Anchors()
	for _, a := range resolved.Anchors {
		have := a.AnchorType + ":" + a.AnchorToken
		for _, want := range anchors {
			if have == want {
				return true
			}
		}
	}
	return false
}

// measurementFromResolved maps a single resolved measurement reading onto the
// MeasurementEvent read model (mirrors the persistence worker's mapping, minus the DB
// round trip), so a streamed event resolves identically to a queried one.
//
// 🔴 IT TAKES THE SAMPLE (entry) AS WELL AS THE READING (mx), and that is what makes
// the sentence above true rather than aspirational. The reading itself carries no time —
// a batch's instants live on the enclosing sample — so a version of this function that
// saw only mx could not do anything but stamp the envelope's time, which is precisely
// what it used to do while its comment claimed identical resolution. It was the one
// consumer that could not be fixed without a signature change, which is how it stayed
// wrong while the others were being argued about.
//
// 🔴 IT ALSO DERIVES THE ROW'S IDENTITY, FOR THE SAME REASON AND WITH THE SAME HAZARD.
// A streamed reading is never read back from storage, so nothing fills event_id or
// payload_id for it — and once `id` resolves from payload_id, a version of this function
// that left them empty would push every streamed reading out under an EMPTY `ID!`, which
// is the collision the id change exists to remove, arriving on the live path instead of
// the historical one. The identity is derived through the SAME model-side functions the
// persist path uses (model/payload_identity.go), so the id a subscriber sees now is the id
// the row will carry once the persister catches up. That is why the tenant is a parameter:
// an event's identity is scoped to it.
//
// It returns an error rather than a half-identified row, and the caller drops that reading
// with a log line instead of failing the whole subscription: one unencodable reading must
// not tear down a live chart that is otherwise working.
func measurementFromResolved(tenant string, e *resolvedevent.ResolvedEvent,
	entry resolvedevent.ResolvedMeasurementsEntry,
	mx resolvedevent.ResolvedMeasurementEntry) (model.MeasurementEvent, error) {
	me := model.MeasurementEvent{
		DeviceToken:  e.SourceDeviceToken,
		EventType:    e.EventType,
		OccurredTime: entry.OccurredTime,
		Name:         mx.Name,
	}
	// A STRING reading carries its value as text, exactly as the persist path keeps it, so
	// the payload id derived below is the id the stored row gets.
	if mx.DataType != nil && *mx.DataType == model.DataTypeString && !mx.Derived {
		text := mx.Value
		me.TextValue = &text
	} else if f, err := strconv.ParseFloat(mx.Value, 64); err == nil {
		me.Value = sql.NullFloat64{Float64: f, Valid: true}
	}
	if mx.Classifier != nil {
		c := uint(*mx.Classifier)
		me.Classifier = &c
	}
	me.Unit = mx.Unit
	me.DataType = mx.DataType

	// The parent envelope, built exactly as the persistence worker builds it — the
	// MESSAGE's time and alternateId, not the sample's, because the parent event IS the
	// message.
	parent := model.Event{
		DeviceToken:  e.SourceDeviceToken,
		OccurredTime: e.OccurredTime,
		Source:       e.Source,
		AltId:        rdb.NullStrOf(e.AltId),
		EventType:    e.EventType,
	}
	// The derived-only payload cannot reproduce the original event's identity.
	var eventId []byte
	if ref := e.AverageOf; ref != nil {
		if !mx.Derived || len(ref.EventId) != model.EventIdSize || ref.StreamSeq == 0 {
			return model.MeasurementEvent{}, fmt.Errorf("invalid average reference or reading")
		}
		eventId = ref.EventId
	} else {
		var err error
		eventId, err = model.DeriveEventIdForPayload(tenant, &parent, e.Payload)
		if err != nil {
			return model.MeasurementEvent{}, err
		}
	}
	// Stamped onto the PARENT before the request is built, not merely onto the row: a
	// payload identity is scoped to its event, and it reads that scope from the embedded
	// event. Setting only me.EventId would derive every streamed reading's payload_id
	// under an empty parent — well-formed, stable, and different from the one the
	// persisted row gets.
	parent.EventId = eventId
	me.EventId = eventId

	request := &model.MeasurementEventCreateRequest{
		Event:             parent,
		EntryOccurredTime: entry.OccurredTime,
		Name:              mx.Name,
		Classifier:        me.Classifier,
		Unit:              mx.Unit,
		DataType:          mx.DataType,
		TextValue:         me.TextValue,
		Derived:           mx.Derived,
	}
	// The value goes into the preimage as the same *float64 the persist path builds. The
	// one input where the two paths differ is a NON-NUMERIC value: persistence rejects it
	// deterministically and stores no row at all, while this stream has always pushed the
	// reading with a null value. So there is no persisted row for such a reading to
	// disagree with — an id derived here is simply the id that row would have had.
	if me.Value.Valid {
		v := me.Value.Float64
		request.Value = &v
	}
	payloadId, err := model.DeriveMeasurementPayloadId(request)
	if err != nil {
		return model.MeasurementEvent{}, err
	}
	me.PayloadId = payloadId
	return me, nil
}
