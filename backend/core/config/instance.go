// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtime"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/rs/zerolog"
)

// NATS configuration parameters
type NatsConfiguration struct {
	// ShardGroups is disabled when absent; enabling routing requires an explicit
	// NatsManager.EnableStreamSharding call with a placement router.
	ShardGroups *NatsShardGroupsConfiguration `json:"shardGroups,omitempty"`
	Hostname    string
	Port        uint32
	// StreamReplicas is the JetStream replica count for created streams AND for
	// every KV bucket (core/messaging kv.go reads this same value — there is no
	// separate KV lever). 1 for single-node dev; 3 for the ADR-020 HA topology.
	//
	// This value is HALF of a pair and cannot be raised on its own. The broker must
	// already be clustered, which is the deployment's other lever (tofu var.ha /
	// nats_cluster_replicas sizing the NATS server StatefulSet). Raising this one
	// against an unclustered broker is not a degraded configuration, it is a hard
	// server error on every stream and bucket creation — see effectiveStreamReplicas
	// in core/messaging, which clamps to what the broker can actually do so a
	// mismatched pair degrades loudly instead of crashlooping the platform.
	// This half is rendered by helm and the other by tofu, so nothing in either tool
	// can see both. `dcctl bootstrap --ha` sets them from ONE value (haTopology) and
	// preflights the broker's actual server count against this one before installing,
	// which is the supported way to raise it. Setting this key BY HAND is still a
	// two-step change across two tools, and getting only one step done is the
	// expected mistake — which is what the clamp above and the desired-vs-actual
	// gauges exist to make loud rather than silent.
	StreamReplicas uint32
	// StreamMaxBytes / StreamMaxMsgs bound the on-disk size and message count of
	// each per-suffix JetStream stream (ADR-023): a PER-STREAM platform ceiling so a
	// producer flood — or a wedged consumer that stops draining — cannot grow one
	// stream without limit. Paired with DiscardOld retention, hitting a ceiling
	// evicts the OLDEST messages (the same backpressure as the 7-day age window, by
	// size instead of time), so size these for the retention a busy cluster needs.
	// Note this is a per-stream bound, not an aggregate-disk guarantee: the true
	// disk ceiling is the SUM of every stream's ceiling (see StreamMaxBytesFor),
	// which must fit the broker's JetStream store. The belt to that suspenders is
	// the account-level max_file_store, which the deployment sets from the PV size
	// (jetstream_max_file_store in deploy/opentofu/modules/nats/main.tf); this sum
	// is what has to fit under it. StreamMaxMsgSize rejects an oversized single message at
	// publish. All three are fail-safe (ADR-023 never-unlimited): a zero, negative,
	// or unset value is coerced to the platform default in ApplyDefaults rather
	// than left at 0, which JetStream would treat as UNLIMITED. Raise them for a
	// high-throughput deployment; there is deliberately no unlimited setting.
	//
	// StreamMaxBytes applies to the HOT streams — those whose volume scales with
	// device count × message rate (inbound-events, resolved-events, …). The
	// control-plane streams, whose volume is driven by human/CRUD activity and is
	// orders of magnitude lower, take StreamMaxBytesCold instead; see
	// streams.All in core/streams for the classification, and StreamMaxBytesFor
	// for the lookup. Splitting them is what keeps the aggregate reservation small: the
	// ceiling is reserved UP FRONT at stream creation, so a uniform bound sizes
	// every control-plane stream for a load it will never see.
	StreamMaxBytes     int64
	StreamMaxBytesCold int64
	// StreamDesignRate and StreamRunwayMinutes size the streams that carry one message per
	// ingested event (those that declare streams.Stream.RunwayBytesPerMessage: inbound-events,
	// resolved-events and the device-events capture stream) BY TIME instead of by a flat byte
	// count.
	//
	// THE CEILING IS THE OUTAGE RUNWAY. While the event store, a consumer or a whole service is
	// down, these streams are where events wait, and the history they keep is how far back rule
	// preview and detection replay can reach. How long that lasts is ceiling / (rate x bytes per
	// event): a flat 1 GiB held resolved-events for 2.8 minutes at 20,000 events a second.
	//
	// So each such stream gets AT LEAST StreamDesignRate x StreamRunwayMinutes x its per-event
	// cost; StreamMaxBytes remains the floor (the larger of the two applies), and the message
	// count ceiling StreamMaxMsgs is raised to rate x runway the same way, so neither limit cuts
	// the runway short. StreamDesignRate is the events a second the INSTANCE is expected to
	// ingest at its peak, in total, across tenants. It is not enforced as a rate limit: it is
	// the rate the disk is sized for.
	//
	// Fail-closed: a value outside the bounds is refused by Validate. The bytes are reserved UP
	// FRONT like every other ceiling, so a runway the JetStream volume cannot hold is refused by
	// `dcctl bootstrap` before anything is written, naming the runway as the cause (the
	// reservation precheck). Read through StreamMaxBytesFor, StreamMaxMsgsFor and
	// StreamRunwayFor.
	//
	// A rate of 0 or an absent key means the streams are NOT sized by time and keep their
	// byte ceilings alone, exactly as before this key existed. ApplyDefaults deliberately does
	// not fill it: an instance whose document predates the key, or one sized small by hand
	// (--compact), or run from the chart without dcctl, must not have its reservation raised by
	// an upgrade it did not ask for. The chart's own default is 0 for the same reason; dcctl states
	// DefaultStreamDesignRate for the standard profile and its own rate for --compact, because it
	// checks the reservation against the volume, so an instance dcctl manages is sized by time.
	StreamDesignRate    int64
	StreamRunwayMinutes int
	// MqttStoreMaxBytes bounds each of the MQTT gateway's OWN JetStream streams
	// ($MQTT_msgs, $MQTT_out). nats-server creates them with no size limit at all
	// and offers no option to bound them, yet they sit in the same account and
	// count against the same max_file_store as the platform's streams — so an
	// unbounded $MQTT_msgs can consume the headroom this budget leaves and produce
	// the very crashloop the ceilings prevent. Applied by
	// messaging.ReconcileMqttStores at startup. Fail-safe like the rest: a
	// non-positive value is coerced to the default rather than left meaning
	// UNLIMITED.
	MqttStoreMaxBytes int64
	// MqttQoS2StoreMaxBytes bounds the gateway's QoS 2 stores ($MQTT_out,
	// $MQTT_qos2in). Smaller than MqttStoreMaxBytes on purpose: QoS 2 is not the
	// recommended publish mode, so its buffers should not reserve disk the
	// recommended configuration never uses. $MQTT_qos2in is the one gateway stream
	// a device can fill deliberately — a QoS 2 publish is held until its PUBREL
	// arrives — and it discards NEW on full, so this ceiling turns that from a
	// disk-exhaustion vector into a refused publish.
	MqttQoS2StoreMaxBytes int64
	// MqttFailClosed makes a QoS 1 PUBACK from the broker's MQTT gateway mean that the
	// platform holds the message. It is OFF unless set, and while it is off nothing about
	// the gateway's streams differs from an install that has never heard of it.
	//
	// The gateway already answers a QoS 1 PUBLISH only once its own message store,
	// $MQTT_msgs, has stored the message, and closes the connection without a PUBACK when
	// that store refuses it. When this is on, event-sources declares that store itself
	// (discard NEW, bounded by the hot stream ceiling, replicas explicit) and keeps a
	// platform durable consumer on it for each kind of device publish: events, command
	// responses and device reports. A full store then refuses rather than evicts, and the
	// device keeps the message.
	//
	// It covers QoS 1 only. A QoS 0 publish is never stored, and reaches the platform through
	// the device-events capture stream as it always has (best effort); QoS 2 is refused by
	// default. The capture stream therefore stays: the QoS 1 copies that also land in it are
	// skipped by its reader once the store's durables are known to hold them. Above 80% of
	// the store's bound, device-management's auth callout refuses new device connections
	// until it is below 60%, and a refusal-close is not reported as the device going offline
	// unless it stays away for the debounce. The guarantee is stated for a replicated broker
	// (three replicas): on one replica, a node crash can lose what the file store had not yet
	// synced. The edge agent's own embedded broker is not covered.
	//
	// It is refused at startup on a broker that also serves another instance: the store is
	// per broker account, so one instance's backlog would refuse the other's devices, and
	// each instance would rewrite the other's bound. Turning it off again releases the store
	// once no pod with it on holds it, and once the platform durables are drained removes
	// them and hands the store back to the gateway's default discard policy and bound.
	MqttFailClosed bool
	// MqttDeviceUplinks lets a device publish its OWN payload (a binary or vendor-JSON message, not the
	// DeviceChain JSON envelope) to its raw-payload topic, {instance}/{tenant}/devices/{device}/uplink,
	// for the decoder on its device type's profile to read. It is OFF unless set: it is read by
	// device-management when it mints a device's broker grant, so with it off no device may publish
	// there and nothing about the broker differs from an install that has never heard of it.
	//
	// 🔴 TURN IT ON ONLY AFTER EVERY event-sources AND device-management REPLICA RUNS A RELEASE THAT
	// KNOWS THE TOPIC, in an upgrade of its own. It also decides the device-events capture stream's
	// subject list: with it off the stream is exactly what earlier releases declared (so a pod of an
	// earlier release that restarts mid-roll is unaffected), and with it on the stream also stores the
	// topic. An earlier event-sources pod already running would then discard such a message as foreign,
	// and one that restarts stops with a stream-drift error; an earlier device-management pod refuses
	// the uplink the new one produces. A device is granted the topic when it next connects (and loses it
	// the same way when this is turned off), so the setting reaches a fleet as its devices reconnect.
	MqttDeviceUplinks bool
	// KvCacheMaxBytes / KvStateMaxBytes bound each JetStream KV bucket
	// (messaging.KeyValueStore). KV buckets are backed by KV_-prefixed streams in
	// the same account and draw on the same max_file_store, but until now nothing
	// bounded or counted them — they shared whatever headroom was left over.
	//
	// The split keys on what a FULL bucket costs, not on how much it holds. nats.go
	// creates every KV bucket with DiscardNew, so a full one refuses writes rather
	// than evicting: a cache bucket degrades to a miss and the read falls through
	// to the database, while a state bucket fails the login, token exchange, or
	// lock acquisition that needed it. So the state tier takes the LARGER ceiling
	// even though the cache tier holds far more entries — see kv.All for the
	// per-bucket classification and kv.TierFor for the lookup.
	//
	// Fail-safe like the rest (ADR-023 never-unlimited): a non-positive value is
	// coerced to the platform default rather than left at 0, which JetStream would
	// read as UNLIMITED.
	KvCacheMaxBytes  int64
	KvStateMaxBytes  int64
	StreamMaxMsgs    int64
	StreamMaxMsgSize int32
	// Tls, when enabled, makes clients dial the broker over TLS and verify the
	// server certificate against Ca (ADR-025). The broker terminates TLS on both
	// the 4222 client listener and the 1883 MQTT gateway with a cert this CA
	// signs, so this single flag governs every client connection. Server-auth
	// only in v1 — no client certificate is presented (device authentication is
	// the separate auth-callout half of ADR-025).
	Tls NatsTlsConfiguration
	// Auth carries the broker-authentication material once auth callout is enabled
	// (ADR-025): the shared service credential every internal service presents, and
	// (device-management only) the callout issuer seed.
	Auth NatsAuthConfiguration
	// Fetch shapes how every plain durable reader pulls from the broker. It is a FIXED-plane
	// setting: it is read once when a reader is built and touches no durable consumer
	// config, so changing it is a restart, never a consumer recreate.
	Fetch NatsFetchConfiguration
	// Affinity keeps each consumer's leader on the server its reader is connected to, and
	// has each pipelined writer publish over a connection to its stream's leader, so that
	// neither a delivery nor a publish crosses a route between servers. It is a FIXED-plane
	// setting, read when a service starts. See NatsAffinityConfiguration.
	Affinity NatsAffinityConfiguration
}

// NatsAffinityConfiguration switches the two halves of leader affinity. The gauges that
// say whether each consumer's leader and each writer's connection are local
// (jetstream_consumer_leader_local, jetstream_publish_leader_local) are exported whatever
// these say: the watcher is never switched off with the thing it watches.
//
// Pointers, so an absent key can be told from an explicit false. ApplyDefaults fills only an
// ABSENT key: PublishToLeader defaults ON, ConsumerLeaders stays OFF; an explicit value of
// either is honoured.
//
// 🔑 EACH DEFAULT IS A CLUSTER MEASUREMENT (GKE round 11, each half on in its own arm).
// Neither half changes what is stored, in what order, or what is acknowledged.
//   - PublishToLeader earned ON. Broker messages per event fell 11.2 -> 9.2-9.9, the
//     single-device-management ceiling rose 6% (12,729 -> 13,512 resolves/s at 14,000
//     offered, drain 18.7 s -> 7.8 s), and the resolved-publish PubAck p50 roughly halved
//     (17.3 -> 9.6 ms at 12,400). Through a forced stream-leader election its p99 peaked
//     lower than with it off (87 vs 130 ms), and it followed the leader through a rolling
//     restart and a scale-up, with event identity intact in every run.
//   - ConsumerLeaders stays OFF. It behaved exactly as specified (hysteresis held, one move
//     per durable, none oscillating), but it STEPS DOWN broker leaders on its own initiative,
//     each step-down pauses that consumer's deliveries, and on this shape it bought no
//     throughput: moving event-processing's consumer onto the resolved stream's leader
//     loaded the busiest broker (-5.5% at 12,400 offered, one rung). A default that moves
//     broker leadership needs a gain to pay for that, and none was measured.
//
// On an unclustered broker both halves find nothing to do.
type NatsAffinityConfiguration struct {
	// ConsumerLeaders moves a reader's consumer leader to the server the reader is
	// connected to when it has been elsewhere for several samples in a row and the
	// broker is healthy. One replica acts, and only when most of the durable's readers
	// share a server.
	ConsumerLeaders *bool
	// PublishToLeader has each pipelined writer publish over a second connection, dialled
	// to the server leading its stream, and follow the leader when it changes. Any failure
	// leaves the writer on the service's ordinary connection.
	PublishToLeader *bool
}

// ConsumerLeadersEnabled reports whether the consumer-leader reconciler acts: only on an
// explicit true.
func (c NatsAffinityConfiguration) ConsumerLeadersEnabled() bool {
	return c.ConsumerLeaders != nil && *c.ConsumerLeaders
}

// PublishToLeaderEnabled reports whether pipelined writers follow their stream's leader:
// only on an explicit true. ApplyDefaults sets an absent key to true where configuration is
// loaded, so a configuration nothing defaulted (a manager assembled by hand in a test) reads
// as off.
func (c NatsAffinityConfiguration) PublishToLeaderEnabled() bool {
	return c.PublishToLeader != nil && *c.PublishToLeader
}

// Bounds and defaults for NatsFetchConfiguration.
const (
	// DefaultFetchBatch is how many messages one pull asks for when Batch is unset.
	//
	// 256 measured better than 128, and it is MaxFetchBatch. On GKE (round 10, fetch batch
	// 256 against 128 with the same build and placement) the single-DM resolve rate rose 12%
	// (10.36k to 11.62k events/s at 12.4k offered) and the share of read-loop samples spent
	// waiting on the next fetch fell from about 90% to 70%: the consume end is bound by the
	// round trip of a pull, not by how long the broker takes to fill it, and the larger pull
	// was not proportionally slower to deliver. It stays inside the window a lost pull leaves
	// behind (MaxFetchBatch is the widest range the gap fill reads cheaply).
	//
	// What it costs is acknowledgement-window margin. Every message of a pull starts its
	// 60 s window at delivery, so the last of a full batch waits behind the other 255. A
	// reader that handles messages one at a time on its read goroutine now runs past the
	// window at about 234 ms a message (60 s / 256), where 128 allowed about 469 ms; a
	// worker pool divides that by its width. The event-path consumers are far inside it
	// (device-management resolves on ten workers in milliseconds, the writers commit a batch
	// per transaction); the serial readers are the low-volume ones (roster, rules,
	// entity-deleted, command responses), which see a full batch only behind a backlog and,
	// like every durable consumer, take deliveries at least once: a message that does run
	// past it is redelivered and handled again, not lost. A deployment with a slow serial
	// consumer can set batch back to 128.
	DefaultFetchBatch = 256
	// MaxFetchBatch is the widest pull the platform allows. It is the same number as the
	// widest range the event-processing gap fill reads one request per sequence
	// (messaging's rangeDirectMax; a compile-time assertion there keeps the two equal), so
	// the range a lost pull leaves behind is always one the cheap path reads.
	MaxFetchBatch = 256
	// DefaultFetchAheadHoldBudgetMillis is how long a reader's recent batches may take to
	// drain before it stops fetching ahead, when AheadHoldBudgetMillis is unset.
	DefaultFetchAheadHoldBudgetMillis = 1000
	// fetchAheadBudgetDivisor sizes the hold budget against the acknowledgement window: a
	// batch fetched ahead waits roughly one budget before it is handed out, and that wait
	// is spent from the same window the handler needs.
	fetchAheadBudgetDivisor = 10
)

// NatsFetchConfiguration is the pull shape of the plain durable readers. Readers that
// fetch only as many messages as they have free workers (the capacity readers) ignore it.
type NatsFetchConfiguration struct {
	// Batch is how many messages one pull asks for: 1 to MaxFetchBatch, 0 meaning
	// DefaultFetchBatch. A larger batch amortizes the round trip over more messages, and
	// is also the most a single dropped connection can lose from one pull (one batch),
	// which the live gap fill then reads back from the stream.
	Batch int
	// Ahead, when true, has a reader ask for its next batch while the caller is still
	// working through the one in hand, so the round trip overlaps the work instead of
	// following it. Messages are still handed out in the order they arrive.
	//
	// ABSENT MEANS ON (ApplyDefaults); `ahead: false` turns it off. It is a pointer so an
	// absent key can be told from an explicit false.
	//
	// 🔑 IT IS ON FOR DETECTION'S SAKE, NOT FOR THROUGHPUT. On a six-node GKE cluster it left
	// the ceiling and the per-event CPU of every service where they were, and did nothing
	// measurable for device-management, event-management or device-state. What it changed was
	// event-processing's backlog behind the resolved-events stream: the peak fell from
	// thousands (2,700 to 61,000) to hundreds (58 to 391) at 7,600 to 10,000 events a second
	// offered, at no cost in CPU, broker load or correctness. A smaller backlog is a detection
	// engine that evaluates events nearer the time they happened. Do not read it as a way to
	// resolve more events a second.
	Ahead *bool
	// AheadHoldBudgetMillis is the longest a reader's batches may take to hand out and
	// still be fetched ahead; past it the reader falls back to one pull at a time, so a
	// slow consumer never holds a prefetched batch against the acknowledgement window.
	// 0 means DefaultFetchAheadHoldBudgetMillis (capped at a tenth of the window); an
	// explicit value may be at most a tenth of the window.
	AheadHoldBudgetMillis int
}

// AheadEnabled reports whether a reader fetches ahead. A configuration that never went
// through ApplyDefaults (a manager assembled by hand in a test) has the key absent, and
// reads as off: the default is applied where configuration is loaded, once.
func (c NatsFetchConfiguration) AheadEnabled() bool {
	return c.Ahead != nil && *c.Ahead
}

// AheadFlag returns a pointer to on, for a Go caller that sets Ahead explicitly.
func AheadFlag(on bool) *bool { return &on }

// BoolFlag returns a pointer to on, for a Go caller that sets a pointer switch (such as
// NatsAffinityConfiguration's) explicitly.
func BoolFlag(on bool) *bool { return &on }

// validate checks the parts of the fetch settings that do not depend on the
// acknowledgement window.
func (c NatsFetchConfiguration) validate() error {
	if c.Batch < 0 || c.Batch > MaxFetchBatch {
		return fmt.Errorf("infrastructure.nats.fetch.batch is %d; it must be between 1 and %d "+
			"(0 or absent means %d)", c.Batch, MaxFetchBatch, DefaultFetchBatch)
	}
	if c.AheadHoldBudgetMillis < 0 {
		return fmt.Errorf("infrastructure.nats.fetch.aheadHoldBudgetMillis is %d; it cannot be negative "+
			"(0 or absent means %d)", c.AheadHoldBudgetMillis, DefaultFetchAheadHoldBudgetMillis)
	}
	return nil
}

// ValidateAgainst adds the check that needs the broker's acknowledgement window, which
// lives in the messaging package: an explicit hold budget may be at most a tenth of it.
func (c NatsFetchConfiguration) ValidateAgainst(ackWait time.Duration) error {
	if err := c.validate(); err != nil {
		return err
	}
	if limit := ackWait / fetchAheadBudgetDivisor; c.AheadHoldBudgetMillis > 0 &&
		int64(c.AheadHoldBudgetMillis) > limit.Milliseconds() {
		return fmt.Errorf("infrastructure.nats.fetch.aheadHoldBudgetMillis is %d, which is more than a "+
			"tenth of the %s acknowledgement window (%d ms at most). A batch fetched ahead waits about "+
			"one budget before it is handed out, and that wait comes out of the window the handler "+
			"needs. Lower it to %d or less",
			c.AheadHoldBudgetMillis, ackWait, limit.Milliseconds(), limit.Milliseconds())
	}
	return nil
}

// HoldBudget is the budget in force for a window: the configured value, or the default
// capped at a tenth of the window.
func (c NatsFetchConfiguration) HoldBudget(ackWait time.Duration) time.Duration {
	if c.AheadHoldBudgetMillis > 0 {
		return time.Duration(c.AheadHoldBudgetMillis) * time.Millisecond
	}
	return min(DefaultFetchAheadHoldBudgetMillis*time.Millisecond, ackWait/fetchAheadBudgetDivisor)
}

// BatchSize is the pull size in force.
func (c NatsFetchConfiguration) BatchSize() int {
	if c.Batch <= 0 {
		return DefaultFetchBatch
	}
	return c.Batch
}

// NatsAuthConfiguration is the broker-authentication material threaded into the
// instance config once auth callout is enabled (ADR-025).
type NatsAuthConfiguration struct {
	// User / Password are the shared static service credential every internal
	// service presents to the broker (the `dc_service` login in the callout's
	// auth_users, so service connections bypass the device callout). Empty means
	// the broker requires no client auth (pre-cutover), and clients connect
	// anonymously.
	User     string
	Password string
	// SysUser / SysPassword are the SEPARATE login for the NATS system account,
	// consumed by event-sources (the broker-presence tap and session kicks) and by
	// device-management (the callout's issuer pin, which learns the broker's live server ids
	// from it and fails closed for certificate connects without it): the system account is
	// where the broker publishes its connection advisories and answers its monitoring
	// requests, and a connection there observes every account's traffic. It is carried
	// in every service's instance config for the same provisioning-simplicity reason
	// as the callout seed above, and read by those two.
	//
	// Empty means the tap is OFF (and device-management refuses to start its callout with the
	// issuer pin on), and the tap reading is the intended one rather than a degraded one: an instance whose broker predates the system-account login has no
	// such user, so a service that connected anyway would fail authorization on every
	// attempt and log a reconnect storm. Absent credential ⇒ no tap ⇒ MQTT presence
	// stays inferred, which is exactly the behaviour of the release before this one.
	SysUser     string
	SysPassword string
	// CalloutIssuerPublic and CalloutXKeyPublic are the PUBLIC halves of the device auth
	// callout's two keys: the account nkey its user JWTs are signed with, and the curve key the
	// broker encrypts each authorization request to. Neither is secret, so both ride in the
	// instance config every service reads; they answer "does this broker run the callout" and
	// "is it encrypted" for the services that must know (event-sources keys its session-kick
	// requirement on the first).
	//
	// 🔴 THE SEEDS ARE NOT HERE. They live in a Secret of their own, mounted into
	// device-management alone (DC_CALLOUT_ISSUER_SEED, DC_CALLOUT_XKEY_SEED), so no other pod
	// can sign a device grant or open a device's CONNECT credentials. device-management checks
	// each seed against the public key recorded here and refuses to start on a missing or
	// mismatched one.
	CalloutIssuerPublic string
	CalloutXKeyPublic   string
	// CalloutIssuerSeed is the account nkey seed, as releases before the seeds got their own
	// Secret wrote it into this document.
	//
	// Deprecated: read ONLY by dcctl, to carry the seed into the callout Secret when it upgrades
	// such an instance. Nothing writes it now and no service reads it as a seed: a document that
	// still carries one makes device-management refuse to start unless the Secret supplies the
	// seeds too, so a half-migrated instance is loud rather than quietly served from the wrong
	// place.
	//
	// dcctl also uses this field, and CalloutXKeySeed, as the VIEW it builds of a running
	// instance: DeployedInstanceConfig overlays what the callout Secret holds, so every caller
	// that asks "what is this instance running on" gets the seeds from where they now live.
	// That view is never marshalled back into a document.
	CalloutIssuerSeed string
	// CalloutXKeySeed is the curve seed that opens the broker's encrypted callout requests. It
	// exists only in dcctl's view of a running instance (see CalloutIssuerSeed) and is never
	// written to the document.
	CalloutXKeySeed string
	// IdentityAccount says the broker has the IDENTITY account (natsauth.IdentityAccount) and
	// user-management must open its sign-in buckets there. The flag is not secret and rides in the
	// document every service reads; the login's PASSWORD does not. It lives in a Secret of its own
	// that only user-management mounts (DC_NATS_IDENTITY_PASSWORD).
	//
	// 🔴 FAIL CLOSED. When this is true user-management refuses to start without the password, and
	// without a reachable account, rather than quietly keeping the buckets in the shared account
	// where any service login can read them. When it is false (a broker with no authentication, or
	// one built before the account existed) the buckets stay where they were.
	IdentityAccount bool
	// IdentityPassword is dcctl's view of a running instance only (DeployedInstanceConfig overlays
	// it from the identity Secret). Nothing writes it into the document and no service reads it.
	IdentityPassword string
	// AreaLogins says the broker has a login of its own for every area that uses it (NatsLoginAreas),
	// and that each such area must present ITS OWN instead of the shared User/Password above. The
	// flag is not secret and rides in the document every service reads; the logins do not. Each is in
	// a Secret of its own that only that area's Deployment mounts (DC_NATS_USER, DC_NATS_PASSWORD).
	//
	// 🔴 FAIL CLOSED. When this is true an area that uses the broker refuses to start without its
	// login, rather than quietly connecting as the shared one. When it is false (a broker with no
	// authentication, or one built before the logins existed) every area uses User/Password as it
	// always did.
	AreaLogins bool
	// AreaPasswords is dcctl's view of a running instance only (DeployedInstanceConfig overlays it
	// from the per-area Secrets), keyed by login principal: an area, or NatsAdminPrincipal. Nothing
	// writes it into the document and no service reads it.
	AreaPasswords map[string]string
}

// CalloutEnabled reports whether the broker runs the device auth callout. It is keyed on the
// public issuer key, with the deprecated seed as the fallback for a document written before the
// split.
func (a NatsAuthConfiguration) CalloutEnabled() bool {
	return a.CalloutIssuerPublic != "" || a.CalloutIssuerSeed != ""
}

// NatsTlsConfiguration controls client-side TLS to the NATS broker (ADR-025).
type NatsTlsConfiguration struct {
	Enabled bool
	// Ca is the PEM-encoded CA certificate(s) that signed the NATS server cert.
	// The broker lives in the shared infra namespace, so rather than mount its
	// cert Secret cross-namespace, the bring-up threads the CA into this instance
	// config (which every service already loads) from the OpenTofu nats_ca output.
	Ca string
}

// TLSConfig builds the client tls.Config for connecting to NATS with the given
// serverName (matched against the certificate SANs), or (nil, nil) when TLS is
// disabled. Callers pass nil straight through to leave the connection plaintext.
func (c NatsConfiguration) TLSConfig(serverName string) (*tls.Config, error) {
	if !c.Tls.Enabled {
		return nil, nil
	}
	if c.Tls.Ca == "" {
		return nil, fmt.Errorf("infrastructure.nats.tls is enabled but tls.ca is empty")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(c.Tls.Ca)) {
		return nil, fmt.Errorf("infrastructure.nats.tls.ca contained no valid PEM certificates")
	}
	return &tls.Config{
		RootCAs:    pool,
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}, nil
}

// Prometheus metrics configuration. Metrics are served on the operations port
// (8083) at /metrics. The port is fixed by core.OpsPort, not instance config.
// Enabled is informational — scrape discovery is gated by the Helm chart's
// metrics.enabled value (the ServiceMonitor), not by the running service.
type MetricsConfiguration struct {
	Enabled bool
}

// User-management connectivity configuration. The user-management service
// issues the platform's RS256 JWT signing key (ADR-008); every other service
// fetches the public key from this host at startup to validate access tokens.
//
// 🔴 TWO PORTS, AND THEY ARE TWO DIFFERENT TRUST BOUNDARIES. Port is the public GraphQL
// port: the one an ingress routes to, and the one that serves /graphql. InternalPort is a
// separate listener that serves ONLY the endpoints no outside caller may ever reach: the
// service-token mint (a shared-secret to token exchange) and the platform JWKS every peer
// validates tokens against. Nothing routes to it; the chart exposes it on the ClusterIP
// Service alone. Everything a service dials to authenticate itself goes to InternalPort,
// and nothing else does. See InternalAddr.
type UserManagementConfiguration struct {
	Hostname     string
	Port         uint32
	InternalPort uint32
}

// DefaultUserManagementInternalPort is the internal listener's port when none is configured.
// Only ABSENCE is defaulted (ApplyDefaults).
const DefaultUserManagementInternalPort = 8082

// InternalAddr is host:port of the internal listener, the one address every in-cluster
// caller of the service-token mint and the JWKS uses. It is the single place that answer
// is computed, so a caller cannot reach those endpoints by building the public address.
func (c UserManagementConfiguration) InternalAddr() string {
	return net.JoinHostPort(c.Hostname, strconv.FormatUint(uint64(c.InternalPort), 10))
}

// DeviceManagementConfiguration locates the device-management GraphQL endpoint for
// synchronous cross-service calls (ADR-044 amendment) — e.g. command-delivery
// verifying a target device exists before enqueue (W1.1b). Only that caller
// consumes it, and only when the service secret is also set, so it is neither
// required by Validate nor filled by ApplyDefaults; command-delivery guards on it
// at startup (warn-and-skip if unset). The Helm chart supplies the in-cluster
// coordinate for a normal deploy.
type DeviceManagementConfiguration struct {
	Hostname string
	Port     uint32
}

// EventProcessingConfiguration locates the event-processing GraphQL endpoint for
// synchronous cross-service calls (ADR-044 amendment) — device-management compiling a
// profile's draft detection rules at publish (ADR-051 slice 4b), the reverse direction
// of the command-delivery→device-management device check. Only that caller consumes it,
// and only when the service secret is also set, so it is neither required by Validate
// nor filled by ApplyDefaults; device-management guards on it at startup (warn-and-skip
// if unset). The Helm chart supplies the in-cluster coordinate for a normal deploy.
type EventProcessingConfiguration struct {
	Hostname string
	Port     uint32
}

// CommandDeliveryConfiguration locates the command-delivery GraphQL endpoint for
// synchronous cross-service calls (ADR-044 amendment) — event-processing's REACT
// dispatcher enqueuing a command when a detection rule's sendCommand action fires
// (ADR-051 slice 5b). Only that caller consumes it, and only when the service secret
// is also set, so it is neither required by Validate nor filled by ApplyDefaults;
// event-processing guards on it at startup (warn-and-skip if unset, so REACT
// send-command is inert rather than a startup failure). The Helm chart supplies the
// in-cluster coordinate for a normal deploy.
type CommandDeliveryConfiguration struct {
	Hostname string
	Port     uint32
}

// DeviceStateConfiguration locates the device-state GraphQL endpoint for synchronous
// cross-service reads (ADR-044 amendment) — the Sparkplug adapter enumerating a
// tenant's asserted-active devices on failover to reconcile presence (ADR-067 SP4b).
// That caller uses it only when the service secret is also set. device-management also reads
// it, under its caller's own bearer, to place reported positions in a building (unset: that
// read is unavailable). So it is neither required by Validate nor filled by ApplyDefaults;
// sparkplug-ingest guards on it at startup (fail-closed if unset, since reconciliation is a correctness guarantee,
// not a degrade). The Helm chart supplies the in-cluster coordinate for a normal deploy.
type DeviceStateConfiguration struct {
	Hostname string
	Port     uint32
}

// AiInferenceConfiguration locates the ai-inference GraphQL endpoint for the
// synchronous cross-service call event-processing makes to draft a detection rule
// from natural language (ADR-056 slice 1): event-processing carries the human's
// NL prompt to the active provider over a service token (least-privilege ai:infer)
// and runs the returned candidate through its own rules.Compile firewall. Only that
// caller consumes it, and only when the service secret is also set, so it is neither
// required by Validate nor filled by ApplyDefaults; event-processing guards on it at
// startup (warn-and-skip if unset, so NL drafting is cleanly UNAVAILABLE rather than a
// startup failure). The Helm chart supplies the in-cluster coordinate for a normal
// deploy. ai-inference is an OPT-IN area, so this is commonly unset.
type AiInferenceConfiguration struct {
	Hostname string
	Port     uint32
}

// The timeout chain on an AI rule draft, defined together because it is only correct
// as a whole. Outermost first:
//
//	RequestEdgeTimeout (60s)       the browser's request: ingress-nginx's default
//	                               proxy-read-timeout, and the GraphQL execution default
//	 └ AiDraftBudget (50s)         the whole draft, every attempt included, in
//	                               event-processing — inside the edge, so the author
//	                               gets the draft's own answer, not a gateway error
//	    └ per attempt: min(remaining budget, AiInferenceCallerTimeout)
//	       └ AiInferenceDefaultCallTimeout (40s)  ai-inference's default deadline on
//	                               one provider call — inside the budget, so its
//	                               "timed out" can reach the author
//
// The deadline on the PROVIDER belongs to ai-inference, which is the side that knows
// what ran out; a caller that gives up first replaces that typed answer with its own
// transport error. So AiInferenceCallerTimeout is derived from the callee's CEILING,
// not its default: no configured value can make the caller's own bound fire first.
// The draft budget can — an operator who raises the inference timeout above the
// budget gets "timed out" from the budget for the slow tail instead of from
// ai-inference, an honest answer either way, but such values are not reachable from
// the console's drafting door.
const (
	// RequestEdgeTimeout is the one edge every synchronous browser request lives
	// inside: the edge controller's response-header timeout (set explicitly in the
	// traefik module, whose value a test holds to this one; ingress-nginx's default
	// proxy-read-timeout) and the GraphQL execution default. A synchronous operation that can run longer must budget below it, or
	// its own answer is replaced at the edge by a gateway error.
	RequestEdgeTimeout = 60 * time.Second
	// AiDraftBudget bounds one whole NL rule draft (every infer/repair attempt), with
	// room under RequestEdgeTimeout to compile and answer.
	AiDraftBudget = RequestEdgeTimeout - 10*time.Second
	// AiInferenceDefaultCallTimeout is ai-inference's default deadline on one provider
	// call. It fits inside AiDraftBudget, so a slow first attempt is reported by
	// ai-inference as timed out rather than cut short by the budget.
	AiInferenceDefaultCallTimeout = 40 * time.Second
	// AiInferenceMaxCallTimeout is the ceiling ai-inference's configured per-call
	// inference timeout is validated against at startup.
	AiInferenceMaxCallTimeout = 120 * time.Second
	// AiInferencePreCallBound bounds the work ai-inference does before its inference
	// deadline starts, cold: a service-token mint, the tenant-limits read and the
	// tenant-facts read, each a cross-service call bounded at 10s.
	AiInferencePreCallBound = 3 * 10 * time.Second
	// AiInferenceCallerTimeout bounds one whole call TO ai-inference: the inference
	// ceiling, the pre-call work, and room to carry the answer back.
	AiInferenceCallerTimeout = AiInferenceMaxCallTimeout + AiInferencePreCallBound + 10*time.Second
)

// The timeout pair on a replay preview (previewRule), defined here so the server's budget and
// the client's patience cannot drift apart: the server answers within PreviewBudget, with a
// typed truncated result when the replay runs out, so a caller that gives up before that
// replaces the answer with its own transport error. A client that reads the answer over the
// service-to-service transport (30s response-header timeout) must give this one call more
// headroom, but still end inside the request edge so a gateway never answers first.
const (
	// PreviewBudget is the most time one preview replay is given.
	PreviewBudget = 45 * time.Second
	// PreviewClientHeaderTimeout is how long a client waits for a preview's response headers:
	// above PreviewBudget, below RequestEdgeTimeout.
	PreviewClientHeaderTimeout = PreviewBudget + 10*time.Second
	// PreviewClientTimeout bounds the whole preview call, body included.
	PreviewClientTimeout = PreviewClientHeaderTimeout + 10*time.Second
)

// ServiceAuthConfiguration carries the shared secret backing the synchronous
// cross-service call primitive (ADR-044 amendment). A caller presents Secret to
// user-management's mint endpoint to obtain a short-lived service token; the mint
// endpoint compares it (constant-time) against its copy of the same value. It is
// threaded into every service's instance config for provisioning simplicity (the
// same trusted-boundary tradeoff NatsAuth already makes — all services share the
// instance config's secrets). Empty disables service-token minting: user-management
// refuses to mint and svcclient refuses to call, both fail-closed.
type ServiceAuthConfiguration struct {
	Secret string
}

// Default secret-store backend and KEK provider (ADR-059). These mirror the
// canonical identifiers in the secrets package (secrets.BackendPostgres /
// secrets.InstanceKEKProvider); they are duplicated here as literals rather than
// imported because rdb→config, so a config→secrets→rdb import would cycle. The
// secrets package's own Config.Validate is the authoritative check of the selected
// identifiers at wiring time.
const (
	DefaultSecretsBackend     = "postgres"
	DefaultSecretsKEKProvider = "instance"
)

// SecretsConfiguration selects the secret-storage backend and, for the Postgres
// backend, the KEK provider, plus (for the default instance KEK provider) the root
// key that wraps every per-secret DEK (ADR-059). RootKey is supplied by a dedicated
// Kubernetes Secret or the legacy config field. Services using it for encryption
// or credential-key derivation decode it through DecodedRootKey.
type SecretsConfiguration struct {
	// Backend selects where a value lives. Default "postgres" (envelope-encrypted
	// in the service DB). External secret-manager backends are additive (ADR-059).
	Backend string
	// KEKProvider selects DEK wrapping for the Postgres backend. Default "instance"
	// (the RootKey below). Cloud-KMS providers are additive.
	KEKProvider string
	// RootKey is the base64-encoded 256-bit instance root key for the instance KEK
	// provider. Empty when the deployment does not use the secret store (or uses an
	// external backend/KMS that owns its own keys).
	RootKey string
}

// LoadRootKeyFile loads the dedicated Secret's base64-encoded key. A missing
// projection leaves the legacy config value available to pre-v1.12 deployments.
func (c *SecretsConfiguration) LoadRootKeyFile(path string) error {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the instance root-key file: %w", err)
	}
	projected := SecretsConfiguration{RootKey: strings.TrimSpace(string(raw))}
	if _, err := projected.DecodedRootKey(); err != nil {
		return fmt.Errorf("invalid instance root-key file %q: %w", path, err)
	}
	c.RootKey = projected.RootKey
	return nil
}

// DecodedRootKey decodes and validates the instance root key. It fails closed on an
// absent, malformed, or wrong-length key so a service that constructs the secret
// store cannot start without a usable KEK (ADR-059: "a service that cannot form its
// KEK must not start"). It is called at store construction, not by Validate, so a
// service that does not use secrets is not forced to configure a key.
func (c SecretsConfiguration) DecodedRootKey() ([]byte, error) {
	if c.RootKey == "" {
		return nil, fmt.Errorf("infrastructure.secrets.rootKey is not configured; a service using the secret store cannot form its instance KEK")
	}
	raw, err := base64.StdEncoding.DecodeString(c.RootKey)
	if err != nil {
		return nil, fmt.Errorf("infrastructure.secrets.rootKey is not valid base64: %w", err)
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("infrastructure.secrets.rootKey decodes to %d bytes, want 32 (256-bit)", len(raw))
	}
	return raw, nil
}

// DefaultBlobBackend is the object-store backend selected when none is configured:
// the local filesystem/PVC (ADR-058). Declared here (not imported from core/blob)
// for the same reason as the secrets defaults above — the blob package's own
// Config.Validate is the authoritative check, run at store construction in the
// service that uses it (fail-closed at startup on an unknown/unbuilt backend).
const DefaultBlobBackend = "filesystem"

// BlobConfiguration selects the object/asset-store backend and carries the
// filesystem root for the default backend (ADR-058). It is instance-infra config,
// like Secrets: only a service that constructs a blob store needs it (today,
// user-management for branding logos). Cloud-backend settings (bucket/region/
// endpoint) are additive fields introduced with those backends; no cloud
// credential is ever a plaintext value here (ADR-058 §5 — those resolve from the
// instance secret material).
type BlobConfiguration struct {
	// Backend selects where objects live. Default "filesystem". S3/GCS are additive.
	Backend string
	// Directory is the filesystem-backend root (a mounted volume/PVC). Required by a
	// service that constructs a filesystem-backed store; the store's construction
	// fails closed on an empty directory.
	Directory string

	// S3-backend settings (backend "s3"), non-secret only. Bucket is required;
	// Region is the AWS region (or default when only Endpoint is set); Endpoint
	// targets an S3-compatible service (MinIO); UsePathStyle forces path-style
	// addressing (MinIO). Credentials come from the standard AWS chain (env from the
	// instance K8s Secret, IRSA, or an instance profile), never from here (ADR-058 §5).
	Bucket       string
	Region       string
	Endpoint     string
	UsePathStyle bool
}

// Infrastructure configuration section
type InfrastructureConfiguration struct {
	Mcp              McpConfiguration
	Tracing          TracingConfiguration
	Nats             NatsConfiguration
	Metrics          MetricsConfiguration
	UserManagement   UserManagementConfiguration
	DeviceManagement DeviceManagementConfiguration
	EventProcessing  EventProcessingConfiguration
	CommandDelivery  CommandDeliveryConfiguration
	UpdateManagement UpdateManagementConfiguration
	DeviceState      DeviceStateConfiguration
	AiInference      AiInferenceConfiguration
	ServiceAuth      ServiceAuthConfiguration
	Secrets          SecretsConfiguration
	Blob             BlobConfiguration
	Egress           EgressConfiguration
	GraphQL          GraphQLConfiguration
	Shutdown         ShutdownConfiguration
	Logging          LoggingConfiguration
	Messaging        MessagingConfiguration
	Http             HttpConfiguration
	// TokenAudience is the token-audience policy (which `aud` an API plane accepts, which
	// `resource` the authorization server may issue for). FIXED configuration.
	TokenAudience TokenAudienceConfiguration
}

// UpdateManagementConfiguration is FIXED instance configuration, adopted by rolling pods.
type UpdateManagementConfiguration struct {
	// RolloutSafety has no effect. It gated cohort plans and failure-rate policies while pods that
	// did not know them could still run; every release from v2.0 on runs them. The key stays
	// accepted, because the document is decoded strictly and installed instances may carry it.
	RolloutSafety bool
}

// McpConfiguration contains FIXED MCP capability switches.
type McpConfiguration struct {
	// CommandProposals is FIXED, default off. Turns on agent command proposals (Preview).
	// Enable it in an upgrade of its own after the release rollout completes:
	// pods from an earlier release refuse this key. While it is off, command-delivery
	// refuses command proposals and approvals; rejecting, reading, expiry and the kill
	// path keep working, and MCP offers propose_command only while it is on.
	CommandProposals bool
}

// HttpConfiguration is how the instance's HTTP servers read a request's origin.
//
// It is FIXED configuration, like the log level: part of the mounted instance document,
// validated at startup, adopted by rolling the pods.
type HttpConfiguration struct {
	// TrustedProxies are the CIDR prefixes (IPv4 or IPv6) of the proxies whose
	// X-Forwarded-For header may be believed: in Kubernetes the ingress controller's pod or
	// Service range. Empty, the default, believes no proxy, so an endpoint that keys on the
	// source address keys on the connection's own peer, which behind an ingress is the
	// ingress itself, not the client.
	//
	// Each entry must be a CIDR in canonical masked form (10.1.2.0/24, never 10.1.2.3/24), and
	// a malformed one stops the service at startup: a list that silently dropped an entry
	// would read as configured and behave as though it were not, and one that read host
	// bits as a wider range would trust more proxies than the operator wrote.
	TrustedProxies []string
}

// TrustedProxyPrefixes parses TrustedProxies. Validate has already refused a malformed
// entry, so an error here only means a document that was never validated.
func (c HttpConfiguration) TrustedProxyPrefixes() ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(c.TrustedProxies))
	for _, entry := range c.TrustedProxies {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			return nil, fmt.Errorf("infrastructure.http.trustedProxies has an empty entry")
		}
		p, err := netip.ParsePrefix(trimmed)
		if err != nil {
			return nil, fmt.Errorf("infrastructure.http.trustedProxies entry %q is not a CIDR prefix "+
				"(want a form like 10.42.0.0/16 or fd00::/8): %w", entry, err)
		}
		if p.Addr().Is4In6() {
			return nil, fmt.Errorf("infrastructure.http.trustedProxies entry %q is an IPv4-mapped IPv6 "+
				"prefix, which never matches: addresses are compared as IPv4. Write the IPv4 prefix", entry)
		}
		if p.Masked() != p {
			return nil, fmt.Errorf("infrastructure.http.trustedProxies entry %q has bits set below its prefix "+
				"length, so it trusts %s, a wider range than it reads as. Write it masked", entry, p.Masked())
		}
		out = append(out, p)
	}
	return out, nil
}

// MessagingConfiguration is how every producer in the instance writes the event messages
// (the inbound event an ingest source publishes and the resolved event device-management
// publishes) onto the retained streams.
//
// It is FIXED configuration, like the log level: part of the mounted instance document,
// validated at startup, applied once by each service's own load
// (core.Microservice.LoadInstanceConfigurationFrom), and adopted by rolling the pods.
type MessagingConfiguration struct {
	// WireFormat is legacy or compact, exactly as written. Absent means
	// eventtime.DefaultWireFormat, which is compact.
	//
	//   - compact: instants as nanosecond counts and seals in binary, about a third
	//     smaller. Read by the release that introduced it and every release since.
	//   - legacy: every instant as an RFC 3339 string and every seal in its text form,
	//     byte for byte what the releases before the compact reader wrote.
	//
	// 🔴 Every reader in this release takes both, but a pod on a release from before the
	// compact reader takes only legacy, and drops or dead-letters a compact message. An
	// upgrade straight from such a release sets legacy for the upgrade and compact only
	// once every pod has rolled; set legacy again before rolling back to one. The full plan
	// is on eventtime.WireFormat.
	WireFormat string

	// Envelopes are the producer-side switches for event envelopes (core/eventenvelope): k
	// events of one tenant in one message on inbound-events and resolved-events.
	//
	// 🔴 READING IS NOT A SWITCH: every reader of both streams reads envelopes and legacy
	// messages always. These two decide only whether a producer WRITES them, and both are off.
	// Resolved is honoured by device-management (it publishes resolved-events as envelopes, one
	// per inbound envelope when the inbound message is one); Inbound by event-sources (the
	// capture hop and HTTP /events, with InboundLingerMillis).
	//
	// 🔴 SET EITHER SWITCH ONLY AFTER EVERY POD RUNS A RELEASE THAT READS ENVELOPES. A pod on an
	// older release cannot read one and dead-letters it; upgrade every pod first, then enable.
	// Set it false again, and wait for the streams to hold no envelope, before rolling back
	// below that release: `dcctl upgrade` records when either switch is turned on and what the
	// streams held when both are off, and refuses such a move until every hot stream's oldest
	// message is past that mark (and while a sample of them holds an envelope).
	//
	// 🔴 THE DETECT GUARD EXISTS, AND IT IS ON ONLY WITH EITHER SWITCH. Event-processing then
	// remembers the identity of every event it applied for the platform's redelivery span (ten
	// minutes of broker append time, streams.RedeliveryDuplicateWindowSeconds) and skips a second
	// copy (detect_duplicate_events_skipped_total), so an event the settlement protocol stores
	// twice, or an inbound message redelivered across a change of id shape, is not applied twice
	// inside that span. With both switches off DETECT builds, primes and consults nothing. Turn a
	// switch on once EVERY pod runs a release with the readers AND the guard (the same release);
	// both stay false by default. Known residual the guard does not
	// cover: a recreated or renamed inbound durable resets every source's delivery count to 1 and
	// redelivers from its start, so a source redelivered across that change can be stored a
	// second time MORE than ten minutes after its first copy; event-management and device-state
	// absorb it, DETECT applies it.
	Envelopes EnvelopesConfiguration

	// FailedEventReplay says whether this pod runs with failed-event replay on. The loader sets
	// it from EnvFailedReplayActivation; a value in the mounted document is ignored, because an
	// earlier release's pods read the same document.
	FailedEventReplay bool
}

// FailedEventReplayUnavailableMessage is what a caller is told while replay is off.
const FailedEventReplayUnavailableMessage = "Failed-event replay is off on this instance. An operator switches it on with dcctl upgrade --failed-event-replay."

// FailedEventReplaySettingMessage refuses a setting that would switch replay on without the
// restart dcctl makes first.
const FailedEventReplaySettingMessage = "Failed-event replay cannot be set in the configuration document, Helm values or a values overlay. Switch it on with dcctl upgrade --failed-event-replay."

// EnvelopesConfiguration is MessagingConfiguration.Envelopes.
type EnvelopesConfiguration struct {
	// Resolved: device-management publishes resolved-events as envelopes.
	Resolved bool
	// Inbound: event-sources publishes inbound-events as envelopes, on the capture hop (the MQTT
	// capture stream) and on HTTP /events. A tenant whose rate predicts company waits up to the
	// linger for it; a quiet tenant never waits and its events keep the legacy shape.
	//
	// 🔴 SET INBOUND ONLY AFTER EVERY POD RUNS A RELEASE THAT READS ENVELOPES (device-management,
	// the failed-events indexer and the max-deliveries recorder read inbound-events), and see the
	// DETECT note on Messaging.Envelopes: it applies here too.
	//
	// 🔴 FLIPPING Inbound (or upgrading to a release that groups with Resolved already on) CHANGES
	// THE SHAPE OF THE IDS a source is published under: a group id names the source's bucket where
	// the per-event id named the message. A capture message or inbound envelope redelivered ACROSS
	// the rolling restart, whose first publish was under the other shape, is therefore not folded by
	// the broker and can be stored a second time. It is the documented upgrade class: the
	// event-management event id is content-derived and absorbs it, device-state's guards absorb it,
	// and DETECT's duplicate-event guard (on with this switch) skips it inside its ten-minute span.
	Inbound bool
	// InboundLingerMillis is how long an inbound event may wait for a second one when its
	// tenant's recent rate predicts one (event-sources). 0 is the default, 5. The cap is 10: no
	// configuration makes an event wait longer, so the hop adds at most that to the persist path.
	// A value outside 0..10 is refused at startup.
	InboundLingerMillis int
}

// Envelope linger bounds, in milliseconds.
const (
	DefaultInboundLingerMillis = 5
	MaxInboundLingerMillis     = 10
)

// InboundLinger is the inbound linger in force, defaulted at the point of use as well as
// validated, for a Microservice built as a struct literal.
func (c EnvelopesConfiguration) InboundLinger() time.Duration {
	if c.InboundLingerMillis <= 0 {
		return DefaultInboundLingerMillis * time.Millisecond
	}
	return time.Duration(c.InboundLingerMillis) * time.Millisecond
}

// Validate refuses an out-of-range linger, naming the key.
func (c EnvelopesConfiguration) Validate() error {
	if c.InboundLingerMillis < 0 || c.InboundLingerMillis > MaxInboundLingerMillis {
		return fmt.Errorf("infrastructure.messaging.envelopes.inboundLingerMillis is %d: it must be between 0 (the default, %d) and %d",
			c.InboundLingerMillis, DefaultInboundLingerMillis, MaxInboundLingerMillis)
	}
	return nil
}

// EventWireFormat is the format WireFormat names, defaulted at the point of use as well
// as in ApplyDefaults, for the same reason as ShutdownConfiguration.DrainWindow: a
// Microservice built as a struct literal never loads a document. A value that names no
// format is an error, never the default.
func (c MessagingConfiguration) EventWireFormat() (eventtime.WireFormat, error) {
	if c.WireFormat == "" {
		return eventtime.DefaultWireFormat, nil
	}
	f, err := eventtime.ParseWireFormat(c.WireFormat)
	if err != nil {
		return 0, fmt.Errorf("infrastructure.messaging.wireFormat: %w", err)
	}
	return f, nil
}

// LoggingConfiguration sets how much every service in the instance logs.
//
// It is FIXED configuration: part of the mounted instance document, typed and
// validated at startup, and adopted by rolling the pods, the same as everything
// else in this document. A change is rendered by the chart, changes the config
// checksum, and the pods restart onto it. There is no in-place reload.
//
// Before this existed nothing set a level at all. zerolog's global level defaults
// to Debug, so every Debug line in every service was always emitted, including the
// per-message lines on the ingest path, and every `log.Debug().Enabled()` guard was
// a guard that could not be false.
type LoggingConfiguration struct {
	// Level is one of trace, debug, info, warn or error, exactly as written here:
	// lowercase, no surrounding space. Absent means DefaultLogLevel.
	//
	// zerolog also knows fatal, panic and disabled, and parses numeric levels. They
	// are refused on purpose. Each of them silences Error lines, and running a
	// service that cannot report its own failures is not a supported way to operate.
	Level string
}

// DefaultLogLevel is the level every service runs at when the instance document
// does not set infrastructure.logging.level. It is also the level a service starts
// at, before the document has been read (see core.NewMicroservice).
const DefaultLogLevel = "info"

// logLevels is the single definition of which levels an operator may configure.
// ZerologLevel, its refusal message and LogLevelNames all read it.
var logLevels = map[string]zerolog.Level{
	"trace": zerolog.TraceLevel,
	"debug": zerolog.DebugLevel,
	"info":  zerolog.InfoLevel,
	"warn":  zerolog.WarnLevel,
	"error": zerolog.ErrorLevel,
}

// LogLevelNames returns the configurable level names, most verbose first.
func LogLevelNames() []string {
	names := make([]string, 0, len(logLevels))
	for name := range logLevels {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return logLevels[names[i]] < logLevels[names[j]] })
	return names
}

// ZerologLevel returns the zerolog level that Level names, or an error naming the
// key and the accepted values when it names none of them. An empty Level is an
// error too: by the time anything asks for the level ApplyDefaults has filled it
// in, so an empty one means defaulting never ran and there is no level to report.
//
// 🔴 IT MUST STAY PURE, and so must Validate, which calls it. APPLYING the level
// (zerolog.SetGlobalLevel) belongs to the microservice's own load,
// core.Microservice.LoadInstanceConfigurationFrom, and nowhere else.
// This package is also used over this document by processes that are not services:
// dcctl's pre-install check runs core.LoadConfiguration (and so Validate) over the
// document the chart would render, and its HA verifier decodes the deployed one and
// calls ApplyDefaults. A side effect in either would change the logging of the tool
// doing the checking, on the strength of a document written for somebody else.
func (c LoggingConfiguration) ZerologLevel() (zerolog.Level, error) {
	if lvl, ok := logLevels[c.Level]; ok {
		return lvl, nil
	}
	return zerolog.NoLevel, fmt.Errorf("infrastructure.logging.level is %q; it must be one of %s "+
		"(lowercase, exactly as written). Omit the key to run at %s",
		c.Level, strings.Join(LogLevelNames(), ", "), DefaultLogLevel)
}

// ShutdownConfiguration is the graceful-shutdown budget: how long a terminating
// pod keeps serving after it reports itself unready, and how long the kubelet
// will wait before it stops asking.
//
// 🔴 IT IS TYPED CONFIG BECAUSE THE ALTERNATIVE FAILS AT THE WORST MOMENT. The
// drain window used to be read straight from the environment inside the signal
// handler, so a value that could not be parsed — or one larger than the pod's
// grace period — was discovered while the process was already trying to shut
// down, with nobody watching and no way to act on it. Here it is decoded,
// defaulted and validated at startup, alongside everything else a service
// refuses to run without.
type ShutdownConfiguration struct {
	// DrainSeconds is how long a terminating service keeps serving after it flips
	// readiness to 503, giving the endpoint controllers time to pull the pod out of
	// Service endpoints before it stops accepting traffic. kube-proxy is eventually
	// consistent, so a pod that tore down the moment it was told to would still be
	// receiving connections it had already stopped answering. The scratch service
	// images have no shell for a preStop hook, so this drain is app-side.
	//
	// It is a POINTER, and that is the one field on this struct where the
	// distinction earns its keep: 0 is a real, supported value meaning "do not
	// drain", which a local single-instance run wants because there is no Service
	// to drain from. A plain int cannot tell that from an absent key, so an
	// instance document that simply omitted it would silently stop draining — the
	// severed-request behaviour the window exists to prevent, arrived at by writing
	// nothing at all. nil means absent and takes the default; 0 means the operator
	// asked for no drain.
	//
	// A negative value is refused rather than coerced. Every other ceiling in this
	// file coerces, because there the wrong answer is "unlimited" and the safe
	// direction is obvious; here the wrong answer is a number nobody can act on,
	// and the operator's intent is unrecoverable.
	DrainSeconds *int
	// TerminationGracePeriodSeconds is the pod's own grace period, rendered into
	// this document by the chart from the same value it writes into the pod spec,
	// so the two cannot drift. It is here to be VALIDATED AGAINST, not to be
	// enforced by the process: the kubelet owns the real clock, and a service that
	// disagrees with it about the budget simply gets SIGKILLed.
	//
	// That is what the pairing buys. A drain longer than the grace period is not a
	// slow shutdown, it is no shutdown: the process sleeps out the window and is
	// killed inside it, so the context is never cancelled, Stop and Terminate never
	// run, the broker consumers are not drained and the database pool is not
	// closed — and the pod dies mid-sleep with nothing in its log to say why.
	TerminationGracePeriodSeconds int
}

// DrainWindow is the drain window to actually sleep, defaulted at the point of use
// as well as in ApplyDefaults.
//
// Twice on purpose: a Microservice built as a struct literal never loads an
// instance document, so this is read from a zero ShutdownConfiguration in a good
// deal of this tree's test fixtures, and a nil there must not read as "sever every
// in-flight request".
func (c ShutdownConfiguration) DrainWindow() time.Duration {
	if c.DrainSeconds == nil || *c.DrainSeconds < 0 {
		return DefaultShutdownDrainSeconds * time.Second
	}
	return time.Duration(*c.DrainSeconds) * time.Second
}

// Graceful-shutdown defaults.
//
// DefaultShutdownDrainSeconds is sized against what the drain actually waits for,
// which is endpoint-removal propagation: the endpoints controller observing the
// pod's readiness change, writing the EndpointSlice, and every node's kube-proxy
// picking it up. That is a control-plane round trip measured in hundreds of
// milliseconds to a couple of seconds on a healthy cluster, so 5 leaves several
// times the headroom without spending a meaningful share of the grace period. It
// is deliberately NOT a guess at how long in-flight work takes — the phase after
// the window is what waits for that.
//
// DefaultTerminationGracePeriodSeconds is not a number this platform chose. It is
// Kubernetes' own default for a pod that sets none, so an instance document that
// omits the key is validated against the grace period its pods will actually get.
const (
	DefaultShutdownDrainSeconds          = 5
	DefaultTerminationGracePeriodSeconds = 30
)

// validate refuses a drain window that cannot do its job inside the pod's grace
// period.
//
// The rule is that the drain may take at most HALF the grace period, and the half
// is the argument rather than a round number: the window only WAITS, and the phase
// after it — cancelling the root context, the graceful HTTP shutdown that finishes
// in-flight requests, draining the broker consumers, closing the database pool —
// is the phase that does the work and the phase that cannot be skipped. Giving the
// waiting half more of the budget than the working half inverts it. A strict
// "drain < grace" would admit 29 against 30 and call it configured.
//
// It refuses rather than clamping, for the reason the rest of this file refuses:
// an operator who wrote two numbers meant both of them, and which one to correct
// is theirs to choose. The message names both keys and both remedies, because from
// inside the process there is no way to tell which of the two was the typo.
func (c ShutdownConfiguration) validate() error {
	if c.TerminationGracePeriodSeconds < 0 {
		return fmt.Errorf("infrastructure.shutdown.terminationGracePeriodSeconds is %d; must not be negative",
			c.TerminationGracePeriodSeconds)
	}
	if c.DrainSeconds == nil {
		// Absent, and ApplyDefaults has not run yet. Judging it here would report on a
		// key the operator never wrote.
		return nil
	}
	drain := *c.DrainSeconds
	if drain < 0 {
		return fmt.Errorf("infrastructure.shutdown.drainSeconds is %d; a drain window cannot be "+
			"negative. Use 0 to skip the drain entirely, or a positive number of seconds", drain)
	}
	// DrainWindow converts whole seconds to nanoseconds.
	if int64(drain) > math.MaxInt64/int64(time.Second) {
		return fmt.Errorf("infrastructure.shutdown.drainSeconds is %d, which exceeds the maximum timer duration", drain)
	}
	grace := c.TerminationGracePeriodSeconds
	if grace == 0 {
		// Same reasoning as above: not defaulted yet, so there is nothing to compare against.
		return nil
	}
	if drain > grace/2 {
		return fmt.Errorf("infrastructure.shutdown.drainSeconds is %d, which does not fit inside "+
			"terminationGracePeriodSeconds (%d). The drain only WAITS for endpoint removal to "+
			"propagate; closing in-flight connections, the broker consumers and the database pool "+
			"happens AFTER it, and the kubelet SIGKILLs the pod when the grace period expires "+
			"whether or not that has finished. Leave the drain at most half the budget: lower "+
			"drainSeconds to %d or less, or raise terminationGracePeriodSeconds to %d or more",
			drain, grace, grace/2, int64(drain)*2)
	}
	return nil
}

// GraphQLConfiguration carries the request-shape ceilings that every service's
// GraphQL server enforces and that an operator may need to move.
type GraphQLConfiguration struct {
	// MaxSubscriptionMessageBytes bounds a single inbound WebSocket message on the
	// subscription transport, in bytes.
	//
	// It is the WebSocket half of a pair whose HTTP half already existed. A POST to
	// /graphql is capped by the handler's request-body ceiling; a WebSocket upgrade
	// to that SAME path was capped by nothing, because gorilla's read limit is
	// unlimited until something sets it. The frame is read, and its payload
	// materialised on the heap, before the connection's credential has been looked
	// at — so an unbounded frame is reachable by any peer that can complete the
	// upgrade. The parsed-document ceilings (query length, selection depth) do not
	// help: they apply after the frame has already been read.
	//
	// The default deliberately equals the HTTP body ceiling, so the same operation
	// carries the same bound over either transport on the one route. Raise it for a
	// deployment whose subscribe payloads are genuinely larger.
	//
	// Fail-safe like the rest of the platform's ceilings (never-unlimited, ADR-023):
	// a zero, negative, or absent value is the platform default, not "no limit".
	// There is deliberately no value that turns the ceiling off — a peer that
	// exceeds it is closed 1009 rather than served.
	MaxSubscriptionMessageBytes int64

	// MaxSubscriptionsPerTenant is how many GraphQL subscriptions one tenant may have
	// open at once, counted across every socket, every area that serves subscriptions
	// and every replica of each.
	//
	// The per-socket ceiling (graphql.MaxSubscriptionsPerConnection) bounds one
	// connection, so on its own it bounds nothing: a tenant that wants more opens
	// another socket. This is the bound that does not move when it does.
	//
	// It is the PLATFORM's allowance: every tenant gets the same number until a tier
	// carries one of its own. Same fail-safe rule as the frame ceiling above, for the
	// same reason: a zero, negative or absent value is the platform default, and there
	// is no value that turns the bound off. The chart renders no default for this key,
	// so the instance document a pod of the previous release reads does not carry it.
	//
	// Deprecated: set subscriptionsPerTenant on the tenant tier. This setting still
	// supplies the instance fallback when a tier has no allowance.
	MaxSubscriptionsPerTenant int
}

// EgressConfiguration is the operator's escape hatch for the tenant-egress boundary
// (ADR-023): the destinations a tenant-configured webhook, httpCall or SMTP relay may
// reach even though the guard would otherwise refuse them.
//
// It exists because the boundary is fail-closed by default and some legitimate
// deployments live behind it: an in-cluster SMTP relay is the ordinary Kubernetes mail
// pattern, and a single-operator self-hosted install may point "tenant" webhooks at its
// own in-cluster services. Without this they break with no recourse, and the failure
// surfaces only as a log line in one pod.
//
// 🔴 The sharp edge, which belongs here because it is not visible from the values file.
// In Kubernetes the smallest CIDR that reaches one in-cluster relay is often the WHOLE
// service CIDR — and granting that re-opens every private address for every tenant,
// which is the entire boundary. Grant /32s. This cannot express a hostname: the check
// runs on the resolved address at dial time, which is the only place a DNS answer cannot
// change underneath it, and a name is not available there.
type EgressConfiguration struct {
	// AllowedDestinations are CIDR prefixes (IPv4 or IPv6) exempt from the guard's deny
	// list. Empty — the default — means no exemptions.
	AllowedDestinations []string

	// DevAllowedDestinations is the LOCAL-DEVELOPMENT allowance: CIDR prefixes (IPv4 or IPv6) a
	// developer's own instance may reach even though the guard refuses them, so a webhook or
	// connector can point at a service on the developer's machine or LAN.
	//
	// It is not a second spelling of AllowedDestinations. dcctl writes it only for an instance
	// on a local cluster (dcctl bootstrap|upgrade --dev-allow-egress), records it on the
	// declaration, shows it in `dcctl instances`, and every service that builds a guard from it
	// logs a warning at startup. Unlike AllowedDestinations it can NEVER exempt the cloud
	// metadata addresses, loopback, link-local, multicast or the unspecified address, and a
	// prefix that overlaps one fails the service at startup rather than being trimmed.
	// Empty (the default) means none. An operator's production exemption belongs in
	// AllowedDestinations, which dcctl does not write.
	DevAllowedDestinations []string
}

// Generic datastore configuration
type DatastoreConfiguration struct {
	Type          string
	Configuration map[string]interface{}
}

// Configuration of persistence stores
type PersistenceConfiguration struct {
	Rdb  DatastoreConfiguration
	Tsdb DatastoreConfiguration
}

// Instance-level configuration settings
type InstanceConfiguration struct {
	Infrastructure InfrastructureConfiguration
	Persistence    PersistenceConfiguration
}

// Platform-default JetStream stream bounds (ADR-023). JetStream reserves a
// stream's MaxBytes UP FRONT at creation, so the platform's true disk floor is
// the SUM of the per-stream ceilings — not what the streams actually hold. The
// platform creates one stream per suffix (15 today, a fixed set: streams are
// per-suffix and capture every tenant via the wildcard subject, so this does NOT
// grow with tenant count).
//
// A uniform 1 GiB across all 15 reserved 15 GiB, which forced a 32 GiB PV — and
// spent most of it on control-plane streams that will never hold more than a few
// MiB. Splitting hot from cold reserves (7 × 1 GiB) + (8 × 128 MiB) = 8 GiB,
// which fits a 12 GiB PV with the HOT streams keeping their full buffer. Halving
// the bound uniformly would have hit the same disk target only by halving the
// ingest buffer — the one place buffering earns its keep.
//
// The ceiling that has to hold is max_file_store, which is 10 GiB on that 12 GiB
// PV — the deployment floors 90% of the PV's MAGNITUDE and reattaches the unit
// (floor(12 * 0.9) = 10 → "10Gi"), so it is NOT 10.8 GiB. See the shared
// constants in instance_test.go, which pin the arithmetic against that real
// ceiling rather than a nominal 90%.
//
// The message-size default mirrors the broker's default max_payload (1 MiB) so
// the stream ceiling reflects the limit actually enforced at publish rather than
// an inert larger value. See NatsConfiguration for the fail-safe rules.
const (
	DefaultStreamMaxBytes     int64 = 1 << 30   // 1 GiB per hot stream
	DefaultStreamMaxBytesCold int64 = 128 << 20 // 128 MiB per control-plane stream
	DefaultStreamMaxMsgs      int64 = 5_000_000 // 5M messages per stream
	DefaultStreamMaxMsgSize   int32 = 1 << 20   // 1 MiB per message (matches default max_payload)
	// DefaultStreamDesignRate is the ingest rate, in events a second across the instance, the
	// standard dcctl profile states for the hot event streams. ApplyDefaults does not apply it
	// (see NatsConfiguration.StreamDesignRate); dcctl does, and a test holds the two together.
	// At the default runway it asks for less disk than DefaultStreamMaxBytes already gives, so
	// a default install keeps its 1 GiB ceiling; raise it, with the JetStream volume, for a
	// busier instance.
	DefaultStreamDesignRate int64 = 1000
	// DefaultStreamRunwayMinutes is how long the hot event streams are sized to hold events at
	// the design rate while a consumer or the database is down.
	DefaultStreamRunwayMinutes = 15
	// MaxStreamDesignRate bounds StreamDesignRate. It is not a platform limit; it keeps the
	// arithmetic far from overflow and a mistyped extra zero from reserving a petabyte.
	MaxStreamDesignRate int64 = 1_000_000
	// MaxStreamRunwayMinutes is the longest runway that can be honoured: the streams' own
	// 7-day age window (messaging streamMaxAge) discards anything older whatever the ceiling.
	MaxStreamRunwayMinutes = 7 * 24 * 60
	// MinStreamRunwayMinutes is the shortest runway accepted. The alerts that warn the runway is
	// running out predict from five minutes of samples and must fire before the platform stops
	// accepting events at 90% of the stream; on a runway shorter than this they cannot.
	MinStreamRunwayMinutes = 10
	// DefaultMqttStoreMaxBytes bounds each MQTT gateway stream. Sized as a
	// working buffer, not a retention window: $MQTT_msgs drains as the QoS-1
	// subscriber acks, so it holds in-flight messages rather than history. It is
	// deliberately small — its whole purpose is to cap an otherwise unlimited
	// store, and every byte reserved here is a byte the platform streams cannot
	// use.
	DefaultMqttStoreMaxBytes int64 = 256 << 20 // 256 MiB for the QoS>=1 message store
	// DefaultMqttQoS2StoreMaxBytes bounds each QoS 2 store. Deliberately small: QoS
	// 2 is not recommended here, so these are a safety cap on an otherwise
	// unlimited store rather than a working buffer sized for throughput.
	DefaultMqttQoS2StoreMaxBytes int64 = 64 << 20 // 64 MiB per QoS 2 store
	// DefaultKvCacheMaxBytes bounds each cache bucket. These are the KV buckets
	// that scale with fleet size, so they are the ones that would otherwise consume
	// the headroom — and they are also the ones where hitting the ceiling is
	// cheapest, since a refused write is a cache miss and the next read falls
	// through to the database. Sizing them below the state tier is therefore the
	// safe direction, not a compromise: the cost of being wrong here is latency.
	DefaultKvCacheMaxBytes int64 = 64 << 20 // 64 MiB per cache bucket
	// DefaultKvStateMaxBytes bounds each state bucket. Larger than a cache bucket
	// because a refused write here fails a login, an OAuth code exchange, or a lock
	// acquisition rather than degrading to a database read. What makes that bound
	// safe at all is that none of these scales with fleet size — they scale with
	// concurrent humans and concurrent reconcilers, and every entry carries a TTL,
	// so the working set is bounded by activity rather than by device count.
	DefaultKvStateMaxBytes int64 = 128 << 20 // 128 MiB per state bucket
)

// DefaultGraphQLMaxSubscriptionMessageBytes is the platform ceiling on a single
// inbound WebSocket message on the GraphQL subscription transport.
//
// 4 MiB, which is the HTTP request-body ceiling the sibling handler on the SAME
// /graphql route already applies. Matching it is the whole argument for this
// number: a subscribe frame carries a GraphQL operation and its variables, which
// is exactly what a POST body carries, so the two transports should not disagree
// about how large that is allowed to be. It dwarfs every operation the platform
// issues — the largest documents in the tree are a few KB — while keeping a single
// frame from being materialised without bound on a pod's heap.
//
// See GraphQLConfiguration.MaxSubscriptionMessageBytes for the fail-safe rules.
const DefaultGraphQLMaxSubscriptionMessageBytes int64 = 4 << 20

// DefaultGraphQLMaxSubscriptionsPerTenant is how many GraphQL subscriptions one tenant
// may have open at once across the instance, when the instance document names no number.
//
// 20,000 is sized against what was possible before the bound existed, so that turning it
// on refuses nobody who was being served: one socket carries at most 1,000 subscriptions,
// the largest thing a first-party client opens is one subscription per device of a
// 500-device dashboard page, and each live feed already refuses a tenant past 5,000
// subscribers on one replica (messaging.DefaultMaxLiveSubscribersPerTenant). Twenty
// full sockets, or forty of the largest dashboards open at once, fit under it.
//
// See GraphQLConfiguration.MaxSubscriptionsPerTenant for the fail-safe rules.
const DefaultGraphQLMaxSubscriptionsPerTenant = 20000

// KvMaxBytesFor is the ceiling for the named KV bucket, keyed on its declared
// tier (kv.All). An unregistered bucket takes the state ceiling — see kv.TierFor
// for why the unknown case takes the larger one.
func (c *NatsConfiguration) KvMaxBytesFor(bucket string) int64 {
	ceiling := c.tierKvMaxBytes(bucket)
	// A bucket may declare a smaller ceiling of its own (kv.Bucket.MaxBytes); never a larger one.
	if b, ok := kv.Lookup(bucket); ok && b.MaxBytes > 0 && b.MaxBytes < ceiling {
		return b.MaxBytes
	}
	return ceiling
}

func (c *NatsConfiguration) tierKvMaxBytes(bucket string) int64 {
	if kv.TierFor(bucket) == kv.Cache {
		if c.KvCacheMaxBytes > 0 {
			return c.KvCacheMaxBytes
		}
		return DefaultKvCacheMaxBytes
	}
	if c.KvStateMaxBytes > 0 {
		return c.KvStateMaxBytes
	}
	return DefaultKvStateMaxBytes
}

// KvReservation is the disk every declared KV bucket reserves up front.
//
// A KV bucket is a stream, so its MaxBytes is reserved at creation exactly like a
// message stream's — which is what makes bounding them an accounting improvement
// and not merely a safety cap. Before this existed the buckets were unbounded, so
// they could not appear in the budget at all: the reservation understated the
// true floor and the difference was tracked as "headroom" that anything could
// eat. Counting them converts that hope into arithmetic.
//
// It derives from kv.All rather than a hand-maintained count, so declaring a new
// bucket raises the reservation automatically. That is the same failure this
// codebase already hit when the platform's own stream set was mirrored by hand
// (see core/streams), and it is not worth hitting twice.
func (c *NatsConfiguration) KvReservation() int64 {
	var total int64
	for _, b := range kv.All {
		total += c.KvMaxBytesFor(b.Name)
	}
	return total
}

// MqttGatewayStreamCount is how many MQTT gateway streams
// messaging.ReconcileMqttStores bounds: one message store plus two QoS 2 stores.
//
// It is a count here rather than the stream names themselves because core/config
// cannot import core/messaging — messaging depends on config, not the reverse.
// That is the same layering that made the platform's own stream set unknowable
// from here until core/streams existed, so it gets the same treatment:
// TestMqttGatewayStreamCountMatchesReconciler in the messaging package asserts
// this matches the set actually reconciled, and that the reservation below equals
// the sum of the ceilings actually applied.
const MqttGatewayStreamCount = 3

// MqttStoreReservation is the disk the MQTT gateway's bounded streams reserve up
// front: the message store plus the two QoS 2 stores. Once
// messaging.ReconcileMqttStores gives them a ceiling, JetStream reserves it like
// any other stream's — so this belongs in the same budget as the platform's own.
func (c *NatsConfiguration) MqttStoreReservation() int64 {
	return c.MqttMessageStoreMaxBytes() + 2*c.MqttQoS2StoreMaxBytes
}

// MqttMessageStoreMaxBytes is the ceiling on the gateway's message store, $MQTT_msgs.
//
// With MqttFailClosed off it is MqttStoreMaxBytes, a safety cap on a store the platform
// does not read. With it on, the store is the platform's own buffer for every QoS 1 device
// publish, which is the job the device-events capture stream's hot ceiling is sized for,
// so it takes that ceiling instead. Both the reconciler and the disk reservation read it
// here, so the bound applied and the bound budgeted cannot differ.
func (c *NatsConfiguration) MqttMessageStoreMaxBytes() int64 {
	if c.MqttFailClosed {
		return c.StreamMaxBytesFor(streams.DeviceEventsCapture)
	}
	return c.MqttStoreMaxBytes
}

func (c *NatsConfiguration) StreamMaxBytesFor(suffix string) int64 {
	tier := c.tierMaxBytesFor(suffix)
	// A stream sized by time is never smaller than its runway. The larger of the tier and the
	// runway wins, so the tier stays the floor an operator already sized a deployment with
	// (and --compact runs far below the defaults), and the runway only ever RAISES a ceiling
	// when the configured rate and window need more than the tier gives.
	if run := c.StreamRunwayBytes(suffix); run > tier {
		tier = run
	}
	// A stream may cap itself BELOW its tier — for one whose tier is right but whose
	// tier ceiling does not fit the budget. The tier says what drives the volume,
	// which is a different question from how much disk there is to give it.
	//
	// The smaller of the two wins, so the cap can only ever lower a ceiling. That
	// direction is the whole point: the tier ceilings are what an operator sizes a
	// deployment with (--compact runs them far below the defaults), and a cap that
	// could RAISE one would silently overrun a budget the volume was sized from.
	//
	// Because the reservation is summed through this function, a capped ceiling is
	// counted automatically; there is no second place to remember it. It is
	// deliberately not operator-tunable — an operator raises StreamMaxBytes /
	// StreamMaxBytesCold and the PV together, as those fields' own comments describe.
	if cap := streams.MaxBytesCapFor(suffix); cap > 0 && cap < tier {
		return cap
	}
	return tier
}

// StreamRunwaySeconds is the outage runway the hot event streams are sized for, in seconds,
// or 0 when the instance is not runway-sized (no design rate or no window).
func (c *NatsConfiguration) StreamRunwaySeconds() int64 {
	if c.StreamDesignRate <= 0 || c.StreamRunwayMinutes <= 0 {
		return 0
	}
	return int64(c.StreamRunwayMinutes) * 60
}

// StreamRunwayBytes is the disk the runway asks of a suffix's stream: design rate x runway x
// the stream's per-event cost. 0 for a stream not sized by time, or an instance with no design
// rate. It is the runway alone: StreamMaxBytesFor is what the stream is actually given.
func (c *NatsConfiguration) StreamRunwayBytes(suffix string) int64 {
	per, secs := streams.RunwayBytesPerMessageFor(suffix), c.StreamRunwaySeconds()
	if per <= 0 || secs <= 0 {
		return 0
	}
	return c.StreamDesignRate * secs * per
}

// StreamMaxMsgsFor is the message-count ceiling for a suffix: StreamMaxMsgs, or the number of
// events the runway holds when that is larger and the stream is sized by time. A count ceiling
// that bound first would cut the runway short just as a byte ceiling would.
func (c *NatsConfiguration) StreamMaxMsgsFor(suffix string) int64 {
	base := c.StreamMaxMsgs
	if base <= 0 {
		base = DefaultStreamMaxMsgs
	}
	if streams.RunwayBytesPerMessageFor(suffix) > 0 {
		if run := c.StreamDesignRate * c.StreamRunwaySeconds(); run > base {
			return run
		}
	}
	return base
}

// StreamRunwayFor is how long a suffix's stream holds events at the design rate, given the
// ceilings it is actually created with: the tighter of its byte and message ceilings. It is
// at least the configured runway, and longer when the byte floor is larger than the runway
// needs. 0 for a stream not sized by time, or an instance with no design rate.
func (c *NatsConfiguration) StreamRunwayFor(suffix string) time.Duration {
	per := streams.RunwayBytesPerMessageFor(suffix)
	if per <= 0 || c.StreamDesignRate <= 0 {
		return 0
	}
	byBytes := float64(c.StreamMaxBytesFor(suffix)) / float64(c.StreamDesignRate*per)
	byMsgs := float64(c.StreamMaxMsgsFor(suffix)) / float64(c.StreamDesignRate)
	return time.Duration(min(byBytes, byMsgs) * float64(time.Second))
}

// RunwayReservation is the disk the runway adds to the up-front reservation: for every stream
// sized by time, what its ceiling exceeds the tier's by. Zero while the tier already covers
// the runway, which is how a default install keeps the reservation it always had.
func (c *NatsConfiguration) RunwayReservation() int64 {
	var extra int64
	for _, s := range streams.RunwaySuffixes() {
		if d := c.StreamMaxBytesFor(s) - c.tierMaxBytesFor(s); d > 0 {
			extra += d
			// With fail-closed MQTT the gateway's message store is sized from the capture
			// stream's ceiling (MqttMessageStoreMaxBytes), so it carries the same extra.
			if c.MqttFailClosed && s == streams.DeviceEventsCapture {
				extra += d
			}
		}
	}
	return extra
}

// validateRunway rejects a design rate or runway that cannot be honoured.
func (c *NatsConfiguration) validateRunway() error {
	if c.StreamDesignRate < 0 || c.StreamDesignRate > MaxStreamDesignRate {
		return fmt.Errorf("infrastructure.nats.streamDesignRate is %d; it must be between 1 and %d events a "+
			"second (0 or absent leaves the streams sized by their byte ceilings alone)",
			c.StreamDesignRate, MaxStreamDesignRate)
	}
	if c.StreamRunwayMinutes < 0 || c.StreamRunwayMinutes > MaxStreamRunwayMinutes ||
		(c.StreamRunwayMinutes > 0 && c.StreamRunwayMinutes < MinStreamRunwayMinutes) {
		return fmt.Errorf("infrastructure.nats.streamRunwayMinutes is %d; it must be between %d and %d "+
			"(0 or absent means %d). Under %d minutes the alerts that warn the runway is running out cannot "+
			"fire before the platform stops accepting events, and the streams discard anything older than "+
			"7 days whatever their size, so a longer runway cannot be held", c.StreamRunwayMinutes,
			MinStreamRunwayMinutes, MaxStreamRunwayMinutes, DefaultStreamRunwayMinutes, MinStreamRunwayMinutes)
	}
	return nil
}

// tierMaxBytesFor is the ceiling a suffix's TIER alone would give it, before any
// per-stream cap.
func (c *NatsConfiguration) tierMaxBytesFor(suffix string) int64 {
	if streams.TierFor(suffix) == streams.Cold {
		if c.StreamMaxBytesCold > 0 {
			return c.StreamMaxBytesCold
		}
		return DefaultStreamMaxBytesCold
	}
	if c.StreamMaxBytes > 0 {
		return c.StreamMaxBytes
	}
	return DefaultStreamMaxBytes
}

// RetiredConfigKeys names the keys the instance configuration document accepted in an
// earlier release and no longer has a field for, so a document still carrying one is
// reported rather than refused. Each is a PATH from the document root: this document is
// nested, unlike the per-service ones, and a bare key name would match nothing here.
//
// infrastructure.metrics.httpPort was a configurable Prometheus listener. The
// field was dead config and was removed; operations now use a fixed port. The chart shipped it as a DEFAULT under
// instance.config, which means every operator who copied values.yaml has it, and an
// operator running a pre-created instance Secret (instance.existingSecret) has it in a
// document this chart cannot edit. Refusing it would stop every pod in the instance on
// upgrade over a value that has not been read by anything for several releases.
//
// The value is not honoured anywhere. Nothing listens on it, and nothing did when it was
// still a field — which is why the guidance says to delete the key rather than where to
// set it instead.
func (c *InstanceConfiguration) RetiredConfigKeys() map[string]string {
	return map[string]string{
		"infrastructure.metrics.httpPort": "Metrics are served on the operations port (8083) at /metrics " +
			"on a separate mux; this configuration key does not control the listener. " +
			"Delete the key. Scrape discovery is controlled by the chart's metrics.enabled value, which " +
			"renders the ServiceMonitor against the ops port.",
	}
}

// ApplyDefaults fills unset infrastructure fields with their defaults so an
// instance document that omits them is still well-formed (ADR-022 decision 1 /
// review E3). It is applied after decoding and before Validate.
func (c *InstanceConfiguration) ApplyDefaults() {
	c.Infrastructure.Tracing.ApplyDefaults()
	nats := &c.Infrastructure.Nats
	if nats.StreamReplicas == 0 {
		nats.StreamReplicas = 1
	}
	// Coerce any non-positive stream bound to the platform default: a 0 left in the
	// StreamConfig means UNLIMITED to JetStream, which would defeat the ceiling
	// (ADR-023 never-unlimited). An operator raises a bound by setting it explicitly.
	if nats.StreamMaxBytes <= 0 {
		nats.StreamMaxBytes = DefaultStreamMaxBytes
	}
	if nats.StreamMaxBytesCold <= 0 {
		nats.StreamMaxBytesCold = DefaultStreamMaxBytesCold
	}
	if nats.StreamRunwayMinutes == 0 {
		nats.StreamRunwayMinutes = DefaultStreamRunwayMinutes
	}
	if nats.StreamMaxMsgs <= 0 {
		nats.StreamMaxMsgs = DefaultStreamMaxMsgs
	}
	if nats.StreamMaxMsgSize <= 0 {
		nats.StreamMaxMsgSize = DefaultStreamMaxMsgSize
	}
	if nats.MqttStoreMaxBytes <= 0 {
		nats.MqttStoreMaxBytes = DefaultMqttStoreMaxBytes
	}
	if nats.MqttQoS2StoreMaxBytes <= 0 {
		nats.MqttQoS2StoreMaxBytes = DefaultMqttQoS2StoreMaxBytes
	}
	if nats.KvCacheMaxBytes <= 0 {
		nats.KvCacheMaxBytes = DefaultKvCacheMaxBytes
	}
	if nats.KvStateMaxBytes <= 0 {
		nats.KvStateMaxBytes = DefaultKvStateMaxBytes
	}
	// Only ABSENCE is defaulted: an operator's explicit `ahead: false` is honoured.
	if nats.Fetch.Ahead == nil {
		nats.Fetch.Ahead = AheadFlag(true)
	}
	// Leader affinity: the writer half defaults on, the reconciler half stays off (see
	// NatsAffinityConfiguration for the measurement). Only ABSENCE is defaulted: an
	// operator's explicit `publishToLeader: false` is honoured.
	if nats.Affinity.PublishToLeader == nil {
		nats.Affinity.PublishToLeader = BoolFlag(true)
	}
	// Default the secret-store selection so an instance document that omits it means
	// "the zero-infra default" (envelope-in-Postgres, instance KEK), not an invalid
	// empty selection. RootKey is deliberately NOT defaulted — key material is
	// supplied via the K8s Secret, never synthesized here.
	secrets := &c.Infrastructure.Secrets
	if secrets.Backend == "" {
		secrets.Backend = DefaultSecretsBackend
	}
	if secrets.KEKProvider == "" {
		secrets.KEKProvider = DefaultSecretsKEKProvider
	}
	// Coerce a non-positive GraphQL subscription frame ceiling to the platform
	// default. gorilla/websocket reads a non-positive read limit as UNLIMITED, so an
	// omitted or mistyped key must not reach it — same never-unlimited rule as the
	// stream bounds above.
	if c.Infrastructure.GraphQL.MaxSubscriptionMessageBytes <= 0 {
		c.Infrastructure.GraphQL.MaxSubscriptionMessageBytes = DefaultGraphQLMaxSubscriptionMessageBytes
	}
	// A count of zero is not "none allowed" and not "unlimited": it is the value a
	// missing key decodes to, so it means the platform default.
	if c.Infrastructure.GraphQL.MaxSubscriptionsPerTenant <= 0 {
		c.Infrastructure.GraphQL.MaxSubscriptionsPerTenant = DefaultGraphQLMaxSubscriptionsPerTenant
	}
	// Default the object-store backend so an instance document that omits it means
	// "the zero-cloud default" (filesystem/PVC), not an invalid empty selection. The
	// Directory is deliberately NOT defaulted — it is a deployment-specific mount
	// path supplied via Helm, and the store construction fails closed if it is
	// missing for a service that uses the store.
	if c.Infrastructure.Blob.Backend == "" {
		c.Infrastructure.Blob.Backend = DefaultBlobBackend
	}
	// Default the graceful-shutdown budget. Only an absent drain window is
	// defaulted: 0 is supported and a negative value is refused in Validate
	// rather than quietly rewritten. An omitted or zero grace period takes Kubernetes' own
	// default; a negative grace period is preserved for Validate to refuse.
	shutdown := &c.Infrastructure.Shutdown
	if shutdown.DrainSeconds == nil {
		d := DefaultShutdownDrainSeconds
		shutdown.DrainSeconds = &d
	}
	if shutdown.TerminationGracePeriodSeconds == 0 {
		shutdown.TerminationGracePeriodSeconds = DefaultTerminationGracePeriodSeconds
	}
	// Only ABSENCE is defaulted. A value that is present but is not a level is
	// refused in Validate, never rewritten to the default: an operator who asked for
	// debug output while chasing an incident and silently got info would be reading a
	// log that cannot contain what they are looking for.
	if c.Infrastructure.Logging.Level == "" {
		c.Infrastructure.Logging.Level = DefaultLogLevel
	}
	// Absence only: an instance config rendered before the internal listener existed still
	// names the right port.
	if c.Infrastructure.UserManagement.InternalPort == 0 {
		c.Infrastructure.UserManagement.InternalPort = DefaultUserManagementInternalPort
	}
	// Absence only, as with the log level: a present value that names no format is refused
	// in Validate, never rewritten.
	if c.Infrastructure.Messaging.WireFormat == "" {
		c.Infrastructure.Messaging.WireFormat = eventtime.DefaultWireFormat.String()
	}
}

// Validate fails closed on an instance configuration missing the infrastructure
// a service cannot run without (ADR-022 decision 1 / review E3): the NATS
// backbone and the user-management endpoint every service validates tokens
// against. A misrendered config Secret then surfaces at startup rather than as a
// confusing downstream connection failure.
func (c *InstanceConfiguration) Validate() error {
	return c.validate(true)
}

// validateMigrate is Validate for an area-bound area's MIGRATE document (PurposeMigrate), which
// carries the relational store and no endpoint: the migration Job opens no broker connection and
// calls no peer, so the endpoints Validate requires are not asked of it. Every other check runs, on
// the defaults, as it does for a serving pod. What it does require is the store itself: a migrate
// document that names none has nothing to migrate with.
func (c *InstanceConfiguration) validateMigrate() error {
	if len(c.Persistence.Rdb.Configuration) == 0 {
		return fmt.Errorf("the migration document names no relational store (persistence.rdb.configuration is empty)")
	}
	return c.validate(false)
}

// validate is Validate, with the required endpoints asked for only when requireEndpoints is set.
func (c *InstanceConfiguration) validate(requireEndpoints bool) error {
	checkPort := func(name string, p uint32) error {
		if p > 65535 {
			return fmt.Errorf("%s is %d; must not exceed 65535", name, p)
		}
		return nil
	}
	for _, endpoint := range []struct {
		name string
		port uint32
	}{
		{"infrastructure.nats.port", c.Infrastructure.Nats.Port},
		{"infrastructure.userManagement.port", c.Infrastructure.UserManagement.Port},
		{"infrastructure.userManagement.internalPort", c.Infrastructure.UserManagement.InternalPort},
		{"infrastructure.deviceManagement.port", c.Infrastructure.DeviceManagement.Port},
		{"infrastructure.eventProcessing.port", c.Infrastructure.EventProcessing.Port},
		{"infrastructure.commandDelivery.port", c.Infrastructure.CommandDelivery.Port},
		{"infrastructure.deviceState.port", c.Infrastructure.DeviceState.Port},
		{"infrastructure.aiInference.port", c.Infrastructure.AiInference.Port},
	} {
		if err := checkPort(endpoint.name, endpoint.port); err != nil {
			return err
		}
	}
	if err := c.Infrastructure.Tracing.Validate(); err != nil {
		return err
	}
	if requireEndpoints && (c.Infrastructure.Nats.Hostname == "" || c.Infrastructure.Nats.Port == 0) {
		return fmt.Errorf("infrastructure.nats hostname and port are required")
	}
	if requireEndpoints && (c.Infrastructure.UserManagement.Hostname == "" || c.Infrastructure.UserManagement.Port == 0) {
		return fmt.Errorf("infrastructure.userManagement hostname and port are required")
	}
	// A configured secret-store root key must be well-formed so a misrendered key
	// surfaces at startup rather than as a decrypt failure later. Absence is allowed
	// here — only a service that actually constructs the store requires a key, and
	// that path fails closed via DecodedRootKey.
	if c.Infrastructure.Secrets.RootKey != "" {
		if _, err := c.Infrastructure.Secrets.DecodedRootKey(); err != nil {
			return err
		}
	}
	if err := c.Infrastructure.Nats.ShardGroups.Validate(); err != nil {
		return err
	}
	if err := c.Infrastructure.Nats.validateTierOrdering(); err != nil {
		return err
	}
	if err := c.Infrastructure.Nats.validateStreamReplicas(); err != nil {
		return err
	}
	if err := c.Infrastructure.Nats.validateRunway(); err != nil {
		return err
	}
	if err := c.Infrastructure.Nats.Fetch.validate(); err != nil {
		return err
	}
	if err := c.Infrastructure.Shutdown.validate(); err != nil {
		return err
	}
	// Empty means ApplyDefaults has not run yet, as with the shutdown budget above:
	// judging it here would report on a key the operator never wrote.
	if c.Infrastructure.Logging.Level != "" {
		if _, err := c.Infrastructure.Logging.ZerologLevel(); err != nil {
			return err
		}
	}
	if _, err := c.Infrastructure.Messaging.EventWireFormat(); err != nil {
		return err
	}
	if err := c.Infrastructure.Messaging.Envelopes.Validate(); err != nil {
		return err
	}
	if _, err := c.Infrastructure.Http.TrustedProxyPrefixes(); err != nil {
		return err
	}
	if err := c.Infrastructure.TokenAudience.Validate(); err != nil {
		return err
	}
	return nil
}

// StreamMaxReplicas is the largest replica count JetStream accepts for a stream.
// It is the server's own hard limit (nats-server StreamMaxReplicas), restated here
// so a value it would reject is refused at config load with a sentence, rather
// than at the first stream creation with a broker error code.
const StreamMaxReplicas = 5

// validateStreamReplicas rejects a replica count that cannot describe a quorum.
//
// Two rules, and only the first is obvious. Above StreamMaxReplicas JetStream
// simply refuses the stream. An EVEN count is worse, because JetStream accepts it
// and it looks like more redundancy than the odd number below it while providing
// strictly less: RAFT needs a majority, so 2 replicas tolerate zero failures (a
// majority of 2 is 2) exactly like 1 replica, while costing twice the disk and a
// quorum round-trip on every publish. 4 tolerates one failure, the same as 3. An
// operator who writes 2 has bought the entire cost of replication and none of its
// benefit, which is precisely the class of silent non-HA this whole workstream
// exists to make unrepresentable.
//
// Zero is not rejected: it means "unset", and ApplyDefaults floors it to 1 before
// this runs. Validating it here would fail a config that omits the key entirely.
func (c *NatsConfiguration) validateStreamReplicas() error {
	r := c.StreamReplicas
	if r == 0 {
		return nil
	}
	if r > StreamMaxReplicas {
		return fmt.Errorf("infrastructure.nats.streamReplicas is %d, above the JetStream maximum of %d",
			r, StreamMaxReplicas)
	}
	if r%2 == 0 {
		// tolerated = r - majority, where majority = r/2+1. For 2 that is 0 (the same
		// as no replication at all); for 4 it is 1 (the same as 3).
		tolerated := r - (r/2 + 1)
		return fmt.Errorf("infrastructure.nats.streamReplicas is %d; it must be ODD. RAFT needs a majority, "+
			"so %d replicas tolerate %d node failure(s) — no better than %d — while costing the extra disk "+
			"and a quorum round-trip on every write. Use %d or %d",
			r, r, tolerated, r-1, r-1, r+1)
	}
	return nil
}

// validateTierOrdering rejects a JetStream ceiling pair whose two tiers have been
// inverted.
//
// Both splits below exist to make the disk reservation affordable, and both do it
// the same way: the tier that grows — with device traffic, with fleet size — takes
// the SMALLER ceiling, and the tier that cannot grow takes the larger one. That
// ordering is not a stylistic preference, it is the entire mechanism. Invert it
// and the bound sits on the wrong side of the thing it is meant to bound: the
// control-plane streams become the largest on disk, or the fleet-scaling caches do
// — and in both cases the reservation the budget test checks is still satisfied,
// because the SUM barely moves. Nothing else would notice.
//
// The realistic way to get here is not a typo but a partial edit: lowering
// streamMaxBytes for a small-footprint deployment and leaving streamMaxBytesCold
// at its default silently makes every control-plane stream the biggest one in the
// instance. That is exactly what the compact preset does to the hot bound, which
// is why this guard lands before it.
//
// It rejects rather than clamping. A silent clamp is server-side inference of an
// operator's intent, which this codebase does not do (CLAUDE.md fail-closed): an
// operator who writes two numbers meant both of them, and the one to correct is
// theirs to choose.
//
// The MQTT pair (MqttQoS2StoreMaxBytes vs MqttStoreMaxBytes) is deliberately NOT
// guarded here. Those two are sized by which publish mode is recommended, not by
// which one scales, so inverting them wastes disk on a discouraged path without
// putting the smaller bound on the growing side. There is no invariant to break.
func (c *NatsConfiguration) validateTierOrdering() error {
	for _, p := range []struct {
		smaller, larger           string
		smallerValue, largerValue int64
		why                       string
	}{
		{
			smaller: "streamMaxBytesCold", smallerValue: c.StreamMaxBytesCold,
			larger: "streamMaxBytes", largerValue: c.StreamMaxBytes,
			why: "the cold bound applies to control-plane streams, whose volume cannot " +
				"scale with device count, so it must not exceed the hot bound",
		},
		{
			smaller: "kvCacheMaxBytes", smallerValue: c.KvCacheMaxBytes,
			larger: "kvStateMaxBytes", largerValue: c.KvStateMaxBytes,
			why: "the cache ceiling applies to the KV buckets that scale with fleet " +
				"size, so it must not exceed the state ceiling",
		},
	} {
		// A zero on either side means the value has not been defaulted yet; leave it
		// to ApplyDefaults rather than reporting an inversion against an unset field.
		if p.smallerValue <= 0 || p.largerValue <= 0 {
			continue
		}
		if p.smallerValue > p.largerValue {
			return fmt.Errorf(
				"infrastructure.nats.%s (%d) exceeds %s (%d): %s. Raise %s to at least "+
					"%d, or lower %s — and remember every ceiling here is reserved up "+
					"front, so raising one may also need a larger JetStream volume",
				p.smaller, p.smallerValue, p.larger, p.largerValue, p.why,
				p.larger, p.smallerValue, p.smaller)
		}
	}
	return nil
}

// Creates the default instance configuration
func NewDefaultInstanceConfiguration() *InstanceConfiguration {
	// DrainSeconds is a pointer so an absent key is distinguishable from an explicit
	// zero, which means this default needs somewhere to live.
	defaultDrain := DefaultShutdownDrainSeconds
	return &InstanceConfiguration{
		Infrastructure: InfrastructureConfiguration{
			Tracing: TracingConfiguration{Protocol: "grpc"},
			Nats: NatsConfiguration{
				// In the instance's own namespace, beside the services that dial it.
				Hostname:           "dc-nats",
				Port:               4222,
				StreamReplicas:     1,
				StreamMaxBytes:     DefaultStreamMaxBytes,
				StreamMaxBytesCold: DefaultStreamMaxBytesCold,
				StreamMaxMsgs:      DefaultStreamMaxMsgs,
				StreamMaxMsgSize:   DefaultStreamMaxMsgSize,
			},
			Metrics: MetricsConfiguration{
				Enabled: true,
			},
			UserManagement: UserManagementConfiguration{
				Hostname:     "dc-user-management.dc-system",
				Port:         8080,
				InternalPort: DefaultUserManagementInternalPort,
			},
			DeviceManagement: DeviceManagementConfiguration{
				Hostname: "dc-device-management.dc-system",
				Port:     8080,
			},
			EventProcessing: EventProcessingConfiguration{
				Hostname: "dc-event-processing.dc-system",
				Port:     8080,
			},
			DeviceState: DeviceStateConfiguration{
				Hostname: "dc-device-state.dc-system",
				Port:     8080,
			},
			Secrets: SecretsConfiguration{
				Backend:     DefaultSecretsBackend,
				KEKProvider: DefaultSecretsKEKProvider,
			},
			GraphQL: GraphQLConfiguration{
				MaxSubscriptionMessageBytes: DefaultGraphQLMaxSubscriptionMessageBytes,
			},
			Shutdown: ShutdownConfiguration{
				DrainSeconds:                  &defaultDrain,
				TerminationGracePeriodSeconds: DefaultTerminationGracePeriodSeconds,
			},
			Logging: LoggingConfiguration{
				Level: DefaultLogLevel,
			},
			Messaging: MessagingConfiguration{
				WireFormat: eventtime.DefaultWireFormat.String(),
			},
		},
		Persistence: PersistenceConfiguration{
			Rdb: DatastoreConfiguration{
				Type: "postgres95",
				Configuration: map[string]interface{}{
					"hostname":       "dc-postgresql.dc-system",
					"port":           5432,
					"maxConnections": 5,
					"username":       "devicechain",
					// 🔴 NO DEFAULT PASSWORD, AND THE EMPTINESS IS THE POINT. This
					// used to be the literal "devicechain" — the same value here, in
					// the chart's values and in the infrastructure variable that
					// created the role, which made it one working credential for
					// every instance anyone has ever built the supported way. dcctl
					// mints a per-instance password and threads it into the
					// configuration it writes; anything else has to supply one.
					// Empty fails at connect, which is loud; a shared default
					// succeeds, which is not.
					"password": "",
				},
			},
			Tsdb: DatastoreConfiguration{
				Type: "timescaledb",
				Configuration: map[string]interface{}{
					// The instance's own event store, in its namespace.
					"hostname": "dc-timescaledb-single",
					"port":     5432,
					// The event store runs as a CloudNativePG Cluster (ADR-020
					// A2.4), where the application role is distinct from the
					// superuser and `postgres` is reserved for the operator. This
					// was "postgres" while the store was a StatefulSet built from
					// the stock image, whose POSTGRES_USER is the superuser.
					// Keep in step with deploy/helm/devicechain/values.yaml and
					// timescale_username in deploy/opentofu/instance/variables.tf.
					"maxConnections": 5,
					"username":       "devicechain",
					// Empty for the same reason as the relational store's above.
					"password": "",
				},
			},
		},
	}
}
