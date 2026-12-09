// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"strings"

	"github.com/devicechain-io/dc-microservice/messaging"
)

const (
	MQTT5PreviewAccount = "MQTT5_PREVIEW"
	MQTT5OpsAccount     = "MQTT5_OPS"
	MQTT5OpsAPIPrefix   = messaging.MQTT5OpsAPIPrefix

	mqtt5Listener = messaging.MQTT5ListenerPrincipal
	mqtt5Worker   = messaging.MQTT5WorkerPrincipal
	mqtt5Ops      = messaging.MQTT5OpsPrincipal
)

var (
	MQTT5PreviewListenerUser = LoginUser(mqtt5Listener)
	MQTT5PreviewWorkerUser   = LoginUser(mqtt5Worker)
	MQTT5OpsUser             = LoginUser(mqtt5Ops)
)

// AddMQTT5PreviewPermissions adds the dedicated queue and operations accounts to a broker render.
// The returned subjects are the exact JetStream services that the queue account exports to Ops.
// APP never imports either account. The two runtime users share the queue account but cannot
// create or reshape its streams or readers.
func AddMQTT5PreviewPermissions(instance, generation string, users map[string]map[string]Permissions) ([]string, error) {
	if err := checkInstanceToken(instance); err != nil {
		return nil, err
	}
	if err := messaging.CheckMQTT5Generation(generation); err != nil {
		return nil, err
	}

	listener, worker, ops := newGrant(), newGrant(), newGrant()
	for _, lane := range messaging.MQTT5Lanes() {
		stream := messaging.MQTT5QueueStream(instance, generation, lane)
		durable := messaging.MQTT5QueueDurable(instance, generation, lane)
		listener.publish(messaging.MQTT5QueuePublishSubjects(instance, lane)...)
		listener.api("STREAM.INFO." + stream)
		worker.api("STREAM.INFO."+stream, "CONSUMER.INFO."+stream+"."+durable,
			"CONSUMER.MSG.NEXT."+stream+"."+durable)
		worker.publish("$JS.ACK." + stream + "." + durable + ".>")
		ops.api("STREAM.CREATE."+stream, "STREAM.UPDATE."+stream, "STREAM.INFO."+stream,
			"CONSUMER.CREATE."+stream+"."+durable, "CONSUMER.DURABLE.CREATE."+stream+"."+durable,
			"CONSUMER.INFO."+stream+"."+durable)
	}
	bucket := messaging.MQTT5WorkerBucket(instance, generation)
	heartbeat := messaging.KvStreamName(bucket)
	listener.api("STREAM.INFO."+heartbeat, "DIRECT.GET."+heartbeat+".>")
	// 🔴 Only its own heartbeat keys, never the bucket's whole subject space: one-token keys under
	// "workers.". What removes values in a key-value bucket is a rollup header on an ordinary publish,
	// which no subject grant can see, so the bucket itself refuses rollups and purges
	// (messaging.MQTT5WorkerBucketConfig); the worker holds no purge or delete API grant either.
	worker.publish(messaging.MQTT5WorkerHeartbeatGrant(instance, generation))
	ops.api("STREAM.CREATE."+heartbeat, "STREAM.UPDATE."+heartbeat, "STREAM.INFO."+heartbeat)

	listener.subscribe(messaging.InboxPrefix(mqtt5Listener) + ".>")
	worker.subscribe(messaging.InboxPrefix(mqtt5Worker) + ".>")
	ops.subscribe(messaging.InboxPrefix(mqtt5Ops) + ".>")

	users[MQTT5PreviewAccount] = map[string]Permissions{
		MQTT5PreviewListenerUser: listener.permissions(false),
		MQTT5PreviewWorkerUser:   worker.permissions(false),
	}
	exports := sortedKeys(ops.pub)
	opsPermissions := ops.permissions(false)
	for i, subject := range opsPermissions.Publish.Allow {
		opsPermissions.Publish.Allow[i] = MQTT5OpsAPIPrefix + "." + strings.TrimPrefix(subject, jsAPI)
	}
	users[MQTT5OpsAccount] = map[string]Permissions{MQTT5OpsUser: opsPermissions}
	return exports, nil
}
