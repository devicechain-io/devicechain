// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
)

const publishFramingBytes = 256

type queueJetStream interface {
	StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error)
	GetLastMsg(string, string, ...nats.JSOpt) (*nats.RawStreamMsg, error)
	GetMsg(string, uint64, ...nats.JSOpt) (*nats.RawStreamMsg, error)
	PublishMsg(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error)
}

type qos1Queue struct {
	js         queueJetStream // the connection in the MQTT5_PREVIEW account
	generation string

	// handoffReady must report live coverage without making a network call.
	handoffReady func() bool
	probeHandoff func(context.Context) error
	sample       atomic.Pointer[queueSample]
	lanes        [messaging.MQTT5LaneCount]queueLane
}

type queueLane struct {
	mu   sync.Mutex // serializes QoS 1 sequence reservations on the serving replica
	last uint64
}

type queueSample struct {
	validUntil   time.Time
	retryCreated time.Time
	lanes        [messaging.MQTT5LaneCount]queueLaneSample
}

type queueLaneSample struct {
	created  time.Time
	sequence uint64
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
		if info.Created.IsZero() || (before != nil && !before.lanes[lane].created.Equal(info.Created)) {
			return fmt.Errorf("frontend: MQTT 5 Preview queue %s changed identity", stream)
		}
		if err := messaging.CheckMQTT5QueueAdmission(instance, q.generation, lane, info.Config); err != nil {
			return err
		}
		next.lanes[lane] = queueLaneSample{
			created:  info.Created,
			sequence: info.State.LastSeq,
		}
	}
	retry, err := q.js.StreamInfo(messaging.MQTT5RetryStream(instance, q.generation), nats.Context(ctx))
	if err != nil {
		return err
	}
	if err := messaging.CheckMQTT5RetryConfig(instance, q.generation, retry.Config); err != nil {
		return err
	}
	if retry.Created.IsZero() || (before != nil && !before.retryCreated.Equal(retry.Created)) {
		return errors.New("frontend: MQTT 5 Preview retry stream changed identity")
	}
	next.retryCreated = retry.Created
	if q.probeHandoff != nil {
		if err := q.probeHandoff(ctx); err != nil {
			return err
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

// retryReceipt reserves exactly one stream sequence. The sequence precondition
// still fences a retry if JetStream loses its duplicate cache after a restart
// and the worker already removed the original record.
type retryReceipt struct {
	ID          string
	Fingerprint string
	Previous    uint64
	Confirmed   bool
}

// One append per socket keeps PUBACKs in packet order. The read loop leaves an ambiguous
// packet and its suffix unacknowledged, after the preceding PUBACKs have been flushed.
func (c *conn) appendQoS1(p *packets.Publish, msg *nats.Msg) bool {
	s, q := c.s, c.s.qos1
	target, ok := messaging.MQTT5QueueFor(s.cfg.Instance, q.generation, msg.Subject, s.cfg.RawUplinks)
	if !ok || !strings.HasPrefix(msg.Subject, s.cfg.Instance+"."+c.grant.Tenant+".") {
		return c.denyPublish(p, packets.PubackNotAuthorized)
	}
	msg.Header.Set(messaging.MQTT5HeaderOriginalSubject, msg.Subject)
	msg.Subject = messaging.MQTT5QueueAppendSubject(s.cfg.Instance, target.Lane, c.grant.Tenant)
	msg.Header.Set(qosHeader, "1")
	stamp := c.grant.TenantIncarnation.UTC().Format(time.RFC3339Nano)
	msg.Header.Set(messaging.MQTT5HeaderTenantIncarnation, stamp)

	ctx, cancel := context.WithTimeout(c.ctx, s.cfg.WriteTimeout)
	defer cancel()
	unblock := c.blockReader()
	reason, ok := c.commitQoS1(ctx, p, msg, target, stamp)
	unblock()
	if reason == packets.PubackQuotaExceeded {
		s.Stats.QoS1QuotaRefused.Add(1)
	}
	return ok && c.publishAck(p.PacketID, reason)
}

func (c *conn) commitQoS1(ctx context.Context, p *packets.Publish, msg *nats.Msg, target messaging.MQTT5QueueTarget, stamp string) (byte, bool) {
	s, q := c.s, c.s.qos1
	lane := &q.lanes[target.Lane]
	lane.mu.Lock()
	defer lane.mu.Unlock()
	sample := q.currentSample()
	if ctx.Err() != nil || sample == nil || !s.routeHealthy.Load() || !s.qos1FleetReady() {
		return 0, false
	}
	lane.last = max(lane.last, sample.lanes[target.Lane].sequence)
	key := sha256.Sum256([]byte(c.clientID + "/" + stamp + "/" + strconv.Itoa(int(p.PacketID))))
	retry := messaging.MQTT5RetryStream(s.cfg.Instance, q.generation)
	subject := messaging.MQTT5RetrySubject(s.cfg.Instance, q.generation, c.grant.Tenant, hex.EncodeToString(key[:]))
	// The forwarded properties are encoded as base64. Neither they nor the
	// validated NATS route contain a NUL, so the fingerprint is unambiguous.
	hash := sha256.New()
	hash.Write([]byte(target.Subject + "\x00" + msg.Header.Get(propertiesHeader) + "\x00"))
	hash.Write(msg.Data)
	fingerprint := hex.EncodeToString(hash.Sum(nil))
	opts := []nats.PubOpt{nats.Context(ctx), nats.RetryAttempts(0)}

	var receipt retryReceipt
	var revision uint64
	if p.Duplicate {
		record, err := q.js.GetLastMsg(retry, subject, nats.Context(ctx))
		if err != nil || record == nil || record.Subject != subject || record.Sequence == 0 ||
			json.Unmarshal(record.Data, &receipt) != nil || receipt.ID == "" || receipt.Fingerprint != fingerprint {
			return 0, false
		}
		if receipt.Confirmed {
			return packets.PubackSuccess, true
		}
		revision = record.Sequence
	} else {
		receipt = retryReceipt{ID: rand.Text(), Fingerprint: fingerprint, Previous: lane.last}
		body, _ := json.Marshal(receipt)
		ack, err := q.js.PublishMsg(&nats.Msg{Subject: subject, Data: body}, append(opts, nats.ExpectStream(retry))...)
		if definiteQueueQuota(err) {
			return packets.PubackQuotaExceeded, true
		}
		if err != nil || ack == nil || ack.Stream != retry || ack.Sequence == 0 || ack.Duplicate {
			return 0, false
		}
		revision = ack.Sequence
	}

	if ctx.Err() != nil || !s.qos1FleetReady() {
		return 0, false
	}
	sequence := receipt.Previous + 1
	var stored *nats.RawStreamMsg
	if p.Duplicate {
		// A standalone broker can check the sequence precondition before msg-ID
		// deduplication. The retained record is also authoritative confirmation.
		var err error
		stored, err = q.js.GetMsg(target.Stream, sequence, nats.Context(ctx))
		if err != nil && !errors.Is(err, nats.ErrMsgNotFound) {
			return 0, false
		}
	}
	if stored != nil {
		if stored.Sequence != sequence || stored.Subject != msg.Subject || stored.Header.Get(nats.MsgIdHdr) != receipt.ID {
			return 0, false
		}
	} else {
		ack, err := q.js.PublishMsg(msg, append(opts, nats.ExpectStream(target.Stream),
			nats.MsgId(receipt.ID), nats.ExpectLastSequence(receipt.Previous))...)
		if definiteQueueQuota(err) {
			return packets.PubackQuotaExceeded, true
		}
		if err != nil || ack == nil || ack.Stream != target.Stream || ack.Sequence == 0 ||
			ack.Sequence != sequence || (ack.Duplicate && !p.Duplicate) {
			return 0, false
		}
	}
	lane.last = max(lane.last, sequence)
	// Retain the confirmation after the worker ACKs the queue record. A lost
	// confirmation reply is harmless: the next DUP can still use the original reservation.
	receipt.Confirmed = true
	body, _ := json.Marshal(receipt)
	_, _ = q.js.PublishMsg(&nats.Msg{Subject: subject, Data: body},
		append(opts, nats.ExpectStream(retry), nats.ExpectLastSequencePerSubject(revision))...)
	return packets.PubackSuccess, true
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
