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

type conn struct {
	s  *Server
	nc net.Conn
	br *bufio.Reader

	wmu       sync.Mutex
	writeBy   time.Time // under wmu: when the authority for the packet being written ends, if it does
	bw        *bufio.Writer
	connected bool

	ctx               context.Context
	cancel            context.CancelFunc
	candidateID       string
	budget            *tenantBudget
	subscriptionCount int
	subscriptionOps   opBucket
	connectedAt       time.Time
	finished          chan struct{}
	clientID          string
	origin            string
	maxWire           uint32
	grant             *Grant
	admitBy           time.Time // when the policy answer that admits this CONNECT ends; zero in a build that asks for none
	qos1              bool
	done              chan struct{}
	once              sync.Once

	smu  sync.Mutex
	subs map[string]*nats.Subscription
	down downlinks

	// The reader cannot see a downlink PUBACK while it waits on a QoS 1 append, so that wait
	// does not count against the downlink acknowledgement deadline (watchDownlinkAcks).
	bmu         sync.Mutex
	blockSince  time.Time     // when the reader started waiting on an append; zero if not
	blockedDone time.Duration // total of the finished append waits
}

// readerBlocked reports the total time the reader has spent waiting on QoS 1 appends, the
// current wait included, and whether it is waiting now.
func (c *conn) readerBlocked(now time.Time) (time.Duration, bool) {
	c.bmu.Lock()
	defer c.bmu.Unlock()
	if c.blockSince.IsZero() {
		return c.blockedDone, false
	}
	return c.blockedDone + max(0, now.Sub(c.blockSince)), true
}

// blockReader marks the reader as waiting on a QoS 1 append until the returned func runs.
func (c *conn) blockReader() func() {
	c.bmu.Lock()
	c.blockSince = time.Now()
	c.bmu.Unlock()
	return func() {
		c.bmu.Lock()
		c.blockedDone += max(0, time.Since(c.blockSince))
		c.blockSince = time.Time{}
		c.bmu.Unlock()
	}
}

func (c *conn) handle() {
	if c.s.downlinkModes != nil && c.s.cfg.Instance != "" {
		defer c.finishDrainWork()
	}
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
	go c.watchDownlinkAcks()
	c.readLoop(keepAlive)
}

// connect reads and answers CONNECT. It returns the read deadline to hold the connection to.
func (c *conn) connect() (time.Duration, bool) {
	s := c.s
	deadline := time.Now().Add(s.cfg.ConnectTimeout)
	_ = c.nc.SetDeadline(deadline)
	// The first packet must be CONNECT. Judge it on the fixed header's first byte, before its
	// Remaining Length is read or any body is buffered and decoded on an unauthenticated socket.
	if first, err := c.br.Peek(1); err != nil || first[0]>>4 != packets.CONNECT {
		return 0, false
	}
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
	case errors.Is(err, errEnhancedAuth):
		// Refused by property PRESENCE: an empty Authentication Method, or Authentication Data
		// without one, is still a request for enhanced authentication.
		return refuse(packets.ConnackBadAuthenticationMethod, "")
	case errors.Is(err, errQuota):
		return refuse(packets.ConnackQuotaExceeded, "")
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
	if code := c.beginConnect(in.ClientID); code != packets.ConnackSuccess {
		return refuse(code, "")
	}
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
	if s.downlinkModes != nil {
		// The grant can have waited here while the tenant's route closed, and the pod that issued it
		// may predate the route's fence. Ask after authorization, so that an unauthenticated peer
		// spends no policy question.
		until, ok := s.downlinkModes.shadow(ctx, grant.Tenant)
		if !ok {
			s.Stats.AuthUnavailable.Add(1)
			return refuse(packets.ConnackServerUnavailable, "")
		}
		c.admitBy = until
	}
	// A grant without a tenant incarnation (a responder or user-management that predates it)
	// still opens a QoS 0 session; accept advertises QoS 1 only for a stamped grant.
	// MQTT No Local compares ClientIDs, including when the same ID reconnects on another replica.
	origin := sha256.Sum256([]byte(in.ClientID))
	c.origin = hex.EncodeToString(origin[:])
	c.grant = grant

	keep := in.KeepAlive
	ack := packets.NewControlPacket(packets.CONNACK)
	ca := ack.Content.(*packets.Connack)
	p := ca.Properties
	zero, one, mps := byte(0), byte(1), s.cfg.MaxPacketSize
	p.MaximumQOS, p.RetainAvailable, p.WildcardSubAvailable = &zero, &zero, &one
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
	// Recheck readiness atomically with registration after authorization.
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

// admissionCurrent reports whether the policy answer that admits this CONNECT still holds.
func (c *conn) admissionCurrent() bool {
	return c.admitBy.IsZero() || time.Now().Before(c.admitBy)
}

func (c *conn) accept(ack *packets.ControlPacket) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	// The write ends with the policy answer. If that ran out during the wait for the write lock, the
	// deadline has passed and nothing is written.
	c.writeBy = c.admitBy
	defer func() { c.writeBy = time.Time{} }()
	// Check the rollout proof again immediately before writing CONNACK.
	if c.s.qos1 != nil && c.s.qos1FleetReady() && c.s.qos1.currentSample() != nil && !c.grant.TenantIncarnation.IsZero() {
		p := ack.Content.(*packets.Connack).Properties
		p.MaximumQOS = new(byte(1))
		p.ReceiveMaximum = new(uint16(1))
		if !c.controlFits(ack) {
			return false
		}
		c.qos1 = true
	}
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
		case errors.Is(err, errTopicNameLimit):
			c.disconnect(packets.DisconnectTopicNameInvalid)
			return
		case errors.Is(err, errTopicFilterLimit):
			c.disconnect(packets.DisconnectTopicFilterInvalid)
			return
		case errors.Is(err, errEnhancedAuth):
			c.disconnect(packets.DisconnectProtocolError) // a second CONNECT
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
		default: // CONNECT again, PUBREC/PUBREL/PUBCOMP (no QoS 2 uplinks)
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
	case p.QoS > 1 || (p.QoS == 1 && !c.qos1):
		c.disconnect(packets.DisconnectQoSNotSupported)
		return false
	case p.Retain:
		c.disconnect(packets.DisconnectRetainNotSupported)
		return false
	case p.Properties != nil && p.Properties.TopicAlias != nil:
		c.disconnect(packets.DisconnectTopicAliasInvalid) // Topic Alias Maximum is 0
		return false
	}
	// charge spends the tenant's publish budget; false means the PUBLISH was answered.
	cost, charged := len(p.Payload)+len(p.Topic)+len(properties)*2+publishFramingBytes, false
	charge := func() (ok, open bool) {
		if s.cfg.Instance == "" {
			return true, true
		}
		if !c.chargePublish(cost) {
			if p.QoS == 1 {
				s.Stats.QoS1QuotaRefused.Add(1)
				return false, c.publishAck(p.PacketID, packets.PubackQuotaExceeded)
			}
			s.Stats.Publish0Failed.Add(1)
			return false, true
		}
		charged = true
		return true, true
	}
	defer func() {
		if charged {
			c.releasePublish(cost)
		}
	}()
	// A refused QoS 1 PUBLISH keeps the connection open, so it is charged BEFORE it is
	// authorized: a denied topic costs what an accepted one does, or a device could spend the
	// listener's work without spending its tenant's budget. A denied QoS 0 PUBLISH closes the
	// connection, and keeps its original order.
	if p.QoS == 1 {
		if ok, open := charge(); !ok {
			return open
		}
	}
	subject, err := authorizedSubject(p.Topic, c.grant.Pub, false)
	switch {
	case errors.Is(err, errGrant):
		return c.denyPublish(p, packets.PubackNotAuthorized)
	case err != nil:
		return c.denyPublish(p, packets.PubackTopicNameInvalid)
	case s.cfg.Instance != "" && !Allowed(s.publishSubjects, subject):
		return c.denyPublish(p, packets.PubackNotAuthorized)
	}
	if p.QoS == 0 {
		if ok, open := charge(); !ok {
			return open
		}
	}
	msg := &nats.Msg{Subject: subject, Data: p.Payload, Header: nats.Header{}}
	msg.Header.Set(originHeader, c.origin)
	msg.Header.Set(qosHeader, "0")
	if len(properties) != 0 {
		msg.Header.Set(propertiesHeader, encodeForwardedProperties(properties))
	}
	if p.QoS == 1 {
		return c.appendQoS1(p, msg)
	}
	if !s.nc.IsConnected() || s.nc.PublishMsg(msg) != nil {
		s.Stats.Publish0Failed.Add(1)
	} else {
		s.Stats.Published0.Add(1)
	}
	return true
}

func (c *conn) denyPublish(p *packets.Publish, reason byte) bool {
	c.s.Stats.Denied.Add(1)
	if p.QoS == 1 {
		return c.publishAck(p.PacketID, reason)
	}
	c.disconnect(reason)
	return false
}

func (c *conn) onSubscribe(in *packets.Subscribe) {
	if !c.chargeSubscriptionOps(len(in.Subscriptions)) {
		c.disconnect(0x97) // Quota exceeded
		return
	}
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
	//subconfirm:ok onSubscribe flushes the connection after every granted filter and before
	// it writes SUBACK, so the device is told it is subscribed only once the broker can route
	// to the subscription; a failed flush disconnects instead of acknowledging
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
	if !c.chargeSubscriptionOps(len(in.Topics)) {
		c.disconnect(0x97) // Quota exceeded
		return
	}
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

// write serializes control packets with NATS delivery callbacks.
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

func (c *conn) flushLocked() bool {
	if c.bw.Buffered() != 0 {
		c.writeDeadline()
		if err := c.bw.Flush(); err != nil {
			c.close()
			return false
		}
	}
	return true
}

func (c *conn) writeDeadline() {
	due := time.Now().Add(c.s.cfg.WriteTimeout)
	if !c.writeBy.IsZero() && c.writeBy.Before(due) {
		due = c.writeBy
	}
	_ = c.nc.SetWriteDeadline(due)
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
