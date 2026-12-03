// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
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

// ServeSessionControl confirms the directed subscription before publishing any membership.
func (s *Server) ServeSessionControl() (*nats.Subscription, error) {
	receipts, err := messaging.SubscribeSynced(s.nc, messaging.MQTT5StoredSubject(s.cfg.Instance), s.answerStoreReceipt)
	if err != nil {
		return nil, err
	}
	s.member = rand.Text()
	control, err := messaging.SubscribeSynced(s.nc, messaging.MQTT5ControlSubject(s.cfg.Instance, s.member), s.answerSessionControl)
	if err != nil {
		_ = receipts.Unsubscribe()
		return nil, err
	}
	s.receiptSub = receipts
	return control, nil
}

func (s *Server) renewMembership(ctx context.Context) error {
	if s.member == "" {
		return errors.New("MQTT 5 session control has not started")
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
	if _, err := s.js.Publish(subject, []byte(s.member), nats.Context(ctx),
		nats.ExpectStream(stream), nats.ExpectLastSequencePerSubject(revision)); err != nil {
		return err
	}
	s.owner = observedOwner{}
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
		result.Kicked = s.KickDevices(s.cfg.Instance, *in.Kick)
	case in.Evict != "":
		result.Kicked = s.endSessions(func(id string) bool {
			return id != "" && messaging.MqttSessionClientIDHash(id) == in.Evict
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
func (s *Server) KickDevices(instance string, req messaging.SessionKickRequest) int {
	return s.endSessions(func(id string) bool {
		parts, err := messaging.ParseDeviceClientIDFor(instance, id)
		return err == nil && parts.Tenant == req.Tenant && slices.Contains(req.Tokens, parts.DeviceToken)
	})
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

func (s *Server) setServingLease(until time.Time) {
	s.mu.Lock()
	if s.closed || !time.Now().Before(until) {
		s.mu.Unlock()
		return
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
