// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/transport"
	"github.com/rs/zerolog/log"
)

const (
	// DefaultCapturePublishWindow is how many inbound-events publishes the gateway source
	// keeps awaiting the broker's acknowledgement at once when capture.publishWindow is not
	// set.
	//
	// 🔑 THE WINDOW IS A THROUGHPUT CEILING: events per second can be no more than the window
	// divided by the time a PubAck takes (Little's law). On a replicated stream a PubAck is a
	// quorum commit plus a route hop; measured on a three-node cluster it took 8.4 ms at the
	// median and 11.4 ms on average at saturation, so the 128 this replaced capped a pod at
	// 128 / 11.4 ms, about 11,200 events a second, at the platform's front door. The 128 was
	// chosen with an in-process benchmark whose PubAck took well under a millisecond, where no
	// window is ever full; it could not see this ceiling.
	//
	// 🔴 1024, NOT 512, BECAUSE THE PUBACK THAT COUNTS IS THE ONE UNDER LOAD. 512 was sized
	// from that 11.4 ms. GKE perf round 12 drove 12,000 events/s over MQTT and one pod drained
	// about 7,100/s at 0.38 cores with its whole pipeline in flight: 512 / 7,100 is a 72 ms
	// mean settle time (the writer settles in order, so a slow PubAck holds every slot behind
	// it, and the broker leading inbound-events was on a node 95% busy). Devices kept
	// publishing at 12,000, and the difference filled the capture stream until the broker
	// evicted events it had already PUBACKed. BenchmarkCaptureIngestUnderPubAckLatency
	// reproduces it in process: with every PubAck 72 ms late, 512 drains 7,062/s and 1024
	// 14,111/s, and at 36 ms, 13,990 and 27,497. 1024 is messaging.MaxOrderedWindow: past it,
	// run more replicas, each of which brings its own window to the shared durable.
	//
	// MEMORY BOUND: at most window x (one built inbound event + the capture message it came
	// from, held unacked until its publish is acknowledged) per pod. With typical payloads of
	// a few KiB that is a few MiB at 1024, small next to the reader's fetch batch and decode
	// queue. A crash redelivers those sources at AckWait; the capture dedup id stores each once.
	DefaultCapturePublishWindow = 1024

	// DefaultPresencePublishWindow is how many presence transitions the broker tap keeps
	// awaiting the broker's acknowledgement at once, across both of its subscriptions, when
	// brokerPresence.publishWindow is not set. The tap used to emit from its two delivery
	// goroutines, each waiting for its own acknowledgement (about 11.4 ms on a replicated
	// broker), so a pod handled about 88 transitions a second per subject and a 10,000
	// device reconnect took about two minutes on one replica. 128 lifts that to about
	// 128 / 11.4 ms, some 11,000 a second. A transition is a few hundred bytes, so the
	// memory bound is negligible; the window is also a LOSS BOUND (see
	// BrokerPresence.PublishWindow), which is why it is not the gateway's 1024.
	DefaultPresencePublishWindow = 128

	// DefaultIngestReadingsPerSecond and DefaultIngestBurst are the platform
	// per-tenant ingest ceiling applied when none is configured, counted in READINGS
	// after decode and in messages before it, at the same number (see
	// governance.ReadingCeiling). High enough not to shed a normally busy fleet, low
	// enough that one tenant at the default stays below what a default HA installation
	// was measured to store; the measurement and the arithmetic are in the chart's
	// values.yaml, event-sources block. A genuinely high-volume tenant is raised past
	// this on its tier; the platform default is deliberately never unlimited.
	DefaultIngestReadingsPerSecond = 1000
	DefaultIngestBurst             = 2000

	// DefaultIngestDeviceShare is the fraction of its tenant's ingest ceiling one device may
	// spend on the platform-broker capture path when ingestRateLimit.deviceShare is not set
	// (see IngestRateLimit.DeviceShare). A half keeps the other half of the ceiling for the
	// rest of the fleet whatever one device does, and is far above what any one device of a
	// normal fleet sends: at the platform default it is 500 messages a second from ONE device.
	DefaultIngestDeviceShare = 0.5

	// Broker-presence defaults.
	//
	// The reconcile interval is the one with a real trade in it. It is how long a
	// device can read as connected after a broker restart that announced no deaths —
	// so shorter is more accurate — against the cost of a full cluster inventory plus
	// one projection read per tenant. Five minutes keeps the repair well inside the
	// window that matters for command delivery while leaving the steady-state cost
	// negligible; the advisories, not this pass, carry the normal case.
	DefaultPresenceReconcileSeconds = 300
	// The canary runs far more often than the reconciler: it is the only signal that
	// distinguishes a healthy quiet fleet from a dead subscription, and being an hour
	// late to notice a dead tap is being an hour late to every alarm behind it.
	DefaultPresenceCanarySeconds = 60
	// One probe's budget: a broker round trip plus an advisory, with generous room for
	// a loaded cluster. Too tight and the canary reports failures the tap does not have.
	DefaultPresenceCanaryDeadlineSeconds = 15
	// The fan-out collection window. Long enough that a busy server is not mistaken for
	// an absent one — which would withhold every disconnect that pass — and short
	// enough not to stretch the pass itself.
	DefaultPresenceInventoryGatherSeconds = 5
)

// Decodes event payloads into standardized format.
type EventDecoder struct {
	Type          string
	Configuration map[string]string
}

// Source that reads events from a protocol and decodes them.
//
// It carried a `Debug` flag that nothing ever read — the transports log at debug level
// through the process-wide zerolog level (infrastructure.logging.level in the instance
// document, applied by core at startup), which is where a per-source flag would have had
// to be consulted and never was. It is gone rather than wired up: a per-source log level
// is a real feature and this was not it, and a field that accepts a value and ignores it
// is worse than one that does not exist.
type EventSource struct {
	Id            string
	Type          string
	Configuration map[string]string
	Decoder       EventDecoder
}

// IngestRateLimit is the platform-default, per-tenant ingest ceiling. Every
// tenant is metered by independent token buckets at these rates: once per message
// at the receive point, before decode, so a noisy tenant spends no pipeline CPU past
// its allowance, and once per READING after decode, so a message carrying many
// readings costs what it stores. A zero/unset value takes the platform default,
// never unlimited. Validate refuses negative values rather than silently replacing
// the ceiling the operator was trying to change. A tenant's tier overrides both numbers.
type IngestRateLimit struct {
	// ReadingsPerSecond is the sustained per-tenant rate, in readings per second (and,
	// at the same number, in messages per second before decode). The key names the
	// reading because that is what a tenant's budget is spent in.
	ReadingsPerSecond float64
	// Burst is the largest instantaneous batch a tenant may send before the
	// sustained rate applies — it absorbs bursty devices without raising the
	// sustained ceiling.
	Burst int
	// DeviceShare is the fraction of its tenant's ceiling (rate and burst alike) one device may
	// spend on the platform-broker capture path, metered in front of the tenant's ceiling, so a
	// single device sending at line rate is shed against itself rather than emptying the
	// allowance the tenant's other devices share. Absent takes DefaultIngestDeviceShare; 1 lets
	// a device use the whole ceiling, which is the behaviour before this setting existed.
	// Validate refuses anything outside (0, 1]. A device's single full event always fits its
	// share, however small.
	DeviceShare *float64
}

// DeviceShareFraction is DeviceShare with the default applied.
func (r IngestRateLimit) DeviceShareFraction() float64 {
	if r.DeviceShare == nil {
		return DefaultIngestDeviceShare
	}
	return *r.DeviceShare
}

// DefaultExternalMqttPublishWindow is how many events one external MQTT source keeps awaiting
// the platform broker's acknowledgement at once. The source used to publish from five decode
// workers, each waiting for its own acknowledgement, so it could not exceed five divided by
// the acknowledgement time (about 440 events a second on a replicated broker, where one takes
// about 11 ms) and, because one pod reads a source, that was the CLUSTER-WIDE ceiling for it.
// 128 lifts that to about 128 / 11.4 ms, some 11,200 events a second for ONE source: more
// than one MQTT subscription delivers in order to five decode workers, and about what the
// whole platform downstream stores. It is deliberately NOT the gateway's 1024
// (DefaultCapturePublishWindow). There a deeper window costs only memory, because the capture
// stream redelivers and its dedup id stores each event once; here the window is also a LOSS
// BOUND (see ExternalMqtt.PublishWindow), so 1024 would multiply by eight what a pod that dies can lose
// and buy throughput this source cannot use. The window is a ceiling, not an occupancy: a
// low-rate source keeps about rate x acknowledgement time in flight, a handful, whatever it is.
const DefaultExternalMqttPublishWindow = 128

// ExternalMqtt configures the sources of type mqtt that point at a broker other than the
// platform's own.
type ExternalMqtt struct {
	// PublishWindow is how many events one external MQTT source keeps awaiting the platform
	// broker's acknowledgement at once, from 1 to messaging.MaxOrderedWindow. Unset (absent)
	// defaults to DefaultExternalMqttPublishWindow; an explicit 0 is refused, not defaulted,
	// and so is anything outside the range: a window that is silently clamped is a throughput
	// limit nobody chose. A fixed setting, read once at startup.
	//
	// 🔴 IT IS ALSO A LOSS BOUND. This transport is at-most-once by decision (a clean session,
	// a client id of this pod's own, no dedup id), and the external broker is acknowledged as
	// soon as the message is queued for decode, never on the publish. A pod that dies loses
	// what it has not published, which was the decode queue plus one message per decode worker
	// and is now also up to this many messages awaiting their acknowledgement.
	//
	// It is a pointer so that "not written" and "written as 0" are different things; after
	// ApplyDefaults it is never nil.
	PublishWindow *int
}

// PublishWindowSize is the publish window in effect: the configured one, or the default when
// the setting was never written.
func (e ExternalMqtt) PublishWindowSize() int {
	if e.PublishWindow == nil {
		return DefaultExternalMqttPublishWindow
	}
	return *e.PublishWindow
}

// Contention is the ADR-063 preferential-shedding control. At GA the whole trigger
// surface is one operator knob, ManualFloor: the composite level L = max(auto, manual)
// collapses to L = manualFloor because the automatic saturation controller is deferred
// post-GA (it would make the load-test gate's verdict flaky — ADR-063 amendment
// 2026-07-20). At the active level, event-sources lowers the effective ingest ceiling
// of the shed classes (best-effort first, then bronze, then silver; gold is never
// shed) so a premium tenant rides through while a lower-tier one sheds at the same 429
// path — reusing the ADR-023 limiter, never a new drop.
type Contention struct {
	// ManualFloor is the shed level L ∈ {0..3}. 0 (the default) sheds nothing —
	// preferential shedding is off. 1 sheds best-effort, 2 adds bronze, 3 adds silver.
	// Deliberately NOT defaulted through ApplyDefaults: 0 is the intended resting value
	// AND a legal explicit setting, so a "<=0 → default" clause would only make an
	// explicit floor of 0 impossible to express. Range-enforced in Validate.
	ManualFloor int
}

// BrokerPresence configures broker-asserted MQTT presence (ADR-067): the tap that
// turns the NATS broker's own connection advisories into authoritative device presence,
// replacing the "published within 600s" guess that alarms, dashboards and command
// delivery all inherit.
//
// 🔑 ENABLED IS NOT THE ONLY SWITCH, AND IT IS THE LEAST INTERESTING ONE. The tap also
// requires a system-account credential, a source pointed at the platform broker, and
// reachable service-to-service calls; any of those missing leaves it off with a log
// line saying which. This flag exists so an operator can turn it off deliberately —
// on an instance where the broker is shared with something that objects to a system
// account subscriber, say — rather than by removing a credential.
type BrokerPresence struct {
	// Enabled turns the tap on, defaulting to TRUE when unset: presence that is merely
	// inferred is a guess every downstream feature inherits, so the accurate answer is
	// the one to have by default.
	//
	// 🔑 IT IS A POINTER BECAUSE A bool CANNOT EXPRESS THIS. The zero value of a bool is
	// false, which is indistinguishable from an operator writing `enabled: false` — so a
	// plain bool defaulting to true could only be done by rewriting false to true in
	// ApplyDefaults, which would make the setting impossible to turn off. Same trap the
	// contention floor documents from the other direction, where 0 is a legal explicit
	// value. nil ⇒ unset ⇒ the default; a written value is honoured either way.
	Enabled *bool
	// ReconcileSeconds is how often the broker's live connection inventory is compared
	// against the projection. This is NOT a backstop — a graceful broker shutdown emits
	// no disconnect advisories at all, so this pass is the only account of those deaths.
	ReconcileSeconds int
	// CanarySeconds is how often the tap proves itself alive by opening its own MQTT
	// connection and observing the broker announce it. See presence.Canary for why the
	// obvious instrument cannot fail.
	CanarySeconds int
	// CanaryDeadlineSeconds bounds one canary probe.
	CanaryDeadlineSeconds int
	// InventoryGatherSeconds is how long to collect monitoring replies from the
	// cluster. It bounds a fan-out, so it trades pass latency against the risk of
	// judging the inventory incomplete because a server was merely slow — and an
	// inventory judged incomplete withholds every disconnect that pass.
	InventoryGatherSeconds int
	// PublishWindow is how many presence transitions the tap keeps awaiting the broker's
	// acknowledgement at once, from 1 to messaging.MaxOrderedWindow. Unset (absent or null)
	// defaults to DefaultPresencePublishWindow; an explicit 0 is refused, not defaulted, and
	// so is anything outside the range. A fixed setting, read once at startup.
	//
	// 🔴 IT IS ALSO A LOSS BOUND. The advisories arrive on core NATS, which has no
	// acknowledgement and no redelivery, so a pod that dies loses the transitions it had
	// queued and not yet had acknowledged: up to this many. Reconciliation recovers them (it
	// compares the broker's live connections with the projection), but only at its next pass.
	//
	// A pointer so "not written" and "written as 0" differ; after ApplyDefaults never nil.
	PublishWindow *int
}

// PublishWindowSize is the presence publish window in effect: the configured one, or the
// default when the setting was never written.
func (b BrokerPresence) PublishWindowSize() int {
	if b.PublishWindow == nil {
		return DefaultPresencePublishWindow
	}
	return *b.PublishWindow
}

// ReconcileInterval, CanaryInterval, CanaryDeadline and InventoryGatherWindow render
// the configured seconds as durations, applying the same fail-safe defaulting the rest
// of this file uses: a non-positive value falls back to the platform default rather
// than to zero, which would make a ticker panic or a gather window collect nothing.
func (b BrokerPresence) ReconcileInterval() time.Duration {
	return secondsOr(b.ReconcileSeconds, DefaultPresenceReconcileSeconds)
}
func (b BrokerPresence) CanaryInterval() time.Duration {
	return secondsOr(b.CanarySeconds, DefaultPresenceCanarySeconds)
}
func (b BrokerPresence) CanaryDeadline() time.Duration {
	return secondsOr(b.CanaryDeadlineSeconds, DefaultPresenceCanaryDeadlineSeconds)
}
func (b BrokerPresence) InventoryGatherWindow() time.Duration {
	return secondsOr(b.InventoryGatherSeconds, DefaultPresenceInventoryGatherSeconds)
}

// IsEnabled reports whether the tap should run, applying the default for an unset
// value. It is the only thing that reads Enabled, so the nil case is handled once.
func (b BrokerPresence) IsEnabled() bool { return b.Enabled == nil || *b.Enabled }

func secondsOr(v, fallback int) time.Duration {
	if v <= 0 {
		v = fallback
	}
	return time.Duration(v) * time.Second
}

// Capture configures the gateway source's publish into inbound-events.
type Capture struct {
	// MqttStoreEnvelopes is the v1.9 WAL-envelope prototype, off by default. It also
	// requires infrastructure.messaging.envelopes.inbound. Enable after all inbound
	// readers support envelopes and all event-sources pods run this build.
	MqttStoreEnvelopes bool
	// PublishWindow is how many inbound-events publishes the gateway source keeps awaiting
	// their PubAck at once, from 1 to messaging.MaxOrderedWindow. Unset (absent or null)
	// defaults to DefaultCapturePublishWindow; an explicit 0 is refused, not defaulted, and
	// so is anything outside the range: a window that is silently clamped is a throughput
	// limit nobody chose. A fixed setting, read once at startup.
	//
	// It is a pointer so that "not written" and "written as 0" are different things; after
	// ApplyDefaults it is never nil.
	PublishWindow *int
}

// PublishWindowSize is the publish window in effect: the configured one, or the default
// when the setting was never written.
func (c Capture) PublishWindowSize() int {
	if c.PublishWindow == nil {
		return DefaultCapturePublishWindow
	}
	return *c.PublishWindow
}

type EventSourcesConfiguration struct {
	EventSources    []EventSource
	IngestRateLimit IngestRateLimit
	// HttpIngest carries the settings of the DEVICE-FACING HTTP listeners alone; the
	// GraphQL/management server keeps the shared platform defaults.
	HttpIngest     HttpIngest
	Contention     Contention
	BrokerPresence BrokerPresence
	Capture        Capture
	// ExternalMqtt carries the settings of the sources that read a broker the operator runs.
	ExternalMqtt ExternalMqtt
	// LpwanDownlink says the outbound-connectors LoRaWAN downlink is enabled, so the inbound
	// integration route carries a network server's reports about downlinks (a ChirpStack ack or
	// txack) to the adapter that settles confirmed downlinks. Off, those events are answered 204 and
	// ignored unread, as they always were.
	//
	// 🔴 NOBODY AUTHORS THIS. The chart derives it from
	// functionalAreas.outbound-connectors.config.lpwanDownlink.enabled and refuses a hand-set copy, as
	// it does for command-delivery's flag, so the route cannot take reports nothing reads, or ignore
	// reports something waits for.
	LpwanDownlink bool
}

// Creates the default event sources configuration
func NewEventSourcesConfiguration() *EventSourcesConfiguration {
	cfg := &EventSourcesConfiguration{}
	cfg.ApplyDefaults()
	return cfg
}

// ApplyDefaults fills unset fields with their defaults so configuration loaded
// from a document that omits them is still well-formed (ADR-022 decision 1). It
// runs on both the constructor and the load path so there is one source of
// defaults. An empty event-source list is load-bearing: without a source the
// service ingests nothing, so it is populated with the default MQTT source.
func (c *EventSourcesConfiguration) ApplyDefaults() {
	if len(c.EventSources) == 0 {
		c.EventSources = []EventSource{
			{
				Id:   "mqtt1",
				Type: "mqtt",
				Configuration: map[string]string{
					"host": "dc-nats",
					"port": "1883",
					// Device-plane topic (ADR-006): "{instanceId}/{tenant}/...". The
					// first level is the instance id and the second carries the tenant
					// the producer scopes on.
					//
					// This applies ONLY to an external-broker source. A source whose
					// host is the platform's own broker is not an MQTT client at all
					// any more (ADR-030 amendment) — it consumes the device-events
					// capture stream, whose subject filter is structural — so this
					// value is not read for it, at bind time or ever.
					//
					// Note "+/#" is deliberately permissive and is only defensible
					// against a broker we do not own, where the topic shape is the
					// operator's to choose. It will also match anything else on that
					// broker, so an external source pointed at a busy broker should be
					// narrowed.
					"topic": "+/#",
				},
				Decoder: EventDecoder{
					Type:          "json",
					Configuration: map[string]string{},
				},
			},
			{
				// HTTP ingest is on by default alongside MQTT (TB §2.9, the most
				// common integration after MQTT). Devices POST events to
				// "/{instanceId}/{tenant}/events"; the instance and tenant are taken
				// from the path, mirroring the MQTT topic convention (ADR-006/ADR-048).
				Id:   "http1",
				Type: SourceTypeHttp,
				Configuration: map[string]string{
					"port": strconv.Itoa(DefaultHttpIngestPort),
				},
				Decoder: EventDecoder{
					Type:          "json",
					Configuration: map[string]string{},
				},
			},
		}
	}
	// A zero/unset rate or burst takes the platform default, never unlimited.
	// A negative is an operator mistake that Validate refuses rather than silently
	// replacing it with the platform ceiling the operator was trying to change.
	if c.IngestRateLimit.ReadingsPerSecond == 0 {
		c.IngestRateLimit.ReadingsPerSecond = DefaultIngestReadingsPerSecond
	}
	if c.IngestRateLimit.Burst == 0 {
		c.IngestRateLimit.Burst = DefaultIngestBurst
	}
	// nil, not 0, means unset: an explicit 0 must reach Validate and be refused.
	if c.Capture.PublishWindow == nil {
		w := DefaultCapturePublishWindow
		c.Capture.PublishWindow = &w
	}
	if c.ExternalMqtt.PublishWindow == nil {
		w := DefaultExternalMqttPublishWindow
		c.ExternalMqtt.PublishWindow = &w
	}
	if c.BrokerPresence.PublishWindow == nil {
		w := DefaultPresencePublishWindow
		c.BrokerPresence.PublishWindow = &w
	}
}

// RetiredConfigKeys names the keys this service accepted in an earlier release and has
// since removed, so a document still carrying one is reported rather than refused.
//
// maxReadingsPerMessage set the JSON transports' per-message reading ceiling, defaulting to
// 1000 with no upper bound. The limit is now the platform's eventlimit.MaxReadingsPerEvent on
// every transport, and a constant, so the key has nothing left to configure.
//
// inboundEventBatching (a `KafkaEventBatching`, on a platform that has never had Kafka in
// it) named a producer batch size and a flush timeout for a producer that does not exist:
// nothing in this service ever read either value. It stayed harmless right up to its
// Validate clause, which REFUSED THE LOAD on a non-positive value — so an operator who
// wrote `maxBatchSize: 0` took down every event source and the presence tap on the
// instance over a number nothing would have consulted.
//
// It is listed here rather than simply deleted because the load is a strict decode: a
// document still carrying the key would otherwise be called unknown and fail closed, which
// is the same outage in a different sentence.
func (c *EventSourcesConfiguration) RetiredConfigKeys() map[string]string {
	return map[string]string{
		"inboundEventBatching": "Inbound events are not batched by this service and never were — " +
			"the key configured a Kafka producer this platform does not have, and no code read it. " +
			"Remove it; there is no replacement setting.",
		"maxReadingsPerMessage": "The readings one event may carry are now a fixed platform limit of 256, the same " +
			"on every transport, and no longer configurable — a value above 256 is no longer honoured, and neither " +
			"is a value below it. Remove the key. A device that sends more than 256 readings in one message is " +
			"refused and counted on total_msg_too_many_readings; it must split them across messages.",
	}
}

// Validate enforces semantic constraints after decoding and defaulting, failing
// the load closed on an invalid configuration (ADR-022 decision 1): a shed floor must
// name a level, a source id must be usable AS the value it becomes, and the listeners
// this process binds must not ask for the same port.
//
// It used to say the source list was "left to the source loaders", and the loaders
// check only that a Type is known and that no source points at the platform broker
// — an Id was accepted whatever it said. That is what validateSourceIds closes.
func (c *EventSourcesConfiguration) Validate() error {
	if r := c.IngestRateLimit.ReadingsPerSecond; math.IsNaN(r) || math.IsInf(r, 0) || r < 0 {
		return fmt.Errorf("ingestRateLimit.readingsPerSecond must be a positive number (got %v)", r)
	}
	if c.IngestRateLimit.Burst < 0 {
		return fmt.Errorf("ingestRateLimit.burst must be positive (got %d)", c.IngestRateLimit.Burst)
	}
	if f := c.IngestRateLimit.DeviceShareFraction(); math.IsNaN(f) || f <= 0 || f > 1 {
		return fmt.Errorf("ingestRateLimit.deviceShare must be greater than 0 and at most 1 (got %v)", f)
	}
	// The shed floor names a level on the ADR-063 ladder (0..3); a value outside it
	// names no level. Fail the load closed rather than clamp — a floor of 7 is a
	// misconfiguration the operator must see, not one to silently reinterpret.
	if c.Contention.ManualFloor < 0 || c.Contention.ManualFloor > governance.MaxShedLevel {
		return fmt.Errorf("contention.manualFloor must be between 0 and %d (got %d)", governance.MaxShedLevel, c.Contention.ManualFloor)
	}
	if w := c.Capture.PublishWindowSize(); w < 1 || w > messaging.MaxOrderedWindow {
		return fmt.Errorf("capture.publishWindow must be between 1 and %d (got %d)", messaging.MaxOrderedWindow, w)
	}
	if w := c.ExternalMqtt.PublishWindowSize(); w < 1 || w > messaging.MaxOrderedWindow {
		return fmt.Errorf("externalMqtt.publishWindow must be between 1 and %d (got %d)", messaging.MaxOrderedWindow, w)
	}
	if w := c.BrokerPresence.PublishWindowSize(); w < 1 || w > messaging.MaxOrderedWindow {
		return fmt.Errorf("brokerPresence.publishWindow must be between 1 and %d (got %d)", messaging.MaxOrderedWindow, w)
	}
	if err := c.validateSourceIds(); err != nil {
		return err
	}
	return c.validateListenerPorts()
}

// validateSourceIds refuses the ids that cannot serve as the value they become, and warns
// about the ones that merely should not have been chosen.
//
// 🔴 AN EventSource.Id IS NOT A LABEL, IT IS A STORED KEY. It is stamped onto every event
// this source ingests as the projected `source`, lands in device_states.source, and is read
// back by the asserted-presence reconciler through EXACT SQL EQUALITY. It is also a
// Prometheus label value on four counters. So an id is not free-form text that happens to be
// displayed; it is matched, grouped and reconciled on.
//
// ⚠️ AND THAT CUTS BOTH WAYS. Rejecting an id an operator is ALREADY RUNNING has the same
// effect as renaming it: this service refuses to start — taking down ALL ingest for the
// instance, since every source and the broker-presence tap live in this one process — and if
// they rename the id to get going again, every asserted device_states row filed under the old
// one is stranded, because the source-scoped reconciler will never match it and pre-GA there
// is no backfill.
//
// 🔴 SO BE HONEST ABOUT WHAT THE RESERVATION COSTS, because "it only rejects what was already
// broken" is NOT true and an earlier version of this comment said it was. Of the ids this
// turns away:
//
//   - exactly "lwm2m" IS already broken — it collides whole-value with the LwM2M
//     reconciler's own read, so the two sweep each other's rows today.
//   - "sparkplug" or "sparkplug:x" is broken only for an operator who SENDS COMMANDS; the
//     deny list makes those Undeliverable. A telemetry-only fleet on such an id works fine.
//   - "lwm2m:site-a" is broken by NOTHING today. The one transport-classified consumer denies
//     only Sparkplug, and the LwM2M reconciler matches the whole value, so this id is never
//     swept by it and never denied a command.
//
// 🔴 THAT ACCOUNTING IS WHAT SPLIT THE RULE IN TWO, and it is why only the first bullet
// refuses the load. The other two are groundwork for the allow list the stranded-SENT
// reconciler needs, where a collision stops being self-inflicted and starts making a foreign
// device look like a member. Groundwork is a defensible reason to reject a NEW configuration
// and a bad one for rejecting a RUNNING one: it spends the outage described above on a defect
// that does not exist yet. So those two now warn and start, and the reservation still reaches
// the operator — just at the cost of a log line rather than their ingest.
//
// This function is therefore the one place in the file that both fails closed and does not,
// deliberately. The test names say which is which.
func (c *EventSourcesConfiguration) validateSourceIds() error {
	seen := make(map[string]int, len(c.EventSources))
	for i, src := range c.EventSources {
		// An empty id projects an empty source, and device-state's projection deliberately
		// never lets an empty overwrite a non-empty. A device's FIRST event still creates its
		// row with an empty source — it is the merge path that refuses — so the result is not
		// "no source" but a source that can never be corrected by this gateway and can be
		// overwritten by any other, which is worse than either.
		if src.Id == "" {
			return fmt.Errorf("eventSources[%d].id must not be empty: it is stamped on every event as the projected source, and an empty source never updates the projection", i)
		}
		// 🔴 THE RESERVATION, AND IT IS DELIBERATELY ON THE CLASSIFICATION RATHER THAN ON THE
		// SPELLING. Every consumer that asks "what transport is this device on?" reduces the
		// source with transport.Of — cutting at the first ":" — so an id of "sparkplug" and
		// an id of "sparkplug:plant-a" are equally a Sparkplug device to all of them, while
		// "sparkplug-test" and "acme:line3" are equally not. Testing the reduction is
		// therefore both stricter and more permissive than a spelling rule, in exactly the
		// places that matter: it catches the qualified impostor a "no colons" rule would
		// miss, and it permits the operator's own namespaced id that such a rule would
		// reject for nothing.
		if name := transport.Of(src.Id); transport.IsMinted(name) {
			// 🔴 REFUSE WHAT IS BROKEN NOW; WARN ABOUT WHAT IS RESERVED FOR LATER. The two were
			// one rule and it made every id in the second class an upgrade that stops the
			// service — which for this process means ALL ingest for the instance, since every
			// source and the broker-presence tap live in it.
			//
			// The line between them is not a matter of degree. An id EQUAL to a name the
			// platform stamps bare shares a whole source value with rows the platform is
			// already writing, and the asserted-presence reconcilers match a source by plain
			// SQL equality — so the two sweep and re-file each other's rows, today, on every
			// pass. That is corruption in progress, and the fail-closed posture is right: an
			// operator in this state is already losing the presence data they think they have.
			//
			// Everything else in this class is groundwork. "lwm2m:site-a" is swept by nothing
			// and denied by nothing today; "sparkplug:plant-a" costs an operator only if they
			// send commands, and a telemetry-only fleet on it works. Taking those instances
			// down to enforce a rule that protects a list which has not landed spends an
			// outage on a defect that does not exist yet.
			//
			// ⚠️ THE REMEDY IS NAMED IN BOTH MESSAGES BECAUSE THE OBVIOUS ONE HAS A TRAP, and
			// the operator reads the string rather than this comment. Renaming the id starts
			// the service and silently orphans every presence row already filed under the old
			// name — so someone with live devices needs to know that before they type the new
			// id, not after.
			if transport.IsStampedBare(transport.Name(src.Id)) {
				return fmt.Errorf(
					"eventSources[%d].id %q collides with the platform's own: %q is the source value the %q transport files its device presence under, and the presence reconcilers match a source by exact equality — so this source and that transport re-file each other's rows on every pass. Choose another id — but note that if this source has been running, renaming it strands the device presence already recorded under the old id, which nothing backfills",
					i, src.Id, src.Id, name)
			}
			log.Warn().Int("index", i).Str("id", src.Id).Str("transport", string(name)).
				Msg("Event source id is RESERVED: it reads as a transport the platform mints, so every consumer that classifies a source will call this source's devices that transport. " +
					"Nothing refuses them today and the service is starting, but commands to them can be judged undeliverable, and a future allow list would treat a foreign transport's device as one of yours. " +
					"Rename it when you can — and note that renaming strands the device presence already recorded under the old id, which nothing backfills.")
		}
		// Two sources sharing an id are indistinguishable AFTER the fact: they project one
		// source value, merge into one Prometheus series, and reconcile as one emitter — so
		// each would re-file the other's asserted rows.
		if first, dup := seen[src.Id]; dup {
			return fmt.Errorf("eventSources[%d].id %q duplicates eventSources[%d]: two sources sharing an id are one source to everything downstream", i, src.Id, first)
		}
		seen[src.Id] = i
	}
	return nil
}

// RemovedConfigKeys refuses the load while a removed setting is still present (core.ConfigRemover).
//
// capture.bodyCredential chose between refusing a body credential on the platform MQTT broker
// and accepting it with the credential stripped. The strip is gone; refusal is the only
// behaviour. It is refused rather than retired, whatever its value: an operator still on
// "strip" has a fleet that is about to go quiet, and has to be told before it happens.
func (c *EventSourcesConfiguration) RemovedConfigKeys() map[string]string {
	return map[string]string{
		"capture.bodyCredential": "Delete functionalAreas.event-sources.config.capture.bodyCredential. " +
			"A body credential on the platform MQTT broker is always refused (counted on total_msg_credential_in_mqtt_body); " +
			"update the devices still sending one and rotate their credentials.",
	}
}

// RenamedConfigKeys refuses the old spelling of a renamed key with the new one named
// (core.ConfigRenamer): the ingest ceiling meters READINGS, and the key now says so. It is refused rather than
// retired because the setting still exists — stripping it would start the service on
// the platform default instead of the ceiling the operator chose.
func (c *EventSourcesConfiguration) RenamedConfigKeys() map[string]string {
	return map[string]string{"ingestRateLimit.messagesPerSecond": "ingestRateLimit.readingsPerSecond"}
}
