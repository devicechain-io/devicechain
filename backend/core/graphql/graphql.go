// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/occupancy"
	"github.com/friendsofgo/graphiql"
	"github.com/rs/zerolog/log"
)

const (
	// GRAPHQL_PORT is the public API port the GraphQL server binds, named core.HttpPort.
	GRAPHQL_PORT = core.HttpPort

	// graphiqlEndpoint is the GraphQL URL the /graphiql explorer page posts to. It
	// is templated into the page's fetch() call, which resolves it against the
	// document URL — so a RELATIVE value is what makes one string correct in every
	// topology the explorer is reached through:
	//
	//	/graphiql             -> /graphql             (port-forward, straight at the pod)
	//	/api/<area>/graphiql  -> /api/<area>/graphql  (through the ingress, which
	//	                                               strips the /api/<area> prefix)
	//	/api/<area>/graphiql  -> /api/<area>/graphql  (the console's vite dev proxy,
	//	                                               which strips the same prefix)
	//
	// No absolute path can do all three: "/graphql" drops the prefix the ingress and
	// the dev proxy both expect, and "/api/<area>/graphql" is not a route this mux
	// registers. This previously read "/<instance>/<tenant>/<area>/graphql", which is
	// served by NONE of them — the page loaded and every query it sent 404'd.
	//
	// The only GraphQL route ExecuteInitialize registers is "/graphql" (it also
	// registers "/graphiql"; RegisterProbes adds the operational endpoints
	// on a separate mux). Keep this resolving onto it.
	graphiqlEndpoint = "graphql"
)

// Manages lifecycle of microservice GraphQL server.
type GraphQLManager struct {
	Microservice     *core.Microservice
	Schema           *Schema
	Server           *core.HttpServer
	ContextProviders map[ContextKey]interface{}
	// Gate supplies the late-bound JWT validator and the readiness state the
	// /readyz probe reports (ADR-022 decision 3). Pass nil only for a deliberately
	// unauthenticated server (tests); production services pass ms.Readiness.
	Gate *core.ReadinessGate

	// ExecTimeout raises the execution deadline of this service's /graphql handler
	// above the platform bound (see HttpHandler.ExecTimeout). Zero keeps the platform
	// bound.
	ExecTimeout time.Duration

	// Port is the port ExecuteStart binds. NewGraphQLManager sets GRAPHQL_PORT, which
	// is what every service serves on and what the chart's container port names.
	//
	// It is a field rather than the constant read inline so a test can drive the REAL
	// ExecuteStart rather than reimplementing it — with the constant inline, a restart
	// test had to build the server itself, so it exercised its own wiring, and a
	// registration moved back into ExecuteStart went undetected.
	//
	// 🔴 ITS ZERO VALUE MEANS GRAPHQL_PORT, NOT "ANY FREE PORT", AND THAT IS WHY
	// listenPort EXISTS. A field defaulted only by the constructor is one refactor away
	// from being dropped, and net.Listen reads 0 as "pick anything" — so all eleven
	// services would bind a random port, log a successful start and report healthy,
	// while public routes went on addressing the container port by name
	// and found nothing there. The API would be unreachable despite healthy probes. The zero value is the value a
	// mistake produces, so it has to be the safe one.
	Port int32

	// subscriptions is the WebSocket half of the /graphql route, kept here so
	// ExecuteStop can close the connections http.Server.Shutdown will not.
	// ExecuteInitialize builds it, and only for a schema with a Subscription root;
	// it is nil before that has run, and always nil for any other schema.
	subscriptions *SubscriptionHandler

	// SubscriptionOccupancy is the store this server's subscription ledger shares with
	// every other replica that serves subscriptions (the broker's subscription-occupancy
	// bucket). core/service sets it before Initialize, for a service that has a broker.
	// Nil counts each tenant's subscriptions inside this process only. It is read only
	// by a schema with a Subscription root; no other schema builds a ledger.
	SubscriptionOccupancy occupancy.Store

	// SubscriptionAllowance reads a tenant's tier ceiling. A nil reader or a
	// non-positive result inherits the instance allowance.
	SubscriptionAllowance func(tenant string) int
	// subscriptionLease overrides the shared count's entry lifetime for tests, which
	// must see lines outlive several leases in seconds rather than minutes. Zero is the
	// bucket's lifetime, which is the only value production has.
	subscriptionLease time.Duration

	opsServer *core.HttpServer
	// Keep the test ops listener ephemeral when a restart pins the API port.
	opsServerEphemeral bool

	lifecycle core.LifecycleManager
}

// Create a new graphql manager.
func NewGraphQLManager(ms *core.Microservice, callbacks core.LifecycleCallbacks,
	schema *Schema, providers map[ContextKey]interface{}, gate *core.ReadinessGate) *GraphQLManager {
	gql := &GraphQLManager{
		Microservice:     ms,
		Schema:           schema,
		ContextProviders: providers,
		Gate:             gate,
		Port:             GRAPHQL_PORT,
	}
	// Create lifecycle manager.
	gqlname := fmt.Sprintf("%s-%s", ms.FunctionalArea, "graphql")
	gql.lifecycle = core.NewLifecycleManager(gqlname, gql, callbacks)
	return gql
}

// Initialize component.
func (gql *GraphQLManager) Initialize(ctx context.Context) error {
	return gql.lifecycle.Initialize(ctx)
}

// Lifecycle callback that runs initialization logic: it registers this server's whole
// route set on the microservice's OWN mux, rather than on http.DefaultServeMux.
//
// 🔴 REGISTERED HERE, IN THE INITIALIZE PHASE, AND NOT WHERE THE SERVER STARTS.
// LifecycleComponent does not promise ExecuteStart runs once — a start that fails
// restores the component to Initialized, so a retried start enters it again — and every
// registration below goes through ServeMux.Handle, which PANICS on a duplicate pattern.
// Registering from the start path turns that retry into a crash. Initialize is where
// the routes belong, which is what makes this the safe half.
//
// It was in ExecuteStart until the mux switchover, and it was survivable there only
// because http.DefaultServeMux panics identically: the hazard is not new, it was
// simply never reachable by any test. TestRestartDoesNotPanic reaches it now.
//
// 🔴 THE SERVICES THAT ADD THEIR OWN ROUTES REGISTER THEM IN THE SAME PHASE, AND THE
// ORDER BETWEEN THEM GENUINELY DOES NOT MATTER. user-management registers some of its
// routes BEFORE it calls GraphQLManager.Initialize and the rest after it; ai-inference
// registers after. All of it happens inside afterMicroserviceInitialized, so everything
// lands on the one mux this manager serves before ExecuteStart binds a socket.
//
// What makes the order irrelevant is that Microservice.Mux() creates the mux on first
// use rather than in a constructor, so a service registering first does not race an
// uninitialized field — and ServeMux.Handle is itself order-independent.
func (gql *GraphQLManager) ExecuteInitialize(context.Context) error {
	mux := gql.Microservice.Mux()

	// Add handler for queries. A WebSocket upgrade on the same /graphql path is
	// routed to the graphql-transport-ws subscription handler (ADR-037); a plain
	// POST goes to the HTTP handler. Sharing one path lets a client derive
	// the ws:// URL from the http:// one, matching GraphQL client conventions.
	//
	// 🔴 ONLY A SCHEMA WITH A SUBSCRIPTION ROOT GETS A WEBSOCKET AT ALL. The socket
	// accepts nothing but subscription operations, so on any other schema it would
	// authenticate, acknowledge, keep itself alive with pings and then refuse every
	// operation — an endpoint with no purpose that still holds a connection and a
	// credential. Not building it is better than guarding it; the dispatcher answers
	// such an upgrade with a plain 400 instead.
	var ws http.Handler
	if hasSubscriptionRoot(gql.Schema) {
		gql.subscriptions = NewSubscriptionHandler(gql.Schema, gql.ContextProviders, gql.Gate)
		// The operator-tunable inbound-frame ceiling. ApplyDefaults has already floored a
		// missing or non-positive value to the platform default, and readLimit floors it
		// again at the point of use — a service whose instance config was never loaded
		// (every test that builds a Microservice by hand) must not end up unbounded.
		gql.subscriptions.MaxMessageBytes =
			gql.Microservice.InstanceConfiguration.Infrastructure.GraphQL.MaxSubscriptionMessageBytes
		// The tenant's allowance across sockets and replicas. NewSubscriptionLedger
		// floors a missing number to the platform default, for the same hand-built
		// Microservice the frame ceiling above is floored for.
		gql.subscriptions.Occupancy = newSubscriptionLedger(gql.SubscriptionOccupancy,
			gql.Microservice.InstanceConfiguration.Infrastructure.GraphQL.MaxSubscriptionsPerTenant,
			gql.subscriptionLease, gql.SubscriptionAllowance)
		ws = gql.subscriptions
	}

	mux.Handle("/graphql", graphqlDispatcher(
		gql.dataPlaneHandler(),
		ws,
	))

	// The /graphiql explorer is developer tooling — register it only when dev tools
	// are enabled (secure by default, ADR-029). It pairs with schema introspection,
	// which MustParseSchema gates on the same flag; a prod deploy exposes neither.
	if DevToolsEnabled() {
		graphiqlHandler, err := graphiql.NewGraphiqlHandler(graphiqlEndpoint)
		if err != nil {
			return err
		}
		mux.Handle("/graphiql", graphiqlHandler)
	}

	// /metrics, /healthz and /readyz on the separate ops mux, which
	// the chart addresses by name.
	gql.Microservice.RegisterProbes(gql.Gate)
	return nil
}

// dataPlaneHandler builds the /graphql HTTP handler, carrying the manager's deadline.
func (gql *GraphQLManager) dataPlaneHandler() *HttpHandler {
	h := NewHttpHandler(gql.Schema, gql.ContextProviders, gql.Gate)
	h.ExecTimeout = gql.ExecTimeout
	h.mutationAttempts = gql.Microservice.NewCounter("graphql_mutation_requests_total",
		"HTTP GraphQL requests selecting a mutation, including operations refused by validation or resolvers.")
	return h
}

// Start component.
func (gql *GraphQLManager) Start(ctx context.Context) error {
	return gql.lifecycle.Start(ctx)
}

// Lifecycle callback that runs startup logic: it binds and serves the mux
// ExecuteInitialize populated.
//
// 🔴 A FRESH SERVER PER START, AND IT REGISTERS NOTHING. Both halves matter, and they
// pull in opposite directions:
//
//   - It registers nothing because ServeMux.Handle panics on a duplicate pattern and
//     this may run again on a retried start. The routes belong to ExecuteInitialize.
//   - It builds a new server because an http.Server cannot be restarted: Shutdown
//     latches its shuttingDown flag permanently, so reusing one would bind and then
//     serve nothing.
//
// The bind is synchronous and its error is returned, so a port collision refuses
// startup instead of being logged from inside a goroutine while the service reports
// success and runs with no HTTP surface at all.
func (gql *GraphQLManager) ExecuteStart(ctx context.Context) error {
	gql.opsServer = gql.Microservice.NewOpsServer()
	if gql.Port == ephemeralPort || gql.opsServerEphemeral {
		gql.opsServerEphemeral = true
		gql.opsServer = core.NewHttpServerForHandler(0, gql.Microservice.OpsMux())
	}
	if err := gql.opsServer.Start(); err != nil {
		return err
	}
	gql.Server = gql.Microservice.NewHttpServer(gql.listenPort())
	if err := gql.Server.Start(); err != nil {
		return errors.Join(err, gql.opsServer.Shutdown(ctx))
	}
	// After the bind, so a start that failed leaves no reconcile loop behind. Start is a
	// no-op for a ledger with no store and for one already running, so a retried start
	// that reaches here twice starts one loop.
	if gql.subscriptions != nil {
		gql.subscriptions.ledger().Start()
	}
	log.Info().Str("addr", gql.Server.Addr()).Msg("Started GraphQL server.")
	return nil
}

// OpsAddr is the ops listener's bound address, or "" before Start.
func (gql *GraphQLManager) OpsAddr() string {
	if gql.opsServer == nil {
		return ""
	}
	return gql.opsServer.Addr()
}

// ephemeralPort asks the operating system for an unused port.
//
// It is unexported and NEGATIVE on purpose. A test needs to drive the real ExecuteStart
// without racing whatever holds 8080, and the obvious way to say that — Port: 0 — is
// exactly the value listenPort has to read as "the default was lost". A negative
// sentinel cannot be produced by a dropped assignment, and cannot be named from outside
// this package at all.
const ephemeralPort int32 = -1

// listenPort resolves Port to the port ExecuteStart binds. See Port for why 0 is the
// production default rather than an ephemeral one.
func (gql *GraphQLManager) listenPort() int32 {
	switch gql.Port {
	case 0:
		return GRAPHQL_PORT
	case ephemeralPort:
		return 0 // net.Listen's own "any free port"
	default:
		return gql.Port
	}
}

// Stop component.
func (gql *GraphQLManager) Stop(ctx context.Context) error {
	return gql.lifecycle.Stop(ctx)
}

// Lifecycle callback that runs shutdown logic.
//
// 🔴 THE SUBSCRIPTIONS ARE CLOSED FIRST, AND THAT ORDER IS THE WHOLE POINT.
// http.Server.Shutdown neither closes nor waits for HIJACKED connections, and every
// WebSocket on /graphql is hijacked — so on its own it returns as soon as the
// ordinary connections idle, and this function logged a successful stop while N
// subscriptions were still streaming from a pod that had been declared drained.
// Closing them afterwards would be no better: Shutdown would already have returned
// and the caller would already have moved on.
//
// ctx is honoured rather than replaced with context.Background(). It is the shutdown
// context itself, so passing it on is the only way a caller can bound the drain at
// all; handing Shutdown a Background context asks the stdlib to wait indefinitely.
// Both halves get the same ctx, so a caller's bound covers the whole teardown.
func (gql *GraphQLManager) ExecuteStop(ctx context.Context) error {
	// Both errors are collected rather than the first one returned: an unfinished
	// subscription drain must not skip the HTTP shutdown, and a stop that reports one
	// problem while silently declining to do the other half is how a leak like this
	// stays invisible.
	var subErr error
	if gql.subscriptions != nil {
		subErr = gql.subscriptions.Shutdown(ctx)
		// After the sockets are closed, so what this replica writes to the shared count
		// on its way out is zero: a pod that leaves in order gives its tenants' places
		// back now, and only one that is killed leaves them to expire.
		gql.subscriptions.ledger().Close(ctx)
	}

	// Nil until ExecuteStart has run.
	//
	// ⚠️ The lifecycle does not reach here in that state today — ShutDownNow refuses a
	// stop from phaseStarting, which is what a refused startup leaves behind — so this
	// guards against a CALLER, not against the lifecycle. GraphQLManager is exported and
	// every service drives Stop by hand; one that stops without having started would
	// otherwise get a nil dereference where a no-op belongs.
	var httpErr, opsErr error
	if gql.Server != nil {
		httpErr = gql.Server.Shutdown(ctx)
	}
	if gql.opsServer != nil {
		opsErr = gql.opsServer.Shutdown(ctx)
	}
	if err := errors.Join(subErr, httpErr, opsErr); err != nil {
		return err
	}
	log.Info().Int32("port", GRAPHQL_PORT).Msg("GraphQL server shut down successfully.")
	return nil
}

// Terminate component.
func (gql *GraphQLManager) Terminate(ctx context.Context) error {
	return gql.lifecycle.Terminate(ctx)
}

// Lifecycle callback that runs termination logic.
func (gql *GraphQLManager) ExecuteTerminate(context.Context) error {
	return nil
}
