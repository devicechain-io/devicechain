// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// httpReadHeaderTimeout bounds how long a client may take to send its request
// headers. Without it a connection that dribbles headers forever occupies a server
// goroutine indefinitely, which is a cheap denial of service against an endpoint that
// is reachable from a cluster network. net/http applies no default.
const httpReadHeaderTimeout = 5 * time.Second

// HttpPort is the publicly routed API port, serving GraphQL and service routes.
// Operational endpoints are served separately on OpsPort.
const HttpPort = 8080

// OpsPort serves metrics and health probes. No public route may target this port.
const OpsPort = 8083

// Mux is the HTTP request multiplexer this microservice owns, created on first use.
//
// It exists so a service's routes live somewhere the service can name, rather than on
// http.DefaultServeMux — a package-level global shared by every registration in the
// process, including any a dependency makes.
//
// 🔴 THE DANGEROUS PART OF ADOPTING IT IS THE SWITCHOVER, NOT THIS METHOD. Giving an
// http.Server an explicit Handler SILENTLY UNMOUNTS everything still registered on the
// default mux. http.Handle keeps compiling and keeps registering; the routes simply
// stop being served, with no error and no log line. So a binary must move ALL of its
// registrations in the same commit that gives its server a Handler — for
// user-management that includes the internal listener's /auth/jwks mux, whose loss
// makes every other service's token validation fail and pulls the whole instance out
// of its Service endpoints.
func (ms *Microservice) Mux() *http.ServeMux {
	ms.muxOnce.Do(func() { ms.mux = http.NewServeMux() })
	return ms.mux
}

// OpsMux is the operations multiplexer, created once independently of Mux.
func (ms *Microservice) OpsMux() *http.ServeMux {
	ms.opsMuxOnce.Do(func() { ms.opsMux = http.NewServeMux() })
	return ms.opsMux
}

// NewOpsServer builds the operations server. Nothing is bound until Start.
func (ms *Microservice) NewOpsServer() *HttpServer {
	return NewHttpServerForHandler(OpsPort, ms.OpsMux())
}

// RegisterProbes registers the four routes only on the operations mux:
// /healthz, /readyz, /startupz and /metrics.
//
// It is the one definition of a contract the chart depends on: the deployment's
// liveness probe targets /healthz and its readiness probe /readyz by name; its startup
// probe targets /startupz for an area-bound area (the areas that take readiness holds)
// and /readyz for every other, because an older image serves no /startupz and must
// still start on the new pod spec during a rolling upgrade. The ServiceMonitor scrapes
// /metrics. A copy that drifts is not a compile error, which is why
// no service registers these itself — the GraphQL manager calls this, and core/service
// calls it for a service with no GraphQL plane.
//
// gate may be nil, and nil means NOT READY rather than ready. That is the fail-closed
// direction and it matches what the GraphQL server already does: a server whose
// readiness gate was never wired should be pulled from Service endpoints, not treated
// as healthy.
//
// Liveness and readiness are deliberately different questions.
//
// /healthz answers "can this process still do its job without a restart?". It is 200
// while the service is not yet serving — a live process waiting for its auth gate must
// be restarted by nobody, or the probe itself causes a crash loop — and it turns 503
// only once a component has called MarkNotLive, which a component does only for a
// state that nothing but a restart can clear (a broker connection closed permanently
// and not by this process is the first). The body is a generic "not live": the
// reason goes to the log MarkNotLive writes, not to the caller.
//
// /readyz reports 503 until the auth gate opens, and again once a SIGTERM starts the
// drain, so a pod leaves its Service endpoints while it can still finish the requests
// already in flight. It is also 503 whenever /healthz is: a process that cannot do its
// job must not take traffic for the liveness window before its restart — and a pod
// whose broker connection closed during startup would otherwise pass its startup probe
// and join its Service endpoints mute.
//
// /readyz is also 503 while any HoldReadiness hold is set. A hold is revocable and
// leaves /healthz, the gate and its consumers alone: it pulls the pod from its Service
// endpoints and nothing else. Its name goes to the log, not to the body. It is 503, too,
// while any AddReadinessCondition condition fails, which /startupz does not read either, for
// the same reason as the holds.
//
// /startupz is /readyz WITHOUT the holds: the gate is open, not draining, and the
// process is live. 🔴 The startup probe must not read holds. A failed startup probe
// RESTARTS the container once its failure threshold is spent, so a hold taken before
// startup succeeded — and taken again on every boot — would become the crash loop a
// hold exists to avoid.
//
// It must be called at most once per mux: ServeMux panics on a duplicate pattern, and
// that panic is the enforcement — a second caller is a routing mistake, not a runtime
// condition.
func (ms *Microservice) RegisterProbes(gate *ReadinessGate) {
	mux := ms.OpsMux()

	// 🔴 ms.MetricsHandler(), never promhttp.Handler(). Every metric this microservice
	// constructs is registered on a registry the Microservice owns, and
	// promhttp.Handler() gathers prometheus.DefaultGatherer and nothing else — so it
	// answers 200 with every one of them missing. MetricsHandler also keeps promhttp's
	// own scrape instrumentation, which a bare promhttp.HandlerFor drops.
	mux.Handle("/metrics", ms.MetricsHandler())

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		if ms.Live() != nil {
			http.Error(w, "not live", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	started := func() bool {
		return gate != nil && gate.Ready() && !gate.Draining() && ms.Live() == nil
	}

	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if started() && !ms.readinessHeld() && ms.readinessConditionsMet() {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, "not ready", http.StatusServiceUnavailable)
	})

	mux.HandleFunc("/startupz", func(w http.ResponseWriter, _ *http.Request) {
		if started() {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, "not started", http.StatusServiceUnavailable)
	})
}

// HttpServer is a microservice's HTTP server, serving that microservice's own mux.
//
// 🔴 IT DELIBERATELY DOES NOT IMPLEMENT LifecycleComponent. Where an HTTP server starts
// and stops relative to the broker depends on what it serves, and that is a property of
// the component holding it, not of the server:
//
//   - the GraphQL manager's server carries resolvers that read wiring the broker builds,
//     so it must start after NATS and stop before NATS drains — a request still inside a
//     resolver must not reach a connection that is going away;
//   - core/service's probes-only server depends on nothing, so it starts first and stops
//     last, and keeps /metrics answering through the whole unwind.
//
// The holder fixes the position — core/service's sequence for its adopters, the service's
// own callbacks for the few that still wire their managers by hand. A server that placed
// itself in the lifecycle would pick one answer for both, silently. So Start and Shutdown
// are plain methods and the component that owns the server decides when they run.
type HttpServer struct {
	server *http.Server

	// listen binds the socket Start serves. The constructor always sets it to net.Listen;
	// it is a field only so a test can hand Serve a listener whose close it controls,
	// which is the one way to hold open the window Shutdown has to wait out (see
	// Shutdown). There is deliberately no fallback for a nil one: a server built without
	// the constructor panics in Start rather than binding through a second path.
	listen func(network, address string) (net.Listener, error)

	// mu guards ln, served and stopped. The lifecycle callers are sequential, so it is not
	// there to order Start against Shutdown — it is there because Addr is the natural
	// way for anything else to discover the bound port, and reading a field another
	// goroutine writes is a data race whether or not the values ever disagree.
	mu sync.Mutex
	ln net.Listener
	// served is closed when the goroutine Start launched has returned from Serve, and
	// therefore after Serve's own deferred close of the listener has finished. Start
	// sets it together with ln, so it is non-nil whenever ln is.
	served  chan struct{}
	stopped bool
}

// NewHttpServer builds an HTTP server for this microservice's mux on the given port.
// Nothing is bound and nothing is served until Start.
//
// This is the constructor to reach for when the server carries the microservice's own
// routes — GraphQL and other public API endpoints. A listener that deliberately serves something else
// on its own port (the HTTP event source ingests device telemetry on a port of its own,
// with its own handler, so a device POST cannot reach the management API) builds its
// server with NewHttpServerForHandler instead and gets the same bind and restart
// behaviour.
func (ms *Microservice) NewHttpServer(port int32) *HttpServer {
	return NewHttpServerForHandler(port, ms.Mux())
}

// NewHttpServerForHandler builds an HTTP server for an arbitrary handler on the given
// port. Nothing is bound and nothing is served until Start.
//
// Port 0 asks the operating system for an unused one, which is what makes a test able
// to drive a real listener; Addr reports what was actually bound.
//
// 🔴 DO NOT ADD WriteTimeout OR IdleTimeout HERE. They look like the obvious companions
// to the ReadHeaderTimeout below, and adding them reads as hardening — but the servers
// built here carry the GraphQL SUBSCRIPTION endpoint, whose WebSocket connections are long-lived
// by design and idle by design between events. A WriteTimeout would sever a
// subscription mid-stream; an IdleTimeout would sever a quiet one. Either would surface
// as subscriptions that "randomly" drop, a long way from the line that caused it.
//
// ReadHeaderTimeout is safe precisely because it does not have that reach: it bounds
// only the wait for request headers, which for a WebSocket upgrade completes before the
// connection is hijacked, after which net/http stops accounting for it at all. Shutdown
// does not close or wait for hijacked connections either — that gap is #949, and it is
// the subscription layer's to close, not this constructor's.
func NewHttpServerForHandler(port int32, handler http.Handler) *HttpServer {
	return NewHttpServerForHandlerWithOptions(port, handler, HttpServerOptions{})
}

// HttpServerOptions are the per-listener settings a caller may override. Every zero
// value keeps the behaviour NewHttpServerForHandler has always had, so a caller that
// wants none of this passes the zero struct.
//
// 🔴 IT EXISTS BECAUSE THE CONSTANTS ABOVE WERE CHOSEN FOR MANAGEMENT SURFACES AND ARE
// NOW ALSO CARRYING A DEVICE-FACING ONE. event-sources serves device telemetry on a
// listener of its own, whose callers are constrained radios on NB-IoT, 2G or satellite
// links rather than a console on a datacentre network. A header budget that is generous
// for one of those populations is not obviously generous for the other, and a device
// that exceeds it has its connection closed with nothing in the pipeline to attribute
// it to — the request never became an event. Two listeners with different callers
// should not be forced to share a constant.
type HttpServerOptions struct {
	// ReadHeaderTimeout overrides the default header budget. Zero keeps the default.
	// It is never left unset: an unbounded header read is a cheap denial of service.
	ReadHeaderTimeout time.Duration
	// ReadTimeout bounds the read of the WHOLE request, headers and body. Zero leaves
	// it unset, which is net/http's own default and means a slow body is unbounded.
	//
	// 🔴 IT IS OPT-IN RATHER THAN DEFAULTED HERE, unlike the header timeout, and for
	// the reason the doc comment on the constructor gives about WriteTimeout: the
	// servers built by the plain constructor carry the GraphQL subscription endpoint,
	// and bounding the whole read of a connection that is about to be hijacked for a
	// long-lived WebSocket is not a bound this package can choose for them. A listener
	// that serves ordinary bounded requests — device ingest — sets it.
	ReadTimeout time.Duration
	// IdleTimeout bounds how long a keep-alive connection may sit between requests. Zero
	// leaves it unset (net/http then uses ReadTimeout, which is also unset by default).
	//
	// Opt-in for the same reason ReadTimeout is: only a listener that serves ordinary bounded
	// requests may set it, never one that carries a WebSocket. A listener behind a reverse proxy
	// sets it ABOVE the proxy's upstream keep-alive (ingress-nginx closes an idle upstream
	// connection after 60 s), so the proxy, not this server, is the side that closes a quiet
	// connection; the other way round, a proxy can send a POST on a connection this server is
	// closing in that instant and read the reset as a failure of an event that never arrived.
	IdleTimeout time.Duration
	// ConnState, when non-nil, is net/http's per-connection state hook. It runs on the
	// connection's own goroutine for every transition but the first — StateNew runs on
	// the serve loop's goroutine, which Shutdown and Close wait for — so an
	// implementation must be cheap and must not block.
	//
	// 🔴 IT CANNOT TELL YOU WHETHER A REQUEST WAS SERVED, which is the thing a caller
	// reaches for it wanting to know. StateActive fires as soon as ONE BYTE of a
	// request has been read and before the request enters a handler, so a connection
	// cut off part-way through its headers has already been reported active and is
	// indistinguishable here from one that was served. Correlating a connection with
	// the requests it produced needs ConnContext below as well.
	ConnState func(net.Conn, http.ConnState)
	// ConnContext, when non-nil, is net/http's per-connection context hook: whatever it
	// returns becomes the base context of every request on that connection, which is
	// how a handler learns which connection it is answering on. It must return a
	// non-nil context — net/http panics otherwise. It runs on the serve loop's own
	// goroutine, once per accepted connection, so it must be cheap and must not block:
	// Shutdown and Close wait for that goroutine to exit.
	ConnContext func(context.Context, net.Conn) context.Context
	// TLS, when non-nil, makes the listener speak TLS with it, HTTP/1.1 only.
	TLS *tls.Config
}

// NewHttpServerForHandlerWithOptions builds an HTTP server for an arbitrary handler,
// overriding the per-listener settings the zero-valued options leave alone. See
// NewHttpServerForHandler for everything else about the server it returns, including
// why WriteTimeout is not offered here at all and IdleTimeout is opt-in.
func NewHttpServerForHandlerWithOptions(port int32, handler http.Handler, opts HttpServerOptions) *HttpServer {
	return NewHttpServerAt(fmt.Sprintf(":%d", port), handler, opts)
}

// NewHttpServerAt is NewHttpServerForHandlerWithOptions on an explicit listen ADDRESS,
// host and port, rather than a port on every interface. It exists for the listeners
// whose address is configured whole: the profiling listener, whose default is the pod's
// loopback address alone, and the edge agent's metrics endpoint. Everything else about
// the server it returns is as NewHttpServerForHandler describes.
func NewHttpServerAt(addr string, handler http.Handler, opts HttpServerOptions) *HttpServer {
	readHeaderTimeout := opts.ReadHeaderTimeout
	if readHeaderTimeout <= 0 {
		readHeaderTimeout = httpReadHeaderTimeout
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ConnState:         opts.ConnState,
		ConnContext:       opts.ConnContext,
	}
	if opts.ReadTimeout > 0 {
		srv.ReadTimeout = opts.ReadTimeout
	}
	if opts.IdleTimeout > 0 {
		srv.IdleTimeout = opts.IdleTimeout
	}
	listen := net.Listen
	if opts.TLS != nil {
		listen = func(network, addr string) (net.Listener, error) { return tls.Listen(network, addr, opts.TLS) }
	}
	return &HttpServer{server: srv, listen: listen}
}

// Start binds the listening socket and then serves in the background.
//
// 🔴 THE BIND IS SYNCHRONOUS AND ITS ERROR IS RETURNED, WHICH IS THE POINT. Every
// server in this tree was started as `go func() { ListenAndServe() }()`, where a bind
// failure — a port already in use, a permission refusal — could only be logged from
// inside the goroutine. Startup carried on and reported success, and the service ran
// with no HTTP surface at all: no probes, no metrics, and no way for the lifecycle to
// know. Returning the bind error lets a service refuse to start, which is what the
// repository's fail-closed convention asks for.
//
// Only the serve loop runs in the background, and it can no longer fail in a way that
// matters: a Serve error after a successful bind is either the ErrServerClosed of a
// clean Shutdown or a genuinely exotic condition on an already-bound socket.
func (s *HttpServer) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 🔴 A SHUT-DOWN SERVER IS FINISHED, NOT MERELY IDLE, AND THE TWO REFUSALS SAY SO
	// DIFFERENTLY. http.Server latches its shuttingDown flag on the first Shutdown and
	// never clears it, so a later Serve returns ErrServerClosed immediately — inside
	// the goroutine below, where it is indistinguishable from a clean stop and is
	// swallowed. Restarting one therefore SUCCEEDS and serves nothing. Refusing here is
	// what turns that into an error the caller can act on, and a message that said
	// "already started" would send them looking for a second Start that does not exist.
	// A service that needs to serve again builds a new HttpServer.
	if s.stopped {
		return fmt.Errorf("http server on %s was shut down and cannot be restarted", s.server.Addr)
	}
	if s.ln != nil {
		return fmt.Errorf("http server is already started on %s", s.ln.Addr())
	}
	ln, err := s.listen("tcp", s.server.Addr)
	if err != nil {
		return fmt.Errorf("binding http server to %s: %w", s.server.Addr, err)
	}
	served := make(chan struct{})
	s.ln, s.served = ln, served
	log.Info().Str("addr", ln.Addr().String()).Msg("Serving HTTP.")

	go func() {
		// Closed only once Serve has RETURNED, which is after Serve's deferred close of
		// the listener has completed. Closing it any earlier reopens the window Shutdown
		// waits on this channel to close.
		defer close(served)
		if err := s.server.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Error().Err(err).Msg("HTTP server stopped serving.")
		}
	}()
	return nil
}

// Addr is the address actually bound, which is not the configured one when the port
// was 0. It returns "" before Start, and is safe to call from any goroutine.
func (s *HttpServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Shutdown stops serving, letting requests already in flight finish until ctx expires.
//
// It is safe on a server that was never started, because a service's teardown path
// runs after a startup that may have refused partway through — and a teardown that
// panics on the way out of a failed startup replaces the real error with its own. That
// case is a genuine no-op: forwarding it to http.Server.Shutdown would latch the
// shuttingDown flag and leave a server that binds but never serves.
//
// 🔴 WHAT net/http'S Shutdown DOES NOT COVER, since this wrapper looks like it might:
// it closes idle connections and waits for active ones, but HIJACKED connections it
// neither closes nor waits for. A caller that takes over a connection owns its
// teardown, and net/http stops accounting for it entirely.
//
// That is not hypothetical here. The GraphQL subscription endpoint upgrades through
// gorilla/websocket, whose Upgrader hijacks — so every live subscription is a
// connection this Shutdown will neither wait for nor close, and the server can report a
// clean stop with subscription goroutines still running on sockets it no longer knows
// about. Closing those is the subscription layer's job, not this one's (#949).
//
// MCP's event streams are the contrasting case and are NOT affected: they are ordinary
// active responses, which Shutdown does wait on.
func (s *HttpServer) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	served := s.served
	started := served != nil
	if started {
		s.stopped = true
	}
	s.mu.Unlock()

	// Deliberately outside the lock: Shutdown blocks until the active requests drain,
	// and holding mu across it would make every concurrent Addr wait out the drain.
	if !started {
		return nil
	}
	err := s.server.Shutdown(ctx)

	// 🔴 THE PORT IS RELEASED BY THE SERVE LOOP, AND SHUTDOWN WAITS FOR IT. Serve closes
	// its listener on its way out, whichever way it leaves, so the serve goroutine
	// having returned is what proves the socket is free. http.Server.Shutdown alone does
	// not prove it. It closes and waits on only the listeners Serve has already
	// registered, and Start hands the listener to Serve in a goroutine. A Shutdown that
	// lands before that goroutine runs finds nothing to close. Serve then sees the
	// server shutting down, returns ErrServerClosed, and closes the listener itself,
	// after Shutdown has returned unless something waits. A restart on the same port in
	// that gap fails with "address already in use".
	//
	// 🔴 DO NOT ALSO CLOSE THE LISTENER HERE. This function used to, to cover that window.
	// That made two goroutines close one socket at once, and of two concurrent closes
	// only the one that gets there first waits for the descriptor to be released; the
	// other returns at once. When Serve won, the close here returned over a port that
	// was still bound. With the wait below, the serve loop is the ONE closer on every
	// path. On the registered path net/http's own close and Serve's deferred one are a
	// single close, because Serve wraps the listener so that only the first runs.
	//
	// The wait is not bounded by ctx, deliberately. On the path it exists for, Serve
	// returns before accepting anything, so nothing a client does can delay it. On the
	// path where Serve did register the listener, http.Server.Shutdown has already waited,
	// without regard to ctx, for the serve loop to exit before it returned above, so the
	// wait here adds nothing. Either way it holds only while the hooks Serve runs on its
	// own goroutine — HttpServerOptions.ConnState and ConnContext — do not block, which
	// is what their doc comments require. Bounding the wait would add a path on which
	// Shutdown returns with the port possibly still held, which is the one thing this
	// function promises against.
	<-served
	return err
}

// Close cuts every connection the server still holds, without waiting for the
// responses on them to finish. It is for after a Shutdown whose ctx ran out: a graceful
// shutdown waits for every response to be written, and a client that has stopped
// reading never lets one be, so a caller that must not wait on its clients follows a
// bounded Shutdown with this. It is a no-op on a server that was never started, for the
// same reason Shutdown is.
//
// Like Shutdown, it neither closes nor accounts for hijacked connections.
func (s *HttpServer) Close() error {
	s.mu.Lock()
	served := s.served
	started := served != nil
	if started {
		s.stopped = true
	}
	s.mu.Unlock()
	if !started {
		return nil
	}
	// The serve loop releases the port, and Shutdown says why this waits for it, unbounded.
	// net/http's Close goes FIRST: once Serve has registered the listener, that close is
	// what ends the serve loop, so waiting before it would wait forever.
	err := s.server.Close()
	<-served
	// A Shutdown that ran first has closed the listeners already; closing them again is
	// what the error would report, and it is not a failure to stop.
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return err
}
