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
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
)

// Config bounds the front end.
type Config struct {
	Instance      string
	RawUplinks    bool
	QueueReplicas int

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
	// AckTimeout bounds one JetStream publish acknowledgement.
	AckTimeout time.Duration
}

// DefaultConfig is what the tests and the bench run with.
func DefaultConfig() Config {
	return Config{QueueReplicas: 1, ReceiveMaximum: 256, MaxPacketSize: maxInboundPacketBytes, AuthTimeout: 5 * time.Second,
		ConnectTimeout: 3 * time.Second, WriteTimeout: 5 * time.Second, AckTimeout: 5 * time.Second}
}

const (
	maxInboundPacketBytes = 1 << 20
	maxConnections        = 512
	maxSubscriptions      = 32
	maxUnauthenticated    = 64
	maxAdmissionSources   = 1024
	sourceConnectBurst    = 16
	sourceRefillInterval  = 250 * time.Millisecond
	sourceIdleTTL         = time.Minute
)

// Stats are the front end's counters.
type Stats struct {
	Connects, Refused, Published0, Published1, Acked, AckFailed, Denied atomic.Int64

	// QuotaRefused counts QoS 1 PUBLISHes answered 0x97 because the replica's own windows or the
	// lane's Preview queue had no room: refused before any append.
	QuotaRefused atomic.Int64

	AuthUnavailable      atomic.Int64
	Publish0Failed       atomic.Int64
	ConnectionLimit      atomic.Int64
	DownlinkTooLarge     atomic.Int64
	DownlinkQueueFull    atomic.Int64
	DownlinkInvalid      atomic.Int64
	DownlinkAckDropped   atomic.Int64
	DownlinkSlowConsumer atomic.Int64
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

	member          string
	owner           observedOwner
	leaseUntil      atomic.Pointer[time.Time]
	leaseTimer      *time.Timer
	routeHealthy    atomic.Bool
	queues          atomic.Pointer[messaging.MQTT5Queues]
	storeUsed       laneBudgets
	storeIssued     laneBudgets
	storeInFlight   laneBudgets
	mu              sync.Mutex
	sessions        map[string]*conn
	sockets         map[*conn]struct{}
	unauthenticated int
	tenantBudgets   map[string]*tenantBudget
	subscriptions   int
	sources         map[netip.Addr]sourceBudget
	lastPrune       time.Time
	ln              net.Listener
	closed          bool
	wg              sync.WaitGroup
}

type sourceBudget struct {
	tokens int
	last   time.Time
}

// allowSource requires mu. Bound both the per-IP burst and the population of the table.
func (s *Server) allowSource(addr net.Addr, now time.Time) bool {
	peer, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return false
	}
	if now.Sub(s.lastPrune) >= sourceIdleTTL {
		for ip, budget := range s.sources {
			if now.Sub(budget.last) >= sourceIdleTTL {
				delete(s.sources, ip)
			}
		}
		s.lastPrune = now
	}
	ip := peer.Addr().Unmap()
	budget, seen := s.sources[ip]
	if !seen {
		if len(s.sources) >= maxAdmissionSources {
			return false
		}
		budget = sourceBudget{tokens: sourceConnectBurst, last: now}
	}
	refill := min(now.Sub(budget.last)/sourceRefillInterval, sourceConnectBurst)
	if refill > 0 {
		budget.tokens = min(sourceConnectBurst, budget.tokens+int(refill))
		budget.last = now
	}
	if budget.tokens == 0 {
		return false
	}
	budget.tokens--
	s.sources[ip] = budget
	return true
}

// refundSource needs s.mu. Only authenticated connections release their burst token.
func (s *Server) refundSource(addr net.Addr) {
	peer, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return
	}
	ip := peer.Addr().Unmap()
	if budget, ok := s.sources[ip]; ok {
		budget.tokens = min(budget.tokens+1, sourceConnectBurst)
		s.sources[ip] = budget
	}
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
	maxPending := 1024
	if cfg.Instance != "" {
		maxPending = 128
	}
	js, err := nc.JetStream(nats.PublishAsyncMaxPending(maxPending), nats.PublishAsyncTimeout(cfg.AckTimeout))
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Server{cfg: cfg, nc: nc, js: js, auth: auth, ctx: ctx, stop: stop,
		sessions: map[string]*conn{}, sockets: map[*conn]struct{}{}, sources: map[netip.Addr]sourceBudget{}, tenantBudgets: map[string]*tenantBudget{}}, nil
}

// CheckRoute refreshes CONNECT readiness and the independently enforced serving lease.
// The caller owns the refresh loop.
func (s *Server) CheckRoute(ctx context.Context, probe func(context.Context) error) error {
	started := time.Now()
	if err := s.renewMembership(ctx); err != nil {
		s.routeHealthy.Store(false)
		return err
	}
	s.setServingLease(started.Add(messaging.MQTT5SessionLease))
	sample := s.beginStoreSample()
	// A missing or drifted queue withdraws readiness AND every reservation: no QoS 1 publish is
	// appended anywhere the listener has not just verified holds the durable-acceptance contract.
	queues, err := messaging.ReadMQTT5Queues(ctx, s.js, s.cfg.Instance, s.cfg.RawUplinks, s.cfg.QueueReplicas)
	if err == nil {
		s.setQueues(&queues, sample)
		err = probe(ctx)
		if err == nil {
			err = messaging.ProbeMQTT5Handoff(ctx, s.nc, s.cfg.Instance, s.cfg.RawUplinks)
		}
	} else {
		s.setQueues(nil, sample)
	}
	s.routeHealthy.Store(err == nil)
	return err
}

func (s *Server) RouteReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routeReadyLocked()
}

func (s *Server) routeReadyLocked() bool {
	if !s.serving() {
		return false
	}
	if s.cfg.Instance == "" {
		return true
	}
	queues := s.queues.Load()
	// Admission uses the queues' reservation, including local writes missing from the last sample.
	return s.routeHealthy.Load() && queues != nil && s.queuesAdmitLocked(queues)
}

func (s *Server) serving() bool {
	until := s.leaseUntil.Load()
	return s.nc.IsConnected() && (s.cfg.Instance == "" || (until != nil && time.Now().Before(*until)))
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
		if s.closed || len(s.sockets) >= maxConnections ||
			s.unauthenticated >= maxUnauthenticated || !s.allowSource(nc.RemoteAddr(), time.Now()) {
			s.mu.Unlock()
			_ = nc.Close()
			s.Stats.ConnectionLimit.Add(1)
			continue
		}
		br, bw := bufioPair(nc)
		ctx, cancel := context.WithCancel(s.ctx)
		c := &conn{s: s, nc: nc, br: br, bw: bw, ctx: ctx, cancel: cancel,
			done: make(chan struct{}), finished: make(chan struct{}), maxWire: maxRemainingLength + 5, subs: map[string]*nats.Subscription{}}
		s.sockets[c] = struct{}{}
		s.unauthenticated++
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			defer close(c.finished)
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
	if s.leaseTimer != nil {
		s.leaseTimer.Stop()
	}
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
// this replica (0x8E). It returns the CONNACK reason: success, 0x88 when the replica cannot admit
// (closing, not serving, or no queue room for the smallest valid publish), or 0x97 when a suffix,
// tenant or tracking quota is spent.
func (s *Server) register(c *conn, clientID string) byte {
	s.mu.Lock()
	if _, present := s.sockets[c]; s.closed || !present || c.ctx.Err() != nil || (s.nc != nil && !s.routeReadyLocked()) {
		s.mu.Unlock()
		return packets.ConnackServerUnavailable
	}
	old := s.sessions[clientID]
	if s.cfg.Instance != "" {
		if queues := s.queues.Load(); queues != nil {
			for lane, queue := range queues.Lanes {
				if !c.queueEpoch[lane].Equal(queue.Created) {
					s.mu.Unlock()
					return packets.ConnackServerUnavailable
				}
			}
		}
		if old == nil && !s.admitSuffix(clientID, c.grant.SuffixLimit) {
			s.mu.Unlock()
			return packets.ConnackQuotaExceeded
		}
		budget := s.tenantBudgets[c.grant.Tenant]
		if budget == nil {
			if len(s.tenantBudgets) >= maxTrackedTenants {
				second := time.Now().Unix()
				for tenant, limits := range s.tenantBudgets {
					s.pruneBudget(tenant, limits, second)
				}
				if len(s.tenantBudgets) >= maxTrackedTenants {
					s.mu.Unlock()
					return packets.ConnackQuotaExceeded
				}
			}
			budget = &tenantBudget{}
			s.tenantBudgets[c.grant.Tenant] = budget
		}
		if budget.sockets >= maxTenantSockets && old == nil {
			s.mu.Unlock()
			return packets.ConnackQuotaExceeded
		}
		budget.sockets++
		c.budget = budget
	}
	c.clientID = clientID
	s.unauthenticated--
	s.sessions[clientID] = c
	s.mu.Unlock()
	if old != nil {
		old.disconnect(packets.DisconnectSessionTakenOver)
	}
	return packets.ConnackSuccess
}

func (s *Server) unregister(c *conn) {
	s.mu.Lock()
	s.publishPresence(c, time.Now())
	delete(s.sockets, c)
	if c.clientID == "" {
		s.unauthenticated--
	}
	if c.budget != nil {
		c.budget.sockets--
		c.budget.subscriptions -= c.subscriptionCount
		s.subscriptions -= c.subscriptionCount
		s.pruneBudget(c.grant.Tenant, c.budget, time.Now().Unix())
	}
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
