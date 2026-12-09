// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-microservice/messaging"
)

const (
	MQTT5PreviewAccount = "MQTT5_PREVIEW"
	MQTT5OpsAccount     = "MQTT5_OPS"
	MQTT5OpsAPIPrefix   = "$MQTT5.API"

	mqtt5Listener = "mqtt5-preview-listener"
	mqtt5Worker   = "mqtt5-preview-worker"
	mqtt5Ops      = "mqtt5-ops"
)

var (
	MQTT5PreviewListenerUser = LoginUser(mqtt5Listener)
	MQTT5PreviewWorkerUser   = LoginUser(mqtt5Worker)
	MQTT5OpsUser             = LoginUser(mqtt5Ops)
)

type mqtt5QueueGrant struct {
	lane   string
	routes []string
}

func mqtt5QueueGrants(instance string) []mqtt5QueueGrant {
	return []mqtt5QueueGrant{
		{"events", []string{messaging.DeviceEventsWildcard(instance), messaging.GatewayEventsWildcard(instance)}},
		{"responses", []string{messaging.DeviceScopedSubject(instance, "*", messaging.SubjectCommandResponses, "*")}},
		{"reports", []string{messaging.DeviceScopedSubject(instance, "*", messaging.SubjectDeviceReports, "*")}},
		{"raw-uplinks", []string{messaging.DeviceUplinkWildcard(instance)}},
	}
}

func mqtt5LaneStream(instance, generation, lane string) string {
	return messaging.StreamName(instance, "mqtt5q-"+lane+"-g"+generation)
}

// AddMQTT5PreviewPermissions adds the dedicated queue and operations accounts to a broker render.
// The returned subjects are the exact JetStream services that the queue account exports to Ops.
// APP never imports either account. The two runtime users share the queue account but cannot
// create or reshape its streams or readers.
func AddMQTT5PreviewPermissions(instance, generation string, users map[string]map[string]Permissions) ([]string, error) {
	if err := checkInstanceToken(instance); err != nil {
		return nil, err
	}
	gen, err := strconv.ParseUint(generation, 10, 64)
	if err != nil || gen == 0 || strconv.FormatUint(gen, 10) != generation {
		return nil, fmt.Errorf("MQTT 5 broker activation generation must be a canonical positive integer")
	}

	listener, worker, ops := newGrant(), newGrant(), newGrant()
	for _, queue := range mqtt5QueueGrants(instance) {
		stream := mqtt5LaneStream(instance, generation, queue.lane)
		durable := stream + "-handoff"
		for _, route := range queue.routes {
			tail := strings.TrimPrefix(route, instance+".")
			listener.publish("$DC." + instance + ".mqtt5q." + queue.lane + "." + tail)
		}
		listener.api("STREAM.INFO." + stream)
		worker.api("STREAM.INFO."+stream, "CONSUMER.INFO."+stream+"."+durable,
			"CONSUMER.MSG.NEXT."+stream+"."+durable)
		worker.publish("$JS.ACK." + stream + "." + durable + ".>")
		ops.api("STREAM.CREATE."+stream, "STREAM.UPDATE."+stream, "STREAM.INFO."+stream,
			"CONSUMER.CREATE."+stream+"."+durable, "CONSUMER.DURABLE.CREATE."+stream+"."+durable,
			"CONSUMER.INFO."+stream+"."+durable)
	}
	bucket := instance + "_mqtt5-workers-g" + generation
	heartbeat := messaging.KvStreamName(bucket)
	listener.api("STREAM.INFO."+heartbeat, "DIRECT.GET."+heartbeat+".>")
	worker.publish("$KV." + bucket + ".>")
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
