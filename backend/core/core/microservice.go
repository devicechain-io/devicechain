// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/tracing"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/eventtime"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/fatih/color"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const (
	METRICS_NAMESPACE = "devicechain"
)

// Microservice is the shared body of a DeviceChain service: its identity, its
// configuration, its own metrics registry, its own HTTP mux, and its lifecycle.
//
// 🔴 A STRUCT LITERAL IS A SUPPORTED WAY TO BUILD ONE, AND WHAT SURVIVES IT IS A
// PER-METHOD FACT RATHER THAN A PER-FIELD ONE. Around thirty fixtures in this tree write
// &core.Microservice{…}, two of them exported package-level vars in non-test files, so
// the mode is real and is staying. The list below is what actually holds, and it is
// pinned by TestStructLiteralMicroserviceMethods rather than asserted here:
//
//	Safe — they behave as they do on a constructed Microservice:
//	  Banner, Mux, OpsMux, RegisterProbes, AddReadinessCondition, Live, MarkNotLive, NewHttpServer, NewOpsServer,
//	  MetricsSubsystem,
//	  MetricsRegisterer, MetricsHandler, UseMetricsRegistry, NewCounter, NewCounterVec, NewGauge,
//	  NewGaugeVec, NewScrapedGaugeVec, NewHistogramVec, NewProcessorMetrics, NewPeriodicTaskMetrics, LoadInstanceConfiguration,
//	  LoadInstanceConfigurationFrom, LoadMicroserviceConfiguration,
//	  LoadMicroserviceConfigurationFrom, PrepareMigrate, PrepareMigrateFrom, ExecuteInitialize,
//	  ExecuteStart, ExecuteStop, ExecuteTerminate, InitializeAndStart, Run, ShutDownNow,
//	  FailNow.
//
//	  The metric constructors are the one place where "safe" is not "identical": with no
//	  registry the collectors are built UNREGISTERED. They still count, so the code under
//	  test behaves the same; they are simply not gatherable. MetricsRegisterer says why
//	  that is the safe direction.
//
//	  The two config loads are safe for a plainer reason: nothing on their path is a
//	  constructor-only field. InstanceConfiguration and MicroserviceConfigurationRaw are
//	  plain value fields, so a struct literal has them, and the load fills them in exactly
//	  as it does on a constructed Microservice. LoadInstanceConfigurationFrom is therefore
//	  not merely non-panicking here but fully FUNCTIONAL, which is why the tests for the
//	  instance document drive it: it reads the path it is handed rather than the chart's
//	  mount point, which is the only part of that pair a test can supply. Its no-argument
//	  sibling is equally safe and, off a pod, simply reports that /etc/dci-config/instance
//	  is not there. LoadMicroserviceConfigurationFrom is the same seam for the per-area
//	  document. PrepareMigrate and PrepareMigrateFrom, the migration Job's load, refuse a struct
//	  literal with no valid instance id or no area holding a database login before reading
//	  anything, and are otherwise the same load with the same seam. One thing a successful instance load does that is NOT confined to the
//	  struct: it sets the process-wide zerolog level from the document, exactly as it
//	  does on a constructed Microservice, so a test that loads one is changing the level
//	  for everything logged after it.
//
//	Refuse, loudly, because any answer they could invent would be indistinguishable from
//	a real one:
//	  Initialize, Start, Stop, Terminate — the zero LifecycleManager has no Component and
//	  no Callbacks. A manufactured one would return nil, i.e. success, for a service that
//	  ran no initializer and started nothing.
//	  MarkReady, MarkReadyWithoutAuthSurface, StartAuthGate, StartInstanceAuthGate — see
//	  readinessGate for why a gate is not conjured up on demand.
//
// A fixture that needs one of those sets the single field it needs, or calls
// NewMicroservice.
type Microservice struct {
	tracingShutdown func(context.Context) error
	StartTime       time.Time

	// Passed from environment
	InstanceId       string
	TenantId         string
	TenantName       string
	MicroserviceId   string
	MicroserviceName string
	FunctionalArea   string
	// BrokerBootID, when set before broker initialization, identifies every
	// connection of this process across reconnects and manager replacements.
	BrokerBootID string

	// Deployed is true for a Microservice built by either process constructor,
	// with a functional area fixed by the deployment, and false for a
	// struct literal, which is a fixture that names whatever area its test needs.
	//
	// It exists so the stream and bucket declarations (core/streams, core/kv) can be held to a
	// service without being held to a test: a manager over a Deployed microservice refuses a
	// stream, bucket or consumer its area does not declare (core/messaging, catalog.go), and a
	// fixture's is not asked, because "test-area" declares nothing and would otherwise refuse
	// every broker test in the tree. The default is the unenforced side, and that is safe only
	// because both production constructors explicitly turn enforcement on.
	Deployed bool

	// Standalone processes supply typed configuration before Run and have
	// neither of the two instance configuration mounts.
	standalone bool

	// Configuration content
	InstanceConfiguration        config.InstanceConfiguration
	MicroserviceConfigurationRaw []byte

	// Readiness gates the data plane on auth being live (ADR-022 decision 3).
	//
	// nil on a struct literal, and deliberately NOT created on demand the way mux below
	// is — the methods that need it refuse instead. readinessGate holds the reason: this
	// field is read DIRECTLY by the things that serve traffic, so a gate created behind
	// their backs would not be the one they are consulting.
	Readiness *ReadinessGate

	// metricsReg is the registry every metric this microservice constructs is
	// registered in, and it is a registry this microservice OWNS rather than the
	// process-global default one.
	//
	// The registration key those constructors compose is
	// devicechain_<MetricsSubsystem()>_<name>, and MetricsSubsystem() derives from an
	// environment variable — so on a shared registry the key is ambient environment
	// plus a caller-supplied string, and a duplicate is a MustRegister panic. That
	// made "one Microservice per process, forever" an unstated invariant of a
	// constructor whose name says otherwise, and it had already escaped the library:
	// three places outside core had independently written a unique-area workaround to
	// get around it.
	//
	// nil for a Microservice built as a struct literal instead of by NewMicroservice.
	// See MetricsRegisterer for what that means and why it is the safe direction.
	metricsReg *prometheus.Registry

	// Constructed once during startup, including when startup is retried.
	instanceIdGrammarOnce  sync.Once
	instanceIdNoncanonical prometheus.Gauge

	// audienceRec is the token-audience counter (see installAudiencePolicy). It is built on
	// the first policy install and reused by every later one, because registering the same
	// collector twice on one registry is an AlreadyRegistered error and the instance
	// document may be loaded more than once (tests do).
	audienceRec *auth.PromAudienceRecorder

	failedReplayUnavailableOnce sync.Once

	// metricsHandedOut records that something has asked where to register, i.e. that a
	// collector may already be sitting on whatever metricsReg was at the time. It is
	// what lets UseMetricsRegistry REFUSE a late call instead of merely documenting
	// that it must not happen.
	//
	// A late call is not a no-op, it is a SPLIT: a collector is registered where it was
	// built and cannot be moved, so the metrics built before the swap stay on the old
	// registry while the gatherer reads the new one. Called after NewMicroservice that
	// strands the three readiness collectors — /metrics answers 200 with a missing
	// `ready` gauge, which is the exact failure this registry ownership exists to close.
	//
	// Atomic because MetricsRegisterer is reachable from any goroutine that builds a
	// metric, and an unsynchronized bool written from two of them is a data race.
	metricsHandedOut atomic.Bool

	// mux is the HTTP multiplexer this microservice owns, created on first use by
	// Mux(). Lazily rather than in NewMicroservice so a Microservice built as a struct
	// literal has one too — unlike the metrics registry above, a private mux carries no
	// collision hazard, since each Microservice gets its own.
	muxOnce sync.Once
	mux     *http.ServeMux

	// OpsMux is separate from the publicly routed API mux.
	opsMuxOnce sync.Once
	opsMux     *http.ServeMux

	// profiler is the opt-in profiling listener, nil unless ENV_PROFILER_ADDRESS asked
	// for one and ExecuteStart started it. It is a SEPARATE server on a separate address,
	// never a route on mux above: the traffic port does not serve profiles. Atomic
	// because the start and the shutdown run on different goroutines.
	profiler atomic.Pointer[profilerListener]

	// notLive is the liveness latch: nil while this process can still do its job, and
	// the first recorded reason once a component has declared that only a restart can
	// clear its state. See MarkNotLive. Usable at its zero value, so a struct literal
	// is live, like one built by NewMicroservice.
	notLive atomic.Pointer[livenessFailure]

	// readinessHolds are the named, revocable holds that keep /readyz at 503 without
	// touching the readiness gate or liveness. See HoldReadiness. Usable at its zero
	// value.
	readinessHolds readinessHolds

	// readyConditions are the extra conditions /readyz requires beyond the readiness gate (see
	// AddReadinessCondition). Copy-on-write, so the probe reads them without a lock. Usable at
	// its zero value: no conditions.
	readyConditions atomic.Pointer[[]*readinessCondition]

	// Observability metrics (E17). nil when the microservice was built without
	// NewMicroservice (e.g. in unit tests), so every use of THESE THREE is nil-guarded.
	//
	// ⚠️ That is a statement about these three fields and nothing else. Read as a
	// statement about the type it is false, and it was: four other constructor-only
	// fields carried no such guarantee. The per-method boundary is on Microservice above.
	readyGauge   prometheus.Gauge
	authAttempts prometheus.Counter
	authFailures prometheus.Counter

	// Internal lifeycle processing.
	//
	// lifecycle is a VALUE, so a struct literal holds a zero LifecycleManager rather than
	// a nil one — no Component and no Callbacks, which is what makes Initialize, Start,
	// Stop and Terminate panic on one. See Microservice above for why they are left that way.
	lifecycle LifecycleManager
	shutdown  chan os.Signal

	// outcome carries HOW the process ended: nil for an orderly shutdown, non-nil
	// when startup was refused or teardown failed. Run turns it into an exit status.
	//
	// 🔴 It is deliberately not the `chan bool` it used to be. That channel's value was
	// always true, so it recorded that the process had stopped while discarding the only
	// bit anyone can act on — which is how a service that refused its own configuration
	// came to exit 0 and report Completed.
	//
	// Created by outcomeCh on first use, and by nothing else — see that method for why
	// building it in NewMicroservice put the defect back through the field that fixes it.
	outcomeOnce sync.Once
	outcome     chan error

	// finish makes the FIRST outcome the reported one and every later one a no-op.
	//
	// ⚠️ Be exact about what it does NOT do: it does not prevent a deadlock. With a
	// cap-1 buffer and Run already sitting on the receive, a late sender could never
	// have blocked for longer than that receive takes. An earlier version of this
	// comment claimed a stranded-goroutine hazard, in the emphatic register, and the
	// hazard did not exist.
	//
	// What it buys is that "exactly one outcome" is stated rather than inferred from a
	// buffer size, and that it keeps holding if a third sender is ever added. 🔴 The
	// property that actually matters — a later nil never painting over an earlier
	// failure — is pinned by TestARefusedStartupSurvivesTheStopThatFollowsIt, not by
	// this field.
	finish sync.Once

	// phase is the distinction whose absence made shutdown incoherent: whether this
	// service ever actually started. Two goroutines drive the lifecycle — startup, and
	// the signal handler, which is armed BEFORE startup is launched — and this is what
	// says which of them owns the process.
	//
	// 🔴 Without it, a SIGTERM during initialization ran the full teardown against a
	// service that did not exist yet. Stop's state guards permitted it — they were deny
	// lists, so every state nobody named was legal by omission — and initialization is
	// where a service spends most of its startup. So Stop and Terminate both SUCCEEDED,
	// reported an orderly shutdown, and took the outcome slot — and a startup failure
	// arriving a moment later was dropped, exiting 0. That is the exact defect the
	// outcome channel exists to fix, reachable through the channel meant to fix it.
	//
	// Those guards are allow lists now and refuse a stop from Initializing, but that is
	// a second line and NOT a replacement for this field. A stop from Initialized is
	// still permitted — it has to be, for reasons lifecycle.go sets out — and the guards
	// can only ever refuse a teardown, never decide whether the process ends orderly or
	// failed, nor whether a readiness drain is owed. Those are this field's job.
	//
	// 🔴 IT IS A CAS AND NOT A FLAG, because a flag leaves a window instead of closing
	// one. Set after InitializeAndStart returns, a plain flag is still false for the
	// instant after startup has genuinely finished, so a SIGTERM landing there would
	// treat a fully-started service as never-started: no teardown, and no readiness
	// drain, severing in-flight requests on a pod that was serving. Exactly one of the
	// two goroutines can move phase out of phaseStarting, so there is no such instant.
	//
	// 🔴 It also supplies a happens-before edge that was missing outright:
	// LifecycleManager has no synchronization of its own, so reading its State from the
	// signal goroutine while startup writes it is a data race — one that now decides an
	// exit status. Startup's CAS publishes every state write it made, and the shutdown
	// path's CAS observes them. CI runs this module's tests under -race (hack/go-race.sh).
	phase atomic.Int32

	// startupHeld says that startup has done something its failure path must undo, so a
	// shutdown that arrives during startup waits for it. See FinishStartupBeforeExit.
	// startupErr is how startup ended; it may be read only after startupEnd is closed.
	startupHeld atomic.Bool
	startupOnce sync.Once
	startupEnd  chan struct{}
	startupErr  error

	// rootCtx is the cancelable context handed to Initialize/Start; cancel is
	// invoked at the start of shutdown so long-running loops (NATS consumers, the
	// background auth gate) observe cancellation and unwind instead of running on
	// a context that is never cancelled (ADR-022 review E10).
	rootCtx context.Context
	cancel  context.CancelFunc
}

// Create a new microservice instance
func NewMicroservice(callbacks LifecycleCallbacks) *Microservice {
	ms := &Microservice{Deployed: true}
	ms.InstanceId = os.Getenv(ENV_INSTANCE_ID)
	ms.TenantId = os.Getenv(ENV_TENANT_ID)
	ms.TenantName = os.Getenv(ENV_TENANT_NAME)
	ms.MicroserviceId = os.Getenv(ENV_MICROSERVICE_ID)
	ms.MicroserviceName = os.Getenv(ENV_MICROSERVICE_NAME)
	ms.FunctionalArea = os.Getenv(ENV_MS_FUNCTIONAL_AREA)
	return ms.configureProcess(callbacks)
}

// NewStandaloneMicroservice retains the deployed lifecycle, metrics, signal
// handling and messaging catalog for a process outside an instance. Its caller
// owns the closed configuration loader. No instance documents are read.
func NewStandaloneMicroservice(callbacks LifecycleCallbacks, area, database string, cfg config.InstanceConfiguration) *Microservice {
	ms := &Microservice{
		Deployed: true, standalone: true, FunctionalArea: area,
		InstanceId: database, InstanceConfiguration: cfg,
	}
	return ms.configureProcess(callbacks)
}

func (ms *Microservice) configureProcess(callbacks LifecycleCallbacks) *Microservice {
	ms.StartTime = time.Now()

	// Structured logging (E16): JSON by default for log aggregation, the colorized
	// ConsoleWriter only when DC_LOG_CONSOLE is set (local dev). Every line is
	// stamped with the instance/area (and tenant, when the pod is tenant-scoped) so
	// logs are filterable without threading those fields through every call site.
	//
	// The level starts at Info and is replaced by the instance configuration's
	// infrastructure.logging.level once LoadInstanceConfigurationFrom has read it.
	// Nothing set a level before this, and zerolog's own global default is Debug, so
	// every Debug line in every service was always on in production.
	//
	// 🔴 IT IS THE GLOBAL LEVEL, NOT THE LOGGER'S. zerolog.SetGlobalLevel is an atomic
	// store, so the instance load can change it later without writing log.Logger —
	// which the signal goroutine below reads, and which re-assigning would race. It
	// also covers every logger in the process, including any not derived from
	// log.Logger.
	//
	// 🔴 THE WINDOW BETWEEN HERE AND THE INSTANCE LOAD RUNS AT INFO, WHATEVER IS
	// CONFIGURED. What logs inside it today: Run's opening Info line, the startup
	// guards' Error lines, the lifecycle state lines (Info) and any retired-key Warn
	// from the load itself. Nothing in it logs at Debug. The consequence is intended:
	// a configured warn or error cannot hide those few Info lines, and a configured
	// debug or trace does not reach them. A Debug line added before
	// ExecuteInitialize's LoadInstanceConfiguration will never print; put it after.
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	if os.Getenv(ENV_LOG_CONSOLE) != "" {
		log.Logger = log.Output(zerolog.ConsoleWriter{Out: logWriter, TimeFormat: time.RFC3339})
	} else {
		log.Logger = zerolog.New(logWriter).With().Timestamp().Logger()
	}
	baseCtx := log.Logger.With().Str("instance", ms.InstanceId).Str("area", ms.FunctionalArea)
	if ms.TenantId != "" {
		baseCtx = baseCtx.Str("tenant", ms.TenantId)
	}
	log.Logger = baseCtx.Logger()

	// Create common tooling.
	ms.Readiness = NewReadinessGate()

	// This microservice's own metrics registry. It is created BEFORE the metrics
	// below, because a metric constructed while this is nil is not registered
	// anywhere and would be missing from /metrics with nothing to say so.
	ms.metricsReg = prometheus.NewRegistry()

	// Readiness/auth-degrade observability (E17): a gauge that is 1 once the data
	// plane is ready and counters for the background auth-gate attempts/failures,
	// so degraded-for-N is a first-class, alertable app signal.
	ms.readyGauge = ms.NewGauge("ready", "1 when the data plane is ready (auth live), else 0")
	ms.authAttempts = ms.NewCounter("auth_gate_attempts_total", "Background auth-gate JWKS fetch attempts")
	ms.authFailures = ms.NewCounter("auth_gate_failures_total", "Background auth-gate JWKS fetch failures")

	// Create lifecycle manager and channels for tracking shutdown.
	ms.lifecycle = NewLifecycleManager(ms.FunctionalArea, ms, callbacks)
	ms.rootCtx, ms.cancel = context.WithCancel(context.Background())
	ms.shutdown = make(chan os.Signal, 1)

	// Hook interrupt and terminate signals for graceful shutdown
	signal.Notify(ms.shutdown, syscall.SIGINT, syscall.SIGTERM)

	// Async handle shutdown on signals
	go func() {
		sig := <-ms.shutdown
		fmt.Println()
		log.Warn().Msgf("Received signal '%v'. Shutting down gracefully...", sig)
		ms.ShutDownNow()
	}()

	return ms
}

// Prints a banner to the console
func (ms *Microservice) Banner() {
	fmt.Println(color.HiGreenString(`
    ____            _           ________          _     
   / __ \___ _   __(_)_______  / ____/ /_  ____ _(_)___ 
  / / / / _ \ | / / / ___/ _ \/ /   / __ \/ __  / / __ \
 / /_/ /  __/ |/ / / /__/  __/ /___/ / / / /_/ / / / / /
/_____/\___/|___/_/\___/\___/\____/_/ /_/\__,_/_/_/ /_/ 

`))
	// A borderless two-column key/value banner. text/tabwriter (stdlib) aligns the
	// value column across rows, which is all this startup banner needs.
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintf(table, "  Tenant\t%s (%s)\n", ms.TenantName, ms.TenantId)
	fmt.Fprintf(table, "  Microservice\t%s (%s)\n", ms.MicroserviceName, ms.MicroserviceId)
	table.Flush()
	fmt.Println()
}

// The phases a process moves through, held in Microservice.phase. Only one goroutine
// may leave phaseStarting, and whichever does owns what happens next.
const (
	phaseStarting int32 = iota // startup has not finished; nothing exists to tear down
	phaseRunning               // startup succeeded; a shutdown must tear down in full
	phaseStopping              // a shutdown claimed the process
)

// exitProcess is os.Exit behind a variable so the exit decision can be tested. Only a
// test should reassign it, and should restore it — nothing enforces either half; it is
// a package-level var in a package that also holds production code.
var exitProcess = os.Exit

// logWriter is where NewMicroservice points the global logger: stderr, behind a
// variable for the same reason exitProcess is, so a test can read what a real
// microservice logs without assigning the global logger itself (which the
// repository-wide scan in core/test refuses). Only a test should reassign it, before
// calling NewMicroservice, and should restore it.
var logWriter io.Writer = os.Stderr

// Run creates the microservice, starts it, and blocks until it is over.
//
// ⚠️ In a real binary its return value is ALWAYS nil, and a caller must not branch on
// it: the only non-nil outcome exits the process before Run can return. The signature
// is what it is because the exit is indirected for testing, and a test does observe
// the error. Writing `if err := ms.Run(); err != nil { … }` produces dead code.
//
// 🔴 THE EXIT LIVES HERE ON PURPOSE, RATHER THAN IN EACH main(). Run has always
// returned an error and every caller discards it, so "return the error and let main
// exit" would change nothing observable, would have to be repeated in every service,
// and would be silently absent from the next service somebody adds. This repo's own
// rule, from command-delivery/presence: one rule that cannot be forgotten beats two
// where the weaker one looks like the protection. This costs nothing that would
// otherwise run — no main() holds a defer, and all teardown happens inside
// ShutDownNow, well before this point.
//
// What a non-zero status actually buys is REPORTING, and it is worth being exact
// about that: the services are Deployments, whose default restartPolicy of Always
// restarts a pod whatever its exit code, so a service refusing its own config was
// already looping. It simply looped reporting Completed — indistinguishable from an
// orderly stop to `kubectl get pods`, to a container-exit alert, and to anyone
// reading the event stream.
func (ms *Microservice) Run() error {
	log.Info().Msg("Creating new microservice and running intialization/startup...")

	go func() {
		ms.Banner()
		ms.endStartup(ms.InitializeAndStart())
	}()

	return ms.reportOutcome(ms.waitForShutdown())
}

// endStartup records how startup ended and hands the process to whichever shutdown comes next.
//
// Losing the swap means a shutdown claimed the process while startup was still running, and
// that shutdown reports the outcome. It waits for this call only if startup asked it to
// (FinishStartupBeforeExit). Otherwise the process is going away, and every resource startup
// acquired goes with it.
func (ms *Microservice) endStartup(err error) {
	next := phaseRunning
	if err != nil {
		next = phaseStopping
	}
	if ms.phase.CompareAndSwap(phaseStarting, next) && err != nil {
		ms.finished(err)
	}
	ms.startupErr = err
	close(ms.startupEnded())
}

// finished records how the process ended. The first caller wins; later ones are
// dropped rather than blocking (see the finish field).
//
// 🔴 First-wins is only sound because of the phase gate in ShutDownNow, which is what
// makes a nil outcome reachable ONLY after startup succeeded. Without it, tidying up
// after an interrupted startup reported success and the real failure was discarded —
// first-wins was the bug, not the rule. Name the gate before changing either.
func (ms *Microservice) finished(err error) {
	ms.finish.Do(func() { ms.outcomeCh() <- err })
}

// outcomeCh is the channel finished sends on and waitForShutdown receives from, created
// on first use so that BOTH ways of building a Microservice have one. It is the only
// place it is created, for the same reason Mux is the only place the mux is.
//
// 🔴 BUILT IN NewMicroservice INSTEAD, IT IS NIL ON A STRUCT LITERAL — AND A NIL CHANNEL
// DOES NOT FAIL, IT BLOCKS. finished sends inside a sync.Once, so the send parks forever
// and every later caller then parks on that Once's mutex; waitForShutdown parks on the
// receive. Run therefore logged its startup error and hung with no further output, which
// is the exact defect this channel was introduced to fix, reachable through the field
// that fixes it.
//
// A test could work around that by hand-rolling the channel, and several did — a
// workaround that only the tests which already knew about it were carrying, in a
// constructor no service calls.
func (ms *Microservice) outcomeCh() chan error {
	ms.outcomeOnce.Do(func() { ms.outcome = make(chan error, 1) })
	return ms.outcome
}

// ErrStartupNotUndone marks a startup error as one whose cleanup failed too. A shutdown that
// waited for it then exits non-zero.
var ErrStartupNotUndone = errors.New("startup could not undo what it began")

// startupEnded is closed once startup has returned, its deferred cleanup included. It is
// created on first use for the reason outcomeCh is.
func (ms *Microservice) startupEnded() chan struct{} {
	ms.startupOnce.Do(func() { ms.startupEnd = make(chan struct{}) })
	return ms.startupEnd
}

// FinishStartupBeforeExit makes a shutdown that arrives during startup wait for startup to
// return, within the teardown budget. Without it the process exits at once, and no deferred
// cleanup in a start callback runs.
//
// Call it from a start callback before the first step that leaves something outside this
// process for its failure path to undo. It is opt-in because most startups leave nothing, and
// one that ignores its context would otherwise make every such exit wait out the budget.
//
// An error means that a shutdown may have passed already. The step must not run then. The
// order makes this sound: a shutdown cancels the root context and then looks for the hold.
func (ms *Microservice) FinishStartupBeforeExit() error {
	ms.startupHeld.Store(true)
	if ms.rootCtx == nil {
		return nil
	}
	return ms.rootCtx.Err()
}

// finishStartup is the rest of a shutdown that arrived during a startup which asked to be
// waited for. The wait and any teardown share one budget.
func (ms *Microservice) finishStartup(fatal error) {
	ctx, cancel := context.WithTimeout(context.Background(), ms.teardownBudget())
	defer cancel()
	select {
	case <-ms.startupEnded():
	case <-ctx.Done():
		ms.finished(errors.Join(fatal, fmt.Errorf("core: startup did not unwind within %s of a shutdown", ms.teardownBudget())))
		return
	}
	if ms.startupErr != nil {
		// Cancelling it is why it failed, and the stop was asked for, so that is orderly.
		// Being unable to undo what it began is not.
		log.Warn().Err(ms.startupErr).Msg("Startup ended after the shutdown began.")
		if errors.Is(ms.startupErr, ErrStartupNotUndone) {
			fatal = errors.Join(fatal, ms.startupErr)
		}
		ms.finished(fatal)
		return
	}
	// Startup finished in spite of the cancellation, so there is a whole service to stop.
	if ms.Readiness != nil {
		ms.Readiness.BeginDrain()
	}
	if err := ms.teardown(ctx); err != nil {
		ms.finished(err)
		return
	}
	ms.finished(fatal)
}

// cancelRoot cancels the root context if this Microservice has one.
//
// A struct literal has none, and it has none because nothing was ever launched on it —
// so there is nothing to unwind and the guard skips work that does not exist rather than
// substituting a value for it. Before it, every path into shutDown panicked there.
func (ms *Microservice) cancelRoot() {
	if ms.cancel != nil {
		ms.cancel()
	}
}

// reportOutcome logs a failed lifecycle and sets a non-zero exit status for it,
// leaving an orderly shutdown to exit 0.
func (ms *Microservice) reportOutcome(err error) error {
	if err != nil {
		log.Error().Err(err).Msg("Microservice did not complete its lifecycle; exiting with a non-zero status.")
		exitProcess(1)
		// ⚠️ Nothing may be added below this line. In production exitProcess is os.Exit
		// and never returns; under test it does. A statement here would run in every
		// test and never in the field — the two would silently disagree.
	}
	return err
}

// Issue initialize and start commands to microservice
func (ms *Microservice) InitializeAndStart() error {
	startedat := time.Now()
	// Fail closed on a malformed instance id: it is spliced verbatim into every
	// messaging subject ({instanceId}.{tenant}.suffix), the device-plane MQTT topic
	// and HTTP ingest route (ADR-048), and (sanitized) into JetStream stream names,
	// so a metacharacter ('.', '*', '>', '/', '+', '#', '{', '}', whitespace) would
	// shift subject segments, inject a NATS/MQTT wildcard reaching across instances,
	// or malform a route. ValidateToken is exactly this safety alphabet — the same
	// guard tenants get where they are spliced into a subject — enforced once at
	// startup rather than resting on the RFC-1123 namespace-name backstop upstream.
	if err := ValidateToken(ms.InstanceId); err != nil {
		log.Error().Err(err).Str("instanceId", ms.InstanceId).Msg("Invalid instance id (DC_INSTANCE_ID); refusing to start")
		return fmt.Errorf("invalid instance id: %w", err)
	}
	ms.reportInstanceIdGrammar(&log.Logger)
	// A removed environment variable that is still being SET is refused rather than
	// ignored. Ignoring it is the silent half of the defect this key was moved into
	// typed config to close: the deployment that wrote a drain window would get the
	// default instead of the number it asked for, with nothing to say so, and the
	// symptom would be a shutdown behaving differently from the one configured.
	if v, ok := os.LookupEnv(ENV_REMOVED_SHUTDOWN_DRAIN_SECONDS); ok {
		err := fmt.Errorf("%s is set (%q) but is no longer read: the drain window is instance "+
			"configuration now. Set shutdownDrainSeconds in the chart values — or "+
			"infrastructure.shutdown.drainSeconds directly, in a hand-written instance document "+
			"— and remove this variable", ENV_REMOVED_SHUTDOWN_DRAIN_SECONDS, v)
		log.Error().Err(err).Msg("Refusing to start on configuration that would be ignored")
		return err
	}
	err := ms.Initialize(ms.rootCtx)
	if err != nil {
		log.Error().Err(err).Msg("Unable to initialize microservice")
		return err
	}
	err = ms.Start(ms.rootCtx)
	if err != nil {
		log.Error().Err(err).Msg("Unable to start microservice")
		return err
	}
	elapsed := time.Since(startedat)
	log.Info().Msg(fmt.Sprintf("Microservice started in %s", elapsed.String()))
	return nil
}

// drainSleep is time.Sleep behind a variable, for the same reason exitProcess is
// os.Exit behind one: a test has to be able to observe the window a shutdown asked
// for without spending it. Only a test should reassign it, and should restore it.
//
// A test that measured the drain by actually sleeping it would be measuring a
// number it chose to keep small, which is the one number an operator never
// configures.
var drainSleep = time.Sleep

// shutdownTeardownMargin is what the teardown budget deliberately leaves unspent:
// enough for the process to log its outcome and set an exit status before the kubelet's
// clock runs out. Reaching the kubelet's bound instead means SIGKILL, which is a bare
// 137 with nothing in the log saying which component was still working — so the whole
// value of the budget is in ending a few seconds EARLY.
const shutdownTeardownMargin = 2 * time.Second

// minShutdownTeardownBudget keeps a pathologically small grace period from producing a
// budget of zero, which would abandon teardown before it had begun. A budget this small
// will not finish, but it will try, and it will say so.
const minShutdownTeardownBudget = time.Second

// teardownBudget is the total time Stop plus Terminate are given, measured from the
// moment the readiness drain ends.
//
// It is DERIVED from the drain window and the grace period rather than being a third
// number to keep in step with them. Those two are already one budget — the config
// refuses a drain longer than half the grace period, on the argument that the drain
// only waits while the teardown after it is what does the work — and this is the
// remainder of that same budget. A fixed constant would have been wrong in both
// directions: too long for a raised drain, and no longer for a raised grace period.
//
// A zero ShutdownConfiguration reads as the defaults, which is what a Microservice
// built as a struct literal has; DrainWindow does the same, and for the same reason.
func (ms *Microservice) teardownBudget() time.Duration {
	shutdown := ms.InstanceConfiguration.Infrastructure.Shutdown
	grace := shutdown.TerminationGracePeriodSeconds
	if grace <= 0 {
		grace = config.DefaultTerminationGracePeriodSeconds
	}
	budget := time.Duration(grace)*time.Second - shutdown.DrainWindow() - shutdownTeardownMargin
	if budget < minShutdownTeardownBudget {
		return minShutdownTeardownBudget
	}
	return budget
}

// teardown runs Stop and then Terminate under ctx, and returns when they finish OR
// when ctx's budget runs out, whichever comes first.
//
// 🔴 THE BUDGET IS ENFORCED HERE AS WELL AS BEING PASSED DOWN, and both halves are
// load-bearing. Passing it down is what lets a component unwind cleanly and early —
// the NATS manager's stop bounds its sampler join on it, RetryInfraConnect returns
// the context error rather than spending its budget. But a component that does not
// consult its context at all would make the deadline decorative: the call would still
// block, and a deadline nothing observes reads as a bound while being none. The select
// below is what makes the bound hold regardless of who honours what.
//
// Abandoning teardown mid-flight is a real cost and it is the smaller one. The
// alternative at this point is not "teardown completes" — it is SIGKILL a few seconds
// later, which abandons exactly the same work while also destroying the process's
// ability to say so. The goroutine is left running deliberately; the process is on its
// way out and its remaining life is measured in milliseconds.
func (ms *Microservice) teardown(ctx context.Context) error {
	done := make(chan error, 1)
	go func() {
		if err := ms.Stop(ctx); err != nil {
			log.Error().Err(err).Msg("Unable to stop microservice")
			// Terminate is deliberately NOT attempted after a failed Stop. Stop restores
			// the previous lifecycle state on any error, and Terminate refuses every state
			// but Stopped, so the only thing a second call could produce here is a second
			// state-guard error burying the first.
			//
			// ⚠️ What that costs, since the reason above explains only why it is pointless:
			// when Stop fails in its Postprocess — after ExecuteStop already succeeded —
			// whatever Terminate would have closed is left to the process exit instead.
			done <- err
			return
		}
		if err := ms.Terminate(ctx); err != nil {
			log.Error().Err(err).Msg("Unable to terminate microservice")
			done <- err
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		err := fmt.Errorf("core: teardown did not finish within %s: %w", ms.teardownBudget(), ctx.Err())
		log.Error().Err(err).Msg("Teardown exceeded its budget; exiting without waiting for it to finish. " +
			"A component is blocked on a dependency that is not answering.")
		return err
	}
}

// Issue stop and terminate commands to microservice
//
// It reports an ORDERLY stop (exit 0). A component that has decided the process is
// no longer fit to run must call FailNow instead.
func (ms *Microservice) ShutDownNow() { ms.shutDown(nil) }

// FailNow tears the process down exactly as ShutDownNow does and then exits NON-ZERO.
//
// 🔴 IT EXISTS BECAUSE A COMPONENT THAT FAILS AFTER STARTUP HAD NO WAY TO SAY SO. A
// failure during InitializeAndStart is returned, reported and exits 1; a failure a
// minute later had only ShutDownNow, which reports an orderly stop. So a component
// that had irrecoverably stopped doing its job could either keep a Ready pod alive
// doing nothing, or exit 0 — indistinguishable from a rollout. DETECT losing its
// leadership supervisor is the first real instance: with replicas:1 nothing else
// takes the partition, so the pod must go away and be replaced rather than sit there.
//
// The distinction is worth being exact about, because the restartPolicy makes the
// pod come back either way: what a non-zero status buys is REPORTING. Exit 0 looks
// like an orderly stop to `kubectl get pods`, to a container-exit alert and to anyone
// reading the event stream; exit 1 does not.
//
// A nil err becomes a generic error rather than an orderly stop, which is the one thing
// a caller reaching for this method does not want.
//
// 🔴 IT RETURNS AT ONCE, AND IT CLAIMS THE PROCESS BEFORE IT DOES. The drain window and
// the teardown run on a goroutine of their own, so FailNow is safe to call from any
// goroutine — including one the teardown itself waits on (a read loop a Stopper joins),
// a paho callback, or the NATS client's single async-callback goroutine. Run inline, the
// teardown would wait on its own caller: the budget would expire and the outcome would be
// "teardown did not finish" instead of the error that ended the process. Every caller
// used to wrap it in its own `go` for that reason; the contract now lives here, once.
//
// The claim is NOT on that goroutine, and that is the other half of the contract. The
// phase swap that decides which shutdown owns the process runs before FailNow returns,
// so a SIGTERM arriving a moment later finds the process already claimed and cannot
// paint an orderly exit over this failure. Scheduled on the goroutine, the swap would
// race the signal handler and a failure could exit 0.
//
// The first outcome wins: a FailNow after a shutdown has already claimed the process is
// a logged no-op, and does not log the "shutting down with a non-zero status" line,
// because that would be false. A nil receiver logs that it cannot end the process and
// returns; it never panics, since a component that got this far has something to report.
func (ms *Microservice) FailNow(err error) {
	if err == nil {
		err = errors.New("core: a component ended the process without saying why")
	}
	if ms == nil {
		log.Error().Err(err).Msg("FailNow was called with no microservice, so it cannot end the process.")
		return
	}
	prev, claimed := ms.claimShutdown()
	if !claimed {
		log.Warn().Err(err).Msg("A component declared this process unfit to continue, but a shutdown already owns it; that shutdown decides the exit status.")
		return
	}
	log.Error().Err(err).Msg("A component has declared this process unfit to continue; shutting down with a non-zero status.")
	go ms.runShutdown(prev, err)
}

// claimShutdown moves the process to phaseStopping and reports the phase it left, and
// whether this caller is the one that claimed it. Exactly one caller ever wins.
func (ms *Microservice) claimShutdown() (prev int32, claimed bool) {
	prev = ms.phase.Swap(phaseStopping)
	return prev, prev != phaseStopping
}

func (ms *Microservice) shutDown(fatal error) {
	prev, claimed := ms.claimShutdown()
	if !claimed {
		// A shutdown is already running. Teardown is not idempotent, and the outcome
		// has an owner already.
		log.Warn().Msg("Shutdown already in progress; ignoring.")
		return
	}
	ms.runShutdown(prev, fatal)
}

// runShutdown is the shutdown a successful claimShutdown owns; prev is the phase the
// claim moved the process out of.
func (ms *Microservice) runShutdown(prev int32, fatal error) {
	// 🔴 A service that never finished starting has nothing to tear down and MUST NOT
	// try. The lifecycle's own state guards do not stop it: a stop from Initialized is
	// permitted, deliberately and for reasons lifecycle.go sets out, and Initialized is
	// where a service lands the moment it finishes dialing Postgres and running
	// migrations. Teardown then ran against components that were never built, and each
	// service's stop callback reaches package-level values that initialization had not
	// yet assigned.
	//
	// It also decided the exit status wrongly, which is why the gate lives here rather
	// than in the lifecycle guards: that teardown SUCCEEDED, reported an orderly
	// shutdown, and took the outcome slot — so a startup failure arriving a moment
	// later was dropped and the process exited 0.
	//
	// One atomic swap (claimShutdown) answers all three cases and claims the process in
	// the same step, so no ordering against the startup goroutine is left to chance.
	if prev == phaseStarting {
		// 🔴 THIS REPORTS AN ORDERLY STOP, NOT A FAILURE, and that is a deliberate call.
		// Reaching here means something ASKED this process to stop; not having finished
		// starting was not its own verdict on itself. Kubernetes terminates a
		// still-starting pod for entirely routine reasons — a rollout undone, a node
		// drained, a replica scaled away — and startup here runs for seconds, since it
		// dials Postgres and applies migrations. Exiting non-zero would report a fault
		// on every one of those.
		//
		// It does NOT weaken the case this change was built for. A startup that REFUSES
		// itself — bad config, invalid instance id — reports its own error and needs no
		// signal to do it, so it still exits non-zero. And because the first outcome
		// wins, a refusal that has ALREADY happened can never be overwritten by a stop
		// arriving afterwards. Masking would need the failure to occur strictly after
		// the stop claimed the process — i.e. the service was still trying when it was
		// killed — and reporting the signal is the honest answer there. Nor does a
		// genuinely stuck startup go unreported: the chart's startupProbe fails the pod
		// after failureThreshold × periodSeconds, and Kubernetes says so itself, in
		// events and in the restart count.
		//
		// The readiness drain is skipped for the same reason it exists: it lets endpoint
		// removal propagate before the pod stops serving, and a service that never
		// became ready was never in a Service's endpoints. There is nothing to drain,
		// and no reason to sleep the window before exiting.
		ms.cancelRoot()
		if ms.startupHeld.Load() {
			log.Warn().Msg("Asked to shut down before startup completed; waiting for it to undo what it began.")
			ms.finishStartup(fatal)
			return
		}
		log.Warn().Msg("Asked to shut down before startup completed; nothing to tear down.")
		// nil for a signal-driven stop, which is not this process's verdict on itself;
		// non-nil when a component called FailNow, which is.
		ms.finished(fatal)
		return
	}

	// Zero-downtime drain (methodology §10.2): flip readiness to 503 FIRST so the
	// endpoint controllers pull this pod from Service endpoints, then keep serving
	// for a short window while that removal propagates (kube-proxy is eventually
	// consistent). The scratch service images have no shell for a preStop hook, so
	// this drain is app-side. Only after the window do we cancel and tear down, so
	// in-flight requests are not severed.
	if ms.Readiness != nil {
		ms.Readiness.BeginDrain()
		shutdown := ms.InstanceConfiguration.Infrastructure.Shutdown
		if d := shutdown.DrainWindow(); d > 0 {
			log.Info().
				Dur("drain", d).
				Int("terminationGracePeriodSeconds", shutdown.TerminationGracePeriodSeconds).
				Msg("Draining: readiness now reports 503; waiting for endpoint removal to propagate.")
			startedDraining := time.Now()
			drainSleep(d)
			// The window ENDING is logged as well as its beginning, because those are
			// the two lines whose absence tells an operator what happened. A pod
			// SIGKILLed mid-drain — the failure the config validation now refuses up
			// front — prints the first line and never the second, and that is the only
			// evidence it leaves. Nothing is abandoned at the boundary: the window is a
			// fixed wait, not a deadline on in-flight work, and the teardown below is
			// what finishes the requests still running.
			log.Info().
				Dur("elapsed", time.Since(startedDraining)).
				Msg("Drain window elapsed; tearing down. In-flight work is finished by the shutdown that follows, not severed here.")
		}
	}

	// Cancel the root context first so long-running loops (NATS consumers, the
	// auth gate) observe cancellation and unwind (E10). Teardown runs on a context
	// DETACHED from the root — it must still complete after that cancellation — but
	// detached is not the same as unbounded, so it carries its own deadline.
	ms.cancelRoot()

	ctx, cancel := context.WithTimeout(context.Background(), ms.teardownBudget())
	defer cancel()
	if err := ms.teardown(ctx); err != nil {
		ms.finished(err)
		return
	}

	// A clean teardown does not make a FailNow orderly: the reason the process is
	// going away is the caller's error, not how well it packed up.
	ms.finished(fatal)
}

// Wait for microservice to shut down, returning how it ended.
func (ms *Microservice) waitForShutdown() error {
	return <-ms.outcomeCh()
}

// InstanceConfigPath is where the chart mounts the instance-wide configuration
// document from the instance or area config Secret.
const InstanceConfigPath = "/etc/dci-config/instance"

const instanceRootKeyPath = "/etc/dci-root-key/rootKey"

// LoadInstanceConfiguration reads the instance configuration from the mounted
// config volume. It runs once at startup — a config change is rolled out by the
// chart's checksum annotation restarting the pod, not by an in-place reload (E9),
// hence "Load" rather than "Reload". After decoding it applies defaults and
// validates, failing closed on an invalid instance configuration (E3).
//
// It goes through LoadConfiguration, the same strict decode the per-service documents
// use, so an unknown key here is refused rather than discarded. It used to be a plain
// json.Unmarshal, which meant this — the OPERATOR-FACING document, the one the docs site
// tells people to edit — was the one path that silently dropped a misspelled key and
// started healthy on the default. That is worse than never having set the key: the
// setting was deliberately chosen, written down and deployed, so it is believed to be in
// force and will be trusted in an incident. It also defeated every value check in this
// document, each of which refuses a bad VALUE and never sees a mistyped NAME.
func (ms *Microservice) LoadInstanceConfiguration() error {
	return ms.LoadInstanceConfigurationFrom(InstanceConfigPath)
}

// LoadInstanceConfigurationFrom is LoadInstanceConfiguration against an explicit path,
// for a caller whose mount is not at the chart's, and for the tests that exercise this
// wiring — which is the point of the seam rather than a side effect of it. What has to be
// gated here is that this function reaches the STRICT loader; a test that called
// LoadConfiguration itself would pass just as happily with the plain json.Unmarshal this
// replaced still sitting in the line below.
func (ms *Microservice) LoadInstanceConfigurationFrom(path string) error {
	return ms.loadInstanceConfiguration(path, config.PurposeRuntime, &log.Logger)
}

// loadInstanceConfiguration is the one instance-document load, for a serving pod
// (config.PurposeRuntime) or for an area's migration Job (config.PurposeMigrate). The two differ
// in ONE step, the area's own database login, and everything else — the strict decode, the log
// level, the event wire format, the broker login, the audience policy — runs for both, so no
// purpose may return early on success.
func (ms *Microservice) loadInstanceConfiguration(path string, purpose config.Purpose, logger *zerolog.Logger) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	cfg, err := ms.decodeInstanceDocument(raw, purpose)
	if err != nil {
		return fmt.Errorf("instance configuration invalid: %w", err)
	}
	if path == InstanceConfigPath && purpose == config.PurposeRuntime {
		if err := cfg.Infrastructure.Secrets.LoadRootKeyFile(instanceRootKeyPath); err != nil {
			return fmt.Errorf("instance configuration invalid: %w", err)
		}
	}

	// Everything below runs for BOTH loaders: an area-bound area's reduced document gets the
	// same log level, event wire format, broker and database login handling and audience policy as the
	// instance document does, so no branch above may return early on success.
	//
	// Apply the configured log level. This is the ONE place a level is applied, so
	// every service reaches it the same way. It is here rather than in the config
	// package's Validate because other processes strict-load this document too —
	// dcctl checks the one the chart would render — and must not have their own
	// logging changed by it.
	//
	// ZerologLevel cannot fail on a document that has just passed Validate. It is still
	// checked rather than ignored, because the alternative to an error here is quietly
	// running at a level nobody configured.
	//
	// The Info line is written BEFORE the level changes, so it appears whatever the
	// level is: under a configured warn or error it is the last Info line the process
	// writes, and the one that says why the rest are missing.
	logging := cfg.Infrastructure.Logging
	lvl, err := logging.ZerologLevel()
	if err != nil {
		return fmt.Errorf("instance configuration invalid: %w", err)
	}
	// The event wire format is applied here for the same reason, and to the same scope:
	// one process setting, read by every producer of the event messages in this process
	// (eventtime.ProducerWireFormat), so no producer can be wired to a different format
	// from its neighbours. Validate has already refused a value that names none.
	wire, err := cfg.Infrastructure.Messaging.EventWireFormat()
	if err != nil {
		return fmt.Errorf("instance configuration invalid: %w", err)
	}
	if err := eventtime.SetProducerWireFormat(wire); err != nil {
		return fmt.Errorf("instance configuration invalid: %w", err)
	}
	// This area's own broker login replaces the shared one for every connection the process opens. It
	// is here, with the document, so no connection site has to know the logins were split.
	if err := cfg.Infrastructure.Nats.Auth.ApplyAreaLogin(os.Getenv(ENV_MS_FUNCTIONAL_AREA), os.Getenv); err != nil {
		return fmt.Errorf("instance configuration invalid: %w", err)
	}
	// A serving pod of an area that holds a database login of its own signs in as that login and
	// never as the instance's (config.ApplyAreaDatabaseLogin refuses rather than falls back). The
	// migration Job is the one process that keeps the instance's login, because it owns the schema;
	// it is never handed the area's login (PrepareMigrate refuses one in its environment), so the
	// override is not something it could pass through.
	if purpose == config.PurposeRuntime {
		if err := ms.applyAreaDatabaseLogin(cfg, os.Getenv); err != nil {
			return fmt.Errorf("instance configuration invalid: %w", err)
		}
	}
	activation, err := config.FailedReplayActivation(os.Getenv)
	if err != nil {
		return fmt.Errorf("instance configuration invalid: %w", err)
	}
	inDocument := cfg.Infrastructure.Messaging.FailedEventReplay
	cfg.Infrastructure.Messaging.FailedEventReplay = activation != 0
	if inDocument && activation == 0 {
		if purpose == config.PurposeRuntime {
			ms.failedReplayUnavailableOnce.Do(func() {
				logger.Warn().Msg(config.FailedEventReplaySettingMessage)
				switch ms.FunctionalArea {
				case "device-management", "event-management":
					ms.NewGaugeVec("failed_event_replay_unavailable", "Whether configured failed-event replay is unavailable.",
						[]string{"reason"}).WithLabelValues("not_available_in_this_release").Set(1)
				}
			})
		}
	}
	ms.InstanceConfiguration = *cfg
	if err := ms.installAudiencePolicy(cfg.Infrastructure.TokenAudience); err != nil {
		return fmt.Errorf("instance configuration invalid: %w", err)
	}
	logger.Info().Str("eventWireFormat", wire.String()).Msg("Event wire format set from instance configuration")
	logger.Info().Str("level", logging.Level).Msg("Log level set from instance configuration")
	zerolog.SetGlobalLevel(lvl)
	return nil
}

// decodeInstanceDocument decodes the mounted document for purpose, choosing the loader BEFORE any
// decoding. An area-bound area (auth.IsAreaBoundCaller) is never given the instance document: its
// serving pods mount the area's reduced RUNTIME document and its migration Job the area's reduced
// MIGRATE document, and both are loaded by config.AreaBoundInstanceConfiguration for that purpose,
// which refuses a document carrying any key outside the purpose's accept list (a shared credential
// above all; for migrate, an endpoint too). Every other area keeps the ordinary strict loader,
// retirement handling included.
//
// A refusal is final. There is deliberately no second attempt through LoadConfiguration, no
// reduction of a rich document in process, and no other credential source: a pod that was handed
// the instance document is misdeployed, and starting it anyway would hand an area-bound area the
// shared credentials it exists not to hold. Success returns to loadInstanceConfiguration, which runs
// the setup every load shares.
//
// Which area: for a serving pod, DC_MS_FUNCTIONAL_AREA (as every pod has it) or ms.FunctionalArea
// (which NewMicroservice copies from it, and a struct-literal Microservice may carry alone); either
// naming an area-bound area selects the area-bound loader. For the migration Job it is
// ms.FunctionalArea, the one PrepareMigrate admitted. Either way, the two naming different areas
// when one is area-bound is refused rather than resolved in favour of the looser loader.
func (ms *Microservice) decodeInstanceDocument(raw []byte, purpose config.Purpose) (*config.InstanceConfiguration, error) {
	env := os.Getenv(ENV_MS_FUNCTIONAL_AREA)
	if purpose == config.PurposeMigrate {
		area := ms.FunctionalArea
		if env != "" && env != area && (auth.IsAreaBoundCaller(env) || auth.IsAreaBoundCaller(area)) {
			return nil, fmt.Errorf("%s names area %q but this migration Job is %q's; an area-bound area's "+
				"migrate document is not loaded for another area", ENV_MS_FUNCTIONAL_AREA, env, area)
		}
		if auth.IsAreaBoundCaller(area) {
			return config.AreaBoundInstanceConfiguration(raw, area, config.PurposeMigrate)
		}
	} else {
		if env != "" && ms.FunctionalArea != "" && env != ms.FunctionalArea &&
			(auth.IsAreaBoundCaller(env) || auth.IsAreaBoundCaller(ms.FunctionalArea)) {
			return nil, fmt.Errorf("%s names area %q but this service is %q; an area-bound area's document "+
				"is not loaded for another area", ENV_MS_FUNCTIONAL_AREA, env, ms.FunctionalArea)
		}
		area := env
		if !auth.IsAreaBoundCaller(area) {
			area = ms.FunctionalArea
		}
		if auth.IsAreaBoundCaller(area) {
			return config.AreaBoundInstanceConfiguration(raw, area, purpose)
		}
	}
	cfg := &config.InstanceConfiguration{}
	if err := LoadConfiguration(raw, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadMicroserviceConfiguration reads this service's configuration from the
// mounted config volume. Startup-only, like LoadInstanceConfiguration (E9).
func (ms *Microservice) LoadMicroserviceConfiguration() error {
	return ms.LoadMicroserviceConfigurationFrom(MicroserviceConfigDir)
}

// LoadMicroserviceConfigurationFrom is LoadMicroserviceConfiguration against an
// explicit directory, mirroring the instance pair above: the document is the file in
// dir named for this pod's functional area.
func (ms *Microservice) LoadMicroserviceConfigurationFrom(dir string) error {
	fa, found := os.LookupEnv(ENV_MS_FUNCTIONAL_AREA)
	if !found {
		return fmt.Errorf("environment variable for functional area (%s) not set", ENV_MS_FUNCTIONAL_AREA)
	}

	// Read config from filesystem.
	cfgbytes, err := os.ReadFile(filepath.Join(dir, fa))
	if err != nil {
		return err
	}
	ms.MicroserviceConfigurationRaw = cfgbytes

	// Log a short hash of the configuration, never its contents (E20): the raw config
	// is a latent home for sensitive values, and a hash is enough to correlate a
	// running pod with its config version. NO LEVEL PRINTS THE DOCUMENT. It used to be
	// dumped at debug, behind a guard that was always true because nothing set a level,
	// so every pod start wrote it out. To see what a pod loaded, hash the rendered
	// ConfigMap entry (sha256, first 16 hex characters) and compare it with this line.
	sum := sha256.Sum256(cfgbytes)
	log.Info().Str("config_sha256", hex.EncodeToString(sum[:])[:16]).Msg("Loaded microservice configuration")
	return nil
}

// NewCounter builds an unlabelled counter with the namespace and subsystem auto-filled
// based on microservice. It panics if name cannot appear in a Prometheus metric name
// (see requireMetricName).
//
// It takes no label names because it has nothing to do with them: a prometheus.Counter
// is one series with no dimensions. Use NewCounterVec for a counter with labels.
//
// 🔴 It used to take a labels []string it never read. An unused PARAMETER is not a
// compile error the way an unused local is, so a call site asking for a labelled counter
// got an unlabelled one that registered, incremented and exported without complaint — the
// gap surfacing later as a dashboard query returning one undifferentiated series, at which
// point the dashboard is the natural suspect. Dropping the parameter is what makes that
// call site a compile error instead. Do not re-add it "for symmetry" with NewCounterVec:
// the symmetry is the trap, since the two signatures then read alike and mean different
// things. TestUnlabelledMetricConstructorsTakeNoLabelNames enforces this.
func (ms *Microservice) NewCounter(name string, help string) prometheus.Counter {
	sub, name := ms.requireMetricName("NewCounter", name)
	return promauto.With(ms.MetricsRegisterer()).NewCounter(prometheus.CounterOpts{
		Namespace: METRICS_NAMESPACE,
		Subsystem: sub,
		Name:      name,
		Help:      help,
	})
}

// Create a new counter vector with the namespace and subsystem auto-filled based on microservice.
// It panics if name cannot appear in a Prometheus metric name (see requireMetricName).
func (ms *Microservice) NewCounterVec(name string, help string, labels []string) *prometheus.CounterVec {
	sub, name := ms.requireMetricName("NewCounterVec", name)
	return promauto.With(ms.MetricsRegisterer()).NewCounterVec(prometheus.CounterOpts{
		Namespace: METRICS_NAMESPACE,
		Subsystem: sub,
		Name:      name,
		Help:      help,
	}, labels)
}

// NewGauge builds an unlabelled gauge with the namespace and subsystem auto-filled based
// on microservice. It panics if name cannot appear in a Prometheus metric name (see
// requireMetricName).
//
// It takes no label names, for the reason given on NewCounter — a prometheus.Gauge is one
// series with no dimensions, and the labels []string this used to accept was never read.
// Use NewGaugeVec for a gauge with labels.
func (ms *Microservice) NewGauge(name string, help string) prometheus.Gauge {
	sub, name := ms.requireMetricName("NewGauge", name)
	return promauto.With(ms.MetricsRegisterer()).NewGauge(prometheus.GaugeOpts{
		Namespace: METRICS_NAMESPACE,
		Subsystem: sub,
		Name:      name,
		Help:      help,
	})
}

// Create a new gauge vector with the namespace and subsystem auto-filled based on microservice.
// It panics if name cannot appear in a Prometheus metric name (see requireMetricName).
func (ms *Microservice) NewGaugeVec(name string, help string, labels []string) *prometheus.GaugeVec {
	sub, name := ms.requireMetricName("NewGaugeVec", name)
	return promauto.With(ms.MetricsRegisterer()).NewGaugeVec(prometheus.GaugeOpts{
		Namespace: METRICS_NAMESPACE,
		Subsystem: sub,
		Name:      name,
		Help:      help,
	}, labels)
}

// NewHistogramVec builds a histogram vector with the namespace and subsystem auto-filled
// based on microservice, observed into the given bucket upper bounds. It panics if name
// cannot appear in a Prometheus metric name (see requireMetricName).
func (ms *Microservice) NewHistogramVec(name string, help string, labels []string, buckets []float64) *prometheus.HistogramVec {
	sub, name := ms.requireMetricName("NewHistogramVec", name)
	return promauto.With(ms.MetricsRegisterer()).NewHistogramVec(prometheus.HistogramOpts{
		Namespace: METRICS_NAMESPACE,
		Subsystem: sub,
		Name:      name,
		Help:      help,
		Buckets:   buckets,
	}, labels)
}

// Initialize microservice
func (ms *Microservice) Initialize(ctx context.Context) error {
	return ms.lifecycle.Initialize(ctx)
}

// Initialize microservice (as called by lifecycle manager)
func (ms *Microservice) ExecuteInitialize(ctx context.Context) error {
	if ms.standalone {
		return nil
	}
	// Load instance configuration.
	err := ms.LoadInstanceConfiguration()
	if err != nil {
		return err
	}
	log.Info().Msg("Successfully loaded instance configuration.")
	ms.tracingShutdown, err = tracing.Setup(ctx, ms.InstanceConfiguration.Infrastructure.Tracing, os.Getenv(ENV_MS_FUNCTIONAL_AREA))
	if err != nil {
		return fmt.Errorf("initialize tracing: %w", err)
	}

	// Load microservice configuration.
	err = ms.LoadMicroserviceConfiguration()
	if err != nil {
		flush, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ms.tracingShutdown(flush)
		return err
	}
	log.Info().Msg("Successfully loaded microservice configuration.")
	return nil
}

// Start microservice
func (ms *Microservice) Start(ctx context.Context) error {
	return ms.lifecycle.Start(ctx)
}

// ExecuteStart is the shared start step, called by the lifecycle manager. It starts the
// opt-in profiling listener (see startProfiler), and does nothing else.
//
// The listener lives HERE because this is the one step every service shares: each
// builds a Microservice and runs its own start in Starter.Postprocess and its own stop
// in Stopper.Preprocess. So this runs before every service's own start, and ExecuteStop
// after every service's own stop, and the listener is up for the whole of both — the
// stop being the slow part somebody is most likely to want a profile of.
func (ms *Microservice) ExecuteStart(ctx context.Context) error {
	return ms.startProfiler()
}

// Stop microservice
func (ms *Microservice) Stop(ctx context.Context) error {
	return ms.lifecycle.Stop(ctx)
}

// ExecuteStop is the shared stop step, called by the lifecycle manager after the
// service's own stop. It closes the profiling listener, if one is running.
func (ms *Microservice) ExecuteStop(ctx context.Context) error {
	return ms.stopProfiler(ctx)
}

// Terminate microservice
func (ms *Microservice) Terminate(ctx context.Context) error {
	return ms.lifecycle.Terminate(ctx)
}

// Terminate microservice (as called by lifecycle manager)
func (ms *Microservice) ExecuteTerminate(ctx context.Context) error {
	if ms.tracingShutdown != nil {
		flush, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return ms.tracingShutdown(flush)
	}
	return nil
}
