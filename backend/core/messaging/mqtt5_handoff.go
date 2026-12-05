// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
)

// MQTT5HandoffHealthReply names one reply inbox for this versioned health request.
func MQTT5HandoffHealthReply(instance, token string) string {
	return controlSubjectRoot + instance + ".mqtt5-handoff.v1.reply." + token
}

// ProbeMQTT5Handoff requires an upgraded, functioning reader for every lane.
func ProbeMQTT5Handoff(ctx context.Context, nc *nats.Conn, instance string, rawUplinks bool) error {
	return requestMQTT5Worker(ctx, nc, instance, MQTT5HandoffMode(rawUplinks), func(reply []byte) bool {
		return string(reply) == MQTT5HandoffMode(rawUplinks)
	})
}

// MQTT5TenantIncarnationRequest marks a handoff request for a verified tenant incarnation.
const MQTT5TenantIncarnationRequest = "tenant-incarnation.v1:"

func RequestMQTT5TenantIncarnation(ctx context.Context, nc *nats.Conn, instance, tenant string) (time.Time, error) {
	var created time.Time
	err := requestMQTT5Worker(ctx, nc, instance, MQTT5TenantIncarnationRequest+tenant, func(reply []byte) bool {
		var err error
		created, err = time.Parse(time.RFC3339Nano, string(reply))
		return err == nil && !created.IsZero()
	})
	return created, err
}

func requestMQTT5Worker(ctx context.Context, nc *nats.Conn, instance, request string, valid func([]byte) bool) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	inbox := MQTT5HandoffHealthReply(instance, strings.TrimPrefix(nats.NewInbox(), "_INBOX."))
	sub, err := nc.SubscribeSync(inbox)
	if err != nil {
		return err
	}
	defer sub.Unsubscribe()
	if err := nc.PublishRequest(MQTT5HandoffHealthSubject(instance), inbox, []byte(request)); err != nil {
		return err
	}
	for {
		reply, err := sub.NextMsgWithContext(ctx)
		if err != nil {
			return err
		}
		if valid(reply.Data) {
			return nil
		}
	}
}
