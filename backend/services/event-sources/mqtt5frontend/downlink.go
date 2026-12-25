// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"encoding/base64"
	"encoding/binary"
	"sync"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/messaging"
)

const (
	originHeader     = "Devicechain-Mqtt5-Origin"
	qosHeader        = messaging.MQTT5HeaderQoS
	propertiesHeader = "Devicechain-Mqtt5-Properties"

	maxDownlinkInflight = 256
	maxQueuedDownlinks  = 64
	maxQueuedBytes      = 128 << 10
	downlinkAckTimeout  = 5 * time.Second
)

// downlinks holds the shared outbound window for all subscriptions of one connection.
// A PUBACK releases a slot. Live delivery needs no payload retained after sending.
type downlinks struct {
	mu       sync.Mutex
	maximum  int
	lastID   uint16
	inflight map[uint16]time.Time
	waiting  []downlink
	bytes    int
}

type downlink struct {
	prefix  []byte
	payload []byte
	idAt    int // byte offset of the QoS 1 packet identifier, or zero for QoS 0
}

func encodeForwardedProperties(props []byte) string {
	return base64.RawStdEncoding.EncodeToString(props)
}

func decodeForwardedProperties(header string) ([]byte, error) {
	if len(header) > base64.RawStdEncoding.EncodedLen(maxInboundPacketBytes) {
		return nil, errTooLarge
	}
	data, err := base64.RawStdEncoding.Strict().DecodeString(header)
	if err != nil {
		return nil, errMalformed
	}
	props, err := new(propertyBudget).checkFields(data, packets.PUBLISH, false)
	if err != nil {
		return nil, err
	}
	if len(props) != len(data) {
		return nil, errProtocol
	}
	return data, nil
}

func (c *conn) deliver(m *nats.Msg, qos byte, noLocal bool, subscriptionID *int) {
	if noLocal && m.Header.Get(originHeader) == c.origin {
		return
	}
	d := &c.down
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case <-c.done:
		return
	default:
	}
	if !c.s.serving() || c.grantExpired() {
		return
	}
	if m.Header.Get(qosHeader) == "0" {
		qos = 0
	}
	topic := SubjectToTopic(m.Subject)
	if subject, err := TopicToSubject(topic); err != nil || subject != m.Subject {
		c.s.Stats.DownlinkInvalid.Add(1)
		return
	}
	props, err := decodeForwardedProperties(m.Header.Get(propertiesHeader))
	if err != nil {
		c.s.Stats.DownlinkInvalid.Add(1)
		return
	}
	// Keep the validated wire properties verbatim, including duplicate User Properties and
	// empty binary values. Paho's encoder omits some empty properties.
	if subscriptionID != nil {
		props = append(props, packets.PropSubscriptionIdentifier)
		props = binary.AppendUvarint(props, uint64(*subscriptionID))
	}
	remaining := 2 + len(topic) + 2*int(qos) + vbiSize(uint32(len(props))) + len(props) + len(m.Data)
	size := 1 + vbiSize(uint32(remaining)) + remaining
	if remaining > maxRemainingLength || uint64(size) > uint64(c.maxWire) {
		c.s.Stats.DownlinkTooLarge.Add(1)
		return
	}

	prefix := make([]byte, 0, size-len(m.Data))
	prefix = append(prefix, packets.PUBLISH<<4|qos<<1)
	prefix = binary.AppendUvarint(prefix, uint64(remaining))
	prefix = binary.BigEndian.AppendUint16(prefix, uint16(len(topic)))
	prefix = append(prefix, topic...)
	out := downlink{payload: m.Data}
	if qos == 1 {
		out.idAt = len(prefix)
		prefix = append(prefix, 0, 0)
	}
	prefix = binary.AppendUvarint(prefix, uint64(len(props)))
	out.prefix = append(prefix, props...)

	if qos == 1 && len(d.inflight) >= d.maximum {
		if len(d.waiting) >= maxQueuedDownlinks || d.bytes+size > maxQueuedBytes {
			c.s.Stats.DownlinkQueueFull.Add(1)
			c.close()
			return
		}
		d.waiting = append(d.waiting, out)
		d.bytes += size
		return
	}
	c.sendDownlink(out)
}

func (c *conn) onDownlinkAck(pid uint16) {
	d := &c.down
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.inflight[pid]; !ok {
		return
	}
	delete(d.inflight, pid)
	if len(d.waiting) != 0 {
		out := d.waiting[0]
		d.waiting[0] = downlink{}
		d.waiting = d.waiting[1:]
		d.bytes -= len(out.prefix) + len(out.payload)
		c.sendDownlink(out)
	}
}

// mayDownlink requires down.mu and wmu. The CONNECT grant and the enqueue decision can both predate
// an activation, so a build that can enforce asks for the tenant's mode before each packet, a
// PUBACK dequeue included. Only a current SHADOW answer lets the packet out, and only until the
// returned time.
func (c *conn) mayDownlink() (time.Time, bool) {
	if c.grant == nil {
		return time.Time{}, false
	}
	asked := time.Now()
	until, ok := c.s.downlinkModes.shadow(c.ctx, c.grant.Tenant)
	// The reader may have waited behind this answer with a PUBACK unread. That wait is not the
	// device's, so it does not count against the deadlines of the packets already sent.
	if waited := time.Since(asked); waited > time.Millisecond {
		for id, due := range c.down.inflight {
			c.down.inflight[id] = due.Add(waited)
		}
	}
	return until, ok
}

// sendDownlink requires down.mu. Reserve a live identifier before writing the packet. Its
// acknowledgment deadline starts here, before the wait for the write lock.
func (c *conn) sendDownlink(out downlink) {
	d := &c.down
	if out.idAt != 0 {
		if d.inflight == nil {
			d.inflight = make(map[uint16]time.Time)
		}
		for {
			d.lastID++
			if _, used := d.inflight[d.lastID]; d.lastID != 0 && !used {
				break
			}
		}
		d.inflight[d.lastID] = time.Now().Add(c.s.downlinkAckTimeout)
		binary.BigEndian.PutUint16(out.prefix[out.idAt:], d.lastID)
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	select {
	case <-c.done:
		return
	default:
	}
	if c.s.downlinkModes != nil {
		until, ok := c.mayDownlink()
		if !ok {
			c.close()
			return
		}
		// The grant can end during either wait. Its timer needs wmu to disconnect the session.
		if c.grantExpired() {
			return
		}
		if expires := c.grant.Expires; !expires.IsZero() && expires.Before(until) {
			until = expires
		}
		c.writeBy = until
		defer func() { c.writeBy = time.Time{} }()
	}
	c.writeDeadline()
	if _, err := c.bw.Write(out.prefix); err != nil {
		c.close()
		return
	}
	if _, err := c.bw.Write(out.payload); err != nil {
		c.close()
		return
	}
	c.flushLocked()
}

// watchDownlinkAcks closes a stalled live session. Time the reader spent waiting on a QoS 1
// append moves every outstanding deadline back by exactly that time, and no deadline is judged
// while the reader is waiting: a device that acknowledged in time is not closed because the
// listener could not read its PUBACK. Only real waiting is credited, so a device cannot hold
// the deadline off with a stream of quick uplinks.
func (c *conn) watchDownlinkAcks() {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var seen time.Duration
	for {
		select {
		case <-c.done:
			return
		case now := <-tick.C:
			d := &c.down
			d.mu.Lock()
			blocked, waiting := c.readerBlocked(now)
			if blocked > seen {
				for id, due := range d.inflight {
					d.inflight[id] = due.Add(blocked - seen)
				}
				seen = blocked
			}
			if waiting {
				d.mu.Unlock()
				continue
			}
			for _, due := range d.inflight {
				if !now.Before(due) {
					c.s.Stats.DownlinkAckDropped.Add(int64(len(d.inflight) + len(d.waiting)))
					d.mu.Unlock()
					c.close()
					return
				}
			}
			d.mu.Unlock()
		}
	}
}

// The status channel retains a pending-limit drop even if the subscription
// is replaced or removed before the listener processes the notification.
func (c *conn) watchDownlinkDrops(sub *nats.Subscription) {
	events := sub.StatusChanged(nats.SubscriptionSlowConsumer)
	dropped, _ := sub.Dropped()
	go func() {
		if dropped > 0 {
			c.close()
			return
		}
		select {
		case _, ok := <-events:
			if ok {
				c.close()
			}
		case <-c.done:
		}
	}()
}
