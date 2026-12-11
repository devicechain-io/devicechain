// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
)

const publishFramingBytes = 256

type queueJetStream interface {
	StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error)
	PublishMsg(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error)
}

type qos1Queue struct {
	js         queueJetStream // the connection in the MQTT5_PREVIEW account
	generation string

	// handoffReady must report live coverage without making a network call.
	handoffReady func() bool
	sample       atomic.Pointer[queueSample]
}

type queueSample struct {
	validUntil time.Time
	lanes      [messaging.MQTT5LaneCount]queueLaneSample
}

type queueLaneSample struct {
	created  time.Time
	sequence uint64
	hasRoom  bool
}

// refresh runs with the route probe. DiscardNew remains the authority on room at append time.
func (q *qos1Queue) refresh(ctx context.Context, instance string, raw bool) error {
	if instance == "" || q.js == nil || messaging.CheckMQTT5Generation(q.generation) != nil {
		return errors.New("frontend: invalid MQTT 5 Preview queue binding")
	}
	before := q.sample.Load()
	next := &queueSample{validUntil: time.Now().Add(RouteCheckTimeout)}
	for _, lane := range messaging.MQTT5Lanes() {
		if lane == messaging.MQTT5LaneRawUplinks && !raw {
			continue
		}
		stream := messaging.MQTT5QueueStream(instance, q.generation, lane)
		info, err := q.js.StreamInfo(stream, nats.Context(ctx))
		if err != nil {
			return err
		}
		if err := messaging.CheckMQTT5QueueConfig(instance, q.generation, lane, info.Config); err != nil {
			return err
		}
		if info.Created.IsZero() || (before != nil && !before.lanes[lane].created.Equal(info.Created)) {
			return fmt.Errorf("frontend: MQTT 5 Preview queue %s changed identity", stream)
		}
		next.lanes[lane] = queueLaneSample{
			created:  info.Created,
			sequence: info.State.LastSeq,
			hasRoom: info.State.Msgs < uint64(info.Config.MaxMsgs) &&
				info.State.Bytes < uint64(info.Config.MaxBytes),
		}
	}
	q.sample.Store(next)
	return nil
}

func (q *qos1Queue) currentSample() *queueSample {
	sample := q.sample.Load()
	if sample == nil || !time.Now().Before(sample.validUntil) || q.handoffReady == nil || !q.handoffReady() {
		return nil
	}
	return sample
}

func (q *qos1Queue) admits(raw bool) bool {
	sample := q.currentSample()
	if sample == nil {
		return false
	}
	for _, lane := range messaging.MQTT5Lanes() {
		if lane == messaging.MQTT5LaneRawUplinks && !raw {
			continue
		}
		if !sample.lanes[lane].hasRoom {
			return false
		}
	}
	return true
}

// One append per socket keeps PUBACKs in packet order. The read loop leaves an ambiguous
// packet and its suffix unacknowledged, after the preceding PUBACKs have been flushed.
func (c *conn) appendQoS1(p *packets.Publish, msg *nats.Msg) bool {
	s, q := c.s, c.s.qos1
	sample := q.currentSample()
	if sample == nil || !s.routeHealthy.Load() || !s.serving() {
		return false
	}
	target, ok := messaging.MQTT5QueueFor(s.cfg.Instance, q.generation, msg.Subject, s.cfg.RawUplinks)
	if !ok || !strings.HasPrefix(msg.Subject, s.cfg.Instance+"."+c.grant.Tenant+".") {
		return c.denyPublish(p, packets.PubackNotAuthorized)
	}
	lane := sample.lanes[target.Lane]
	if !lane.hasRoom {
		return c.publishAck(p.PacketID, packets.PubackQuotaExceeded)
	}
	msg.Subject = target.Subject
	msg.Header.Set(qosHeader, "1")
	msg.Header.Set(messaging.MQTT5HeaderTenantIncarnation, c.grant.TenantIncarnation.UTC().Format(time.RFC3339Nano))

	ctx, cancel := context.WithTimeout(c.ctx, s.cfg.WriteTimeout)
	defer cancel()
	ack, err := q.js.PublishMsg(msg, nats.Context(ctx), nats.ExpectStream(target.Stream), nats.RetryAttempts(0))
	if definiteQueueQuota(err) {
		return c.publishAck(p.PacketID, packets.PubackQuotaExceeded)
	}
	if err != nil || ack == nil || ack.Stream != target.Stream || ack.Sequence <= lane.sequence || ack.Duplicate {
		return false
	}
	// The stored record's stream sequence is the durable component of its delivery ID.
	return c.publishAck(p.PacketID, packets.PubackSuccess)
}

func (c *conn) publishAck(packetID uint16, reason byte) bool {
	out := packets.NewControlPacket(packets.PUBACK)
	ack := out.Content.(*packets.Puback)
	ack.PacketID, ack.ReasonCode = packetID, reason
	return c.write(out)
}

// 10077 is shared by other store failures. Only an explicit limit refusal or storage exhaustion
// says the append definitely did not happen. A timeout leaves storage ambiguous.
func definiteQueueQuota(err error) bool {
	const (
		streamStoreFailed        nats.ErrorCode = 10077
		storageResourcesExceeded nats.ErrorCode = 10047
	)
	var apiErr *nats.APIError
	return errors.As(err, &apiErr) && (apiErr.ErrorCode == storageResourcesExceeded ||
		(apiErr.ErrorCode == streamStoreFailed && strings.HasPrefix(apiErr.Description, "maximum ")))
}
