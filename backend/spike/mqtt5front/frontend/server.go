// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package frontend is a SPIKE (branch spike/mqtt5-frontend, not production) of an MQTT 5 front end
// that terminates MQTT 5 and translates to NATS/JetStream, written on Eclipse Paho's packet codec.
//
// What it does: CONNECT authenticated through device-management's callout decision (Authorizer);
// the signed grant enforced on every PUBLISH and SUBSCRIBE; QoS 1 PUBLISH sent to JetStream with the
// PUBACK written only after the stream's ack (pipelined: up to ReceiveMaximum in flight per
// connection, PUBACKs in arrival order); QoS 0 PUBLISH as a core NATS publish; downlink as live core
// NATS subscriptions forwarded to the device; same-client-id takeover on one replica; grant expiry
// enforced on the socket.
//
// What it refuses LOUDLY because it is not built: Will messages, QoS 2, retained publishes, topic
// aliases, shared subscriptions, enhanced AUTH, persistent sessions (Session Expiry is overridden to
// 0 in CONNACK), certificate connects. See the design note for the production plan.
package frontend

import (
	"bufio"
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
)

// Config bounds the front end.
type Config struct {
	// ReceiveMaximum is the server's Receive Maximum: QoS 1 PUBLISHes a connection may have awaiting
	// PUBACK (JetStream acks in flight).
	ReceiveMaximum uint16
	// MaxPacketSize caps a packet's Remaining Length before anything is allocated for it.
	MaxPacketSize uint32
	// AuthTimeout bounds the authorization of one CONNECT (the broker's is 5 s).
	AuthTimeout time.Duration
	// ConnectTimeout bounds how long a socket may take to send CONNECT.
	ConnectTimeout time.Duration
	// AckTimeout bounds one JetStream publish ack; past it the PUBACK carries 0x80.
	AckTimeout time.Duration
}

// DefaultConfig is what the tests and the bench run with.
func DefaultConfig() Config {
	return Config{ReceiveMaximum: 256, MaxPacketSize: 1 << 20, AuthTimeout: 5 * time.Second,
		ConnectTimeout: 10 * time.Second, AckTimeout: 5 * time.Second}
}

// Stats are the front end's counters.
type Stats struct {
	Connects, Refused, Published0, Published1, Acked, AckFailed, Denied atomic.Int64
}

// Server is one front-end replica.
type Server struct {
	cfg  Config
	nc   *nats.Conn
	js   nats.JetStreamContext
	auth Authorizer

	Stats Stats

	mu       sync.Mutex
	sessions map[string]*conn
	ln       net.Listener
	closed   bool
	wg       sync.WaitGroup
}

// New builds a front end over a NATS connection that holds the publish rights of the device plane
// (the front end, like the broker, is what makes a device subject broker-asserted).
func New(cfg Config, nc *nats.Conn, auth Authorizer) (*Server, error) {
	if cfg.ReceiveMaximum == 0 || cfg.MaxPacketSize == 0 || auth == nil || nc == nil {
		return nil, errors.New("frontend: incomplete configuration")
	}
	js, err := nc.JetStream(nats.PublishAsyncMaxPending(1 << 16))
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, nc: nc, js: js, auth: auth, sessions: map[string]*conn{}}, nil
}

// Serve accepts connections until Close.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	for {
		nc, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			return err
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(nc)
		}()
	}
}

// Close stops accepting, disconnects every session (0x8B server shutting down) and waits.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	if s.ln != nil {
		_ = s.ln.Close()
	}
	conns := make([]*conn, 0, len(s.sessions))
	for _, c := range s.sessions {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.disconnect(packets.DisconnectServerShuttingDown)
	}
	s.wg.Wait()
}

// register makes c the owner of its client id, taking the session over from an older connection on
// this replica (0x8E). Cross-replica takeover is not in the spike (see the design note).
func (s *Server) register(c *conn) {
	s.mu.Lock()
	old := s.sessions[c.clientID]
	s.sessions[c.clientID] = c
	s.mu.Unlock()
	if old != nil {
		old.disconnect(packets.DisconnectSessionTakenOver)
	}
}

func (s *Server) unregister(c *conn) {
	s.mu.Lock()
	if s.sessions[c.clientID] == c {
		delete(s.sessions, c.clientID)
	}
	s.mu.Unlock()
}

func (s *Server) authorize(username string, password []byte, clientID string) (*Grant, error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.AuthTimeout)
	defer cancel()
	return s.auth.Authorize(ctx, username, password, clientID)
}

func bufioPair(nc net.Conn) (*bufio.Reader, *bufio.Writer) {
	return bufio.NewReaderSize(nc, 16<<10), bufio.NewWriterSize(nc, 16<<10)
}
