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
// A generation is COMPLETED when its heartbeat bucket exists: the bucket is created last, after
// every queue and reader, and the listener cannot become ready without worker heartbeats in it.
// Before that, a run may create what is missing (a first activation, or one interrupted partway),
// but only beside queues that have never held a record (last sequence 0): a queue with a history
// and no bucket is a generation that was completed and then lost its bucket, which is an incident
// too.
//
// What an existing generation's run DOES change, and only upward: queue byte and message caps,
// and queue replicas (each reader inherits its queue's). It never lowers a cap, never converts a drifted queue and never
// replaces a drifted reader; each of those is an error for an operator.

// ErrMQTT5TopologyIncident is a completed generation that has lost part of its topology.
var ErrMQTT5TopologyIncident = errors.New("MQTT 5 Preview topology incident")

// MQTT5WorkerHeartbeatTTL is how long a worker's heartbeat key lives without renewal.
const MQTT5WorkerHeartbeatTTL = 6 * time.Second

// MQTT5WorkerBucketConfig is the heartbeat bucket's stream: a key-value bucket keeping one value
// per worker key, each expiring on its own. It is spelled as the stream nats.go's CreateKeyValue
// would make, because the hook creates it through the named stream service alone: CreateKeyValue
// first asks for the account's JetStream info, which MQTT5_OPS is deliberately not exported.
func MQTT5WorkerBucketConfig(instance, generation string, replicas int) *nats.StreamConfig {
	bucket := MQTT5WorkerBucket(instance, generation)
	return &nats.StreamConfig{
		Name:              KvStreamName(bucket),
		Description:       "MQTT 5 Preview handoff worker heartbeats",
		Subjects:          []string{"$KV." + bucket + ".>"},
		MaxMsgsPerSubject: 1,
		MaxBytes:          MQTT5WorkerBucketMaxBytes,
		MaxAge:            MQTT5WorkerHeartbeatTTL,
		MaxMsgSize:        -1,
		MaxMsgs:           -1,
		MaxConsumers:      -1,
		Storage:           nats.FileStorage,
		Replicas:          max(1, replicas),
		Discard:           nats.DiscardNew,
		AllowRollup:       true,
		DenyDelete:        true,
		AllowDirect:       true,
		Duplicates:        MQTT5WorkerHeartbeatTTL,
	}
}

func checkMQTT5WorkerBucket(instance, generation string, cfg nats.StreamConfig) error {
	bucket := MQTT5WorkerBucket(instance, generation)
	switch {
	case !slices.Equal(cfg.Subjects, []string{"$KV." + bucket + ".>"}):
		return fmt.Errorf("%w: heartbeat bucket %s captures the wrong subjects", errMQTT5Queue, bucket)
	case cfg.MaxMsgsPerSubject != 1 || cfg.MaxAge != MQTT5WorkerHeartbeatTTL:
		return fmt.Errorf("%w: heartbeat bucket %s does not keep one expiring value per key", errMQTT5Queue, bucket)
	case !cfg.AllowDirect:
		return fmt.Errorf("%w: heartbeat bucket %s does not allow direct reads", errMQTT5Queue, bucket)
	}
	return nil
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
	type laneState struct {
		lane   MQTT5Lane
		stream *nats.StreamInfo
		reader *nats.ConsumerInfo
	}
	var lanes []laneState
	var missing []string
	for _, lane := range MQTT5Lanes() {
		ls := laneState{lane: lane}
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
		if err := checkMQTT5QueueConfig(instance, generation, lane, info.Config); err != nil {
			return err
		}
		if info.Created.IsZero() {
			return fmt.Errorf("%w: stream %s has no creation identity", errMQTT5Queue, name)
		}
		if !completed && info.State.LastSeq != 0 {
			return fmt.Errorf("%w: queue %s has held %d records but generation %s has no heartbeat bucket %s; "+
				"a completed generation lost its bucket, so nothing is recreated", ErrMQTT5TopologyIncident,
				name, info.State.LastSeq, generation, bucket)
		}
		ls.stream = info
		durable := MQTT5QueueDurable(instance, generation, lane)
		ci, err := js.ConsumerInfo(name, durable, opt)
		switch {
		case errors.Is(err, nats.ErrConsumerNotFound):
			missing = append(missing, "reader "+name+"/"+durable)
		case err != nil:
			return fmt.Errorf("checking MQTT 5 Preview %s reader: %w", lane, err)
		case !mqtt5ReaderConforms(durable, ci.Config) || ci.Config.Replicas != 0:
			return fmt.Errorf("%w: reader %s/%s is not the unfiltered, explicit-ACK, deliver-all reader "+
				"(it is never replaced in place)", errMQTT5Queue, name, durable)
		default:
			ls.reader = ci
		}
		lanes = append(lanes, ls)
	}
	if completed && len(missing) > 0 {
		for _, m := range missing {
			kind, name, _ := strings.Cut(m, " ")
			note(kind, name, "incident")
		}
		return fmt.Errorf("%w: generation %s is complete (its heartbeat bucket exists) but %s is missing. "+
			"Accepted records may be gone with it, so nothing is recreated and the Preview cannot admit devices. "+
			"Disable the Preview to drain and remove this generation, then enable it again for a new one",
			ErrMQTT5TopologyIncident, generation, strings.Join(missing, ", "))
	}

	for _, ls := range lanes {
		name := MQTT5QueueStream(instance, generation, ls.lane)
		if ls.stream == nil {
			info, err := js.AddStream(MQTT5QueueConfig(instance, generation, ls.lane, limits), opt)
			if err != nil {
				return fmt.Errorf("creating MQTT 5 Preview %s queue: %w", ls.lane, err)
			}
			ls.stream = info
			note("stream", name, "created")
		} else if grown, ok := growMQTT5QueueCaps(ls.stream.Config, limits); ok {
			info, err := js.UpdateStream(&grown, opt)
			if err != nil {
				return fmt.Errorf("raising MQTT 5 Preview %s queue limits: %w", ls.lane, err)
			}
			if err := checkMQTT5QueueConfig(instance, generation, ls.lane, info.Config); err != nil {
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

	if completed {
		cfg := bucketInfo.Config
		if raised, _ := applyStreamReplicas(&cfg, limits.Replicas); raised {
			if _, err := js.UpdateStream(&cfg, opt); err != nil {
				return fmt.Errorf("raising MQTT 5 Preview heartbeat bucket %s replicas: %w", bucket, err)
			}
			note("bucket", bucket, "updated")
			return nil
		}
		note("bucket", bucket, "unchanged")
		return nil
	}
	// Last: the bucket is what marks the generation complete.
	if _, err := js.AddStream(MQTT5WorkerBucketConfig(instance, generation, limits.Replicas), opt); err != nil {
		return fmt.Errorf("creating MQTT 5 Preview heartbeat bucket %s: %w", bucket, err)
	}
	note("bucket", bucket, "created")
	return nil
}
