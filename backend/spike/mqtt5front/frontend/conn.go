// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// pendingAck is one QoS 1 PUBLISH awaiting its PUBACK: either a JetStream future, or a reason code
// already decided (a refusal), which still goes out in arrival order.
type pendingAck struct {
	pid  uint16
	fut  nats.PubAckFuture
	code byte
}

type conn struct {
	s  *Server
	nc net.Conn
	br *bufio.Reader

	wmu sync.Mutex
	bw  *bufio.Writer

	clientID string
	grant    *Grant
	acks     chan pendingAck
	done     chan struct{}
	once     sync.Once

	smu  sync.Mutex
	subs map[string]*nats.Subscription
	pid  uint16
}

func (s *Server) handle(nc net.Conn) {
	br, bw := bufioPair(nc)
	c := &conn{s: s, nc: nc, br: br, bw: bw, done: make(chan struct{}), subs: map[string]*nats.Subscription{}}
	defer c.close()
	defer func() {
		if r := recover(); r != nil {
			log.Error().Interface("panic", r).Msg("MQTT 5 front end: connection handler panicked; connection closed.")
		}
	}()
	keepAlive, ok := c.connect()
	if !ok {
		return
	}
	go c.ackLoop()
	c.readLoop(keepAlive)
}

// connect reads and answers CONNECT. It returns the read deadline to hold the connection to.
func (c *conn) connect() (time.Duration, bool) {
	s := c.s
	_ = c.nc.SetReadDeadline(time.Now().Add(s.cfg.ConnectTimeout))
	cp, err := readPacket(c.br, s.cfg.MaxPacketSize)
	if errors.Is(err, errNotVersion5) {
		// A 3.1.1/3.1 client: answer in ITS protocol (CONNACK return code 1, unacceptable protocol
		// version) so it can tell what happened. That client belongs on the 3.1.1 gateway listener.
		_, _ = c.nc.Write([]byte{0x20, 0x02, 0x00, 0x01})
		return 0, false
	}
	if err != nil || cp.Type != packets.CONNECT {
		return 0, false
	}
	in := cp.Content.(*packets.Connect)
	refuse := func(code byte, why string) (time.Duration, bool) {
		s.Stats.Refused.Add(1)
		ack := packets.NewControlPacket(packets.CONNACK)
		ca := ack.Content.(*packets.Connack)
		ca.ReasonCode = code
		if why != "" {
			ca.Properties.ReasonString = why
		}
		c.write(ack, true)
		return 0, false
	}
	switch {
	case in.ProtocolName != "MQTT":
		return refuse(packets.ConnackProtocolError, "")
	case in.ClientID == "":
		// DeviceChain pins the client id to the device; a server-assigned one can never match.
		return refuse(packets.ConnackInvalidClientID, "")
	case in.WillFlag:
		return refuse(packets.ConnackImplementationSpecificError, "will messages are not implemented by this front end")
	case in.Properties != nil && in.Properties.AuthMethod != "":
		return refuse(packets.ConnackBadAuthenticationMethod, "")
	}
	grant, err := s.authorize(in.Username, in.Password, in.ClientID)
	if err != nil {
		if !errors.Is(err, ErrNotAuthorized) {
			log.Warn().Err(err).Msg("MQTT 5 front end: authorization failed")
		}
		return refuse(packets.ConnackNotAuthorized, "")
	}
	c.clientID, c.grant = in.ClientID, grant
	c.acks = make(chan pendingAck, s.cfg.ReceiveMaximum)

	keep := in.KeepAlive
	ack := packets.NewControlPacket(packets.CONNACK)
	ca := ack.Content.(*packets.Connack)
	p := ca.Properties
	rm, mq, zero, one, mps := s.cfg.ReceiveMaximum, byte(1), byte(0), byte(1), s.cfg.MaxPacketSize
	p.ReceiveMaximum, p.MaximumQOS, p.RetainAvailable, p.WildcardSubAvailable = &rm, &mq, &zero, &one
	p.SubIDAvailable, p.SharedSubAvailable, p.MaximumPacketSize = &zero, &zero, &mps
	if in.Properties != nil && in.Properties.SessionExpiryInterval != nil && *in.Properties.SessionExpiryInterval != 0 {
		var noSession uint32
		p.SessionExpiryInterval = &noSession // no persistent sessions in the spike: say so
	}
	if keep == 0 || keep > 1200 {
		keep = 300
		p.ServerKeepAlive = &keep
	}
	s.register(c)
	c.write(ack, true)
	s.Stats.Connects.Add(1)
	if !grant.Expires.IsZero() {
		// The broker closes a connection at its JWT's expiry; so does this.
		t := time.AfterFunc(time.Until(grant.Expires), func() { c.disconnect(packets.DisconnectMaximumConnectTime) })
		go func() { <-c.done; t.Stop() }()
	}
	return time.Duration(keep) * 1500 * time.Millisecond, true
}

func (c *conn) readLoop(deadline time.Duration) {
	for {
		_ = c.nc.SetReadDeadline(time.Now().Add(deadline))
		cp, err := readPacket(c.br, c.s.cfg.MaxPacketSize)
		switch {
		case errors.Is(err, errTooLarge):
			c.disconnect(packets.DisconnectPacketTooLarge)
			return
		case errors.Is(err, errMalformed):
			c.disconnect(packets.DisconnectMalformedPacket)
			return
		case err != nil:
			return
		}
		switch cp.Type {
		case packets.PUBLISH:
			if !c.onPublish(cp.Content.(*packets.Publish)) {
				return
			}
		case packets.PUBACK:
			// The device's ack of a QoS 1 downlink. Downlinks are live (see deliver), so nothing to settle.
		case packets.SUBSCRIBE:
			c.onSubscribe(cp.Content.(*packets.Subscribe))
		case packets.UNSUBSCRIBE:
			c.onUnsubscribe(cp.Content.(*packets.Unsubscribe))
		case packets.PINGREQ:
			c.write(packets.NewControlPacket(packets.PINGRESP), true)
		case packets.DISCONNECT:
			return
		case packets.AUTH:
			c.disconnect(0x8C) // Bad authentication method: no enhanced auth
			return
		default: // CONNECT again, PUBREC/PUBREL/PUBCOMP (no QoS 2 is ever granted)
			c.disconnect(packets.DisconnectProtocolError)
			return
		}
	}
}

// onPublish handles one inbound PUBLISH; false ends the connection.
func (c *conn) onPublish(p *packets.Publish) bool {
	s := c.s
	switch {
	case p.QoS > 1:
		c.disconnect(packets.DisconnectQoSNotSupported)
		return false
	case p.Retain:
		c.disconnect(packets.DisconnectRetainNotSupported)
		return false
	case p.Properties != nil && p.Properties.TopicAlias != nil:
		c.disconnect(packets.DisconnectTopicAliasInvalid) // Topic Alias Maximum is 0
		return false
	}
	subject, err := TopicToSubject(p.Topic)
	refusal := byte(0)
	switch {
	case err != nil:
		refusal = packets.PubackTopicNameInvalid
	case !Allowed(c.grant.Pub, subject):
		// 🔑 A DELIBERATE WIRE CHANGE from the 3.1.1 gateway, which drops a publish it may not make
		// and still PUBACKs it. MQTT 5 can say so; this does.
		refusal = packets.PubackNotAuthorized
	}
	if refusal != 0 {
		s.Stats.Denied.Add(1)
		if p.QoS == 1 {
			return c.enqueue(pendingAck{pid: p.PacketID, code: refusal})
		}
		return true
	}
	msg := &nats.Msg{Subject: subject, Data: p.Payload}
	if p.QoS == 0 {
		s.Stats.Published0.Add(1)
		_ = s.nc.PublishMsg(msg)
		return true
	}
	s.Stats.Published1.Add(1)
	fut, err := s.js.PublishMsgAsync(msg)
	if err != nil {
		return c.enqueue(pendingAck{pid: p.PacketID, code: packets.PubackUnspecifiedError})
	}
	return c.enqueue(pendingAck{pid: p.PacketID, fut: fut})
}

// enqueue hands a PUBACK to ackLoop in arrival order. The queue holds ReceiveMaximum entries, so a
// client that exceeds its quota is simply not read until acks drain (backpressure, not 0x93).
func (c *conn) enqueue(p pendingAck) bool {
	select {
	case c.acks <- p:
		return true
	case <-c.done:
		return false
	}
}

// ackLoop writes PUBACKs in arrival order, each only once its JetStream ack (or failure) is known.
func (c *conn) ackLoop() {
	s := c.s
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		var p pendingAck
		select {
		case p = <-c.acks:
		default:
			// Nothing queued: push out whatever PUBACKs are buffered before blocking.
			if !c.flush() {
				return
			}
			select {
			case p = <-c.acks:
			case <-c.done:
				return
			}
		}
		code := p.code
		if p.fut != nil {
			// 🔴 Each channel of a future yields its value ONCE: a non-blocking peek that receives it
			// must keep it, or the blocking wait below waits for a value already taken.
			settled := true
			select {
			case <-p.fut.Ok():
				code = packets.PubackSuccess
			case err := <-p.fut.Err():
				code = jsReason(err)
			default:
				settled = false
				// This ack is not back yet: do not hold the earlier ones behind it.
				if !c.flush() {
					return
				}
			}
			if !settled {
				timer.Reset(s.cfg.AckTimeout)
				select {
				case <-p.fut.Ok():
					code = packets.PubackSuccess
				case err := <-p.fut.Err():
					code = jsReason(err)
				case <-timer.C:
					code = packets.PubackUnspecifiedError
				case <-c.done:
					return
				}
				timer.Stop()
			}
			if code == packets.PubackSuccess {
				s.Stats.Acked.Add(1)
			} else {
				s.Stats.AckFailed.Add(1)
			}
		}
		ack := packets.NewControlPacket(packets.PUBACK)
		pa := ack.Content.(*packets.Puback)
		pa.PacketID, pa.ReasonCode = p.pid, code
		// Buffered; flushed when the queue runs dry or the next ack is still outstanding, so a burst
		// costs one syscall rather than one per message.
		if !c.write(ack, false) {
			return
		}
	}
}

// jsReason maps a JetStream publish failure to a PUBACK reason. A full stream (discard new) is
// 0x97 Quota exceeded, which tells the device to hold the message and retry; anything else is 0x80.
func jsReason(err error) byte {
	var apiErr *nats.APIError
	if errors.As(err, &apiErr) && strings.Contains(strings.ToLower(apiErr.Description), "maximum") {
		return packets.PubackQuotaExceeded
	}
	return packets.PubackUnspecifiedError
}

func (c *conn) onSubscribe(in *packets.Subscribe) {
	ack := packets.NewControlPacket(packets.SUBACK)
	sa := ack.Content.(*packets.Suback)
	sa.PacketID = in.PacketID
	for _, o := range in.Subscriptions {
		sa.Reasons = append(sa.Reasons, c.subscribe(o))
	}
	c.write(ack, true)
}

func (c *conn) subscribe(o packets.SubOptions) byte {
	if strings.HasPrefix(o.Topic, "$share/") {
		return packets.SubackSharedSubscriptionnotsupported
	}
	subject, err := FilterToSubject(o.Topic)
	if err != nil {
		return packets.SubackTopicFilterinvalid
	}
	if !Allowed(c.grant.Sub, subject) {
		c.s.Stats.Denied.Add(1)
		return packets.SubackNotauthorized
	}
	qos := o.QoS
	if qos > 1 {
		qos = 1
	}
	// Live delivery, like the gateway's QoS 0 command publications: a core subscription, no JetStream
	// consumer per device, so there is no per-stream consumer ceiling to hit.
	sub, err := c.s.nc.Subscribe(subject, func(m *nats.Msg) { c.deliver(m, qos) })
	if err != nil {
		return packets.SubackUnspecifiederror
	}
	c.smu.Lock()
	if old := c.subs[o.Topic]; old != nil {
		_ = old.Unsubscribe()
	}
	c.subs[o.Topic] = sub
	c.smu.Unlock()
	return qos
}

func (c *conn) onUnsubscribe(in *packets.Unsubscribe) {
	ack := packets.NewControlPacket(packets.UNSUBACK)
	ua := ack.Content.(*packets.Unsuback)
	ua.PacketID = in.PacketID
	c.smu.Lock()
	for _, t := range in.Topics {
		if sub := c.subs[t]; sub != nil {
			_ = sub.Unsubscribe()
			delete(c.subs, t)
			ua.Reasons = append(ua.Reasons, packets.UnsubackSuccess)
		} else {
			ua.Reasons = append(ua.Reasons, packets.UnsubackNoSubscriptionFound)
		}
	}
	c.smu.Unlock()
	c.write(ack, true)
}

// deliver forwards one downlink. QoS 1 gets a packet id but no redelivery: the platform's downlinks
// are live publications today, and the device's PUBACK is not proof of anything the platform reads.
func (c *conn) deliver(m *nats.Msg, qos byte) {
	out := packets.NewControlPacket(packets.PUBLISH)
	p := out.Content.(*packets.Publish)
	p.Topic, p.Payload, p.QoS = SubjectToTopic(m.Subject), m.Data, qos
	if qos == 1 {
		c.smu.Lock()
		c.pid++
		if c.pid == 0 {
			c.pid = 1
		}
		p.PacketID = c.pid
		c.smu.Unlock()
	}
	c.write(out, true)
}

// write serializes writes from the read loop, the ack loop and NATS delivery callbacks.
func (c *conn) write(cp *packets.ControlPacket, flush bool) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.nc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := cp.WriteTo(c.bw); err != nil {
		return false
	}
	if flush {
		if err := c.bw.Flush(); err != nil {
			return false
		}
	}
	return true
}

func (c *conn) flush() bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.bw.Buffered() == 0 {
		return true
	}
	return c.bw.Flush() == nil
}

func (c *conn) disconnect(code byte) {
	d := packets.NewControlPacket(packets.DISCONNECT)
	d.Content.(*packets.Disconnect).ReasonCode = code
	c.write(d, true)
	c.close()
}

func (c *conn) close() {
	c.once.Do(func() {
		close(c.done)
		c.smu.Lock()
		for _, sub := range c.subs {
			_ = sub.Unsubscribe()
		}
		c.subs = nil
		c.smu.Unlock()
		_ = c.nc.Close()
		if c.clientID != "" {
			c.s.unregister(c)
		}
	})
}
