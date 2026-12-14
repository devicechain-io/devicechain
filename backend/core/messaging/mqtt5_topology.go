// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
)

// THE MQTT 5 PREVIEW TOPOLOGY: four work queues, one reader each, and the workers' heartbeat
// bucket, all in the MQTT5_PREVIEW account and all named for one activation generation.
//
// 🔴 ONLY THE BROKER-ADMIN HOOK CREATES IT, AND IT NEVER RE-CREATES WHAT WENT MISSING. A queue
// holds uplinks devices hold a success PUBACK for. If one disappears, its records are gone, and
// an empty replacement under the same name would let the listener carry on acknowledging as if
// nothing happened. So a missing queue or reader of a generation that was completed is an
// INCIDENT: the reconcile changes nothing, names what is missing and fails, and admission stays
// suspended until an operator resolves it (disable and drain, then a new generation).
//
// 🔑 HOW A RUN KNOWS A GENERATION COMPLETED. The heartbeat bucket is the generation's SEAL: the
// listener cannot become ready without worker heartbeats in it, so nothing is accepted before it
// exists. The seal is also recorded on the queues themselves, in their metadata, in this order:
//
//  1. every queue and reader is created;
//  2. every queue is marked "sealing";
//  3. the bucket is created;
//  4. every queue is marked "sealed".
//
// So the bucket can be lost without the evidence that it existed. A run that finds no bucket:
//
//   - and any queue marked "sealed", or any queue that has held a record (last sequence > 0): the
//     generation completed and lost its seal. INCIDENT, records or not.
//   - and any queue marked "sealing" with any queue or reader missing: the generation reached the
//     step before accepting, and what is missing cannot vouch that it held nothing. INCIDENT.
//   - and every queue and reader present, none "sealed", none ever holding a record: a run
//     interrupted at or just after step 3. Finishing it hides nothing, because no queue of the
//     generation has ever held a record, and every queue it ever had is there to say so.
//   - and no mark anywhere: a first activation, or one interrupted before step 2. It creates what
//     is missing beside queues that have never held a record.
//
// 🔴 WHAT THIS CANNOT SEE: a generation whose bucket AND every queue are gone looks exactly like a
// generation that was never created, so it is created. Nothing the runtime logins or the hook's
// login can do removes a queue (none holds a delete grant); that takes the broker's own operator or
// the loss of the JetStream store, and either is an incident the platform's streams share.
//
// What an existing generation's run DOES change, and only upward: queue byte and message caps,
// and queue and bucket replicas (each reader inherits its queue's). It never lowers a cap, never
// converts a drifted queue or bucket and never replaces a drifted reader; each of those is an error
// for an operator.

// ErrMQTT5TopologyIncident is a completed generation that has lost part of its topology.
var ErrMQTT5TopologyIncident = errors.New("MQTT 5 Preview topology incident")

// MQTT5WorkerHeartbeatTTL is how long a worker's heartbeat key lives without renewal.
const MQTT5WorkerHeartbeatTTL = 6 * time.Second

// MQTT5WorkerBucketConfig is the heartbeat bucket's stream: a key-value bucket keeping one value
// per worker key, each expiring on its own. It is spelled as the stream nats.go's CreateKeyValue
// would make, because the hook creates it through the named stream service alone: CreateKeyValue
// first asks for the account's JetStream info, which MQTT5_OPS is deliberately not exported.
//
// 🔴 EXCEPT THAT IT REFUSES ROLLUPS AND PURGES. A key-value purge is no API call: it is an ordinary
// publish to the key's subject carrying a "Nats-Rollup" header, and "Nats-Rollup: all" removes every
// value in the stream. Subject permissions cannot see headers, so a login allowed to write any key
// could wipe every worker's heartbeat. With rollups off and purges denied, the stream refuses such a
// publish outright ("rollup not permitted"), and a published value can only ever replace the one
// value its own key holds. Both are one-way on the pinned broker: purges cannot be re-allowed in an
// update, and rollups cannot be allowed while purges are denied.
func MQTT5WorkerBucketConfig(instance, generation string, replicas int) *nats.StreamConfig {
	bucket := MQTT5WorkerBucket(instance, generation)
	return &nats.StreamConfig{
		Name:              KvStreamName(bucket),
		Description:       "MQTT 5 Preview handoff worker heartbeats",
		Subjects:          []string{"$KV." + bucket + ".>"},
		Retention:         nats.LimitsPolicy,
		MaxMsgsPerSubject: 1,
		MaxBytes:          MQTT5WorkerBucketMaxBytes,
		MaxAge:            MQTT5WorkerHeartbeatTTL,
		MaxMsgSize:        -1,
		MaxMsgs:           -1,
		MaxConsumers:      -1,
		Storage:           nats.FileStorage,
		Replicas:          max(1, replicas),
		Discard:           nats.DiscardNew,
		AllowRollup:       false,
		DenyDelete:        true,
		DenyPurge:         true,
		AllowDirect:       true,
		Duplicates:        MQTT5WorkerHeartbeatTTL,
	}
}

// checkMQTT5WorkerBucket refuses any drift that could stop heartbeats from being written or kept,
// or let a runtime login remove them.
func checkMQTT5WorkerBucket(instance, generation string, cfg nats.StreamConfig) error {
	bucket := MQTT5WorkerBucket(instance, generation)
	bad := func(what string) error {
		return fmt.Errorf("%w: heartbeat bucket %s %s", errMQTT5Queue, bucket, what)
	}
	switch {
	case !slices.Equal(cfg.Subjects, []string{"$KV." + bucket + ".>"}):
		return bad("captures the wrong subjects")
	case cfg.Retention != nats.LimitsPolicy:
		return bad("does not keep values by limits (another retention drops them)")
	case cfg.MaxMsgsPerSubject != 1 || cfg.MaxAge != MQTT5WorkerHeartbeatTTL:
		return bad("does not keep one expiring value per key")
	case cfg.MaxBytes < MQTT5WorkerBucketMaxBytes:
		return bad(fmt.Sprintf("is not bounded at %d bytes or more (unbounded, or too small to take every worker's heartbeat)",
			MQTT5WorkerBucketMaxBytes))
	case cfg.MaxMsgs > 0:
		return bad("caps its values, and so the number of workers that can beat")
	case cfg.DiscardNewPerSubject:
		return bad("refuses a key's next heartbeat")
	case cfg.MaxMsgSize > 0:
		return bad("caps a value's size, which can refuse an ordinary heartbeat")
	case cfg.AllowMsgTTL || cfg.SubjectDeleteMarkerTTL != 0:
		return bad("allows per-message TTLs or delete markers, which let a publish expire a heartbeat early")
	case cfg.AllowRollup || !cfg.DenyPurge:
		return bad("allows rollups or purges, which a runtime publish could use to remove every heartbeat")
	case !cfg.DenyDelete:
		return bad("allows single-value deletes")
	case !cfg.AllowDirect:
		return bad("does not allow direct reads")
	case cfg.Sealed || cfg.Mirror != nil || len(cfg.Sources) != 0 || cfg.SubjectTransform != nil || cfg.RePublish != nil:
		return bad("is not a plain writable stream")
	}
	return nil
}

type mqtt5LaneState struct {
	lane   MQTT5Lane
	stream *nats.StreamInfo
	reader *nats.ConsumerInfo
}

func (ls mqtt5LaneState) seal() string {
	if ls.stream == nil {
		return ""
	}
	return ls.stream.Config.Metadata[mqtt5QueueSealKey]
}

// ReconcileMQTT5Topology creates or verifies one generation's topology. js is the broker-admin
// hook's MQTT5_OPS connection (requests under MQTT5OpsAPIPrefix); note receives what was done to
// each stream, reader and bucket, as the platform reconcile reports it.
func ReconcileMQTT5Topology(ctx context.Context, js nats.JetStreamContext, instance, generation string,
	limits MQTT5QueueLimits, note func(kind, name, action string)) error {
	if err := CheckMQTT5Generation(generation); err != nil {
		return err
	}
	if limits.MaxBytes <= 0 || limits.MaxMsgs <= 0 {
		return fmt.Errorf("%w: both queue caps must be set", errMQTT5Queue)
	}
	opt := nats.Context(ctx)
	bucket := MQTT5WorkerBucket(instance, generation)
	bucketInfo, err := js.StreamInfo(KvStreamName(bucket), opt)
	completed := err == nil
	if err != nil && !errors.Is(err, nats.ErrStreamNotFound) {
		return fmt.Errorf("checking MQTT 5 Preview heartbeat bucket %s: %w", bucket, err)
	}
	if completed {
		if err := checkMQTT5WorkerBucket(instance, generation, bucketInfo.Config); err != nil {
			return err
		}
	}

	// Look at everything first, so an incident changes nothing at all.
	var lanes []mqtt5LaneState
	var missing, sealed, sealing, used []string
	for _, lane := range MQTT5Lanes() {
		ls := mqtt5LaneState{lane: lane}
		name := MQTT5QueueStream(instance, generation, lane)
		info, err := js.StreamInfo(name, opt)
		switch {
		case errors.Is(err, nats.ErrStreamNotFound):
			missing = append(missing, "queue "+name)
			lanes = append(lanes, ls)
			continue
		case err != nil:
			return fmt.Errorf("checking MQTT 5 Preview %s queue: %w", lane, err)
		}
		if err := CheckMQTT5QueueConfig(instance, generation, lane, info.Config); err != nil {
			return err
		}
		if info.Created.IsZero() {
			return fmt.Errorf("%w: stream %s has no creation identity", errMQTT5Queue, name)
		}
		ls.stream = info
		switch ls.seal() {
		case mqtt5SealSealed:
			sealed = append(sealed, name)
		case mqtt5SealSealing:
			sealing = append(sealing, name)
		}
		if info.State.LastSeq != 0 {
			used = append(used, fmt.Sprintf("%s (has held %d records)", name, info.State.LastSeq))
		}
		durable := MQTT5QueueDurable(instance, generation, lane)
		ci, err := js.ConsumerInfo(name, durable, opt)
		switch {
		case errors.Is(err, nats.ErrConsumerNotFound):
			missing = append(missing, "reader "+name+"/"+durable)
		case err != nil:
			return fmt.Errorf("checking MQTT 5 Preview %s reader: %w", lane, err)
		case !mqtt5ReaderConforms(durable, ci.Config) || ci.Config.Replicas != 0:
			return fmt.Errorf("%w: reader %s/%s is not the unfiltered, explicit-ACK, deliver-all reader "+
				"with no inactivity threshold (it is never replaced in place)", errMQTT5Queue, name, durable)
		default:
			ls.reader = ci
		}
		lanes = append(lanes, ls)
	}
	incident := func(why string) error {
		for _, m := range missing {
			kind, name, _ := strings.Cut(m, " ")
			note(kind, name, "incident")
		}
		if !completed {
			note("bucket", bucket, "incident")
		}
		return fmt.Errorf("%w: generation %s %s. Accepted records may be gone, so nothing is recreated and the "+
			"Preview cannot admit devices. Disable the Preview to drain and remove this generation, then enable it "+
			"again for a new one", ErrMQTT5TopologyIncident, generation, why)
	}
	switch {
	case completed && len(missing) > 0:
		return incident(fmt.Sprintf("is complete (its heartbeat bucket %s exists) but %s is missing",
			bucket, strings.Join(missing, ", ")))
	case !completed && len(sealed) > 0:
		return incident(fmt.Sprintf("has lost its heartbeat bucket %s: %s record that it was completed",
			bucket, strings.Join(sealed, ", ")))
	case !completed && len(used) > 0:
		return incident(fmt.Sprintf("has lost its heartbeat bucket %s, but %s, so it was completed",
			bucket, strings.Join(used, ", ")))
	case !completed && len(sealing) > 0 && len(missing) > 0:
		return incident(fmt.Sprintf("has no heartbeat bucket %s and %s is missing, after %s recorded that "+
			"the generation was being sealed", bucket, strings.Join(missing, ", "), strings.Join(sealing, ", ")))
	}

	retry := MQTT5RetryStream(instance, generation)
	retryInfo, err := js.StreamInfo(retry, opt)
	switch {
	case errors.Is(err, nats.ErrStreamNotFound):
		if len(used) != 0 {
			return incident("has used queues but is missing the retry stream " + retry)
		}
		retryInfo = nil // v1.15 generations may have staging queues but no accepted records.
	case err != nil:
		return fmt.Errorf("checking MQTT 5 Preview retry stream: %w", err)
	default:
		if err := CheckMQTT5RetryConfig(instance, generation, retryInfo.Config); err != nil {
			return err
		}
	}
	for _, ls := range lanes {
		if ls.stream != nil && !ls.stream.Config.DiscardNewPerSubject && ls.stream.State.LastSeq != 0 {
			return incident("has records written before the tenant bound was installed")
		}
	}

	for i := range lanes {
		ls := &lanes[i]
		name := MQTT5QueueStream(instance, generation, ls.lane)
		if ls.stream == nil {
			info, err := js.AddStream(MQTT5QueueConfig(instance, generation, ls.lane, limits), opt)
			if err != nil {
				return fmt.Errorf("creating MQTT 5 Preview %s queue: %w", ls.lane, err)
			}
			ls.stream = info
			note("stream", name, "created")
		} else if grown, ok := growMQTT5QueueCaps(ls.stream.Config, limits); ok || !ls.stream.Config.DiscardNewPerSubject {
			grown.DiscardNewPerSubject = true
			grown.MaxMsgsPerSubject = MQTT5TenantQueueMaxMsgs
			grown.Duplicates = max(grown.Duplicates, MQTT5QueueDuplicateWindow)
			info, err := js.UpdateStream(&grown, opt)
			if err != nil {
				return fmt.Errorf("raising MQTT 5 Preview %s queue limits: %w", ls.lane, err)
			}
			if err := CheckMQTT5QueueConfig(instance, generation, ls.lane, info.Config); err != nil {
				return err
			}
			ls.stream = info
			note("stream", name, "updated")
		} else {
			note("stream", name, "unchanged")
		}

		want := MQTT5QueueReaderConfig(instance, generation, ls.lane)
		if ls.reader == nil {
			if _, err := js.AddConsumer(name, want, opt); err != nil {
				return fmt.Errorf("creating MQTT 5 Preview %s reader: %w", ls.lane, err)
			}
			note("consumer", want.Durable, "created")
		} else {
			note("consumer", want.Durable, "unchanged")
		}
	}

	if retryInfo == nil {
		if _, err := js.AddStream(mqtt5RetryConfig(instance, generation, limits.Replicas), opt); err != nil {
			return fmt.Errorf("creating MQTT 5 Preview retry stream: %w", err)
		}
		note("stream", retry, "created")
	} else {
		cfg := retryInfo.Config
		if raised, _ := applyStreamReplicas(&cfg, limits.Replicas); raised {
			if _, err := js.UpdateStream(&cfg, opt); err != nil {
				return fmt.Errorf("raising MQTT 5 Preview retry stream replicas: %w", err)
			}
			note("stream", retry, "updated")
		}
	}

	if completed {
		cfg := bucketInfo.Config
		if raised, _ := applyStreamReplicas(&cfg, limits.Replicas); raised {
			if _, err := js.UpdateStream(&cfg, opt); err != nil {
				return fmt.Errorf("raising MQTT 5 Preview heartbeat bucket %s replicas: %w", bucket, err)
			}
			note("bucket", bucket, "updated")
		} else {
			note("bucket", bucket, "unchanged")
		}
		// A run interrupted after the bucket finishes the marks.
		return markMQTT5Seal(ctx, js, instance, generation, lanes, mqtt5SealSealed, note)
	}
	// Every queue and reader exists: record that the seal is being made, then make it, last.
	if err := markMQTT5Seal(ctx, js, instance, generation, lanes, mqtt5SealSealing, nil); err != nil {
		return err
	}
	if _, err := js.AddStream(MQTT5WorkerBucketConfig(instance, generation, limits.Replicas), opt); err != nil {
		return fmt.Errorf("creating MQTT 5 Preview heartbeat bucket %s: %w", bucket, err)
	}
	note("bucket", bucket, "created")
	return markMQTT5Seal(ctx, js, instance, generation, lanes, mqtt5SealSealed, note)
}

// markMQTT5Seal records mark on every queue that does not already carry it ("sealed" is never moved
// back to "sealing"). note, when set, is told of each queue marked.
func markMQTT5Seal(ctx context.Context, js nats.JetStreamContext, instance, generation string, lanes []mqtt5LaneState,
	mark string, note func(kind, name, action string)) error {
	for i := range lanes {
		ls := &lanes[i]
		have := ls.seal()
		if have == mark || have == mqtt5SealSealed {
			continue
		}
		cfg := ls.stream.Config
		cfg.Metadata = maps.Clone(cfg.Metadata)
		if cfg.Metadata == nil {
			cfg.Metadata = map[string]string{}
		}
		cfg.Metadata[mqtt5QueueSealKey] = mark
		info, err := js.UpdateStream(&cfg, nats.Context(ctx))
		if err != nil {
			return fmt.Errorf("recording the %s mark on MQTT 5 Preview queue %s: %w", mark, cfg.Name, err)
		}
		if err := CheckMQTT5QueueConfig(instance, generation, ls.lane, info.Config); err != nil {
			return err
		}
		if info.Config.Metadata[mqtt5QueueSealKey] != mark {
			return fmt.Errorf("%w: queue %s did not keep the %s mark", errMQTT5Queue, cfg.Name, mark)
		}
		ls.stream = info
		if note != nil {
			note("stream", cfg.Name, mark)
		}
	}
	return nil
}
