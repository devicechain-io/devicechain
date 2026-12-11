// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

// handoffQoS1 settles one delivery from the generation's durable. The caller
// supplies a current tenant-incarnation check. On any error, the record stays
// queued for investigation or retry.
func handoffQoS1(ctx context.Context, dst queuePublisher, instance, generation string, lane messaging.MQTT5Lane,
	msg *nats.Msg, current func(context.Context, string, time.Time) error) error {
	meta, err := msg.Metadata()
	if err != nil {
		return err
	}
	if meta.Stream != messaging.MQTT5QueueStream(instance, generation, lane) ||
		meta.Consumer != messaging.MQTT5QueueDurable(instance, generation, lane) {
		return errors.New("MQTT 5 handoff received a record from the wrong durable")
	}
	original := msg.Header.Get(messaging.MQTT5HeaderOriginalSubject)
	target, ok := messaging.MQTT5QueueFor(instance, generation, original, true)
	tenant, _, hasTenant := strings.Cut(strings.TrimPrefix(original, instance+"."), ".")
	if !ok || !hasTenant || tenant == "" || target.Lane != lane ||
		msg.Subject != messaging.MQTT5QueueAppendSubject(instance, lane, tenant) {
		return errors.New("MQTT 5 handoff received a record outside its tenant or lane")
	}
	stamp, err := time.Parse(time.RFC3339Nano, msg.Header.Get(messaging.MQTT5HeaderTenantIncarnation))
	if err != nil || stamp.IsZero() {
		return errors.New("MQTT 5 handoff received a record without a tenant incarnation")
	}
	if err := current(ctx, tenant, stamp); err != nil {
		return err
	}
	id := messaging.MQTT5QueueDeliveryID(tenant, generation, lane, meta.Sequence.Stream)
	if id == "" {
		return errors.New("MQTT 5 handoff received a record without a delivery identity")
	}
	stream := handoffDestination(instance, lane)
	out := &nats.Msg{Subject: original, Data: msg.Data, Header: nats.Header{}}
	for _, name := range []string{originHeader, qosHeader, propertiesHeader} {
		if value := msg.Header.Get(name); value != "" {
			out.Header.Set(name, value)
		}
	}
	ack, err := dst.PublishMsg(out, nats.Context(ctx), nats.ExpectStream(stream), nats.MsgId(id), nats.RetryAttempts(0))
	if err != nil {
		return err
	}
	if ack == nil || ack.Stream != stream || ack.Sequence == 0 {
		return errors.New("MQTT 5 handoff has no downstream storage confirmation")
	}
	return msg.AckSync(nats.Context(ctx))
}

type queuePublisher interface {
	PublishMsg(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error)
}

func handoffDestination(instance string, lane messaging.MQTT5Lane) string {
	suffix := streams.DeviceEventsCapture // includes raw uplinks when enabled
	switch lane {
	case messaging.MQTT5LaneResponses:
		suffix = streams.CommandResponses
	case messaging.MQTT5LaneReports:
		suffix = streams.DeviceReports
	}
	return messaging.StreamName(instance, suffix)
}
