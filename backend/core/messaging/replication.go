// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/replication"
	"github.com/devicechain-io/dc-microservice/streams"
)

// leaseHolderAreas are the functional areas whose deployment makes the dc_leases
// bucket REQUIRED: the ADR-070 Class-3 operators that keep their partition fence in
// it. A deployment running none of them has no such fence to keep, which is why the
// bucket's ABSENCE is not automatically a defect.
//
// They are NOT the only areas that create it. event-processing takes its DETECT
// lease there, and event-sources takes one per external MQTT source whenever such a
// source is configured. So the bucket's PRESENCE says nothing about whether any area
// listed here runs, and it is checked whenever it is present (see
// replication.Expectation.LeaseBucketRequired). Adding those two here would make the
// bucket required on installs where nothing has created it yet.
var leaseHolderAreas = []string{"lwm2m-ingest", "sparkplug-ingest"}

// leaseHolderDeployed reports whether the lease bucket must exist. Unknown areas
// resolve to REQUIRED, matching streamIsDeployed: a caller that cannot see the
// deployment gets the strict check.
func leaseHolderDeployed(deployedAreas []string) bool {
	if len(deployedAreas) == 0 {
		return true
	}
	for _, a := range leaseHolderAreas {
		if slices.Contains(deployedAreas, a) {
			return true
		}
	}
	return false
}

// streamIsDeployed reports whether any area that creates this stream is running.
//
// A nil area set means "unknown", and unknown resolves to REQUIRED — see
// ReplicationExpectation. A stream with no declared owners is also required,
// because the alternative is that forgetting to annotate a new stream silently
// removes it from the check.
func streamIsDeployed(st streams.Stream, deployedAreas []string) bool {
	// An optional stream is absent while its feature is off, which this check cannot see. When it
	// exists the instance prefix sweep checks its replicas, and its writer refuses to start without it.
	if st.Dormant || st.Switch != "" {
		return false
	}
	if len(deployedAreas) == 0 || len(st.Admins()) == 0 {
		return true
	}
	for _, owner := range st.Admins() {
		if slices.Contains(deployedAreas, owner) {
			return true
		}
	}
	return false
}

// LeaseBucketName is the concrete KV bucket holding an instance's partition
// ownership leases (ADR-070).
//
// Exported because the ADR-020 A0 replication check has to name this bucket
// explicitly rather than sweep for it, and a checker that builds the name itself
// is a checker that keeps looking for a bucket the runtime stopped using. One
// spelling, two callers.
func LeaseBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, leaseBucket))
}

// MqttCaptureGapCheckpointKey identifies the fixed checkpoint key for the
// account's capture stream. The sampler and its broker grants share this key.
func MqttCaptureGapCheckpointKey(instanceId string) string {
	return kvKey(StreamName(instanceId, streams.DeviceEventsCapture))
}

// MqttCaptureGapBucketName names the account sampler's checkpoint bucket.
func MqttCaptureGapBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, kv.BucketMqttCaptureGap))
}

// LockBucketName is the concrete KV bucket holding an instance's distributed
// locks (ADR-007).
func LockBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, lockBucket))
}

// CacheBucketName is the concrete KV bucket for one functional area's cache. The
// area is part of the name so two areas caching the same logical thing do not
// share a bucket, and the instance is part of it so two instances on one broker
// do not either.
func CacheBucketName(instanceId, functionalArea, name string) string {
	return sanitizeName(fmt.Sprintf("%s_%s_%s", instanceId, functionalArea, name))
}

// KvStreamName is the JetStream stream that backs a KV bucket. JetStream owns
// this mapping and nats.go keeps its copy of the prefix unexported, so the one
// place it is spelled here is kvStreamPrefix.
func KvStreamName(bucket string) string { return kvStreamPrefix + bucket }

// mqttStreamNames are the streams nats-server creates for its own MQTT gateway.
//
// All four are created eagerly when the FIRST MQTT client connects to an account
// (server/mqtt.go setup), at the replica factor mqttDetermineReplicas resolved at
// that moment — a decision the broker makes once and never revisits, and the one
// replication factor on the instance that this platform does not set directly.
// That is why they are named here rather than swept for: an instance whose device
// sessions are single-replica loses every live MQTT session with one node, no
// matter how well replicated everything else is.
var mqttStreamNames = []string{
	"$MQTT_sess",   // per-account client sessions
	"$MQTT_msgs",   // inflight QoS 1 messages
	"$MQTT_qos2in", // QoS 2 messages received and not yet PUBREL-ed
	"$MQTT_out",    // outbound QoS 2 PUBREL
}

// CredentialAttemptsBucketName is the concrete KV bucket holding an instance's
// credential-check backoff state (core/credential).
//
// It is instance-PREFIXED, unlike the refresh-token and authorization-code buckets,
// on purpose: the entries are keyed by a hash of the presented email, so two instances
// sharing one broker would otherwise share one throttle — failed sign-ins for an
// address on one instance delaying the same address on the other.
func CredentialAttemptsBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, kv.BucketCredentialAttempts))
}

// DeviceCredentialAttemptsBucketName is the concrete KV bucket holding an instance's
// device MQTT password backoff state. Instance-prefixed for the same reason as
// CredentialAttemptsBucketName: two instances sharing a broker must not share a
// throttle.
func DeviceCredentialAttemptsBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, kv.BucketDeviceCredentialAttempts))
}

// SparkplugCommandsAwaitingBucketName is the concrete KV bucket holding an instance's Sparkplug
// commands that were published and not yet resolved. Instance-prefixed because the entries name
// a tenant's commands, so two instances sharing a broker must not share them.
func SparkplugCommandsAwaitingBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, kv.BucketSparkplugCommandsAwaiting))
}

// MqttSessionDiscriminatorsBucketName is the concrete KV bucket recording the MQTT client-id
// discriminators each device has connected with. Instance-prefixed because its keys name a tenant
// and a device, so two instances sharing a broker must not share them.
func MqttSessionDiscriminatorsBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, kv.BucketMqttSessionDiscriminators))
}

// SubscriptionOccupancyBucketName is the concrete KV bucket counting each tenant's open GraphQL
// subscriptions (core/occupancy). Instance-prefixed because its keys name tenants and an
// allowance belongs to one instance, so two instances sharing a broker must not share a count.
func SubscriptionOccupancyBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, kv.BucketSubscriptionOccupancy))
}

// PartitionPlacementBucketName is the concrete KV bucket holding an instance's mirrored placement
// table (core/partition). Instance-prefixed: two instances sharing a broker place their tenants
// independently, and the vpartition hash itself is keyed by the instance id.
func PartitionPlacementBucketName(instanceId string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, kv.BucketPartitionPlacement))
}

// deviceCredentialStoreArea is the functional area that creates the device
// credential-attempt bucket: device-management, when it serves the MQTT auth callout.
const deviceCredentialStoreArea = "device-management"

// deviceCredentialStoreDeployed reports whether the device credential-attempt bucket
// must exist. A nil area set means "unknown", which resolves to REQUIRED, the strict
// direction (see ReplicationExpectation).
//
// 🔴 THE LIMIT: it is keyed on device-management being DEPLOYED, not on its callout
// being configured, because the check observes which areas run and cannot see a
// service's configuration. device-management creates the bucket only when it serves
// the callout, i.e. when the instance's NATS config carries a callout issuer seed.
// dcctl always provisions one, so on every dcctl install the two coincide; a chart
// installed by hand without the seed runs device-management with no bucket, and the
// check reports it MISSING with nothing wrong. deviceCredentialStoreMissingHint says
// so in the finding itself, where the operator reading it will look.
func deviceCredentialStoreDeployed(deployedAreas []string) bool {
	return len(deployedAreas) == 0 || slices.Contains(deployedAreas, deviceCredentialStoreArea)
}

// deviceCredentialStoreMissingHint is appended to the device credential-attempt
// bucket's MISSING finding (see deviceCredentialStoreDeployed for why it can be absent
// on a healthy instance).
const deviceCredentialStoreMissingHint = " device-management creates this bucket only when it " +
	"serves the MQTT auth callout, which needs a callout issuer seed in the instance's NATS " +
	"configuration. dcctl always sets one; on an instance installed without it the callout is " +
	"off and this absence is expected. Otherwise, check device-management's log for why it did " +
	"not start the callout."

// ReplicationExpectation states, in concrete broker names, what an instance's
// JetStream objects must look like at the given replica factor (ADR-020 A0).
//
// This is the ONLY place instance ids become object names for the checker, which
// is the point: the check is meant to catch an instance whose broker does not
// match its configuration, and it can only do that if it is looking at the same
// objects the runtime created. A checker with its own naming rules fails a
// different way — it reports everything missing, or worse, it finds nothing to
// check and says so in the same green sentence it uses for success.
//
// replicas is the DECLARED factor, not an observation: 1 for a single-node
// instance, 3 for the shipped HA topology. Passing 1 is meaningful and expected —
// it is what proves the suite passes a correct non-HA instance instead of
// failing everything indiscriminately, which is the other half of the negative
// control.
// deployedAreas is the set of functional areas actually running in the instance,
// observed from the cluster rather than resolved from a profile name. It decides
// which streams must be PRESENT: a stream is created by the first service that
// ensures it, so one whose every owner is undeployed does not exist and its
// absence is not a defect. The `default` profile runs neither outbound-connectors
// nor the opt-in ingest areas, so without this the check reports a failure on
// every healthy default install — and a check that is red on a healthy system
// gets switched off, which costs more than it ever caught.
//
// Passing nil requires EVERY declared stream. That is the strict direction on
// purpose: a caller that cannot observe what is deployed should get the loudest
// check, not the most forgiving one.
func ReplicationExpectation(instanceId string, replicas int, deployedAreas []string) replication.Expectation {
	return ReplicationExpectationFor(instanceId, replicas, deployedAreas, false)
}

// ReplicationExpectationFor is ReplicationExpectation for an instance that may keep user-management's
// sign-in buckets in the identity account (identityAccount). The checker reads the shared account,
// where those buckets are no longer, so naming them as required would report every one of them
// missing on a healthy instance. They are replicated by the same code and reported by
// user-management's own replication gauges, which sample the identity account through its own
// connection; this check does not enter that account.
func ReplicationExpectationFor(instanceId string, replicas int, deployedAreas []string, identityAccount bool) replication.Expectation {
	exp := replicationExpectation(instanceId, replicas, deployedAreas)
	if !identityAccount {
		return exp
	}
	moved := map[string]bool{}
	for _, name := range IdentityBucketNames(instanceId) {
		moved[KvStreamName(name)] = true
	}
	kept := exp.StateBuckets[:0:0]
	for _, name := range exp.StateBuckets {
		if !moved[name] {
			kept = append(kept, name)
		}
	}
	exp.StateBuckets = kept
	return exp
}

func replicationExpectation(instanceId string, replicas int, deployedAreas []string) replication.Expectation {
	exp := replication.Expectation{
		Replicas:            replicas,
		MqttStreams:         append([]string(nil), mqttStreamNames...),
		LeaseBucket:         KvStreamName(LeaseBucketName(instanceId)),
		LeaseBucketRequired: leaseHolderDeployed(deployedAreas),
		RequirePods:         replicas,
		Prefixes: []string{
			sanitizeName(instanceId) + "_",
			KvStreamName(sanitizeName(instanceId) + "_"),
			// The two identity buckets are instance-GLOBAL rather than instance-scoped
			// (user-management passes the same name as both logical and concrete), so
			// they do not carry the instance prefix and would otherwise fall outside
			// every sweep. Covering them by their own prefix is what keeps the refresh
			// token store — a full one fails every login — inside the check.
			KvStreamName("dc_"),
			// Sweep every MQTT stream, not only the four named above. nats-server owns
			// that set; a stream it adds in a future release would otherwise be
			// collected and judged by nothing.
			replication.MqttStreamPrefix,
		},
	}
	for _, st := range streams.All {
		if !streamIsDeployed(st, deployedAreas) {
			continue
		}
		exp.Streams = append(exp.Streams, StreamName(instanceId, st.Suffix))
	}
	exp.StateBuckets = []string{
		KvStreamName(LockBucketName(instanceId)),
		// The refresh-token store is created unconditionally by user-management, which
		// every instance runs. The OAuth authorization-code store is NOT required: it
		// exists only when OAuth is enabled (ADR-047), so it is left to the KV_dc_
		// prefix sweep, which checks it when it is there and does not report it
		// missing when it is not.
		KvStreamName(kv.BucketRefreshTokens),
		// The credential-attempt store is created unconditionally by user-management
		// too, and a full or unreplicated one fails every sign-in the same way.
		KvStreamName(CredentialAttemptsBucketName(instanceId)),
	}
	// The device credential-attempt store is created by device-management when it
	// starts the MQTT auth callout, which every instance dcctl installs does (dcctl
	// always provisions the callout's issuer). A full one only drops the device backoff,
	// but an unreplicated one refuses every MQTT password connect for as long as its one
	// replica is down, so it is required by name wherever device-management runs.
	if deviceCredentialStoreDeployed(deployedAreas) {
		name := KvStreamName(DeviceCredentialAttemptsBucketName(instanceId))
		exp.StateBuckets = append(exp.StateBuckets, name)
		exp.StateBucketMissingHints = map[string]string{name: deviceCredentialStoreMissingHint}
	}
	for _, b := range kv.All {
		if b.Tier != kv.Cache {
			continue
		}
		// Matched by suffix, not by name: a cache bucket's concrete name carries the
		// functional area that owns it, so the full set depends on which areas are
		// deployed while the trailing logical name does not.
		exp.CacheBucketSuffixes = append(exp.CacheBucketSuffixes, "_"+b.Name)
	}
	return exp
}

// RebalanceableStreams are the streams of an instance whose leaders may be moved to even out
// the broker: the declared streams that are not on the acknowledged-ingest path (see
// streams.Stream.OnIngestPath), by their concrete names. It is a positive list on purpose. A
// stream not named here is not moved: the broker's own MQTT streams, the device capture stream,
// every stream an ingest area writes, key-value buckets and anything undeclared. The broker
// alert for imbalance selects the same names (templates/prometheusrule-broker.yaml), and a test
// holds the two together.
func RebalanceableStreams(instanceId string) []string {
	var out []string
	for _, s := range streams.All {
		if !s.OnIngestPath() {
			out = append(out, StreamName(instanceId, s.Suffix))
		}
	}
	slices.Sort(out)
	return out
}

// PerEventStreams are the streams of an instance every device event passes through, by concrete
// name (streams.Stream.PerEvent). Some are on the acknowledged-ingest path and never move
// (RebalanceableStreams leaves them out); they are still named here, because the one that may move
// is kept off the server that leads each of the others.
func PerEventStreams(instanceId string) []string {
	var out []string
	for _, s := range streams.All {
		if s.PerEvent() {
			out = append(out, StreamName(instanceId, s.Suffix))
		}
	}
	slices.Sort(out)
	return out
}

// PerEventLeaderStreams is what leader placement keeps apart: PerEventStreams plus the broker's MQTT
// message store, where every QoS 1 device publish is a replicated write before it is acknowledged.
// The store is on the acknowledged-ingest path and is never moved (RebalanceableStreams leaves it
// out); it is named so that resolved-events and its consumers are placed away from the server that
// leads it. nats-server creates it at the first MQTT connect, so on an instance no MQTT client has
// reached yet it is simply absent from what the broker reports.
func PerEventLeaderStreams(instanceId string) []string {
	out := append(PerEventStreams(instanceId), MqttMessageStore)
	slices.Sort(out)
	return out
}
