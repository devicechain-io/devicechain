// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
)

// 🔴 THE MQTT 5 PREVIEW ACCEPTS A QoS 1 UPLINK INTO A WORK QUEUE OF ITS OWN, NOT INTO THE
// GATEWAY'S STORE. The gateway's "$MQTT_msgs" store is an InterestPolicy stream: JetStream keeps a
// record only while some consumer is interested in it, so deleting the last interested durable
// after a success PUBACK let the broker remove a record nothing had read (the r4 re-review's
// release blocker). A WorkQueuePolicy stream keeps every record until a reader ACKs it, whether
// or not any consumer exists — a deleted durable pauses forwarding, it does not lose the backlog.
// So the listener's success PUBACK means "JetStream stored this in a stream whose retention does
// not depend on a reader", and nothing short of that.
//
// The queues live in the MQTT5_PREVIEW broker account, not in APP. Only the broker-admin hook
// creates them, through the MQTT5_OPS account's imports of the named JetStream services
// (ReconcileMQTT5Topology); the listener and the handoff worker hold no right to create, change
// or delete a queue or its reader.
//
// One queue per handoff lane. The device's subject is carried, reversibly, in the queue subject,
// behind a tenant token a tenant-filtered purge can address:
//
//	{instance}.{tenant}.devices.{device}.events  →  $DC.{instance}.mqtt5q.events.{tenant}.devices.{device}.events
//
// Stream, reader and heartbeat-bucket names carry the ACTIVATION GENERATION ("-g{n}"): a later
// activation gets a new generation, so nothing of an earlier one can be mistaken for it.

// MQTT5Lane is one of the Preview's QoS 1 handoff lanes.
type MQTT5Lane int

const (
	MQTT5LaneEvents MQTT5Lane = iota
	MQTT5LaneResponses
	MQTT5LaneReports
	MQTT5LaneRawUplinks
	MQTT5LaneCount
)

var mqtt5LaneNames = [MQTT5LaneCount]string{"events", "responses", "reports", "raw-uplinks"}

func (l MQTT5Lane) String() string {
	if l < 0 || l >= MQTT5LaneCount {
		return "invalid"
	}
	return mqtt5LaneNames[l]
}

// MQTT5Lanes lists every lane in order. All four queues exist while the Preview is enabled,
// including when raw uplinks are off, so provisioning and storage accounting have one shape.
func MQTT5Lanes() []MQTT5Lane {
	return []MQTT5Lane{MQTT5LaneEvents, MQTT5LaneResponses, MQTT5LaneReports, MQTT5LaneRawUplinks}
}

const (
	mqtt5QueueSegment = ".mqtt5q."
	// mqtt5QueueOwnerKey marks a queue as provisioned for one instance, as the fail-closed store's
	// owner key does: a stream of the same name made by something else is not this contract.
	mqtt5QueueOwnerKey      = "io.devicechain.mqtt5-queue.owner"
	mqtt5QueueGenerationKey = "io.devicechain.mqtt5-queue.generation"
	// mqtt5QueueSealKey is the completion record each queue carries, beside the heartbeat bucket
	// that is the generation's seal (ReconcileMQTT5Topology): "sealing" once every queue and reader
	// exists and the bucket is about to be created, "sealed" once it has been. It is what lets a run
	// that finds no bucket tell a generation that never completed from one that lost its seal.
	mqtt5QueueSealKey = "io.devicechain.mqtt5-queue.seal"
	mqtt5SealSealing  = "sealing"
	mqtt5SealSealed   = "sealed"

	// MQTT5OpsPrincipal is the broker-admin hook's login in the MQTT5_OPS account, and
	// MQTT5OpsAPIPrefix the prefix its JetStream requests travel under: the account imports each
	// named management service of MQTT5_PREVIEW to "$MQTT5.API.<rest of the $JS.API subject>".
	MQTT5OpsPrincipal = "mqtt5-ops"
	MQTT5OpsAPIPrefix = "$MQTT5.API"
	// MQTT5ListenerPrincipal and MQTT5WorkerPrincipal are the two runtime logins in MQTT5_PREVIEW.
	MQTT5ListenerPrincipal = "mqtt5-preview-listener"
	MQTT5WorkerPrincipal   = "mqtt5-preview-worker"
)

// CheckMQTT5Generation accepts only a canonical positive integer: the generation is spelled into
// stream, reader and bucket names and into the broker grants, so "01" and "1" must not both exist.
func CheckMQTT5Generation(generation string) error {
	gen, err := strconv.ParseUint(generation, 10, 64)
	if err != nil || gen == 0 || strconv.FormatUint(gen, 10) != generation {
		return fmt.Errorf("MQTT 5 broker activation generation %q must be a canonical positive integer", generation)
	}
	return nil
}

// MQTT5QueueStream is the lane's JetStream stream name for one activation generation.
func MQTT5QueueStream(instance, generation string, lane MQTT5Lane) string {
	return StreamName(instance, "mqtt5q-"+lane.String()+"-g"+generation)
}

// MQTT5QueueDurable is the lane's one reader.
func MQTT5QueueDurable(instance, generation string, lane MQTT5Lane) string {
	return MQTT5QueueStream(instance, generation, lane) + "-handoff"
}

// MQTT5QueueDeliveryID identifies one accepted record across handoff retries. Use the tenant
// from the queue subject and the JetStream stream sequence, which stays fixed across reader
// deletion and redelivery. An MQTT packet identifier can be reused for another publish.
func MQTT5QueueDeliveryID(tenant, generation string, lane MQTT5Lane, sequence uint64) string {
	if tenant == "" || strings.Contains(tenant, ".") || CheckMQTT5Generation(generation) != nil ||
		lane < 0 || lane >= MQTT5LaneCount || sequence == 0 {
		return ""
	}
	return tenant + ".mqtt5-g" + generation + "." + lane.String() + "." + strconv.FormatUint(sequence, 10)
}

// MQTT5HeaderTenantIncarnation is the authenticated tenant's creation time in RFC3339Nano.
const MQTT5HeaderTenantIncarnation = "Devicechain-Mqtt5-Tenant-Incarnation"

// MQTT5HeaderOriginalSubject carries the device route on tenant-bounded queue records.
const MQTT5HeaderOriginalSubject = "Devicechain-Mqtt5-Original-Subject"

// MQTT5QueueAppendSubject places all of a tenant's publishes in a lane under one
// subject, so JetStream enforces the bound across devices and child routes.
func MQTT5QueueAppendSubject(instance string, lane MQTT5Lane, tenant string) string {
	return controlSubjectRoot + instance + mqtt5QueueSegment + lane.String() + "." + tenant + ".pending"
}

// MQTT5WorkerBucket is the handoff workers' heartbeat bucket for one activation generation.
func MQTT5WorkerBucket(instance, generation string) string {
	return instance + "_mqtt5-workers-g" + generation
}

// MQTT5WorkerHeartbeatSubject is where one handoff worker writes its heartbeat: its own key under
// the bucket's "workers." prefix. worker must be a single subject token.
func MQTT5WorkerHeartbeatSubject(instance, generation, worker string) string {
	return "$KV." + MQTT5WorkerBucket(instance, generation) + ".workers." + worker
}

// MQTT5WorkerHeartbeatGrant is the worker login's whole write grant into the heartbeat bucket:
// exactly one-token keys under "workers.", nothing else of the bucket's subject space.
func MQTT5WorkerHeartbeatGrant(instance, generation string) string {
	return MQTT5WorkerHeartbeatSubject(instance, generation, "*")
}

// MQTT5QueueRoot is every queue subject of one lane: "$DC.{instance}.mqtt5q.{lane}.>".
func MQTT5QueueRoot(instance string, lane MQTT5Lane) string {
	return controlSubjectRoot + instance + mqtt5QueueSegment + lane.String() + ".>"
}

// MQTT5QueueTenantFilter addresses one tenant's records in one lane, for a tenant-scoped purge.
func MQTT5QueueTenantFilter(instance string, lane MQTT5Lane, tenant string) string {
	return controlSubjectRoot + instance + mqtt5QueueSegment + lane.String() + "." + tenant + ".>"
}

type mqtt5Route struct {
	pattern string
	lane    MQTT5Lane
}

func mqtt5Routes(instance string) []mqtt5Route {
	return []mqtt5Route{
		{DeviceEventsWildcard(instance), MQTT5LaneEvents},
		{GatewayEventsWildcard(instance), MQTT5LaneEvents},
		{DeviceScopedSubject(instance, "*", SubjectCommandResponses, "*"), MQTT5LaneResponses},
		{DeviceScopedSubject(instance, "*", SubjectDeviceReports, "*"), MQTT5LaneReports},
		{DeviceUplinkWildcard(instance), MQTT5LaneRawUplinks},
	}
}

// MQTT5QueueTarget is where an accepted QoS 1 publish is appended.
type MQTT5QueueTarget struct {
	Lane    MQTT5Lane
	Stream  string
	Subject string
}

// MQTT5QueueFor maps an enabled device route to its Preview queue. A subject outside every
// enabled route has no queue, which the listener answers as Not authorized. Raw uplinks have a
// lane of their own and are enabled only with rawUplinks.
func MQTT5QueueFor(instance, generation, subject string, rawUplinks bool) (MQTT5QueueTarget, bool) {
	rest, ok := strings.CutPrefix(subject, instance+".")
	if !ok {
		return MQTT5QueueTarget{}, false
	}
	for _, r := range mqtt5Routes(instance) {
		if r.lane == MQTT5LaneRawUplinks && !rawUplinks {
			continue
		}
		if storeSubjectMatches(r.pattern, subject) {
			return MQTT5QueueTarget{Lane: r.lane, Stream: MQTT5QueueStream(instance, generation, r.lane),
				Subject: controlSubjectRoot + instance + mqtt5QueueSegment + r.lane.String() + "." + rest}, true
		}
	}
	return MQTT5QueueTarget{}, false
}

// MQTT5QueueOriginal reverses MQTT5QueueFor: the device subject a queue record was published to.
func MQTT5QueueOriginal(instance string, lane MQTT5Lane, queueSubject string) (string, bool) {
	rest, ok := strings.CutPrefix(queueSubject, controlSubjectRoot+instance+mqtt5QueueSegment+lane.String()+".")
	if !ok || rest == "" {
		return "", false
	}
	return instance + "." + rest, true
}

// MQTT5QueuePublishSubjects is one lane's queue-side forms of its device routes: the listener's
// publish grant, so the broker refuses a queue subject that is not the image of a device route.
func MQTT5QueuePublishSubjects(instance string, lane MQTT5Lane) []string {
	var out []string
	for _, r := range mqtt5Routes(instance) {
		if r.lane == lane {
			rest := strings.TrimPrefix(r.pattern, instance+".")
			out = append(out, controlSubjectRoot+instance+mqtt5QueueSegment+lane.String()+"."+rest)
		}
	}
	return out
}

// MQTT5QueueMinPublishSubject is the shortest device subject any route of the lane admits (every
// "*" a single character). A publish costs at least that much on top of framing.
func MQTT5QueueMinPublishSubject(instance string, lane MQTT5Lane) int {
	shortest := -1
	for _, r := range mqtt5Routes(instance) {
		if r.lane != lane {
			continue
		}
		n := len(strings.ReplaceAll(r.pattern, "*", "x"))
		if shortest < 0 || n < shortest {
			shortest = n
		}
	}
	return shortest
}

// MQTT5QueueLimits bounds one lane's queue. Both caps are required: an unbounded work queue would
// turn a reader outage into broker disk exhaustion for every other stream.
type MQTT5QueueLimits struct {
	MaxBytes int64
	MaxMsgs  int64
	Replicas int
}

// The default per-lane caps, and the heartbeat bucket's. dcctl reserves four lanes of
// MQTT5DefaultQueueMaxBytes plus the bucket on each broker server beside the platform streams.
const (
	MQTT5DefaultQueueMaxBytes int64 = 64 << 20
	MQTT5DefaultQueueMaxMsgs  int64 = 100_000
	// A tenant can hold at most 32 packets of at most 1 MiB plus headers in
	// each 64 MiB default lane, even while no worker can settle its records.
	MQTT5TenantQueueMaxMsgs   int64 = 32
	MQTT5QueueDuplicateWindow       = 2 * time.Minute
	MQTT5WorkerBucketMaxBytes int64 = 1 << 20
)

// MQTT5QueueConfig is the one stream configuration the Preview accepts for a lane.
func MQTT5QueueConfig(instance, generation string, lane MQTT5Lane, limits MQTT5QueueLimits) *nats.StreamConfig {
	return &nats.StreamConfig{
		Name:                 MQTT5QueueStream(instance, generation, lane),
		Subjects:             []string{MQTT5QueueRoot(instance, lane)},
		Retention:            nats.WorkQueuePolicy,
		Storage:              nats.FileStorage,
		Discard:              nats.DiscardNew,
		MaxBytes:             limits.MaxBytes,
		MaxMsgs:              limits.MaxMsgs,
		MaxMsgsPerSubject:    MQTT5TenantQueueMaxMsgs,
		DiscardNewPerSubject: true,
		Duplicates:           MQTT5QueueDuplicateWindow,
		Replicas:             max(1, limits.Replicas),
		DenyDelete:           true,
		Description:          "MQTT 5 Preview accepted QoS 1 " + lane.String() + " awaiting platform handoff",
		Metadata:             map[string]string{mqtt5QueueOwnerKey: instance, mqtt5QueueGenerationKey: generation},
	}
}

// MQTT5QueueReaderConfig is the lane's one reader: unfiltered, explicit ACK, from the first
// retained record, never giving up on one. It sets no replica count of its own, so it always has
// its queue's: raising the queue's replicas raises the reader's with it (the pinned broker refuses
// an explicit consumer scale-up until the stream's new peers have joined).
func MQTT5QueueReaderConfig(instance, generation string, lane MQTT5Lane) *nats.ConsumerConfig {
	return &nats.ConsumerConfig{
		Durable:       MQTT5QueueDurable(instance, generation, lane),
		DeliverPolicy: nats.DeliverAllPolicy,
		AckPolicy:     nats.AckExplicitPolicy,
		MaxDeliver:    -1,
		Description:   "MQTT 5 Preview " + lane.String() + " handoff",
	}
}

var errMQTT5Queue = errors.New("MQTT 5 Preview queue does not hold the durable-acceptance contract")

// CheckMQTT5QueueConfig refuses any drift that could let the broker remove or replace an
// accepted record before a reader ACKs it.
func CheckMQTT5QueueConfig(instance, generation string, lane MQTT5Lane, cfg nats.StreamConfig) error {
	bad := func(what string) error {
		return fmt.Errorf("%w: stream %s %s", errMQTT5Queue, cfg.Name, what)
	}
	switch {
	case cfg.Name != MQTT5QueueStream(instance, generation, lane):
		return bad("has the wrong stream name")
	case cfg.Metadata[mqtt5QueueOwnerKey] != instance || cfg.Metadata[mqtt5QueueGenerationKey] != generation:
		return bad("is not owned by this instance's activation generation")
	case cfg.Retention != nats.WorkQueuePolicy:
		return bad("is not a work queue")
	case cfg.Storage != nats.FileStorage:
		return bad("is not file-backed")
	case cfg.Discard != nats.DiscardNew:
		return bad("does not refuse new records when full")
	case cfg.MaxBytes <= 0 || cfg.MaxMsgs <= 0:
		return bad("is not bounded")
	case cfg.MaxAge != 0:
		return bad("expires records by age")
	case cfg.MaxMsgsPerSubject > 0 && !cfg.DiscardNewPerSubject:
		return bad("evicts records per subject")
	case cfg.DiscardNewPerSubject && cfg.MaxMsgsPerSubject != MQTT5TenantQueueMaxMsgs:
		return bad("does not enforce the tenant record limit")
	case cfg.NoAck:
		return bad("suppresses publish acknowledgements")
	case cfg.AllowMsgTTL || cfg.SubjectDeleteMarkerTTL != 0:
		return bad("allows per-message TTLs")
	case cfg.AllowRollup:
		return bad("allows rollups")
	case !cfg.DenyDelete:
		return bad("allows single-record deletes")
	case cfg.Sealed || cfg.Mirror != nil || len(cfg.Sources) != 0 || cfg.SubjectTransform != nil || cfg.RePublish != nil:
		return bad("is not a plain writable stream")
	case !slices.Equal(cfg.Subjects, []string{MQTT5QueueRoot(instance, lane)}):
		return bad("captures the wrong subjects")
	}
	switch cfg.Metadata[mqtt5QueueSealKey] {
	case "", mqtt5SealSealing, mqtt5SealSealed:
		return nil
	}
	return bad("carries an unknown seal mark")
}

// CheckMQTT5QueueAdmission requires the upgraded queue shape before a listener
// can issue QoS 1 PUBACKs. A staged v1.15 queue lacks the per-tenant bound.
func CheckMQTT5QueueAdmission(instance, generation string, lane MQTT5Lane, cfg nats.StreamConfig) error {
	if err := CheckMQTT5QueueConfig(instance, generation, lane, cfg); err != nil {
		return err
	}
	if !cfg.DiscardNewPerSubject || cfg.Duplicates < MQTT5QueueDuplicateWindow ||
		cfg.Metadata[mqtt5QueueSealKey] != mqtt5SealSealed {
		return fmt.Errorf("%w: stream %s is not sealed for bounded, deduplicated admission", errMQTT5Queue, cfg.Name)
	}
	// The provisioner sets no per-record cap. One added by hand could sit below the packet
	// size the listener advertises, and a legal PUBLISH would then reach an append the broker
	// refuses on size, which reads as an ambiguous failure rather than a quota.
	if cfg.MaxMsgSize > 0 {
		return fmt.Errorf("%w: stream %s caps the record size", errMQTT5Queue, cfg.Name)
	}
	return nil
}

func mqtt5ReaderConforms(name string, got nats.ConsumerConfig) bool {
	return got.Durable == name && got.DeliverSubject == "" &&
		got.FilterSubject == "" && len(got.FilterSubjects) == 0 &&
		got.DeliverPolicy == nats.DeliverAllPolicy && got.AckPolicy == nats.AckExplicitPolicy &&
		got.MaxDeliver == -1 && !got.HeadersOnly &&
		// An inactivity threshold lets the broker delete the durable after an idle period.
		got.InactiveThreshold == 0
}

// growMQTT5QueueCaps raises existing queue caps and replicas to the configured minimums.
//
// 🔴 A CAP IS NEVER LOWERED IN PLACE. Every record in this queue is an uplink a device holds a
// success PUBACK for, so nothing the provisioner does may depend on how the broker enforces a cap
// below what the stream already holds: the pinned broker keeps the excess and refuses every new
// record until a reader catches up (a full queue the listener did not size for), and a limits
// stream would evict its oldest records. A lower configured cap leaves the queue as it is; smaller
// caps apply to the next, drained generation.
func growMQTT5QueueCaps(have nats.StreamConfig, limits MQTT5QueueLimits) (nats.StreamConfig, bool) {
	grown := have
	grown.MaxBytes = max(have.MaxBytes, limits.MaxBytes)
	grown.MaxMsgs = max(have.MaxMsgs, limits.MaxMsgs)
	replicasRaised, _ := applyStreamReplicas(&grown, limits.Replicas)
	return grown, replicasRaised || grown.MaxBytes != have.MaxBytes || grown.MaxMsgs != have.MaxMsgs
}
