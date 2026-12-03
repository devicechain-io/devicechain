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

// ServeSessionControl confirms the directed subscription before publishing any membership.
func (s *Server) ServeSessionControl() (*nats.Subscription, error) {
	s.member = rand.Text()
	return messaging.SubscribeSynced(s.nc, messaging.MQTT5ControlSubject(s.cfg.Instance, s.member), s.answerSessionControl)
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
	// One broker lease may admit Preview sessions. A successor cannot start during
	// the previous holder's serving window, including during a pod replacement.
	ack, err := s.js.Publish(messaging.MQTT5OwnerSubject(s.cfg.Instance), []byte(s.member),
		nats.Context(ctx), nats.ExpectStream(stream), nats.ExpectLastSequencePerSubject(s.ownerRevision))
	if err != nil {
		s.ownerRevision = 0
		return err
	}
	s.ownerRevision = ack.Sequence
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

func (s *Server) fenceSessions() {
	s.mu.Lock()
	sockets := make([]*conn, 0, len(s.sockets))
	for socket := range s.sockets {
		sockets = append(sockets, socket)
	}
	s.mu.Unlock()
	for _, socket := range sockets {
		socket.close()
	}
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
