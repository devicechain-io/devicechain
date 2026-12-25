// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/presence"
)

var EventTypesByName map[string]eventtype.EventType

// Unresolved event details.
type UnresolvedEvent struct {
	// LiveReadingCredit is assigned by ingress after it establishes source
	// provenance. The durable writer invokes it at the publish boundary.
	LiveReadingCredit func() error                `json:"-"`
	LiveReadingUnits  int                         `json:"-"`
	ReadingAdmission  *messaging.ReadingAdmission `json:"-"`
	// External MQTT admission time, local to the decode and publish queues.
	PublishQueuedAt time.Time `json:"-"`
	// TraceContext is local pipeline metadata; it is never serialized.
	TraceContext context.Context `json:"-"`
	Source       string
	AltId        *string
	Device       string
	Relationship *string
	// OccurredTime is when the device says the event happened; for an event that
	// reports no time of its own, the same instant as ProcessedTime.
	OccurredTime time.Time
	// ProcessedTime is when the platform received the event: the capture stream's
	// broker append time where there is one, else the moment it was decoded. It is
	// identical on every redelivery of a captured message.
	ProcessedTime time.Time
	EventType     eventtype.EventType
	Payload       interface{}

	// Credential presented by the connecting device (ADR-014). When set, the
	// downstream resolver authenticates the device against the credential store
	// rather than trusting the self-asserted Device token. CredentialSecret
	// carries the bearer secret (e.g. an MQTT password) when the credential type
	// requires one; it is nil when possession of the id is itself the proof.
	//
	// CredentialSecret is the secret AS THE DEVICE SENT IT, and it exists only inside
	// event-sources, between the decoder and the publish. It is never marshalled
	// (MarshalUnresolvedEvent refuses an event that still carries one): the publish
	// seals it into SealedCredentialSecret first, so the inbound stream, which keeps
	// its messages for the retention period, never holds a password as sent.
	CredentialType   *string
	CredentialId     *string
	CredentialSecret *string
	// SealedCredentialSecret is CredentialSecret sealed for the hop to device-management
	// (credential.SecretTransit), in the seal's binary form: the only form of the secret an
	// event carries on the stream. The resolver opens it to compare. A value that is not a
	// sealed secret for this credential, such as a plaintext left in a message from before
	// sealing, authenticates nothing. nil when none was presented.
	SealedCredentialSecret []byte
	// SealedCredentialId is the CredentialId of an ACCESS_TOKEN credential sealed for the
	// hop to device-management (credential.SecretTransit.SealToken). A bearer token is
	// itself the credential, so the stream carries only this form of it and CredentialId
	// stays empty on the wire. The resolver opens it, bound to the tenant and credential
	// type, before it looks the credential up. Binary, like SealedCredentialSecret.
	SealedCredentialId []byte

	// AuthenticatedTransport marks an event whose device was authenticated at the
	// TRANSPORT by a trusted internal ingest source (LwM2M DTLS-PSK / Sparkplug
	// broker), so it presents no per-event credential. The resolver then trusts the
	// self-asserted Device token under deviceAuthMode=required — the same trust the
	// 'disabled'/'optional' transports already grant, but confined to these sources.
	//
	// SAFE only because it is NOT device-forgeable: ADR-025 confines a device's NATS
	// publish to its own devices.{token}.events subject, and the device->inbound-events
	// gateway (event-sources JsonDecoder) copies only named payload fields — it has NO
	// field for this flag. It MUST therefore never be settable from device-controlled
	// input (see the decoder guard test). For LwM2M the Device token is bound to the
	// authenticated PSK identity (per-device); for Sparkplug it is topic-derived
	// (broker-level, NOT per-device — required no longer closes intra-tenant spoofing
	// for Sparkplug; a known, tracked gap).
	AuthenticatedTransport bool

	// BrokerAsserted marks an event whose device is the one the PLATFORM MQTT broker
	// authenticated at CONNECT and confined to this topic: the capture source sets it, and
	// nothing else may. The event then presents no per-event credential (a body that carries
	// one is refused, ErrCredentialInMqttBody), and the resolver trusts the topic-derived
	// device under deviceAuthMode=required for every event type.
	//
	// It is deliberately a SEPARATE marker from AuthenticatedTransport, whose trust is
	// confined to the event types LwM2M and Sparkplug emit. An external-broker MQTT source
	// reads the same topic shape from the CUSTOMER's broker, which did not authenticate the
	// device against this platform, so it must never set this: see
	// processor.TestOnlyTheCaptureSourceAssertsTheBroker. Never settable from device input.
	BrokerAsserted bool

	// Gateway is the token of the GATEWAY device the platform MQTT broker authenticated, set
	// only when the event arrived on that gateway's own subject namespace
	// ("{instance}.{tenant}.gateways.{gateway}.devices.{child}.events"). Device is then the
	// child the subject names, and the resolver accepts the event only if the child's
	// recorded gateway is this one (NotGatewayChild otherwise), in every device auth mode.
	//
	// Set by the same mark as BrokerAsserted and under the same rule: only the capture source
	// can obtain a value that carries it, no decoder has a field for it, and an external-broker
	// or HTTP source can never set it. Empty on every other event.
	Gateway string

	// Integration is the token of the inbound integration (a LoRaWAN network server or a
	// webhook sender) that delivered this event over HTTP, set only by the integration route
	// after it authenticated the sender's bearer token. The resolver does not take that on
	// trust: it opens SealedIntegrationToken, authenticates the integration, requires it to be
	// enabled and requires the device's type to be in its scope, and only then accepts the
	// event's device token (resolveIntegrationDevice). Empty on every other event.
	//
	// Like BrokerAsserted and Gateway it is never settable from device input: no decoder has a
	// field for it, and only the integration route can obtain a value that carries it.
	Integration string
	// SealedIntegrationToken is the integration's bearer token as the sender presented it,
	// sealed for the hop to device-management (credential.SecretTransit.SealToken, bound to the
	// tenant and to the integration token). The stream never carries it as presented. nil on
	// every event that is not an integration's.
	SealedIntegrationToken []byte
	// IntegrationIdentifier is the sender's own name for the device (a DevEUI, a TTS device id, a
	// webhook id) in its canonical spelling, as the route resolved it to Device. The resolver
	// requires Device to hold an alias under the integration's scheme with exactly this value at
	// the moment it resolves the event, so the route's cached answer (a device that has since
	// lost or handed on the alias) can never store the event on the old device. Empty on every
	// event that is not an integration's; an integration event without it is refused.
	//
	// Same trust rule as the two fields above: no decoder has a field for it, and only the
	// integration route sets it.
	IntegrationIdentifier string
}

// WithoutPresentedCredential returns a copy of the event with the credential the
// device presented removed.
//
// The credential is live authentication material only until the resolver has
// authenticated with it. After that it is dead weight the event keeps carrying,
// and every generic sink that handles an event body — the dead-letter archive, a
// debug dump of the whole struct — handles the credential with it. Dropping it at
// the point it stops being needed means those sinks have nothing to hand on,
// rather than each sink having to remember to strip it.
//
// It is a VALUE receiver returning a COPY on purpose. Authentication reads these
// fields (see the resolver's presentedCredential), so a variant that cleared them
// in place could disarm the check that is the reason they exist; this one cannot
// reach the caller's event at all. Callers therefore use the result and leave the
// original alone.
//
// Every credential field goes, including CredentialType. It is the least sensitive of them,
// but it arrives on device-controlled input like the other two, so its contents are
// whatever a producer put there rather than a member of the credential vocabulary.
// The resolution failure REASON, which is server-derived, is what the dead-letter
// record and the accompanying log line carry instead.
func (unrez UnresolvedEvent) WithoutPresentedCredential() UnresolvedEvent {
	unrez.CredentialType = nil
	unrez.CredentialId = nil
	unrez.CredentialSecret = nil
	unrez.SealedCredentialSecret = nil
	unrez.SealedCredentialId = nil
	unrez.SealedIntegrationToken = nil
	return unrez
}

// 🔴 THE JSON TAGS ON THE PAYLOAD STRUCTS BELOW ARE THE PUBLISHED DEVICE CONTRACT.
// Each struct is held to its committed JSON Schema in ../contract by
// processor/contract_test.go: the tag names are the schema's properties, and a tag
// without omitempty is a property the schema requires. Rename a tag and that test
// fails, which is the point — a renamed wire field breaks every device in the field,
// and the schema is what their authors read. Decoding is still encoding/json's
// case-insensitive match, so the tags change nothing a device sends today.
//
// Payload for creating a new relationship. The target is a uniform (type, token)
// reference (ADR-013): TargetType names an entity class and Target is its token.
// The decoder reads these three keys out of the payload map by their exact names
// (see processor.BuildNewRelationshipPayload); the tags declare those names.
type UnresolvedNewRelationshipPayload struct {
	RelationshipType string `json:"relationshipType"`
	TargetType       string `json:"targetType"`
	Target           string `json:"target"`
}

// Information for a location entry. A fix is the full GPS vocabulary, not the
// minimum: position plus the quality and motion a device already knows.
//
// The coordinate contract is fixed platform-wide and is NEVER per-device
// (ADR-078 d.4b): Latitude/Longitude are WGS84 / EPSG:4326 decimal degrees,
// Elevation is metres above the WGS84 ELLIPSOID (not above mean sea level),
// Accuracy is horizontal metres, Speed is metres per second, and Heading is
// degrees clockwise from true north in [0, 360). A device whose sensor reports
// MSL converts before sending. Letting the profile declare a datum instead was
// rejected because getting it wrong is SILENT spatial error — a position drawn
// confidently in the wrong place — and ellipsoid-vs-geoid is tens of metres,
// comfortably enough to put a machine on the wrong side of a geofence.
//
// Every field is a JSON STRING, including the numeric ones, matching the
// measurement convention: a bare `"latitude": 33.749` fails the whole decode.
// Latitude and Longitude are required; the rest are optional. All of it is
// range-checked at decode (see validateLocationEntry) rather than at the
// database, so a units bug is rejected as BAD DATA on first delivery instead of
// surfacing as an unclassified Postgres overflow that retries to MaxDeliver.
//
// Speed and Heading are stored as REPORTED and are never recomputed or
// reconciled against consecutive fixes. The two can legitimately disagree — a
// stationary device with a noisy compass still reports a heading, and a device
// that batches or drops fixes reports a speed no pair of stored positions would
// reproduce. A consumer needing a value it can defend derives it itself.
// OccurredTime is THIS fix's own instant, nil when the device timed only the
// message. It is a parsed time rather than the raw string because this struct is
// only ever built past the untrusted edge: the JSON decoder rejects a malformed
// value outright (a device gets a 400 / dead-letter naming the offending entry),
// and the proto seam fails loudly rather than re-validating. Everything downstream
// therefore has a time or a documented absence, never a string that might not be
// one.
type UnresolvedLocationEntry struct {
	Latitude     *string    `json:"latitude"`
	Longitude    *string    `json:"longitude"`
	Elevation    *string    `json:"elevation,omitempty"`
	Accuracy     *string    `json:"accuracy,omitempty"`
	Speed        *string    `json:"speed,omitempty"`
	Heading      *string    `json:"heading,omitempty"`
	OccurredTime *time.Time `json:"occurredTime,omitempty"`
}

// Payload creating new locations.
type UnresolvedLocationsPayload struct {
	Entries []UnresolvedLocationEntry `json:"entries"`
}

// Information for a measurements entry — ONE sample, a coherent set of named
// readings taken at one instant. OccurredTime is that instant, nil when the device
// timed only the message; see UnresolvedLocationEntry for why it is already parsed.
//
// A batch of these is how a store-and-forward device (and every Sparkplug/LwM2M
// upload) reports buffered history, so the per-entry time is the difference between
// a minute of readings stored as a minute of readings and all of them stored at one
// instant.
type UnresolvedMeasurementsEntry struct {
	Measurements map[string]string `json:"measurements"`
	OccurredTime *time.Time        `json:"occurredTime,omitempty"`
}

// Payload creating new measurements.
type UnresolvedMeasurementsPayload struct {
	Entries []UnresolvedMeasurementsEntry `json:"entries"`
}

// Information for an alert entry. OccurredTime is this alert's own instant, nil
// when the device timed only the message; see UnresolvedLocationEntry for why it is
// already parsed.
type UnresolvedAlertEntry struct {
	Type         string     `json:"type"`
	Level        uint32     `json:"level,omitempty"`
	Message      string     `json:"message,omitempty"`
	Source       string     `json:"source,omitempty"`
	OccurredTime *time.Time `json:"occurredTime,omitempty"`
}

// Payload creating new alerts.
type UnresolvedAlertsPayload struct {
	Entries []UnresolvedAlertEntry `json:"entries"`
}

// Payload for a transport-level device presence transition (ADR-067). SessionId
// is a producer-supplied monotonic session id (a host-observed connect epoch, not
// e.g. a raw Sparkplug bdSeq). It rides the wire as a string so an epoch-sized
// value (UnixNano) survives a JSON decode without float64 precision loss; the
// resolver parses it to a uint64. Reason is descriptive metadata only, never an
// ordering or authorization input.
type UnresolvedStateChangePayload struct {
	State  presence.State
	Reason string
	// ExpectedSessionId is a compare-and-set precondition on the projection's stored
	// session, empty when the producer makes no claim (every transport advisory). It is
	// the only way a transition carrying a session id LOWER than the stored one is
	// applied — see presence.Incoming for why a lower id can be the current truth. It
	// rides as a string for the same precision reason as SessionId.
	ExpectedSessionId string
	SessionId         string
	OccurredTime      *string
}

// Payload of an IntegrationUplink: what an inbound integration's envelope carried, unread, for the
// decoder on the device's profile (see eventtype.IntegrationUplink). Only the integration route
// builds one.
type UnresolvedIntegrationUplinkPayload struct {
	// Frame is the raw frame, at most 4 KiB. Nil when the envelope had none.
	Frame []byte
	// FPort and FCnt are the LoRaWAN application port and uplink frame counter, nil when the
	// envelope is not a LoRaWAN one. A frame counter is an unsigned 32-bit number.
	FPort *int32
	FCnt  *uint32
	// Json is the canonical JSON of a generic sender's item and Decoded that of the network
	// server's decoded object. Each is at most 64 KiB and nested at most 32 deep.
	Json    []byte
	Decoded []byte
	// Link is rssi / snr / gateways, when the envelope had them.
	Link map[string]float64
	// MaxReadings is what the route charged the tenant's reading ceiling for this uplink.
	MaxReadings uint32
	// ProfileVersionToken is the profile version the route selected the decoder on.
	ProfileVersionToken string
}

// Initializer.
func init() {
	EventTypesByName = make(map[string]eventtype.EventType)
	EventTypesByName[eventtype.NewRelationship.String()] = eventtype.NewRelationship
	EventTypesByName[eventtype.Location.String()] = eventtype.Location
	EventTypesByName[eventtype.Measurement.String()] = eventtype.Measurement
	EventTypesByName[eventtype.Alert.String()] = eventtype.Alert
	EventTypesByName[eventtype.StateChange.String()] = eventtype.StateChange
	EventTypesByName[eventtype.CommandInvocation.String()] = eventtype.CommandInvocation
	EventTypesByName[eventtype.CommandResponse.String()] = eventtype.CommandResponse
	EventTypesByName[eventtype.IntegrationUplink.String()] = eventtype.IntegrationUplink
}
