// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
// One queue per existing handoff lane. The device's subject is carried, reversibly, in the queue
// subject, behind a tenant token a tenant-filtered purge can address:
//
//	{instance}.{tenant}.devices.{device}.events  →  $DC.{instance}.mqtt5q.events.{tenant}.devices.{device}.events

// MQTT5Lane is one of the Preview's QoS 1 handoff lanes.
type MQTT5Lane int

const (
	MQTT5LaneEvents MQTT5Lane = iota
	MQTT5LaneResponses
	MQTT5LaneReports
	MQTT5LaneCount
)

var mqtt5LaneNames = [MQTT5LaneCount]string{"events", "responses", "reports"}

func (l MQTT5Lane) String() string {
	if l < 0 || l >= MQTT5LaneCount {
		return "invalid"
	}
	return mqtt5LaneNames[l]
}

// MQTT5Lanes lists every lane in order.
func MQTT5Lanes() []MQTT5Lane {
	return []MQTT5Lane{MQTT5LaneEvents, MQTT5LaneResponses, MQTT5LaneReports}
}

const (
	mqtt5QueueSegment = ".mqtt5q."
	// mqtt5QueueOwnerKey marks a queue as provisioned for one instance, as the fail-closed store's
	// owner key does: a stream of the same name made by something else is not this contract.
	mqtt5QueueOwnerKey = "io.devicechain.mqtt5-queue.owner"

	MQTT5HeaderOrigin            = "Devicechain-Mqtt5-Origin"
	MQTT5HeaderQoS               = "Devicechain-Mqtt5-Qos"
	MQTT5HeaderProperties        = "Devicechain-Mqtt5-Properties"
	MQTT5HeaderSubject           = "Devicechain-Mqtt5-Subject"
	MQTT5HeaderAppendTime        = "Devicechain-Mqtt5-Append-Time"
	MQTT5HeaderTenantIncarnation = "Devicechain-Mqtt5-Tenant-Incarnation"
)

// MQTT5HandoffHealthSubject is answered only by workers using this handoff protocol.
func MQTT5HandoffHealthSubject(instance string) string {
	return controlSubjectRoot + instance + ".mqtt5-handoff-health.v1"
}

// MQTT5HandoffMode binds a health reply to the listener's enabled routes.
func MQTT5HandoffMode(rawUplinks bool) string {
	if rawUplinks {
		return "raw-uplinks"
	}
	return "events-only"
}

// MQTT5QueueDedupID names one accepted record across reader deletion, replay and pod restart.
func MQTT5QueueDedupID(tenant string, incarnation time.Time, lane MQTT5Lane, seq uint64) string {
	return fmt.Sprintf("mqtt5:%s:%d:%s:%d", tenant, incarnation.UnixNano(), lane, seq)
}

// MQTT5QueueStream is the lane's JetStream stream name.
func MQTT5QueueStream(instance string, lane MQTT5Lane) string {
	return StreamName(instance, "mqtt5q-"+lane.String())
}

// MQTT5QueueDurable is the lane's reader durable. An epoch binds its ACK subject to one stream
// incarnation, including when a replacement stream reuses the original stream sequences.
func MQTT5QueueDurable(instance string, lane MQTT5Lane, epoch ...time.Time) string {
	name := sanitizeName(instance + "_mqtt5q-" + lane.String() + "-handoff")
	if len(epoch) != 0 {
		name = fmt.Sprintf("%s-%x", name, epoch[0].UnixNano())
	}
	return name
}

// MQTT5QueueRoot is every queue subject of one lane: "$DC.{instance}.mqtt5q.{lane}.>".
func MQTT5QueueRoot(instance string, lane MQTT5Lane) string {
	return controlSubjectRoot + instance + mqtt5QueueSegment + lane.String() + ".>"
}

// MQTT5QueueTenantFilter addresses one tenant's records in one lane, for a tenant-scoped purge.
func MQTT5QueueTenantFilter(instance string, lane MQTT5Lane, tenant string) string {
	return controlSubjectRoot + instance + mqtt5QueueSegment + lane.String() + "." + tenant + ".>"
}

// MQTT5QueueAllSubjects is every Preview queue subject of the instance, for broker ACL denials.
func MQTT5QueueAllSubjects(instance string) string {
	return controlSubjectRoot + instance + strings.TrimSuffix(mqtt5QueueSegment, ".") + ".>"
}

type mqtt5Route struct {
	pattern string
	lane    MQTT5Lane
}

func mqtt5Routes(instance string, rawUplinks bool) []mqtt5Route {
	routes := []mqtt5Route{
		{DeviceEventsWildcard(instance), MQTT5LaneEvents},
		{GatewayEventsWildcard(instance), MQTT5LaneEvents},
		{DeviceScopedSubject(instance, "*", SubjectCommandResponses, "*"), MQTT5LaneResponses},
		{DeviceScopedSubject(instance, "*", SubjectDeviceReports, "*"), MQTT5LaneReports},
	}
	if rawUplinks {
		routes = append(routes, mqtt5Route{DeviceUplinkWildcard(instance), MQTT5LaneEvents})
	}
	return routes
}

// MQTT5QueueTarget is where an accepted QoS 1 publish is appended.
type MQTT5QueueTarget struct {
	Lane    MQTT5Lane
	Stream  string
	Subject string
}

// MQTT5QueueFor maps an enabled device route to its Preview queue. A subject outside every
// enabled route has no queue, which the listener answers as Not authorized.
func MQTT5QueueFor(instance, subject string, rawUplinks bool) (MQTT5QueueTarget, bool) {
	rest, ok := strings.CutPrefix(subject, instance+".")
	if !ok {
		return MQTT5QueueTarget{}, false
	}
	for _, r := range mqtt5Routes(instance, rawUplinks) {
		if storeSubjectMatches(r.pattern, subject) {
			return MQTT5QueueTarget{Lane: r.lane, Stream: MQTT5QueueStream(instance, r.lane),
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

// MQTT5QueuePublishSubjects are the queue-side forms of every enabled route — the listener's
// publish grant for QoS 1, one pattern per route, so the broker refuses a queue subject that is
// not the image of an enabled device route.
func MQTT5QueuePublishSubjects(instance string, rawUplinks bool) []string {
	var out []string
	for _, r := range mqtt5Routes(instance, rawUplinks) {
		rest := strings.TrimPrefix(r.pattern, instance+".")
		out = append(out, controlSubjectRoot+instance+mqtt5QueueSegment+r.lane.String()+"."+rest)
	}
	return out
}

// MQTT5QueueMinPublishSubject is the shortest device subject any enabled route of the lane
// admits (every "*" a single character). A publish costs at least that much on top of framing.
func MQTT5QueueMinPublishSubject(instance string, lane MQTT5Lane, rawUplinks bool) int {
	shortest := -1
	for _, r := range mqtt5Routes(instance, rawUplinks) {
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

// MQTT5QueueConfig is the one stream configuration the Preview accepts for a lane.
func MQTT5QueueConfig(instance string, lane MQTT5Lane, limits MQTT5QueueLimits) *nats.StreamConfig {
	return &nats.StreamConfig{
		Name:        MQTT5QueueStream(instance, lane),
		Subjects:    []string{MQTT5QueueRoot(instance, lane)},
		Retention:   nats.WorkQueuePolicy,
		Storage:     nats.FileStorage,
		Discard:     nats.DiscardNew,
		MaxBytes:    limits.MaxBytes,
		MaxMsgs:     limits.MaxMsgs,
		Replicas:    max(1, limits.Replicas),
		DenyDelete:  true,
		Description: "MQTT 5 Preview accepted QoS 1 " + lane.String() + " awaiting platform handoff",
		Metadata:    map[string]string{mqtt5QueueOwnerKey: instance},
	}
}

// MQTT5QueueReaderConfig is the lane's one reader: unfiltered, explicit ACK, from the first
// retained record, never giving up on one.
func MQTT5QueueReaderConfig(instance string, lane MQTT5Lane, replicas int, epoch ...time.Time) *nats.ConsumerConfig {
	return &nats.ConsumerConfig{
		Durable:       MQTT5QueueDurable(instance, lane, epoch...),
		DeliverPolicy: nats.DeliverAllPolicy,
		AckPolicy:     nats.AckExplicitPolicy,
		MaxDeliver:    -1,
		Replicas:      max(1, replicas),
		Description:   "MQTT 5 Preview " + lane.String() + " handoff",
	}
}

var errMQTT5Queue = errors.New("MQTT 5 Preview queue does not hold the durable-acceptance contract")

// checkMQTT5QueueConfig refuses any drift that could let the broker remove or replace an
// accepted record before a reader ACKs it.
func checkMQTT5QueueConfig(instance string, lane MQTT5Lane, cfg nats.StreamConfig) error {
	bad := func(what string) error {
		return fmt.Errorf("%w: stream %s %s", errMQTT5Queue, cfg.Name, what)
	}
	switch {
	case cfg.Metadata[mqtt5QueueOwnerKey] != instance:
		return bad("is not owned by this instance")
	case cfg.Retention != nats.WorkQueuePolicy:
		return bad("is not a work queue")
	case cfg.Storage != nats.FileStorage:
		return bad("is not file-backed")
	case cfg.Discard != nats.DiscardNew || cfg.DiscardNewPerSubject:
		return bad("does not refuse new records when full")
	case cfg.MaxBytes <= 0 || cfg.MaxMsgs <= 0:
		return bad("is not bounded")
	case cfg.MaxAge != 0:
		return bad("expires records by age")
	case cfg.MaxMsgsPerSubject > 0:
		return bad("evicts records per subject")
	case cfg.AllowMsgTTL || cfg.SubjectDeleteMarkerTTL != 0:
		return bad("allows per-message TTLs")
	case cfg.AllowRollup:
		return bad("allows rollups")
	case !cfg.DenyDelete:
		return bad("allows single-record deletes")
	case cfg.Sealed || cfg.Mirror != nil || len(cfg.Sources) != 0 || cfg.SubjectTransform != nil:
		return bad("is not a plain writable stream")
	case !slices.Equal(cfg.Subjects, []string{MQTT5QueueRoot(instance, lane)}):
		return bad("captures the wrong subjects")
	}
	return nil
}

// MQTT5QueueState is one lane's sample: the stream incarnation the listener checked and the
// capacity it had left.
type MQTT5QueueState struct {
	Stream        string
	Created       time.Time
	LastSequence  uint64
	Bytes         int64 // free bytes
	Messages      int64 // free message slots
	MinPublishLen int   // smallest charge a valid publish on this lane can have
}

// MQTT5Queues is the listener's sample of every lane.
type MQTT5Queues struct {
	Lanes [MQTT5LaneCount]MQTT5QueueState
}

// ReadMQTT5Queues checks every lane's queue against the contract and samples its capacity. Any
// missing or drifted queue is an error: the listener does not admit a session whose QoS 1
// publishes it could not accept durably.
func ReadMQTT5Queues(ctx context.Context, js nats.JetStreamContext, instance string, rawUplinks bool, replicas ...int) (MQTT5Queues, error) {
	var out MQTT5Queues
	for _, lane := range MQTT5Lanes() {
		state, err := ReadMQTT5Queue(ctx, js, instance, lane, rawUplinks, replicas...)
		if err != nil {
			return MQTT5Queues{}, err
		}
		out.Lanes[lane] = state
	}
	return out, nil
}

// ReadMQTT5Queue verifies one lane, including the creation identity and last committed sequence.
func ReadMQTT5Queue(ctx context.Context, js nats.JetStreamContext, instance string, lane MQTT5Lane, rawUplinks bool, replicas ...int) (MQTT5QueueState, error) {
	info, err := js.StreamInfo(MQTT5QueueStream(instance, lane), nats.Context(ctx))
	if err != nil {
		return MQTT5QueueState{}, fmt.Errorf("checking MQTT 5 Preview %s queue: %w", lane, err)
	}
	if err := checkMQTT5QueueConfig(instance, lane, info.Config); err != nil {
		return MQTT5QueueState{}, err
	}
	if err := checkMQTT5Replicas(info.Config, replicas); err != nil {
		return MQTT5QueueState{}, err
	}
	if info.Created.IsZero() {
		return MQTT5QueueState{}, fmt.Errorf("%w: stream %s has no creation identity", errMQTT5Queue, info.Config.Name)
	}
	return MQTT5QueueState{
		Stream:        info.Config.Name,
		Created:       info.Created,
		LastSequence:  info.State.LastSeq,
		Bytes:         max(0, info.Config.MaxBytes-int64(info.State.Bytes)),
		Messages:      max(0, info.Config.MaxMsgs-int64(info.State.Msgs)),
		MinPublishLen: MQTT5QueueMinPublishSubject(instance, lane, rawUplinks),
	}, nil
}

// EnsureMQTT5Queues provisions every lane's queue and its reader. An existing queue is checked,
// never converted: the broker refuses a retention change in place, and a drifted queue may hold
// accepted records, so it is an error for an operator to resolve rather than something to replace.
// An absent or drifted reader IS replaced: on a work queue that loses nothing, and the new reader
// starts from every retained record.
func EnsureMQTT5Queues(ctx context.Context, js nats.JetStreamContext, instance string, limits MQTT5QueueLimits) error {
	for _, lane := range MQTT5Lanes() {
		if _, err := EnsureMQTT5Queue(ctx, js, instance, lane, limits); err != nil {
			return err
		}
	}
	return nil
}

// EnsureMQTT5Queue reconciles one lane so it can recover independently of the other lanes.
func EnsureMQTT5Queue(ctx context.Context, js nats.JetStreamContext, instance string, lane MQTT5Lane, limits MQTT5QueueLimits) (*nats.StreamInfo, error) {
	if limits.MaxBytes <= 0 || limits.MaxMsgs <= 0 {
		return nil, fmt.Errorf("%w: both queue caps must be set", errMQTT5Queue)
	}
	opt := nats.Context(ctx)
	want := MQTT5QueueConfig(instance, lane, limits)
	info, err := js.StreamInfo(want.Name, opt)
	if errors.Is(err, nats.ErrStreamNotFound) {
		info, err = js.AddStream(want, opt)
		if errors.Is(err, nats.ErrStreamNameAlreadyInUse) {
			info, err = js.StreamInfo(want.Name, opt)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("provisioning MQTT 5 Preview %s queue: %w", lane, err)
	}
	return reconcileMQTT5Queue(ctx, js, instance, lane, info, limits)
}

func reconcileMQTT5Queue(ctx context.Context, js nats.JetStreamContext, instance string, lane MQTT5Lane, info *nats.StreamInfo, limits MQTT5QueueLimits) (*nats.StreamInfo, error) {
	if err := checkMQTT5QueueConfig(instance, lane, info.Config); err != nil {
		return nil, err
	}
	if grown, ok := growMQTT5QueueCaps(info.Config, limits); ok {
		var err error
		if info, err = js.UpdateStream(&grown, nats.Context(ctx)); err != nil {
			return nil, fmt.Errorf("raising MQTT 5 Preview %s queue limits: %w", lane, err)
		}
		if err := checkMQTT5QueueConfig(instance, lane, info.Config); err != nil {
			return nil, err
		}
	}
	return info, ensureMQTT5QueueReader(ctx, js, instance, lane, info)
}

// growMQTT5QueueCaps raises existing queue caps and replicas to the configured minimums.
//
// 🔴 A CAP IS NEVER LOWERED IN PLACE. Every record in this queue is an uplink a device holds a
// success PUBACK for, so nothing the provisioner does may depend on how the broker enforces a cap
// below what the stream already holds: the pinned broker keeps the excess and refuses every new
// record until a reader catches up (a full queue the listener did not size for), and a limits
// stream would evict its oldest records. A lower configured cap leaves the queue as it is; an
// operator who needs the space back drains the queue (drain mode, AdoptMQTT5Queue), deletes it,
// and lets the provisioner create it again.
func growMQTT5QueueCaps(have nats.StreamConfig, limits MQTT5QueueLimits) (nats.StreamConfig, bool) {
	grown := have
	grown.MaxBytes = max(have.MaxBytes, limits.MaxBytes)
	grown.MaxMsgs = max(have.MaxMsgs, limits.MaxMsgs)
	replicasRaised, _ := applyStreamReplicas(&grown, limits.Replicas)
	return grown, replicasRaised || grown.MaxBytes != have.MaxBytes || grown.MaxMsgs != have.MaxMsgs
}

// AdoptMQTT5Queue is the drain-mode counterpart of EnsureMQTT5Queue: it never creates a queue. An
// absent queue has nothing to hand off (found is false); an existing one must still hold the
// contract, and gets its reader back if it lost it, so its retained records can be drained after
// the Preview listener is turned off.
func AdoptMQTT5Queue(ctx context.Context, js nats.JetStreamContext, instance string, lane MQTT5Lane, replicas ...int) (found bool, err error) {
	info, err := js.StreamInfo(MQTT5QueueStream(instance, lane), nats.Context(ctx))
	if errors.Is(err, nats.ErrStreamNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking MQTT 5 Preview %s queue: %w", lane, err)
	}
	var limits MQTT5QueueLimits
	if len(replicas) > 0 {
		limits.Replicas = replicas[0]
	}
	_, err = reconcileMQTT5Queue(ctx, js, instance, lane, info, limits)
	return true, err
}

// The default per-lane caps. The chart's mqtt5Preview.queues values override them, and dcctl
// reserves three lanes of maxBytes on each broker server beside the platform streams.
const (
	MQTT5DefaultQueueMaxBytes int64 = 64 << 20
	MQTT5DefaultQueueMaxMsgs  int64 = 100_000
)

// MQTT5HandoffLimits requires the configured replication even while an HA rollout is in progress.
func (nmgr *NatsManager) MQTT5HandoffLimits() MQTT5QueueLimits {
	return MQTT5QueueLimits{MaxBytes: MQTT5DefaultQueueMaxBytes, MaxMsgs: MQTT5DefaultQueueMaxMsgs, Replicas: nmgr.desiredStreamReplicas()}
}

func mqtt5ReaderConforms(name string, got nats.ConsumerConfig) bool {
	return got.Durable == name && got.DeliverSubject == "" &&
		got.FilterSubject == "" && len(got.FilterSubjects) == 0 &&
		got.DeliverPolicy == nats.DeliverAllPolicy && got.AckPolicy == nats.AckExplicitPolicy &&
		got.MaxDeliver == -1 && !got.HeadersOnly
}

func checkMQTT5Replicas(cfg nats.StreamConfig, replicas []int) error {
	if actual := max(1, cfg.Replicas); len(replicas) > 0 && actual < replicas[0] {
		return fmt.Errorf("%w: stream %s has %d replicas, requires %d", errMQTT5Queue, cfg.Name, actual, replicas[0])
	}
	return nil
}

// CheckMQTT5QueueReader verifies a lane and returns its stream and reader incarnations.
func CheckMQTT5QueueReader(ctx context.Context, js nats.JetStreamContext, instance string, lane MQTT5Lane, replicas ...int) (time.Time, time.Time, error) {
	stream := MQTT5QueueStream(instance, lane)
	info, err := js.StreamInfo(stream, nats.Context(ctx))
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if err := checkMQTT5QueueConfig(instance, lane, info.Config); err != nil {
		return time.Time{}, time.Time{}, err
	}
	if err := checkMQTT5Replicas(info.Config, replicas); err != nil {
		return time.Time{}, time.Time{}, err
	}
	durable := MQTT5QueueDurable(instance, lane, info.Created)
	reader, err := js.ConsumerInfo(stream, durable, nats.Context(ctx))
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if !mqtt5ReaderConforms(durable, reader.Config) || info.Created.IsZero() || reader.Created.IsZero() {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid reader for %s", errMQTT5Queue, stream)
	}
	return info.Created, reader.Created, nil
}

func ensureMQTT5QueueReader(ctx context.Context, js nats.JetStreamContext, instance string, lane MQTT5Lane, info *nats.StreamInfo) error {
	opt := nats.Context(ctx)
	stream := info.Config.Name
	if info.Created.IsZero() {
		return fmt.Errorf("%w: stream %s has no creation identity", errMQTT5Queue, stream)
	}
	want := MQTT5QueueReaderConfig(instance, lane, info.Config.Replicas, info.Created)
	name := want.Durable
	ci, err := js.ConsumerInfo(stream, name, opt)
	if errors.Is(err, nats.ErrConsumerNotFound) {
		// Migrate the fixed-name reader of an earlier Preview build. WorkQueue retention
		// keeps its in-flight and unread records when the reader is replaced.
		name = MQTT5QueueDurable(instance, lane)
		ci, err = js.ConsumerInfo(stream, name, opt)
	}
	switch {
	case err == nil && ci.Config.HeadersOnly:
		return fmt.Errorf("%w: reader for %s delivers headers only", errMQTT5Queue, stream)
	case err == nil && mqtt5ReaderConforms(want.Durable, ci.Config):
		if consumerReplicas(ci, info.Config.Replicas) >= want.Replicas {
			return nil
		}
		updated := ci.Config
		updated.Replicas = want.Replicas
		_, err := js.UpdateConsumer(stream, &updated, opt)
		return err
	case err == nil:
		if err := js.DeleteConsumer(stream, name, opt); err != nil && !errors.Is(err, nats.ErrConsumerNotFound) {
			return fmt.Errorf("replacing drifted MQTT 5 Preview %s reader: %w", lane, err)
		}
	case !errors.Is(err, nats.ErrConsumerNotFound):
		return fmt.Errorf("checking MQTT 5 Preview %s reader: %w", lane, err)
	}
	if _, err := js.AddConsumer(stream, want, opt); err != nil {
		return fmt.Errorf("creating MQTT 5 Preview %s reader: %w", lane, err)
	}
	return nil
}
