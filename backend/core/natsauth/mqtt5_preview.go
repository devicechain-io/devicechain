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
		listener.publish(messaging.MQTT5QueueAppendSubject(instance, lane, "*"))
		listener.api("STREAM.INFO."+stream, "STREAM.MSG.GET."+stream)
		worker.api("STREAM.INFO."+stream, "CONSUMER.INFO."+stream+"."+durable,
			"CONSUMER.MSG.NEXT."+stream+"."+durable)
		worker.publish("$JS.ACK." + stream + "." + durable + ".>")
		ops.api("STREAM.CREATE."+stream, "STREAM.UPDATE."+stream, "STREAM.INFO."+stream,
			"CONSUMER.CREATE."+stream+"."+durable, "CONSUMER.DURABLE.CREATE."+stream+"."+durable,
			"CONSUMER.INFO."+stream+"."+durable)
	}
	retry := messaging.MQTT5RetryStream(instance, generation)
	listener.publish(messaging.MQTT5RetrySubject(instance, generation, "*", "*"))
	listener.api("STREAM.INFO."+retry, "STREAM.MSG.GET."+retry)
	ops.api("STREAM.CREATE."+retry, "STREAM.UPDATE."+retry, "STREAM.INFO."+retry)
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
	// Only Preview activation adds authorization door permissions to the
	// device-management login. The handoff has a separate APP publisher.
	app := users[AppAccount]
	if p, ok := app[LoginUser(calloutArea)]; ok && p.Publish != nil && p.Subscribe != nil {
		app[LoginUser(calloutArea)] = mqtt5ResponderPermissions(instance, p)
	}
	// The MQTT 5 policy question belongs to the listener and device-management's responder alone.
	// The retained shared login is deny-only, so while the Preview is active it is denied the
	// subject both ways: no release that runs on it asks or answers the question. While the Preview
	// is off nothing names the subject: no allow-list login publishes or subscribes it (the
	// responder's grant is added just above, the listener's login is not rendered), so the shared
	// login there has no one to ask and no one to overhear, and a Preview-off render stays free of
	// MQTT 5 subjects.
	if shared, ok := app[ServiceUser]; ok && shared.Publish != nil {
		policy := messaging.MQTT5PolicySubject(instance)
		shared.Publish.Deny = append(shared.Publish.Deny, policy)
		if shared.Subscribe == nil {
			shared.Subscribe = &Rules{}
		}
		shared.Subscribe.Deny = append(shared.Subscribe.Deny, policy)
		app[ServiceUser] = shared
	}
	return exports, nil
}
