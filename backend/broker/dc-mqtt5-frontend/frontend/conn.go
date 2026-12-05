// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// pendingAck is one QoS 1 PUBLISH awaiting its PUBACK: either a JetStream future, or a reason code
// already decided (a refusal), which still goes out in arrival order.
//
// stream names the Preview queue an append was sent to; only a PubAck from that stream can turn
// into a success PUBACK. reserved is the queue capacity the append holds until its outcome is known.
type pendingAck struct {
	pid          uint16
	fut          nats.PubAckFuture
	code         byte
	closeAfter   bool
	stream       string
	bytes        int
	lane         messaging.MQTT5Lane
	reserved     int64
	seenSequence uint64
}

type conn struct {
	s  *Server
	nc net.Conn
	br *bufio.Reader

	wmu             sync.Mutex
	bw              *bufio.Writer
	connected       bool
	inflight        map[uint16]struct{}
	bufferedAcks    []uint16
	bufferedSuccess int64

	ctx               context.Context
	cancel            context.CancelFunc
	candidateID       string
	budget            *tenantBudget
	subscriptionCount int
	connectedAt       time.Time
	finished          chan struct{}
	clientID          string
	origin            string
	maxWire           uint32
	grant             *Grant
	queueEpoch        [messaging.MQTT5LaneCount]time.Time
	acks              chan pendingAck
	done              chan struct{}
	once              sync.Once

	smu  sync.Mutex
	subs map[string]*nats.Subscription
	down downlinks
}

func (c *conn) handle() {
	defer c.close()
	defer func() {
		if recover() != nil {
			log.Error().Msg("MQTT 5 front end: connection handler panicked; connection closed.")
		}
	}()
	keepAlive, ok := c.connect()
	if !ok {
		return
	}
	ackDone := make(chan struct{})
	go func() {
		defer close(ackDone)
		c.ackLoop()
	}()
	defer func() {
		c.close()
		<-ackDone
		for len(c.acks) > 0 {
			go c.abandonPublish(<-c.acks)
		}
	}()
	go c.watchDownlinkAcks()
	c.readLoop(keepAlive)
}

// connect reads and answers CONNECT. It returns the read deadline to hold the connection to.
func (c *conn) connect() (time.Duration, bool) {
	s := c.s
	deadline := time.Now().Add(s.cfg.ConnectTimeout)
	_ = c.nc.SetDeadline(deadline)
	cp, err := readPacket(c.br, s.cfg.MaxPacketSize)
	if errors.Is(err, errNotVersion5) {
		// A 3.1.1/3.1 client: answer in ITS protocol (CONNACK return code 1, unacceptable protocol
		// version) so it can tell what happened. That client belongs on the 3.1.1 gateway listener.
		_ = c.nc.SetWriteDeadline(time.Now().Add(s.cfg.WriteTimeout))
		_, _ = c.nc.Write([]byte{0x20, 0x02, 0x00, 0x01})
		return 0, false
	}
	refuse := func(code byte, why string) (time.Duration, bool) {
		s.Stats.Refused.Add(1)
		ack := packets.NewControlPacket(packets.CONNACK)
		ca := ack.Content.(*packets.Connack)
		ca.ReasonCode = code
		if why != "" {
			ca.Properties.ReasonString = why
			if !c.controlFits(ack) {
				ca.Properties.ReasonString = ""
			}
		}
		c.write(ack)
		return 0, false
	}
	switch {
	case errors.Is(err, errProtocol):
		return refuse(packets.ConnackProtocolError, "")
	case err != nil || cp.Type != packets.CONNECT:
		return 0, false
	}
	in := cp.Content.(*packets.Connect)
	defer clear(in.Password)
	c.down.maximum = maxDownlinkInflight
	if p := in.Properties; p != nil {
		if p.MaximumPacketSize != nil {
			c.maxWire = min(c.maxWire, *p.MaximumPacketSize)
		}
		if p.ReceiveMaximum != nil {
			c.down.maximum = min(c.down.maximum, int(*p.ReceiveMaximum))
		}
	}
	switch {
	case in.ProtocolName != "MQTT":
		return refuse(packets.ConnackProtocolError, "")
	case in.ClientID == "":
		// DeviceChain pins the client id to the device; a server-assigned one can never match.
		return refuse(packets.ConnackInvalidClientID, "")
	case in.WillFlag:
		why := "will messages are not implemented by this front end"
		if p := in.Properties; p != nil && p.RequestProblemInfo != nil && *p.RequestProblemInfo == 0 {
			why = ""
		}
		return refuse(packets.ConnackImplementationSpecificError, why)
	case in.Properties != nil && in.Properties.AuthMethod != "":
		return refuse(packets.ConnackBadAuthenticationMethod, "")
	case strings.HasSuffix(in.Username, ":@x509"):
		return refuse(packets.ConnackNotAuthorized, "")
	}
	if !s.RouteReady() {
		s.Stats.AuthUnavailable.Add(1)
		return refuse(0x88, "")
	}
	s.mu.Lock()
	c.candidateID = in.ClientID
	s.mu.Unlock()
	ctx, cancel := context.WithDeadline(c.ctx, deadline)
	defer cancel()
	grant, err := c.authorize(ctx, in.Username, in.Password, in.ClientID)
	if err != nil {
		if errors.Is(err, ErrNotAuthorized) {
			return refuse(packets.ConnackNotAuthorized, "")
		}
		s.Stats.AuthUnavailable.Add(1)
		return refuse(0x88, "") // Server unavailable
	}
	if ctx.Err() != nil {
		s.Stats.AuthUnavailable.Add(1)
		return refuse(0x88, "")
	}
	if grant == nil || (!grant.Expires.IsZero() && !time.Now().Before(grant.Expires)) {
		return refuse(packets.ConnackNotAuthorized, "")
	}
	if s.cfg.Instance != "" {
		bound, err := messaging.ReadMQTT5Queues(ctx, s.js, s.cfg.Instance, s.cfg.RawUplinks)
		if err != nil {
			return refuse(packets.ConnackServerUnavailable, "")
		}
		for lane, queue := range bound.Lanes {
			c.queueEpoch[lane] = queue.Created
		}
	}
	// MQTT No Local compares ClientIDs, including when the same ID reconnects on another replica.
	origin := sha256.Sum256([]byte(in.ClientID))
	c.origin = hex.EncodeToString(origin[:])
	c.grant = grant
	c.acks = make(chan pendingAck, s.cfg.ReceiveMaximum)
	c.inflight = make(map[uint16]struct{})

	keep := in.KeepAlive
	ack := packets.NewControlPacket(packets.CONNACK)
	ca := ack.Content.(*packets.Connack)
	p := ca.Properties
	rm, mq, zero, one, mps := s.cfg.ReceiveMaximum, byte(1), byte(0), byte(1), s.cfg.MaxPacketSize
	p.ReceiveMaximum, p.MaximumQOS, p.RetainAvailable, p.WildcardSubAvailable = &rm, &mq, &zero, &one
	p.SubIDAvailable, p.SharedSubAvailable, p.MaximumPacketSize = &one, &zero, &mps
	if in.Properties != nil && in.Properties.SessionExpiryInterval != nil && *in.Properties.SessionExpiryInterval != 0 {
		var noSession uint32
		p.SessionExpiryInterval = &noSession
	}
	if keep == 0 || keep > 1200 {
		keep = 300
		p.ServerKeepAlive = &keep
	}
	if !c.controlFits(ack) {
		return 0, false
	}
	// 🔴 Readiness is decided ONCE, atomically with registration: capacity can vanish between any
	// earlier check and this one (another session's publish takes the last queue slot). Whatever
	// register refuses is still ANSWERED with a CONNACK, so the device can tell a refusal from a
	// network fault.
	if code := s.register(c, in.ClientID); code != packets.ConnackSuccess {
		if code == packets.ConnackServerUnavailable {
			s.Stats.AuthUnavailable.Add(1)
		}
		return refuse(code, "")
	}
	if !c.accept(ack) {
		return 0, false
	}
	s.mu.Lock()
	if c.ctx.Err() != nil || s.sessions[c.clientID] != c {
		s.mu.Unlock()
		return 0, false
	}
	c.connectedAt = time.Now()
	s.refundSource(c.nc.RemoteAddr())
	s.publishPresence(c, time.Time{})
	s.mu.Unlock()
	s.Stats.Connects.Add(1)
	if !grant.Expires.IsZero() {
		// The broker closes a connection at its JWT's expiry; so does this.
		t := time.AfterFunc(time.Until(grant.Expires), func() { c.disconnect(packets.DisconnectMaximumConnectTime) })
		go func() { <-c.done; t.Stop() }()
	}
	return time.Duration(keep) * 1500 * time.Millisecond, true
}

func (c *conn) accept(ack *packets.ControlPacket) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.connected = c.writeLocked(ack)
	return c.connected
}

func (c *conn) authorize(parent context.Context, username string, password []byte, clientID string) (*Grant, error) {
	ctx, cancel := context.WithTimeout(parent, c.s.cfg.AuthTimeout)
	defer cancel()
	return c.s.auth.Authorize(ctx, username, password, clientID)
}

func (c *conn) readLoop(deadline time.Duration) {
	for {
		select {
		case <-c.done:
			return
		default:
		}
		_ = c.nc.SetReadDeadline(time.Now().Add(deadline))
		cp, err := readPacket(c.br, c.s.cfg.MaxPacketSize)
		switch {
		case errors.Is(err, errTooLarge):
			c.disconnect(packets.DisconnectPacketTooLarge)
			return
		case errors.Is(err, errMalformed):
			c.disconnect(packets.DisconnectMalformedPacket)
			return
		case errors.Is(err, errProtocol):
			c.disconnect(packets.DisconnectProtocolError)
			return
		case errors.Is(err, errQuota):
			c.disconnect(0x97) // Quota exceeded
			return
		case err != nil:
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				c.disconnect(0x8D) // Keep Alive timeout
			}
			return
		}
		if !c.s.serving() {
			return
		}
		if c.grantExpired() {
			c.disconnect(packets.DisconnectMaximumConnectTime)
			return
		}
		switch cp.Type {
		case packets.PUBLISH:
			if !c.onPublish(cp.Content.(*packets.Publish), cp.forwardedProperties) {
				return
			}
		case packets.PUBACK:
			c.onDownlinkAck(cp.Content.(*packets.Puback).PacketID)
		case packets.SUBSCRIBE:
			c.onSubscribe(cp.Content.(*packets.Subscribe))
		case packets.UNSUBSCRIBE:
			c.onUnsubscribe(cp.Content.(*packets.Unsubscribe))
		case packets.PINGREQ:
			c.write(packets.NewControlPacket(packets.PINGRESP))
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

func (c *conn) grantExpired() bool {
	return !c.grant.Expires.IsZero() && !time.Now().Before(c.grant.Expires)
}

// onPublish handles one inbound PUBLISH; false ends the connection.
func (c *conn) onPublish(p *packets.Publish, properties []byte) bool {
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
	if p.QoS == 1 {
		if code := c.reserveInbound(p.PacketID); code != 0 {
			c.disconnect(code)
			return false
		}
	}
	subject, err := authorizedSubject(p.Topic, c.grant.Pub, false)
	refusal := byte(0)
	switch {
	case errors.Is(err, errGrant):
		// 🔑 A DELIBERATE WIRE CHANGE from the 3.1.1 gateway, which drops a publish it may not make
		// and still PUBACKs it. MQTT 5 can say so; this does.
		refusal = packets.PubackNotAuthorized
	case err != nil:
		refusal = packets.PubackTopicNameInvalid
	}
	var queue messaging.MQTT5QueueTarget
	if refusal == 0 && s.cfg.Instance != "" {
		var enabled bool
		queue, enabled = messaging.MQTT5QueueFor(s.cfg.Instance, subject, s.cfg.RawUplinks)
		if !enabled {
			refusal = packets.PubackNotAuthorized
		}
	}
	if refusal != 0 {
		s.Stats.Denied.Add(1)
		if p.QoS == 1 {
			return c.enqueue(pendingAck{pid: p.PacketID, code: refusal})
		}
		c.disconnect(refusal) // Topic Name Invalid and Not Authorized are also DISCONNECT reasons.
		return false
	}
	charge := 0
	var size int
	if s.cfg.Instance != "" {
		size = len(p.Payload) + len(p.Topic) + len(properties)*2 + publishOverhead
		charge = size
		if p.QoS == 1 {
			charge = publishCharge(size)
		}
		if !c.chargePublish(charge) {
			if p.QoS == 1 {
				s.Stats.QuotaRefused.Add(1)
				return c.enqueue(pendingAck{pid: p.PacketID, code: packets.PubackQuotaExceeded})
			}
			s.Stats.Publish0Failed.Add(1)
			return true
		}
	}
	msg := &nats.Msg{Subject: subject, Data: p.Payload, Header: nats.Header{}}
	msg.Header.Set(originHeader, c.origin)
	msg.Header.Set(qosHeader, string('0'+rune(p.QoS)))
	if len(properties) != 0 {
		msg.Header.Set(propertiesHeader, encodeForwardedProperties(properties))
	}
	if p.QoS == 0 {
		defer c.releasePublish(charge)
		if !s.nc.IsConnected() || s.nc.PublishMsg(msg) != nil {
			s.Stats.Publish0Failed.Add(1)
		} else {
			s.Stats.Published0.Add(1)
		}
		return true
	}
	var opts []nats.PubOpt
	pending := pendingAck{pid: p.PacketID, bytes: charge}
	if queue.Stream != "" {
		// 🔴 Only into a queue this replica has just verified, with room reserved against that
		// verification. Not serving, no verified sample, or no room: refused here, in-band (0x97),
		// before anything is appended — the device keeps the message, the session stays open.
		before := s.queues.Load()
		if before != nil && !c.queueEpoch[queue.Lane].Equal(before.Lanes[queue.Lane].Created) {
			c.releasePublish(charge)
			return c.enqueue(pendingAck{pid: p.PacketID, code: packets.PubackUnspecifiedError, closeAfter: true})
		}
		if !s.serving() || before == nil || !s.reserveQueue(before, queue.Lane, int64(size)) {
			c.releasePublish(charge)
			s.Stats.QuotaRefused.Add(1)
			return c.enqueue(pendingAck{pid: p.PacketID, code: packets.PubackQuotaExceeded})
		}
		msg.Subject = queue.Subject
		if !c.grant.TenantIncarnation.IsZero() {
			msg.Header.Set(messaging.MQTT5HeaderTenantIncarnation, c.grant.TenantIncarnation.UTC().Format(time.RFC3339Nano))
		}
		pending.stream, pending.lane, pending.reserved = queue.Stream, queue.Lane, int64(size)
		pending.seenSequence = before.Lanes[queue.Lane].LastSequence
		opts = append(opts, nats.ExpectStream(pending.stream))
	}
	s.Stats.Published1.Add(1)
	fut, err := s.js.PublishMsgAsync(msg, opts...)
	if err != nil {
		if pending.stream == "" {
			s.Stats.AckFailed.Add(1)
		}
		c.settlePublish(pending)
		pending.reserved, pending.bytes = 0, 0
		pending.code = jsReason(err)
		if pending.code == packets.PubackQuotaExceeded {
			s.Stats.QuotaRefused.Add(1)
		}
	}
	pending.fut = fut
	return c.enqueue(pending)
}

// enqueue hands a PUBACK to ackLoop in arrival order. Each entry already owns an inbound slot.
func (c *conn) enqueue(p pendingAck) bool {
	select {
	case c.acks <- p:
		return true
	case <-c.done:
		go c.abandonPublish(p)
		return false
	}
}

// ackLoop writes PUBACKs in arrival order, each only once its JetStream ack (or failure) is known.
func (c *conn) ackLoop() {
	s := c.s
	for {
		var p pendingAck
		select {
		case p = <-c.acks:
		default:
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
		var ack *nats.PubAck
		if p.fut != nil {
			// 🔴 Each channel of a future yields its value ONCE: a non-blocking peek that receives it
			// must keep it, or the blocking wait below waits for a value already taken.
			settled := true
			select {
			case ack = <-p.fut.Ok():
				code = p.ackReason(ack)
			case err := <-p.fut.Err():
				code = jsReason(err)
			default:
				settled = false
				// This ack is not back yet: do not hold the earlier ones behind it.
				if !c.flush() {
					go c.abandonPublish(p)
					return
				}
			}
			if !settled {
				select {
				case ack = <-p.fut.Ok():
					code = p.ackReason(ack)
				case err := <-p.fut.Err():
					code = jsReason(err)
				case <-c.done:
					go c.abandonPublish(p)
					return
				}
			}
			c.settlePublish(p)
		}
		if ack != nil && p.stream != "" && s.cfg.Instance != "" {
			code, p.closeAfter = c.verifyQueueAck(p, ack, code)
		}
		if p.fut != nil && code != packets.PubackSuccess {
			s.Stats.AckFailed.Add(1)
			if p.stream != "" && code != packets.PubackQuotaExceeded && !p.closeAfter {
				// 🔴 AMBIGUOUS: no answer, or an answer that is not the queue's own (another stream,
				// a duplicate, no sequence). The record may or may not be stored, so neither success
				// nor a refusal is true. Flush the committed prefix and close: this packet and its
				// suffix stay unacknowledged for the device to resend.
				c.flush()
				c.close()
				return
			}
			// DEFINITE: the queue itself refused the record as full. Nothing was stored, so the
			// device is told so in-band and the session goes on.
		}
		out := packets.NewControlPacket(packets.PUBACK)
		pa := out.Content.(*packets.Puback)
		pa.PacketID, pa.ReasonCode = p.pid, code
		// Buffered; flushed when the queue runs dry or the next ack is still outstanding, so a burst
		// costs one syscall rather than one per message.
		if !c.writeAck(out, p.pid, p.fut != nil && code == packets.PubackSuccess) {
			return
		}
		if p.closeAfter {
			c.flush()
			c.close()
			return
		}
	}
}

// A JetStream PubAck identifies a stream by name alone. Check after the append so a replacement
// that reused both the name and the sequence cannot confirm a publish under the old binding.
func (c *conn) verifyQueueAck(p pendingAck, ack *nats.PubAck, code byte) (byte, bool) {
	ctx, cancel := context.WithTimeout(c.ctx, c.s.cfg.AckTimeout)
	defer cancel()
	state, err := messaging.ReadMQTT5Queue(ctx, c.s.js, c.s.cfg.Instance, p.lane, c.s.cfg.RawUplinks)
	if err != nil {
		return packets.PubackUnspecifiedError, code == packets.PubackSuccess
	}
	if !state.Created.Equal(c.queueEpoch[p.lane]) {
		return packets.PubackUnspecifiedError, true
	}
	if state.LastSequence < ack.Sequence {
		return packets.PubackUnspecifiedError, false
	}
	return code, false
}

func (c *conn) settlePublish(p pendingAck) {
	c.s.finishQueueAppend(p.lane, p.reserved)
	c.releasePublish(p.bytes)
}

func (c *conn) abandonPublish(p pendingAck) {
	if p.fut != nil && p.bytes != 0 {
		select {
		case <-p.fut.Ok():
		case <-p.fut.Err():
		case <-c.s.ctx.Done():
		}
	}
	c.settlePublish(p)
}

// ackReason accepts a PubAck as durable acceptance only when it is the expected queue's own record
// of THIS append: the queue's name, a sequence, and not a duplicate of an earlier one.
func (p pendingAck) ackReason(ack *nats.PubAck) byte {
	if p.stream != "" && (ack == nil || ack.Stream != p.stream || ack.Sequence <= p.seenSequence || ack.Duplicate) {
		return packets.PubackUnspecifiedError
	}
	return packets.PubackSuccess
}

// The broker's error codes for a record it refused to store: JSStreamStoreFailedF (here, a
// discard-new stream at a cap) and JSStorageResourcesExceededErr. nats.go names neither.
const (
	jsErrCodeStreamStoreFailed        nats.ErrorCode = 10077
	jsErrCodeStorageResourcesExceeded nats.ErrorCode = 10047
)

// jsReason maps a JetStream publish failure to a PUBACK reason. Only the queue's own refusal to
// store — full under discard-new, or out of storage — is 0x97 Quota exceeded: a definite "not
// stored" the device can act on. Every other failure is 0x80 and, for a queued append, ambiguous.
func jsReason(err error) byte {
	if errors.Is(err, nats.ErrTooManyStalledMsgs) {
		return packets.PubackQuotaExceeded
	}
	var apiErr *nats.APIError
	if errors.As(err, &apiErr) {
		full := apiErr.ErrorCode == jsErrCodeStreamStoreFailed && strings.HasPrefix(strings.ToLower(apiErr.Description), "maximum")
		if full || apiErr.ErrorCode == jsErrCodeStorageResourcesExceeded {
			return packets.PubackQuotaExceeded
		}
	}
	return packets.PubackUnspecifiedError
}

func (c *conn) onSubscribe(in *packets.Subscribe) {
	ack := packets.NewControlPacket(packets.SUBACK)
	sa := ack.Content.(*packets.Suback)
	sa.PacketID = in.PacketID
	var id *int
	if in.Properties != nil {
		id = in.Properties.SubscriptionIdentifier
	}
	granted := false
	for _, o := range in.Subscriptions {
		code := c.subscribe(o, id)
		granted = granted || code < 0x80
		sa.Reasons = append(sa.Reasons, code)
	}
	if granted && c.s.nc.FlushTimeout(c.s.cfg.WriteTimeout) != nil {
		c.disconnect(0x80) // Unspecified error
		return
	}
	c.write(ack)
}

func (c *conn) subscribe(o packets.SubOptions, id *int) byte {
	if strings.HasPrefix(o.Topic, "$share/") {
		return packets.SubackSharedSubscriptionnotsupported
	}
	subject, err := authorizedSubject(o.Topic, c.grant.Sub, true)
	if errors.Is(err, errGrant) {
		c.s.Stats.Denied.Add(1)
		return packets.SubackNotauthorized
	}
	if err != nil {
		return packets.SubackTopicFilterinvalid
	}
	if c.s.cfg.Instance != "" && !Allowed(messaging.MQTT5SubscribeSubjects(c.s.cfg.Instance), subject) {
		return packets.SubackNotauthorized
	}
	qos := min(o.QoS, 1)
	c.smu.Lock()
	defer c.smu.Unlock()
	if c.subs == nil {
		return packets.SubackUnspecifiederror
	}
	old := c.subs[o.Topic]
	if old == nil {
		if len(c.subs) >= maxSubscriptions || !c.reserveSubscription() {
			return 0x97 // Quota exceeded
		}
	}
	admitted := false
	defer func() {
		if old == nil && !admitted {
			c.releaseSubscription()
		}
	}()
	// Live delivery, like the gateway's QoS 0 command publications: a core subscription, no JetStream
	// consumer per device, so there is no per-stream consumer ceiling to hit.
	var sub *nats.Subscription
	sub, err = c.s.nc.Subscribe(subject, func(m *nats.Msg) {
		c.smu.Lock()
		active := c.subs[o.Topic] == sub
		c.smu.Unlock()
		if active {
			c.deliver(m, qos, o.NoLocal, id)
		}
	})
	if err != nil {
		return packets.SubackUnspecifiederror
	}
	if err := sub.SetPendingLimits(16, 128<<10); err != nil {
		_ = sub.Unsubscribe()
		return packets.SubackUnspecifiederror
	}
	c.watchDownlinkDrops(sub)
	if old != nil {
		_ = old.Unsubscribe()
	}
	c.subs[o.Topic] = sub
	admitted = true
	return qos
}

func (c *conn) onUnsubscribe(in *packets.Unsubscribe) {
	ack := packets.NewControlPacket(packets.UNSUBACK)
	ua := ack.Content.(*packets.Unsuback)
	ua.PacketID = in.PacketID
	c.smu.Lock()
	for _, t := range in.Topics {
		if _, err := FilterToSubject(t); err != nil {
			ua.Reasons = append(ua.Reasons, 0x8F) // Topic Filter invalid
			continue
		}
		if sub := c.subs[t]; sub != nil {
			_ = sub.Unsubscribe()
			delete(c.subs, t)
			c.releaseSubscription()
			ua.Reasons = append(ua.Reasons, packets.UnsubackSuccess)
		} else {
			ua.Reasons = append(ua.Reasons, packets.UnsubackNoSubscriptionFound)
		}
	}
	c.smu.Unlock()
	c.write(ack)
}

func (c *conn) reserveInbound(id uint16) byte {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, exists := c.inflight[id]; exists {
		return packets.DisconnectProtocolError
	}
	if len(c.inflight) >= int(c.s.cfg.ReceiveMaximum) {
		return 0x93 // Receive Maximum exceeded
	}
	c.inflight[id] = struct{}{}
	return 0
}

func (c *conn) controlFits(cp *packets.ControlPacket) bool {
	parts, err := cp.Content.Buffers()
	if err != nil {
		return false
	}
	var size uint32
	for _, part := range parts {
		size += uint32(len(part))
	}
	return size+uint32(1+vbiSize(size)) <= c.maxWire
}

// write serializes control packets with the PUBACK loop and NATS delivery callbacks.
func (c *conn) write(cp *packets.ControlPacket) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.writeLocked(cp)
}

func (c *conn) writeLocked(cp *packets.ControlPacket) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	if !c.controlFits(cp) {
		c.close()
		return false
	}
	c.writeDeadline()
	if _, err := cp.WriteTo(c.bw); err != nil {
		c.close()
		return false
	}
	return c.flushLocked()
}

func (c *conn) writeAck(cp *packets.ControlPacket, id uint16, success bool) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if !c.controlFits(cp) {
		c.close()
		return false
	}
	// Keep bufio from flushing these PUBACKs implicitly. Slots are released with the flush.
	if c.bw.Available() < 8 && !c.flushLocked() {
		return false
	}
	if _, err := cp.WriteTo(c.bw); err != nil {
		c.close()
		return false
	}
	c.bufferedAcks = append(c.bufferedAcks, id)
	if success {
		c.bufferedSuccess++
	}
	return true
}

func (c *conn) flush() bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.flushLocked()
}

func (c *conn) flushLocked() bool {
	if c.bw.Buffered() != 0 {
		c.writeDeadline()
		if err := c.bw.Flush(); err != nil {
			c.close()
			return false
		}
	}
	for _, id := range c.bufferedAcks {
		delete(c.inflight, id)
	}
	c.bufferedAcks = c.bufferedAcks[:0]
	c.s.Stats.Acked.Add(c.bufferedSuccess)
	c.bufferedSuccess = 0
	return true
}

func (c *conn) writeDeadline() {
	_ = c.nc.SetWriteDeadline(time.Now().Add(c.s.cfg.WriteTimeout))
}

func (c *conn) disconnect(code byte) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.connected {
		d := packets.NewControlPacket(packets.DISCONNECT)
		d.Content.(*packets.Disconnect).ReasonCode = code
		c.writeLocked(d)
	}
	c.close()
}

func (c *conn) close() {
	c.once.Do(func() {
		close(c.done)
		c.cancel()
		_ = c.nc.Close()
		c.smu.Lock()
		for _, sub := range c.subs {
			_ = sub.Unsubscribe()
		}
		c.subs = nil
		c.smu.Unlock()
		c.s.unregister(c)
	})
}
