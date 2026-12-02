// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package frontend implements the MQTT 5 preview listener backed by NATS and JetStream.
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
// 0 in CONNACK), certificate connects.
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
	// MaxPacketSize caps the full wire size of an inbound MQTT packet.
	MaxPacketSize uint32
	// AuthTimeout bounds the authorization of one CONNECT (the broker's is 5 s).
	AuthTimeout time.Duration
	// ConnectTimeout bounds how long a socket may take to send CONNECT.
	ConnectTimeout time.Duration
	// WriteTimeout bounds an MQTT socket write.
	WriteTimeout time.Duration
	// AckTimeout bounds one JetStream publish ack; past it the PUBACK carries 0x80.
	AckTimeout time.Duration
}

// DefaultConfig is what the tests and the bench run with.
func DefaultConfig() Config {
	return Config{ReceiveMaximum: 256, MaxPacketSize: maxInboundPacketBytes, AuthTimeout: 5 * time.Second,
		ConnectTimeout: 10 * time.Second, WriteTimeout: 5 * time.Second, AckTimeout: 5 * time.Second}
}

const (
	maxInboundPacketBytes = 1 << 20
	maxConnections        = 512
	maxSubscriptions      = 32
)

// Stats are the front end's counters.
type Stats struct {
	Connects, Refused, Published0, Published1, Acked, AckFailed, Denied atomic.Int64

	AuthUnavailable   atomic.Int64
	Publish0Failed    atomic.Int64
	ConnectionLimit   atomic.Int64
	DownlinkTooLarge  atomic.Int64
	DownlinkQueueFull atomic.Int64
	DownlinkInvalid   atomic.Int64
}

// Server is one front-end replica.
type Server struct {
	cfg  Config
	nc   *nats.Conn
	js   nats.JetStreamContext
	auth Authorizer
	ctx  context.Context
	stop context.CancelFunc

	Stats Stats

	mu       sync.Mutex
	sessions map[string]*conn
	sockets  map[*conn]struct{}
	ln       net.Listener
	closed   bool
	wg       sync.WaitGroup
}

// New builds a front end over a NATS connection that holds the publish rights of the device plane
// (the front end, like the broker, is what makes a device subject broker-asserted).
func New(cfg Config, nc *nats.Conn, auth Authorizer) (*Server, error) {
	if cfg.ReceiveMaximum == 0 || cfg.ReceiveMaximum > maxDownlinkInflight ||
		cfg.MaxPacketSize == 0 || cfg.MaxPacketSize > maxInboundPacketBytes ||
		cfg.AuthTimeout <= 0 || cfg.ConnectTimeout <= 0 || cfg.WriteTimeout <= 0 || cfg.AckTimeout <= 0 ||
		auth == nil || nc == nil {
		return nil, errors.New("frontend: invalid configuration")
	}
	js, err := nc.JetStream(nats.PublishAsyncMaxPending(1024), nats.PublishAsyncTimeout(cfg.AckTimeout))
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Server{cfg: cfg, nc: nc, js: js, auth: auth, ctx: ctx, stop: stop,
		sessions: map[string]*conn{}, sockets: map[*conn]struct{}{}}, nil
}

// Serve accepts connections until Close.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	if s.ln != nil {
		s.mu.Unlock()
		return errors.New("frontend: already serving")
	}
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
		s.mu.Lock()
		if s.closed || len(s.sockets) >= maxConnections {
			s.mu.Unlock()
			_ = nc.Close()
			s.Stats.ConnectionLimit.Add(1)
			continue
		}
		br, bw := bufioPair(nc)
		c := &conn{s: s, nc: nc, br: br, bw: bw, done: make(chan struct{}),
			maxWire: maxRemainingLength + 5, subs: map[string]*nats.Subscription{}}
		s.sockets[c] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			c.handle()
		}()
	}
}

// Close stops accepting, disconnects every session (0x8B server shutting down) and waits.
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.wg.Wait()
		return
	}
	s.closed = true
	s.stop()
	if s.ln != nil {
		_ = s.ln.Close()
	}
	conns := make([]*conn, 0, len(s.sessions))
	for _, c := range s.sessions {
		conns = append(conns, c)
	}
	for c := range s.sockets {
		if c.clientID == "" || s.sessions[c.clientID] != c {
			_ = c.nc.Close()
		}
	}
	s.mu.Unlock()
	for _, c := range conns {
		go c.disconnect(packets.DisconnectServerShuttingDown)
	}
	s.wg.Wait()
}

// register makes c the owner of its client id, taking the session over from an older connection on
// this replica (0x8E).
func (s *Server) register(c *conn, clientID string) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	old := s.sessions[clientID]
	c.clientID = clientID
	s.sessions[clientID] = c
	s.mu.Unlock()
	if old != nil {
		old.disconnect(packets.DisconnectSessionTakenOver)
	}
	return true
}

func (s *Server) unregister(c *conn) {
	s.mu.Lock()
	delete(s.sockets, c)
	if s.sessions[c.clientID] == c {
		delete(s.sessions, c.clientID)
	}
	s.mu.Unlock()
}

func bufioPair(nc net.Conn) (*bufio.Reader, *bufio.Writer) {
	return bufio.NewReaderSize(nc, 16<<10), bufio.NewWriterSize(nc, 16<<10)
}

// Connections is how many sockets the replica holds open, authenticated or not.
func (s *Server) Connections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sockets)
}
