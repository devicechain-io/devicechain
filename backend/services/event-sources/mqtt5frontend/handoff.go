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

// ErrStaleTenantIncarnation is a tenant-incarnation check's definite answer that a queued
// record can never be delivered: its tenant is gone, or has been recreated since the
// record was accepted. handoffQoS1 acknowledges such a record without publishing it, so
// it stops holding its tenant's share of the queue. Every other error is indeterminate
// and leaves the record queued for redelivery.
var ErrStaleTenantIncarnation = errors.New("queued MQTT 5 publish belongs to a tenant incarnation that no longer exists")

// handoffQoS1 settles one delivery from the generation's durable. The caller
// supplies a current tenant-incarnation check. A record the check reports stale
// (ErrStaleTenantIncarnation) is acknowledged without being published, one record at a
// time: the queue subject carries no incarnation, so a tenant-wide purge could take a
// recreated tenant's records with it. On any other error, the record stays queued for
// investigation or retry.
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
	// The record is fully validated before any settlement, terminal or not.
	id := messaging.MQTT5QueueDeliveryID(tenant, generation, lane, meta.Sequence.Stream)
	if id == "" {
		return errors.New("MQTT 5 handoff received a record without a delivery identity")
	}
	if err := current(ctx, tenant, stamp); err != nil {
		if errors.Is(err, ErrStaleTenantIncarnation) {
			return msg.AckSync(nats.Context(ctx))
		}
		return err
	}
	stream := handoffDestination(instance, lane)
	out := &nats.Msg{Subject: original, Data: msg.Data, Header: nats.Header{}}
	for _, name := range []string{originHeader, qosHeader, propertiesHeader} {
		if value := msg.Header.Get(name); value != "" {
			out.Header.Set(name, value)
		}
	}
	// The destination's append time is when this worker wrote it; state when the device did.
	for name, value := range messaging.StampDeviceAccepted(nil, meta.Timestamp) {
		out.Header.Set(name, value)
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
