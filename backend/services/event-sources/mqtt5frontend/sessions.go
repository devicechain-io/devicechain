// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
)

type observedOwner struct {
	epoch    time.Time
	revision uint64
	since    time.Time
}

const qos1MemberPrefix = "qos1-"

// ServeSessionControl confirms both subscriptions before publishing any membership.
//
// It also hears every broker session kick and ends the sessions each one names, and it ends
// every session when the listener's connection to the broker drops. A device-management pod
// that predates the Preview sends only the broker kick, and during a rolling upgrade such a pod
// can revoke a credential whose Preview session a newer pod admitted: without the first, that
// session would keep publishing until its grant expired. The second covers a kick sent while
// this listener was not connected to hear it. The listener never answers a broker kick, so the
// broker responder's reply is still the one the requester reads.
func (s *Server) ServeSessionControl() (*nats.Subscription, error) {
	member := rand.Text()
	if s.qos1 != nil {
		member = qos1MemberPrefix + member
	}
	control := messaging.MQTT5ControlSubject(s.cfg.Instance, member)
	if s.cfg.Instance == "" {
		s.member = member
		return messaging.SubscribeSynced(s.nc, control, s.answerSessionControl)
	}
	if s.controlDenied.Load() {
		return nil, nats.ErrPermissionViolation
	}
	kick := messaging.SessionKickSubject(s.cfg.Instance)
	reconnects := s.nc.Stats().Reconnects
	denied := s.watchControlPermissions(kick, control)
	kicks, err := messaging.SubscribeSynced(s.nc, kick, s.observeBrokerKick)
	if err != nil {
		return nil, err
	}
	directed, err := messaging.SubscribeSynced(s.nc, control, s.answerSessionControl)
	if err == nil {
		err = s.confirmControlPermissions(reconnects, denied)
	}
	if err != nil {
		_ = kicks.Unsubscribe()
		if directed != nil {
			_ = directed.Unsubscribe()
		}
		return nil, err
	}
	s.mu.Lock()
	s.member = member
	s.brokerKicks = kicks
	s.controlDenials = denied
	s.controlConfirmed.Store(reconnects)
	s.mu.Unlock()
	s.watchBrokerConnection()
	return directed, nil
}

// nats.go reports subscription violations with a nil subscription. Match the
// quoted subject in the SUB error, excluding publish errors and other replicas.
func (s *Server) watchControlPermissions(kick, control string) <-chan error {
	denied := make(chan error, 1)
	previous := s.nc.ErrorHandler()
	s.nc.SetErrorHandler(func(nc *nats.Conn, sub *nats.Subscription, err error) {
		if errors.Is(err, nats.ErrPermissionViolation) &&
			(strings.Contains(err.Error(), `Subscription to "`+kick+`"`) ||
				strings.Contains(err.Error(), `Subscription to "`+control+`"`)) &&
			s.controlDenied.CompareAndSwap(false, true) {
			s.dropServingLease()
			denied <- err
		}
		if previous != nil {
			previous(nc, sub, err)
		}
	})
	return denied
}

// In nats.go v1.56.0 the reader runs processTransientError before processPong:
// it sets nc.err and queues the callback, but asyncCBDispatcher may still be
// busy even after another flush. Only doReconnect clears nc.err. Thus a clean
// connection across both SUBs proves no denial was queued. ANY error (even one
// overwriting a denial) requires waiting for the latch or failing closed.
func (s *Server) confirmControlPermissions(reconnects uint64, denied <-chan error) error {
	if err := s.nc.LastError(); err != nil {
		select {
		case denial := <-denied:
			return fmt.Errorf("MQTT 5 session control denied: %w", denial)
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-time.After(messaging.SubscribeConfirmTimeout):
			return fmt.Errorf("cannot confirm MQTT 5 session control permissions: %w", err)
		}
	}
	if !s.nc.IsConnected() || s.nc.Stats().Reconnects != reconnects {
		return nats.ErrDisconnected
	}
	if s.controlDenied.Load() {
		return nats.ErrPermissionViolation
	}
	return nil
}

// reconfirmControlPermissions confirms both control grants again after every reconnect, before
// a renewal may restore the serving lease. nats.go resends both SUBs when it reconnects, and a
// broker that now refuses one answers with an -ERR whose callback is queued asynchronously:
// the lease, dropped on the disconnect, must not come back (and admit devices) while that
// denial is still in the queue. A device-management pod that predates the Preview revokes
// through the broker kick alone, so a session admitted in that window could outlive its
// revocation. The flush is the same round trip the startup SUBs end with: the broker answers
// the resent SUBs before the PONG, so after it either nc.err holds the refusal or none came.
func (s *Server) reconfirmControlPermissions() error {
	reconnects := s.nc.Stats().Reconnects
	if s.controlConfirmed.Load() == reconnects {
		return nil
	}
	if err := s.nc.FlushTimeout(messaging.SubscribeConfirmTimeout); err != nil {
		return err
	}
	s.mu.Lock()
	denied := s.controlDenials
	s.mu.Unlock()
	if err := s.confirmControlPermissions(reconnects, denied); err != nil {
		return err
	}
	s.controlConfirmed.Store(reconnects)
	return nil
}

// observeBrokerKick applies a broker session kick to this listener's sessions. It never replies.
func (s *Server) observeBrokerKick(msg *nats.Msg) {
	if len(msg.Data) > 16<<10 {
		return
	}
	var req messaging.SessionKickRequest
	if json.Unmarshal(msg.Data, &req) != nil || messaging.ValidateSessionKick(req) != nil {
		return
	}
	s.KickDevices(s.cfg.Instance, req)
}

// watchBrokerConnection ends every session, and gives up the serving lease, as soon as the
// listener's broker connection is lost. A session admitted afterwards is checked afresh.
func (s *Server) watchBrokerConnection() {
	events := s.nc.StatusChanged(nats.DISCONNECTED, nats.RECONNECTING, nats.CLOSED)
	go func() {
		defer s.nc.RemoveStatusListener(events)
		for {
			select {
			case <-s.ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					return
				}
				s.dropServingLease()
			}
		}
	}()
}

// dropServingLease ends the serving lease now and closes every socket.
func (s *Server) dropServingLease() {
	s.mu.Lock()
	s.leaseUntil.Store(nil)
	s.qos1FleetUntil.Store(nil)
	if s.leaseTimer != nil {
		s.leaseTimer.Stop()
	}
	sockets := s.cancelSocketsLocked()
	s.mu.Unlock()
	for _, socket := range sockets {
		socket.close()
	}
}

// refreshQoS1Fleet runs after taking or renewing the common serving lease.
// v1.15 registers an unversioned membership before becoming eligible and uses
// the same owner CAS. A standby cannot become eligible while this lease holds.
// Keep QoS 1 off until all the old memberships have aged out of the broker.
func (s *Server) refreshQoS1Fleet(ctx context.Context, until time.Time) {
	stream := messaging.KvStreamName(messaging.LockBucketName(s.cfg.Instance))
	prefix := messaging.MQTT5MemberSubject(s.cfg.Instance, "")
	info, err := s.js.StreamInfo(stream, nats.Context(ctx), &nats.StreamInfoRequest{SubjectsFilter: prefix + "*"})
	if err != nil || messaging.CheckMQTT5ControlStore(info) != nil ||
		info.State.Subjects[messaging.MQTT5MemberSubject(s.cfg.Instance, s.member)] == 0 {
		s.qos1FleetUntil.Store(nil)
		return
	}
	for subject := range info.State.Subjects {
		member, ok := strings.CutPrefix(subject, prefix)
		if !ok || !strings.HasPrefix(member, qos1MemberPrefix) {
			s.qos1FleetUntil.Store(nil)
			return
		}
	}
	s.qos1FleetUntil.Store(&until)
}

func (s *Server) qos1FleetReady() bool {
	until := s.qos1FleetUntil.Load()
	return until != nil && time.Now().Before(*until) && s.serving()
}

func (s *Server) renewMembership(ctx context.Context) error {
	if s.controlDenied.Load() {
		return nats.ErrPermissionViolation
	}
	if s.member == "" {
		return errors.New("MQTT 5 session control has not started")
	}
	if err := s.reconfirmControlPermissions(); err != nil {
		return err
	}
	stream := messaging.KvStreamName(messaging.LockBucketName(s.cfg.Instance))
	info, err := s.js.StreamInfo(stream, nats.Context(ctx))
	if err != nil {
		return err
	}
	if err := messaging.CheckMQTT5ControlStore(info); err != nil {
		return err
	}
	// Use the broker's revision even after an ambiguous write. A successor must
	// observe a foreign revision unchanged for a full serving window before its CAS.
	// The CAS checks the leader's revision, so a stale replica read cannot steal a
	// renewed lease. Local elapsed time avoids comparing clocks across pods.
	subject := messaging.MQTT5OwnerSubject(s.cfg.Instance)
	owner, err := s.js.GetLastMsg(stream, subject, nats.Context(ctx), nats.DirectGet())
	var revision uint64
	switch {
	case errors.Is(err, nats.ErrMsgNotFound):
		s.owner = observedOwner{}
	case err != nil:
		return err
	default:
		revision = owner.Sequence
		if string(owner.Data) != s.member {
			now := time.Now()
			if s.owner.revision != revision || s.owner.epoch != info.Created {
				s.owner = observedOwner{epoch: info.Created, revision: revision, since: now}
			}
			if now.Sub(s.owner.since) < messaging.MQTT5SessionLease {
				return errors.New("another MQTT 5 listener holds the serving lease")
			}
		}
	}
	if s.controlDenied.Load() {
		return nats.ErrPermissionViolation
	}
	if _, err := s.js.Publish(subject, []byte(s.member), nats.Context(ctx),
		nats.ExpectStream(stream), nats.ExpectLastSequencePerSubject(revision)); err != nil {
		return err
	}
	s.owner = observedOwner{}
	if s.controlDenied.Load() {
		return nats.ErrPermissionViolation
	}
	_, err = s.js.Publish(messaging.MQTT5MemberSubject(s.cfg.Instance, s.member), []byte("1"),
		nats.Context(ctx), nats.ExpectStream(stream))
	return err
}

func (s *Server) answerSessionControl(msg *nats.Msg) {
	suffix, ok := strings.CutPrefix(msg.Reply, messaging.MQTT5ControlReply(s.cfg.Instance, ""))
	if !ok || suffix == "" || strings.ContainsAny(suffix, ".*> ") || len(msg.Data) > 16<<10 {
		return
	}
	var in messaging.MQTT5ReplicaControl
	if json.Unmarshal(msg.Data, &in) != nil || !in.Valid() {
		return
	}
	owned := s.serving()
	result := messaging.MQTT5ReplicaSessions{OK: true}
	switch {
	case in.Kick != nil:
		// An expired quarantine kick is refused, as the broker responder refuses it: the token
		// may already belong to another device.
		result.OK = !kickExpired(*in.Kick)
		result.Kicked = s.KickDevices(s.cfg.Instance, *in.Kick)
	case in.Evict != "":
		owned := messaging.DiscriminatedSessionOf(in.Owner)
		result.Kicked = s.endSessions(func(id string) bool {
			return messaging.MqttSessionClientIDHash(id) == in.Evict && owned(id)
		})
	default:
		result.Live = s.inventory()
	}
	result.OwnsLease = owned && s.serving()
	body, err := json.Marshal(result)
	if err == nil {
		_ = msg.Respond(body)
	}
}

// KickDevices ends authenticated and in-progress sessions for the revoked devices.
// A socket becomes a candidate before credential lookup, under the same lock as
// this sweep. A candidate arriving afterwards must ask device-management afresh.
//
// A kick past its ExpiresAt ends nothing. A quarantine kick names a deleted device's token only
// until the token may be reused, and one delayed past that (buffered through a reconnect, say)
// would otherwise end the session of the device that now holds it.
func (s *Server) KickDevices(instance string, req messaging.SessionKickRequest) int {
	if kickExpired(req) {
		return 0
	}
	return s.endSessions(func(id string) bool {
		parts, err := messaging.ParseDeviceClientIDFor(instance, id)
		return err == nil && parts.Tenant == req.Tenant && slices.Contains(req.Tokens, parts.DeviceToken)
	})
}

func kickExpired(req messaging.SessionKickRequest) bool {
	return req.ExpiresAt != nil && !time.Now().Before(*req.ExpiresAt)
}

func (s *Server) endSessions(matches func(string) bool) int {
	s.mu.Lock()
	var closeThese []*conn
	for socket := range s.sockets {
		id := socket.clientID
		if id == "" {
			id = socket.candidateID
		}
		if matches(id) {
			closeThese = append(closeThese, socket)
		}
	}
	s.mu.Unlock()
	for _, socket := range closeThese {
		socket.close()
	}
	for _, socket := range closeThese {
		<-socket.finished
	}
	return len(closeThese)
}

func (s *Server) inventory() map[string]time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	live := make(map[string]time.Time, len(s.sessions))
	for id, socket := range s.sessions {
		if !socket.connectedAt.IsZero() {
			live[id] = socket.connectedAt
		}
	}
	return live
}

// publishPresence is called under s.mu so CONNECT and teardown publish in order.
func (s *Server) publishPresence(c *conn, ended time.Time) {
	if s.cfg.Instance == "" || c.connectedAt.IsZero() {
		return
	}
	parts, err := messaging.ParseDeviceClientIDFor(s.cfg.Instance, c.clientID)
	if err != nil || parts.Discriminator != "" {
		return
	}
	body, err := json.Marshal(messaging.MQTT5Presence{ClientID: c.clientID, Started: c.connectedAt, Ended: ended})
	if err == nil {
		_ = s.nc.Publish(messaging.MQTT5PresenceSubject(s.cfg.Instance), body)
	}
}

func (s *Server) setServingLease(until time.Time) error {
	s.mu.Lock()
	// Serialize installation with dropServingLease, including a renewal whose
	// broker write succeeded before the denial but whose reply arrived later.
	if s.controlDenied.Load() {
		s.mu.Unlock()
		return nats.ErrPermissionViolation
	}
	// A reconnect during the renewal resends both SUBs, which have not been confirmed.
	if s.controlDenials != nil && s.nc.Stats().Reconnects != s.controlConfirmed.Load() {
		s.mu.Unlock()
		return nats.ErrDisconnected
	}
	if s.closed || !time.Now().Before(until) {
		s.mu.Unlock()
		return nil
	}
	var expired []*conn
	if previous := s.leaseUntil.Load(); previous != nil && !time.Now().Before(*previous) {
		expired = s.cancelSocketsLocked()
	}
	if s.leaseTimer != nil {
		s.leaseTimer.Stop()
	}
	s.leaseUntil.Store(&until)
	s.leaseTimer = time.AfterFunc(time.Until(until), func() { s.expireServingLease(&until) })
	s.mu.Unlock()
	for _, socket := range expired {
		socket.close()
	}
	return nil
}

func (s *Server) expireServingLease(until *time.Time) {
	s.mu.Lock()
	if !s.leaseUntil.CompareAndSwap(until, nil) {
		s.mu.Unlock()
		return
	}
	sockets := s.cancelSocketsLocked()
	s.mu.Unlock()
	for _, socket := range sockets {
		socket.close()
	}
}

func (s *Server) cancelSocketsLocked() []*conn {
	sockets := make([]*conn, 0, len(s.sockets))
	for socket := range s.sockets {
		socket.cancel()
		sockets = append(sockets, socket)
	}
	return sockets
}

// admitSuffix requires s.mu. The shared index evicts a victim before issuing a
// grant. A concurrent reconnect can still have read the previous index revision,
// so enforce the live bound again before admitting the socket.
func (s *Server) admitSuffix(clientID string, limit int) bool {
	parts, err := messaging.ParseDeviceClientIDFor(s.cfg.Instance, clientID)
	if err != nil {
		return false
	}
	plain, err := messaging.DeviceClientID(s.cfg.Instance, parts.Tenant, parts.DeviceToken)
	if err != nil {
		return false
	}
	if clientID == plain {
		return true
	}
	for id := range s.sessions {
		if id != plain && messaging.DeviceClientIDMatches(id, plain) {
			limit--
		}
	}
	return limit > 0
}
