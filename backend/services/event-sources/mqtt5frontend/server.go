// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package frontend implements the undeployed MQTT 5 Preview transport. It applies a
// signed device grant to QoS 0 uplinks and live downlinks. JetStream holds the serving
// lease and replica membership. QoS 1 uplinks are staged for a future activation.
// QoS 2 uplinks, retained publishes, aliases, enhanced authentication, Will messages
// and persistent sessions are unsupported.
package frontend

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
)

// Config bounds the front end.
type Config struct {
	Instance   string
	RawUplinks bool

	// MaxPacketSize caps the full wire size of an inbound MQTT packet.
	MaxPacketSize uint32
	// AuthTimeout bounds the authorization of one CONNECT (the broker's is 5 s).
	AuthTimeout time.Duration
	// ConnectTimeout bounds how long a socket may take to send CONNECT.
	ConnectTimeout time.Duration
	// WriteTimeout bounds an MQTT socket write.
	WriteTimeout time.Duration
}

// DefaultConfig is what the tests and the bench run with.
func DefaultConfig() Config {
	return Config{MaxPacketSize: maxInboundPacketBytes, AuthTimeout: 5 * time.Second,
		ConnectTimeout: 3 * time.Second, WriteTimeout: 5 * time.Second}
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
	Connects, Refused, Published0, Denied atomic.Int64

	AuthUnavailable      atomic.Int64
	Publish0Failed       atomic.Int64
	QoS1QuotaRefused     atomic.Int64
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

	// nil in a build that cannot enforce: no downlink or CONNECT then waits for a policy answer.
	downlinkModes      *downlinkModes
	downlinkAckTimeout time.Duration // downlinkAckTimeout; a test shortens it

	// The Preview rollout must supply the separate queue connection and handoff readiness
	// before serving. The current listener has only its APP connection.
	qos1 *qos1Queue

	Stats Stats

	// controlDenials receives the latched control-subscription denial; controlConfirmed is the
	// connection's reconnect count at which both control grants were last confirmed. Both are
	// set by ServeSessionControl, under mu, before any renewal can succeed.
	controlDenials   <-chan error
	controlConfirmed atomic.Uint64

	// drainKey signs this boot's answers to a drain challenge. It lives only in memory, so a
	// restarted listener is a different boot with a different key.
	drainKey        ed25519.PrivateKey
	member          string
	owner           observedOwner
	leaseUntil      atomic.Pointer[time.Time]
	qos1FleetUntil  atomic.Pointer[time.Time]
	leaseTimer      *time.Timer
	brokerKicks     *nats.Subscription
	controlDenied   atomic.Bool
	routeHealthy    atomic.Bool
	publishSubjects []string
	mu              sync.Mutex
	sessions        map[string]*conn
	sockets         map[*conn]struct{}
	drainWork       map[*conn]string // identified sockets, including those still unwinding after unregister
	unauthenticated int
	tenantBudgets   map[string]*tenantBudget
	subscriptions   int
	sources         map[netip.Addr]sourceBudget
	sourceSeq       uint64
	lastPrune       time.Time
	ln              net.Listener
	closed          bool
	wg              sync.WaitGroup
}

type sourceBudget struct {
	tokens int
	last   time.Time
	used   uint64 // admission order, for least-recently-used eviction
}

// sourceIPv6Prefix is how much of an IPv6 peer address names one source. A single subscriber is
// commonly delegated a /64 or more, so keying by the full address would hand one peer a burst per
// address and let it fill the table.
const sourceIPv6Prefix = 64

// sourceKey is the admission key: the IPv4 address, or the IPv6 /64 the address is in.
//
// It is the TCP peer address. The listener has no trusted-proxy notion (no PROXY protocol and no
// forwarded source), so behind a shared L4 proxy or NAT every client shares one key and one
// burst, and one unauthenticated peer can spend it for all of them. Do not put this listener
// behind a shared proxy without per-client limits enforced at that proxy.
func sourceKey(addr net.Addr) (netip.Addr, bool) {
	peer, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.Addr{}, false
	}
	ip := peer.Addr().Unmap().WithZone("")
	if ip.Is6() {
		ip = netip.PrefixFrom(ip, sourceIPv6Prefix).Masked().Addr()
	}
	return ip, true
}

// allowSource requires mu. Bound both the per-source burst and the population of the table.
func (s *Server) allowSource(addr net.Addr, now time.Time) bool {
	ip, ok := sourceKey(addr)
	if !ok {
		return false
	}
	if now.Sub(s.lastPrune) >= sourceIdleTTL {
		for key, budget := range s.sources {
			if now.Sub(budget.last) >= sourceIdleTTL {
				delete(s.sources, key)
			}
		}
		s.lastPrune = now
	}
	budget, seen := s.sources[ip]
	if !seen {
		if len(s.sources) >= maxAdmissionSources && !s.evictReplenishedSource(now) {
			return false
		}
		budget = sourceBudget{tokens: sourceConnectBurst, last: now}
	}
	budget.refill(now)
	if budget.tokens == 0 {
		return false
	}
	budget.tokens--
	s.sourceSeq++
	budget.used = s.sourceSeq
	s.sources[ip] = budget
	return true
}

func (b *sourceBudget) refill(now time.Time) {
	refill := min(now.Sub(b.last)/sourceRefillInterval, sourceConnectBurst)
	if refill > 0 {
		b.tokens = min(sourceConnectBurst, b.tokens+int(refill))
		b.last = now
	}
}

// evictReplenishedSource requires mu. It drops the least recently admitted source whose bucket has
// refilled, so a full table makes room for a new source without forgetting any source that is still
// spending its burst (forgetting it would hand that source a fresh one).
func (s *Server) evictReplenishedSource(now time.Time) bool {
	var victim netip.Addr
	var oldest uint64
	found := false
	for key, budget := range s.sources {
		budget.refill(now)
		if budget.tokens == sourceConnectBurst && (!found || budget.used < oldest) {
			victim, oldest, found = key, budget.used, true
		}
	}
	if found {
		delete(s.sources, victim)
	}
	return found
}

// refundSource needs s.mu. Only authenticated connections release their burst token.
func (s *Server) refundSource(addr net.Addr) {
	ip, ok := sourceKey(addr)
	if !ok {
		return
	}
	if budget, ok := s.sources[ip]; ok {
		budget.tokens = min(budget.tokens+1, sourceConnectBurst)
		s.sources[ip] = budget
	}
}

// New builds a front end over a NATS connection that holds the publish rights of the device plane
// (the front end, like the broker, is what makes a device subject broker-asserted).
func New(cfg Config, nc *nats.Conn, auth Authorizer) (*Server, error) {
	return newServer(cfg, nc, auth, control.Enforced)
}

func newServer(cfg Config, nc *nats.Conn, auth Authorizer, enforced bool) (*Server, error) {
	if cfg.MaxPacketSize == 0 || cfg.MaxPacketSize > maxInboundPacketBytes ||
		cfg.AuthTimeout <= 0 || cfg.ConnectTimeout <= 0 || cfg.WriteTimeout <= 0 ||
		auth == nil || nc == nil {
		return nil, errors.New("frontend: invalid configuration")
	}
	js, err := nc.JetStream()
	if err != nil {
		return nil, err
	}
	_, drainKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &Server{drainKey: drainKey, cfg: cfg, nc: nc, js: js, auth: auth, ctx: ctx, stop: stop,
		publishSubjects: messaging.MQTT5PublishSubjects(cfg.Instance, cfg.RawUplinks),
		sessions:        map[string]*conn{}, sockets: map[*conn]struct{}{}, sources: map[netip.Addr]sourceBudget{}, tenantBudgets: map[string]*tenantBudget{},
		downlinkAckTimeout: downlinkAckTimeout}
	if enforced {
		if err := s.RecheckDownlinks(); err != nil {
			stop()
			return nil, err
		}
	}
	return s, nil
}

// CheckRoute refreshes CONNECT readiness and the independently enforced serving lease.
// The caller owns the refresh loop.
func (s *Server) CheckRoute(ctx context.Context, probe func(context.Context) error) error {
	if err := s.renewServingLease(ctx); err != nil {
		return err
	}
	return s.probeRoute(ctx, probe)
}

// renewServingLease renews this replica's membership and, on success, its serving lease.
func (s *Server) renewServingLease(ctx context.Context) error {
	started := time.Now()
	if err := s.renewMembership(ctx); err != nil {
		s.qos1FleetUntil.Store(nil)
		s.routeHealthy.Store(false)
		return err
	}
	until := started.Add(messaging.MQTT5SessionLease)
	if s.qos1 != nil {
		s.refreshQoS1Fleet(ctx, until)
	}
	return s.setServingLease(until)
}

func (s *Server) probeRoute(ctx context.Context, probe func(context.Context) error) error {
	err := probe(ctx)
	if err == nil && s.qos1 != nil {
		err = s.qos1.refresh(ctx, s.cfg.Instance, s.cfg.RawUplinks)
	}
	if s.controlDenied.Load() {
		err = nats.ErrPermissionViolation
	}
	s.routeHealthy.Store(err == nil)
	return err
}

// RouteCheckTimeout bounds one route check: the serving-lease renewal and the responder probe.
//
// 🔴 IT MUST EXCEED messaging.MQTT5DoorClockSkew BY THE PROBE'S OWN WORKING TIME. The probe's
// door request carries this check's deadline, and the responder works only until that deadline
// LESS the skew allowance, so a budget at or under the allowance leaves the responder no time:
// every probe is dropped as expired, the route never turns healthy, and every CONNECT is refused,
// with the clocks in perfect agreement.
const RouteCheckTimeout = messaging.MQTT5DoorClockSkew + 2*time.Second

// CheckRouteOnce runs one route check under RouteCheckTimeout. It is the check the listener runs
// at start.
func (s *Server) CheckRouteOnce(parent context.Context, probe func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, RouteCheckTimeout)
	defer cancel()
	return s.CheckRoute(ctx, probe)
}

// MaintainRoute keeps the serving lease and the route check current until ctx ends.
//
// The lease is renewed on its own cadence, apart from the probe. A probe may take the whole
// RouteCheckTimeout, longer than the lease, and one that stalls must mark the route not ready,
// not let the lease lapse and close every established session while the broker is healthy.
func (s *Server) MaintainRoute(ctx context.Context, probe func(context.Context) error) {
	go every(ctx, messaging.MQTT5SessionLease/4, func() {
		renew, cancel := context.WithTimeout(ctx, messaging.MQTT5SessionLease/2)
		defer cancel()
		_ = s.renewServingLease(renew)
	})
	every(ctx, time.Second, func() {
		check, cancel := context.WithTimeout(ctx, RouteCheckTimeout)
		defer cancel()
		_ = s.probeRoute(check, probe)
	})
}

func every(ctx context.Context, interval time.Duration, run func()) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			run()
		case <-ctx.Done():
			return
		}
	}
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
		return s.qos1 == nil
	}
	return s.routeHealthy.Load() && (s.qos1 == nil || s.qos1.currentSample() != nil)
}

func (s *Server) serving() bool {
	until := s.leaseUntil.Load()
	return !s.controlDenied.Load() && s.nc.IsConnected() && (s.cfg.Instance == "" || (until != nil && time.Now().Before(*until)))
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
	if s.brokerKicks != nil {
		_ = s.brokerKicks.Unsubscribe()
	}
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
// (closing, not serving, no compatible authorization responder, or a policy answer that has run
// out), or 0x97 when a suffix, tenant or tracking quota is spent.
func (s *Server) register(c *conn, clientID string) byte {
	s.mu.Lock()
	if _, present := s.sockets[c]; s.closed || !present || c.ctx.Err() != nil ||
		(s.nc != nil && !s.routeReadyLocked()) || !c.admissionCurrent() || s.tenantDraining(s.drainWork[c]) {
		s.mu.Unlock()
		return packets.ConnackServerUnavailable
	}
	old := s.sessions[clientID]
	if s.cfg.Instance != "" {
		// The responder binds the client ID to the authenticated device; hold the grant to it
		// here as well, so no grant can take over a session that names another tenant.
		tenant := s.drainWork[c]
		if tenant == "" {
			parts, err := messaging.ParseDeviceClientIDFor(s.cfg.Instance, clientID)
			if err != nil {
				s.mu.Unlock()
				return packets.ConnackNotAuthorized
			}
			tenant = parts.Tenant
		}
		if tenant != c.grant.Tenant {
			s.mu.Unlock()
			return packets.ConnackNotAuthorized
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
