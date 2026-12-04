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
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	mode := MQTT5HandoffMode(rawUplinks)
	inbox := MQTT5HandoffHealthReply(instance, strings.TrimPrefix(nats.NewInbox(), "_INBOX."))
	sub, err := nc.SubscribeSync(inbox)
	if err != nil {
		return err
	}
	defer sub.Unsubscribe()
	if err := nc.PublishRequest(MQTT5HandoffHealthSubject(instance), inbox, []byte(mode)); err != nil {
		return err
	}
	for {
		reply, err := sub.NextMsgWithContext(ctx)
		if err != nil {
			return err
		}
		if string(reply.Data) == mode {
			return nil
		}
	}
}
