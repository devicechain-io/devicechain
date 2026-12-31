// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtype"

	"github.com/devicechain-io/dc-event-sources/model"
)

const (
	DECODER_TYPE_JSON = "json"
)

// Payload expected for events passed in json format.
type JsonEvent struct {
	AltId        *string                `json:"altId,omitempty"`
	Device       string                 `json:"device"`
	Relationship *string                `json:"relationship,omitempty"`
	OccurredTime *string                `json:"occurredTime,omitempty"`
	EventType    string                 `json:"eventType"`
	Payload      map[string]interface{} `json:"payload"`

	// Credential presented by the connecting device (ADR-014), carried so the
	// resolver can authenticate the device rather than trusting the Device token.
	CredentialType   *string `json:"credentialType,omitempty"`
	CredentialId     *string `json:"credentialId,omitempty"`
	CredentialSecret *string `json:"credentialSecret,omitempty"`
}

// Interface implemented by all decoders.
type Decoder interface {
	// Decode decodes a binary payload into an event. receivedAt is when the platform
	// received the payload: the capture stream's broker append time where the transport
	// has one, else the zero time, read as now. It becomes the event's ProcessedTime,
	// and the OccurredTime of an event that reports no time of its own.
	Decode(payload []byte, receivedAt time.Time) (*model.UnresolvedEvent, interface{}, error)
}

// Create a new decoder based on the given type indicator.
func NewDecoderForType(decodetype string, cfg map[string]string) (Decoder, error) {
	switch decodetype {
	case DECODER_TYPE_JSON:
		return NewJsonDecoder(cfg), nil
	default:
		return nil, fmt.Errorf("Unknown decoder type: %s", decodetype)
	}
}

// Decodes payloads that use json format.
type JsonDecoder struct {
	Configuration map[string]string
}

// Create a new json decoder. The readings one event may carry are not a decoder setting: every
// decoder refuses above the platform's eventlimit.MaxReadingsPerEvent (see Decode).
func NewJsonDecoder(cfg map[string]string) *JsonDecoder {
	return &JsonDecoder{
		Configuration: cfg,
	}
}

// Builds a new relationship payload from the json content. The target is a
// uniform (type, token) reference (ADR-013).
func (jd *JsonDecoder) BuildNewRelationshipPayload(source *JsonEvent) (*model.UnresolvedNewRelationshipPayload, error) {
	payload := &model.UnresolvedNewRelationshipPayload{}
	if rt, ok := source.Payload["relationshipType"]; ok {
		payload.RelationshipType = fmt.Sprintf("%v", rt)
	}
	if ttype, ok := source.Payload["targetType"]; ok {
		payload.TargetType = fmt.Sprintf("%v", ttype)
	}
	if target, ok := source.Payload["target"]; ok {
		payload.Target = fmt.Sprintf("%v", target)
	}

	return payload, nil
}

// Bounds for the coordinate contract (ADR-078 d.3/d.4b). Latitude and longitude
// are the WGS84 degree ranges. The remaining three are the widths of the columns
// they land in, expressed as a magnitude ceiling: exceeding one is a units bug,
// and the value must be refused HERE rather than at the INSERT.
//
// The reason is a measured failure, not tidiness. A device sending degrees x 1e7
// (the NMEA/LwM2M convention) overflows decimal(10,8) with SQLSTATE 22003, which
// the persistence layer returns unwrapped — so the dispatch switch falls through
// to its retry default, the event burns its whole MaxDeliver budget, and it is
// then misfiled as a downstream API failure rather than as invalid data. A decode
// error, by contrast, is TERMINAL on every transport by construction: HTTP answers
// 400 and the broker path routes to dead-letter and settles. Rejecting at the door
// is what makes this deterministic without touching the classifier at all.
//
// Widening the columns so the value fits was rejected: it would let 337490000 be
// STORED as a latitude, converting a loud retry loop into silent corruption.
const (
	maxAbsLatitude  = 90.0
	maxAbsLongitude = 180.0
	// elevation, accuracy and speed are all decimal(12,4) — precision 12, scale 4,
	// so EIGHT digits before the point and a true ceiling of 99999999.9999.
	//
	// The bound is deliberately a whole metre inside that rather than at it. Excess
	// SCALE rounds silently where excess integer digits raise, so a value like
	// 99999999.99999 would pass a check written at the exact ceiling and then round
	// UP to 100000000.0000 at the column — nine integer digits, and the overflow
	// this whole check exists to prevent, reintroduced by the check itself.
	maxAbsMetres = 99_999_999.0
	// heading is decimal(7,4) and is a compass bearing, so its bound is semantic —
	// [0, 360), because 360 is the same bearing as 0 and storing both spellings of
	// north is how a consumer ends up with two headings that compare unequal.
	//
	// 🔴 But the bound has to be checked one rounding-quantum INSIDE 360, not at it,
	// and this is the same trap as the metre ceiling above rather than a second one.
	// The check runs on the parsed float; the column stores 4 decimal places and
	// ROUNDS to get there. So "359.99999" is below 360 as a float, passes an
	// at-the-boundary check, and is then stored as exactly 360.0000 — the value the
	// exclusive bound exists to refuse, reintroduced by the check itself. Measured
	// on PostgreSQL 17: 359.99995 and above round to 360.0000, and decimal(7,4) has
	// room to 999.9999 so nothing downstream refuses it either.
	//
	// The bound is therefore 360 minus half a quantum. Anything that would round to
	// 360.0000 is refused; 359.9999 and below still store as themselves.
	headingQuantum      = 0.0001 // decimal(7,4)
	maxHeadingExclusive = 360.0 - headingQuantum/2
)

// Range-checks one decoded location entry against the coordinate contract.
//
// Latitude and longitude are REQUIRED. This is not pedantry about a missing key:
// Go's json decoding leaves unmatched fields nil, so an entry that misspells
// "latitude" as "lat" unmarshals cleanly into an entry holding NOTHING, and
// without this check it would resolve, persist a row with no position, and be
// acked to the device as success — the same fail-open the entries wrapper has,
// one level further in.
//
// verticalAccuracy is the exception: a value that is no error in metres is dropped and the fix
// is kept. Releases before it ignored the member, and receivers report a negative one for an
// unknown altitude.
func validateLocationEntry(index int, entry *model.UnresolvedLocationEntry) error {
	if v := entry.VerticalAccuracy; v != nil {
		// NaN fails both comparisons.
		if metres, err := strconv.ParseFloat(*v, 64); err != nil || !(metres >= 0 && metres <= maxAbsMetres) {
			entry.VerticalAccuracy = nil
		}
	}
	type bound struct {
		name     string
		value    *string
		required bool
		min, max float64
		// maxExclusive treats max as an open bound, for heading's [0, 360).
		maxExclusive bool
	}
	for _, b := range []bound{
		{name: "latitude", value: entry.Latitude, required: true, min: -maxAbsLatitude, max: maxAbsLatitude},
		{name: "longitude", value: entry.Longitude, required: true, min: -maxAbsLongitude, max: maxAbsLongitude},
		{name: "elevation", value: entry.Elevation, min: -maxAbsMetres, max: maxAbsMetres},
		{name: "accuracy", value: entry.Accuracy, min: 0, max: maxAbsMetres},
		{name: "speed", value: entry.Speed, min: 0, max: maxAbsMetres},
		{name: "heading", value: entry.Heading, min: 0, max: maxHeadingExclusive, maxExclusive: true},
	} {
		if b.value == nil {
			if b.required {
				return atPointer(entryPointer(index, b.name), fmt.Errorf("location entry %d is missing required field %q", index, b.name))
			}
			continue
		}
		parsed, err := strconv.ParseFloat(*b.value, 64)
		if err != nil {
			return atPointer(entryPointer(index, b.name), fmt.Errorf("location entry %d field %q is not a number: %q", index, b.name, *b.value))
		}
		// NaN fails every comparison below, so it would pass a naive range check.
		if math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return atPointer(entryPointer(index, b.name), fmt.Errorf("location entry %d field %q is not a finite number: %q", index, b.name, *b.value))
		}
		tooBig := parsed > b.max
		if b.maxExclusive {
			tooBig = parsed >= b.max
		}
		if parsed < b.min || tooBig {
			return atPointer(entryPointer(index, b.name), fmt.Errorf("location entry %d field %q is out of range: %q", index, b.name, *b.value))
		}
	}
	return nil
}

// ErrInvalidEventTime marks a decode that failed because a timestamp on the wire — the
// envelope's or any entry's — is not an RFC3339 instant, or is more than eventtime.MaxAge
// before the platform received it (errors.Is(err, eventtime.ErrTooOld) then holds too).
//
// It exists so the caller can count clock-shaped rejections apart from malformed JSON.
// Both are terminal decode failures and both already route to the failed-decode path;
// what the operator cannot see without this is WHICH, and "a fleet whose clocks are
// wrong" is a different call-out from "a fleet whose payloads are wrong".
var ErrInvalidEventTime = errors.New("invalid event timestamp")

// entryTimeProbe mirrors only the per-entry occurredTime of the three entry-carrying
// payloads, which all share the same entries[] wrapper.
type entryTimeProbe struct {
	Entries []struct {
		OccurredTime *string `json:"occurredTime"`
	} `json:"entries"`
}

// validateEntryTimes rejects a per-entry occurredTime that is not an RFC3339 instant,
// naming the entry and the value.
//
// 🔴 IT MUST RUN BEFORE THE PAYLOAD IS UNMARSHALLED, and the ordering is asserted by a
// test. The entry structs carry a *time.Time, so encoding/json would refuse a malformed
// value on its own — safely, but with a message about parsing "2006" out of a quoted
// string, naming neither the entry nor the field. This is therefore an error-quality
// pass, not the safety net: the decode fails closed either way, and running it second
// would simply mean nobody ever sees the better message.
//
// The single-pass decode (decodeOnce) does not run it at all: a failure there is never
// reported, it sends the bytes to decodeReference, which runs this first. decodeOnce
// checks the one thing this refuses that the typed decode accepts, the zero instant, on
// the decoded entries (zeroEntryTime).
//
// A device gets this text back (400 on HTTP, dead-letter with the reason on a broker
// transport), so it is written for whoever has to fix the firmware.
//
// 🔴 THE ZERO INSTANT IS REFUSED THOUGH IT IS PERFECTLY VALID RFC 3339.
// "0001-01-01T00:00:00Z" is exactly Go's zero time.Time, which this platform uses as the
// sentinel for "no time was reported" — the historian keys its fail-closed guard on it. A
// device that sends the sentinel therefore passes every parse, resolves, is projected,
// evaluated and streamed, and is then refused ONLY at the history write, which retries to
// its delivery ceiling and dead-letters as an API failure. The result is a reading every
// surface has except the one that stores it. Refusing it here is what keeps the sentinel a
// sentinel. A device with no clock omits the field: the epoch is no substitute, because a
// time more than eventtime.MaxAge before receipt is refused too (see Decode).
func validateEntryTimes(kind string, payload []byte) error {
	probe := &entryTimeProbe{}
	if err := json.Unmarshal(payload, probe); err != nil {
		// A non-string occurredTime lands here (e.g. an epoch number). Say so in the
		// same vocabulary rather than leaking the probe's field path.
		return atPointer("/payload/entries", fmt.Errorf("%w: %s entry occurredTime must be an RFC3339 string: %v", ErrInvalidEventTime, kind, err))
	}
	for i, entry := range probe.Entries {
		if entry.OccurredTime == nil {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, *entry.OccurredTime)
		if err != nil {
			return atPointer(entryPointer(i, "occurredTime"), fmt.Errorf("%w: %s entry %d field \"occurredTime\" is not an RFC3339 timestamp: %q",
				ErrInvalidEventTime, kind, i, *entry.OccurredTime))
		}
		if parsed.IsZero() {
			return atPointer(entryPointer(i, "occurredTime"), fmt.Errorf("%w: %s entry %d field \"occurredTime\" is the zero instant (%q), which the "+
				"platform reserves to mean NO time was reported", ErrInvalidEventTime, kind, i, *entry.OccurredTime))
		}
	}
	return nil
}

// errNoEntries is the fail-closed rejection shared by all three entry-carrying
// payloads.
//
// 🔴 All three decoders have the SAME fail-open shape and only location was found
// by investigation. Each unmarshals the nested payload object into a struct whose
// only field is Entries, so a body that puts its content directly under "payload"
// with no entries wrapper decodes SUCCESSFULLY with zero entries, resolves,
// persists nothing, and is acked to the device as 202. Measured on all three.
//
// Location was the one that had never been used, so its wrong shape survived in
// fixtures. Measurement is worse: it is the path every SDK, simulator and adapter
// actually takes, and the flat form was sitting in this package's own tests —
// including the one that calls itself "a well-formed device Measurement event" and
// the one named DecodeSuccess, which asserted 202 for a body that stored nothing.
// That is how a wrong shape teaches itself to the next reader.
//
// The published wire contract has always shown the nested form for measurements,
// so nothing outside this repository is promised the flat one, and no in-repo
// producer emits it. Fixing all three together is the point: leaving the identical
// defect one function away, on the more heavily used path, is how it comes back.
//
// This helper covers only the WRAPPER. Each caller also rejects an entry that is
// present but empty, because that is the same silent success one level in — see the
// per-entry checks in the three Build*Payload functions below. The wrapper check
// alone would still ack `{"entries":[{}]}` as 202.
func errNoEntries(kind, example string) error {
	return atPointer("/payload/entries", fmt.Errorf("%s payload carries no entries: content belongs in payload.entries[], as %s", kind, example))
}

// Parses a locations event.
//
// 🔴 This FAILS CLOSED, and that is the whole point of the function. The nested
// payload object unmarshals into a struct whose only field is Entries, so a body
// that puts coordinates at the top of "payload" with no entries wrapper decodes
// SUCCESSFULLY with zero entries, resolves, persists nothing, and is acked to the
// device as 202. Measured before the fix, and both gateway fixtures in this
// package used that wrong shape — which is how the next person would have learned
// it. The canonical shape is:
//
//	"payload": {"entries": [{"latitude": "33.749", "longitude": "-84.388"}]}
//
// A location payload yielding zero entries is therefore a decode error. Nothing in
// production emits location today, so there is no traffic to break, and this is
// the last moment the fix is free.
func (jd *JsonDecoder) BuildLocationsPayload(source *JsonEvent) (*model.UnresolvedLocationsPayload, error) {
	locbytes, err := json.Marshal(source.Payload)
	if err != nil {
		return nil, err
	}
	return jd.buildLocationsPayloadFromBytes(locbytes, true)
}

// wireLocationEntry is a location entry whose verticalAccuracy may be any JSON value: the
// shallower field takes the member. One that is not a string reads as not reported.
type wireLocationEntry struct {
	model.UnresolvedLocationEntry
	VerticalAccuracy json.RawMessage `json:"verticalAccuracy"`
}

// buildLocationsPayloadFromBytes is BuildLocationsPayload from the payload object's JSON bytes.
func (jd *JsonDecoder) buildLocationsPayloadFromBytes(locbytes []byte, probe bool) (*model.UnresolvedLocationsPayload, error) {
	if probe {
		if err := validateEntryTimes("location", locbytes); err != nil {
			return nil, err
		}
	}
	var wire struct {
		Entries []wireLocationEntry `json:"entries"`
	}
	if err := json.Unmarshal(locbytes, &wire); err != nil {
		return nil, atPointer(payloadErrorPointer(err), err)
	}
	if len(wire.Entries) == 0 {
		return nil, errNoEntries("location", `{"entries":[{"latitude":"...","longitude":"..."}]}`)
	}
	payload := &model.UnresolvedLocationsPayload{Entries: make([]model.UnresolvedLocationEntry, len(wire.Entries))}
	for i := range payload.Entries {
		payload.Entries[i] = wire.Entries[i].UnresolvedLocationEntry
		var vertical *string
		if json.Unmarshal(wire.Entries[i].VerticalAccuracy, &vertical) == nil {
			payload.Entries[i].VerticalAccuracy = vertical
		}
		if err := validateLocationEntry(i, &payload.Entries[i]); err != nil {
			return nil, err
		}
	}
	return payload, nil
}

// Parses a measurements event.
func (jd *JsonDecoder) BuildMeasurementsPayload(source *JsonEvent) (*model.UnresolvedMeasurementsPayload, error) {
	locbytes, err := json.Marshal(source.Payload)
	if err != nil {
		return nil, err
	}
	return jd.buildMeasurementsPayloadFromBytes(locbytes, true)
}

// buildMeasurementsPayloadFromBytes is BuildMeasurementsPayload from the payload object's JSON bytes.
func (jd *JsonDecoder) buildMeasurementsPayloadFromBytes(locbytes []byte, probe bool) (*model.UnresolvedMeasurementsPayload, error) {
	if probe {
		if err := validateEntryTimes("measurement", locbytes); err != nil {
			return nil, err
		}
	}
	payload := &model.UnresolvedMeasurementsPayload{}
	if err := json.Unmarshal(locbytes, payload); err != nil {
		return nil, atPointer(payloadErrorPointer(err), err)
	}
	if len(payload.Entries) == 0 {
		return nil, errNoEntries("measurement", `{"entries":[{"measurements":{"temperature":"21.5"}}]}`)
	}
	// The entries wrapper alone is only half the check. An entry carrying no
	// measurements is the SAME silent success one level in: it persists nothing and
	// is acked 202, so a device that sends `{"entries":[{}]}` — which is exactly what
	// an SDK emitting an empty reading set produces — is told its data landed.
	for i := range payload.Entries {
		if len(payload.Entries[i].Measurements) == 0 {
			return nil, atPointer(entryPointer(i, "measurements"), fmt.Errorf("measurement entry %d carries no measurements", i))
		}
	}
	return payload, nil
}

// Parses an alerts event.
func (jd *JsonDecoder) BuildAlertsPayload(source *JsonEvent) (*model.UnresolvedAlertsPayload, error) {
	locbytes, err := json.Marshal(source.Payload)
	if err != nil {
		return nil, err
	}
	return jd.buildAlertsPayloadFromBytes(locbytes, true)
}

// buildAlertsPayloadFromBytes is BuildAlertsPayload from the payload object's JSON bytes.
func (jd *JsonDecoder) buildAlertsPayloadFromBytes(locbytes []byte, probe bool) (*model.UnresolvedAlertsPayload, error) {
	if probe {
		if err := validateEntryTimes("alert", locbytes); err != nil {
			return nil, err
		}
	}
	payload := &model.UnresolvedAlertsPayload{}
	if err := json.Unmarshal(locbytes, payload); err != nil {
		return nil, atPointer(payloadErrorPointer(err), err)
	}
	if len(payload.Entries) == 0 {
		return nil, errNoEntries("alert", `{"entries":[{"type":"...","level":1,"message":"...","source":"..."}]}`)
	}
	// An empty alert entry is worse than an empty measurement one: it does not merely
	// store nothing, it STORES A ROW with an empty type, message and source at level
	// 0. Type is the classifier every consumer keys on — a notification policy, a
	// rule, a console filter — so an untyped alert is a row nothing can route and
	// nobody can search for. Message and source stay optional: a blank message is
	// unhelpful, not corrupt.
	for i := range payload.Entries {
		if payload.Entries[i].Type == "" {
			return nil, atPointer(entryPointer(i, "type"), fmt.Errorf("alert entry %d has no type: an alert must carry the classifier consumers route on", i))
		}
		// Level is served as a GraphQL Int, which is 32-bit, while the wire accepts any
		// uint32. Without this a level above 2147483647 is stored and then either reads
		// back as a negative number or — since the read refuses to wrap it — makes every
		// alert listing that includes the row an error.
		if payload.Entries[i].Level > math.MaxInt32 {
			return nil, atPointer(entryPointer(i, "level"), fmt.Errorf("alert entry %d has level %d: a level must be at most %d", i, payload.Entries[i].Level, math.MaxInt32))
		}
	}
	return payload, nil
}

// Parse json event payload.
func (jd *JsonDecoder) ParseEvent(payload []byte) (*JsonEvent, error) {
	jevent := &JsonEvent{}
	err := json.Unmarshal(payload, jevent)
	if err != nil {
		return nil, err
	}
	return jevent, nil
}

// AssembleEvent assembles an event from json event data. receivedAt is when the
// platform received it (see Decoder.Decode); zero means now.
//
// 🔴 ONE instant serves as both ProcessedTime and the default OccurredTime, and the
// pairing is load-bearing. The skew bound downstream measures a reported time against
// ProcessedTime; a reading with no time of its own must therefore be dated at exactly
// its receipt, or a backlog drained after an outage would be dated at decode (an outage
// after its receipt) and clamped as a clock running ahead. Two separate time.Now() calls
// would also make the two differ for no reason.
func (jd *JsonDecoder) AssembleEvent(jevent *JsonEvent, receivedAt time.Time) (*model.UnresolvedEvent, error) {
	if receivedAt.IsZero() {
		receivedAt = time.Now()
	}
	receivedAt = receivedAt.UTC()
	event := &model.UnresolvedEvent{
		AltId:            jevent.AltId,
		Device:           jevent.Device,
		Relationship:     jevent.Relationship,
		CredentialType:   jevent.CredentialType,
		CredentialId:     jevent.CredentialId,
		CredentialSecret: jevent.CredentialSecret,
	}
	if etype, ok := model.EventTypesByName[jevent.EventType]; ok {
		event.EventType = etype
	} else {
		return nil, atPointer("/eventType", fmt.Errorf("unknown event type in json payload: %s", jevent.EventType))
	}
	if jevent.OccurredTime != nil {
		otime, err := time.Parse(time.RFC3339, *jevent.OccurredTime)
		if err != nil {
			return nil, atPointer("/occurredTime", fmt.Errorf("%w: envelope occurredTime is not an RFC3339 timestamp: %q",
				ErrInvalidEventTime, *jevent.OccurredTime))
		}
		if otime.IsZero() {
			return nil, atPointer("/occurredTime", fmt.Errorf("%w: envelope occurredTime is the zero instant (%q), which the platform "+
				"reserves to mean NO time was reported", ErrInvalidEventTime, *jevent.OccurredTime))
		}
		event.OccurredTime = otime
	} else {
		event.OccurredTime = receivedAt
	}
	event.ProcessedTime = receivedAt
	return event, nil
}

// rawJsonEvent is JsonEvent with the payload object left as the device's own bytes. The
// outer Payload is shallower than the embedded JsonEvent.Payload, so encoding/json binds the
// "payload" key to it and every other field keeps JsonEvent's tags.
type rawJsonEvent struct {
	JsonEvent
	Payload json.RawMessage `json:"payload"`
}

// Decode a json payload into an event.
//
// The payload is parsed once, with the payload object kept as raw bytes that the
// typed entry structs are decoded from directly, instead of being decoded into a
// map, re-marshalled and decoded again. That is only equivalent to the reference
// path (decodeReference) for input whose canonical form is the input: encoding/json
// resolves a repeated key by merging into the field or map decoded so far where the
// map round trip replaces it, and applies same-field keys in sorted order where this
// applies them in wire order. decodeOnce therefore reports ok=false for any input it
// cannot prove equivalent, and for EVERY failure, and Decode then runs the reference
// path on the same bytes, so the error a device is sent is always the reference one.
// Failures are the cold path; the hot path is a well-formed event.
//
// Ahead of both runs decodeFast, a hand-written scanner for the one shape devices
// overwhelmingly send (a Measurement of flat string readings), under the same contract:
// it answers only what it can prove equivalent and declines everything else to the next path.
func (jd *JsonDecoder) Decode(payload []byte, receivedAt time.Time) (*model.UnresolvedEvent, interface{}, error) {
	if event, built, ok := jd.decodeFast(payload, receivedAt); ok {
		return event, built, nil
	}
	if event, built, ok := jd.decodeOnce(payload, receivedAt); ok {
		return event, built, nil
	}
	return jd.decodeReference(payload, receivedAt)
}

// decodeOnce is the single-pass decode. ok=false means "run decodeReference": the
// input is not provably equivalent, or it failed somewhere and the reference path owns
// the error. It never returns a partial result.
func (jd *JsonDecoder) decodeOnce(payload []byte, receivedAt time.Time) (*model.UnresolvedEvent, interface{}, bool) {
	// The cheap scan goes first so input headed for the reference path pays for nothing else.
	if !canonicalKeys(payload) {
		return nil, nil, false
	}
	raw := &rawJsonEvent{}
	if err := json.Unmarshal(payload, raw); err != nil {
		return nil, nil, false
	}
	event, err := jd.AssembleEvent(&raw.JsonEvent, receivedAt)
	if err != nil {
		return nil, nil, false
	}
	// An absent payload is a nil map in the reference path, which marshals as null.
	body := []byte(raw.Payload)
	if len(body) == 0 {
		body = []byte("null")
	}
	var built interface{}
	switch event.EventType {
	case eventtype.NewRelationship:
		// Read through the same map decode as before: BuildNewRelationshipPayload
		// formats the values with %v, which depends on the decoded Go types.
		source := &JsonEvent{}
		if err := json.Unmarshal(body, &source.Payload); err != nil {
			return nil, nil, false
		}
		built, err = jd.BuildNewRelationshipPayload(source)
	case eventtype.Location:
		built, err = jd.buildLocationsPayloadFromBytes(body, false)
	case eventtype.Measurement:
		built, err = jd.buildMeasurementsPayloadFromBytes(body, false)
	case eventtype.Alert:
		built, err = jd.buildAlertsPayloadFromBytes(body, false)
	default:
		return nil, nil, false
	}
	if err != nil || zeroEntryTime(built) {
		return nil, nil, false
	}
	if err := checkBuilt(event, built); err != nil {
		return nil, nil, false
	}
	return event, built, true
}

// zeroEntryTime reports whether any entry of a built payload carries the zero instant.
//
// It is the one refusal of validateEntryTimes that the typed decode does not make itself,
// and the single-pass decode runs it INSTEAD of that probe, which costs a whole extra
// unmarshal of the payload. Every other refusal of the probe is already one of the typed
// decode's: an entry time is a *time.Time, whose UnmarshalJSON refuses anything that is
// not a JSON string and parses the string with the same time.Parse(time.RFC3339) the probe
// uses. So the typed decode succeeds and this answers false exactly when the probe would
// have passed. What the probe adds is only its error TEXT, and decodeOnce reports no
// error: any failure, this one included, sends the same bytes to decodeReference, which
// runs the probe first and owns the message the device is sent.
//
// checkBuilt's age floor refuses the zero instant too, today. This does not lean on that:
// the floor is a policy that can move, and the zero instant is a sentinel that cannot.
func zeroEntryTime(built interface{}) bool {
	zero := func(t *time.Time) bool { return t != nil && t.IsZero() }
	switch p := built.(type) {
	case *model.UnresolvedMeasurementsPayload:
		for i := range p.Entries {
			if zero(p.Entries[i].OccurredTime) {
				return true
			}
		}
	case *model.UnresolvedLocationsPayload:
		for i := range p.Entries {
			if zero(p.Entries[i].OccurredTime) {
				return true
			}
		}
	case *model.UnresolvedAlertsPayload:
		for i := range p.Entries {
			if zero(p.Entries[i].OccurredTime) {
				return true
			}
		}
	}
	return false
}

// decodeReference is the original decode: envelope into a map, then per kind a
// re-marshal of that map. It stays in the build as the authority for every input and
// error the single-pass decode does not take, and decodeOnce is tested against a
// verbatim copy of it.
func (jd *JsonDecoder) decodeReference(payload []byte, receivedAt time.Time) (*model.UnresolvedEvent, interface{}, error) {
	// Parse json payload.
	jevent, err := jd.ParseEvent(payload)
	if err != nil {
		return nil, nil, err
	}
	// Assemble event from json data.
	event, err := jd.AssembleEvent(jevent, receivedAt)
	if err != nil {
		return nil, nil, err
	}

	// Create payload based on event type. Each case yields a payload or an error; the
	// per-event reading limit is then applied ONCE, below, to whatever was built.
	var built interface{}
	switch event.EventType {
	case eventtype.NewRelationship:
		built, err = jd.BuildNewRelationshipPayload(jevent)
	case eventtype.Location:
		built, err = jd.BuildLocationsPayload(jevent)
	case eventtype.Measurement:
		built, err = jd.BuildMeasurementsPayload(jevent)
	case eventtype.Alert:
		built, err = jd.BuildAlertsPayload(jevent)
	case eventtype.StateChange:
		// StateChange (presence, ADR-067) is a PLATFORM-PRODUCER event: a presence-
		// asserting adapter (the Sparkplug host) emits it directly over the wire
		// contract (proto), never through this device-facing JSON decoder. Accepting it
		// here would let any device credential forge its own presence — assert itself
		// permanently CONNECTED with an unbeatable session id, which the ordinary repair
		// mechanisms cannot touch (the sweep skips ASSERTED and no data event flips it),
		// hiding the device's own death from monitoring. Reject it as an unsupported
		// device event.
		//
		// 🔑 THE JUSTIFICATION USED TO SAY "which the projection can never supersede", and
		// that is no longer true: a DEMOTED claim releases custody and hands the row back
		// to inferred presence. The rejection is unchanged and the reason is unweakened —
		// it rests on FORGERY, not on irreversibility. A device that could assert itself
		// would be lying about its own liveness for as long as nobody noticed, and the
		// remedy would be an operator demoting it by hand, which is not a remedy for a
		// device that simply does it again. What the demotion changes is the cost of the
		// mistake, not whether it is one.
		return nil, nil, atPointer("/eventType", fmt.Errorf("state-change (presence) events are platform-produced and not accepted from device ingest"))
	case eventtype.IntegrationUplink:
		// An integration uplink is a sender's raw input for a decoder on the device's profile, built
		// only by the integration route after it authenticated the sender. A device naming the
		// type would be asking the resolver to run a decoder over bytes the device chose, as
		// though an integration had vouched for them.
		return nil, nil, atPointer("/eventType", fmt.Errorf("integration-uplink events are produced by the integration route and not accepted from device ingest"))
	default:
		return nil, nil, atPointer("/eventType", fmt.Errorf("unhandled event type: %s", jevent.EventType))
	}
	if err != nil {
		return nil, nil, err
	}
	if err := checkBuilt(event, built); err != nil {
		return nil, nil, err
	}
	return event, built, nil
}

// checkBuilt applies the limits every built payload is held to, whichever path built it.
func checkBuilt(event *model.UnresolvedEvent, built interface{}) error {
	// 🔴 ONE CALL, FOR EVERY KIND. The limit used to be checked inside each Build*Payload, so
	// a new payload kind had to remember the call; here a kind added to the switch above
	// reaches it without being told, and one model.ReadingCount does not know is refused
	// rather than waved through. The check runs after the payload is built, which is not a
	// missed saving: the 1 MiB body and stream ceilings already bound what can be
	// materialized. What this bounds is what one event becomes — its stored rows, projection
	// writes and evaluations on the shared detection goroutine. It refuses whole, never
	// truncates: the device is told the count and the limit, and the message routes to the
	// failed-decode path intact.
	if err := model.CheckReadingCount(built); err != nil {
		return atPointer("/payload/entries", err)
	}
	// 🔴 THE AGE FLOOR, at the door so HTTP can answer 400 and a broker transport dead-letters
	// with the reason. Measured against the event's ProcessedTime, which AssembleEvent set
	// from receivedAt: NOT against receivedAt itself, which is the zero "now" for a transport
	// with no capture stream. device-management resolution applies the same check again, to
	// every producer; it reads the same constant and the same ProcessedTime, so it never
	// disagrees with this one.
	if err := model.CheckEventAge(event.OccurredTime, event.ProcessedTime, built); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidEventTime, err)
	}
	return nil
}
