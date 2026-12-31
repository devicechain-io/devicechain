// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The automation area (Preview): the home of the intent layer. In this release it is a service on
// core/service with a relational store and a GraphQL plane and no broker connection. It serves
// automationInfo and the intent resource (Preview). The reconciler evaluates published intents
// in SHADOW mode. A separate task rechecks approval before asking device-management to run
// the next wave or stop an execution that a person started (reconcile.go).
//
// Its one contact with the broker is the anonymous boundary probe (boundary.go): the area refuses
// to start on a broker that admits a client presenting nothing (serving its metrics, unready, long
// enough for the admission to be scraped first), and later goes unready and refuses intent changes
// while it cannot show the broker refuses one.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/devicechain-io/dc-automation/config"
	"github.com/devicechain-io/dc-automation/graphql"
	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/brokerprobe"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

// area is this service's functional area and the subject of every token it mints.
//
// 🔴 IT IS FIXED AT COMPILE TIME, NOT READ FROM CONFIGURATION. automation is an area-bound caller:
// user-management derives its token subject from the area's own mounted credential, never from
// what the area says, and the area must name itself the same way. buildPeers refuses to start when
// the deployed functional area is anything else, and the mint-site guard in core/test refuses a
// NewPeers subject under this directory that is not the literal "automation".
const area = "automation"

var (
	Microservice  *core.Microservice
	Configuration *config.AutomationConfiguration

	// Svc owns the managers below and the order of all four of their lifecycle phases.
	Svc *service.Service

	// Boundary is the broker precondition on this pod: the watcher of the anonymous probe. Its Held
	// is what the intent reconciler (reconcile.go) reads before each pass and each claim.
	Boundary *boundary

	// DeviceManagement is the device:read client of device-management's intent observation seam.
	// Publish and rollback ask it about a target and its overlap candidates (seamclient); nil when
	// the area-bound credential was unusable at startup, and then both are refused.
	DeviceManagement *svcclient.Seam

	configurationCountsRefresh *core.PeriodicTask
)

func main() {
	// `automation migrate` is the body of the area's migration Job. It is decided BEFORE the
	// microservice is built and run, so the Job starts no server, no peer and no listener.
	if handled, code := runSubcommand(os.Args, runMigrateJob); handled {
		os.Exit(code)
	}
	Microservice = core.NewMicroservice(lifecycleCallbacks())
	Microservice.Run()
}

// lifecycleCallbacks is the serving pod's lifecycle: the service's managers, with the broker
// boundary's watcher running from before the plane serves until after it has stopped.
func lifecycleCallbacks() core.LifecycleCallbacks {
	return core.LifecycleCallbacks{
		Initializer: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceInitialized,
		},
		Starter: core.LifecycleCallback{
			// The watcher runs before anything serves, so the boundary is being re-checked from
			// the first request on; the probe at initialization already decided whether to start.
			Preprocess: func(ctx context.Context) error {
				if brokerOpenAtStart {
					// The broker admitted an anonymous client: serve the refusal, build nothing.
					return openBrokerRefusal.serve(ctx, Microservice)
				}
				return Boundary.start()
			},
			// The reconciler's passes begin once the managers have started, so the first pass
			// finds the database serving.
			Postprocess: func(ctx context.Context) error {
				if err := Svc.Start(ctx); err != nil {
					return err
				}
				if err := Reconciler.Start(ctx); err != nil {
					return err
				}
				if err := Pruner.Start(ctx); err != nil {
					return err
				}
				if configurationCountsRefresh == nil {
					return errors.New("automation: the configuration count refresh was not initialized")
				}
				return configurationCountsRefresh.Start(ctx)
			},
		},
		Stopper: core.LifecycleCallback{
			// The reconciler stops first, and is waited for: its evaluations are cancelled and
			// have let go of the database before the relational manager stops under them. The
			// plan prune stops beside it, for the same reason. The managers are stopped whatever
			// either stop answered.
			Preprocess: func(ctx context.Context) error {
				err := errors.Join(Reconciler.Stop(ctx), Pruner.Stop(ctx))
				if configurationCountsRefresh != nil {
					err = errors.Join(err, configurationCountsRefresh.Stop(ctx))
				}
				return errors.Join(err, Svc.Stop(ctx))
			},
			// The watcher stops after the plane has, so a request still in flight during the
			// drain is not refused for a boundary nobody has stopped checking yet.
			Postprocess: func(ctx context.Context) error {
				err := Svc.StopRefreshes(ctx)
				Boundary.stop()
				return err
			},
		},
		Terminator: core.LifecycleCallback{
			Preprocess: func(ctx context.Context) error {
				err := errors.Join(Reconciler.terminate(ctx), Pruner.terminate(ctx))
				if configurationCountsRefresh != nil {
					err = errors.Join(err, configurationCountsRefresh.Terminate(ctx))
				}
				return errors.Join(err, Svc.Terminate(ctx))
			},
			Postprocess: func(context.Context) error { return nil },
		},
	}
}

// parseConfiguration parses the typed configuration from raw bytes (unknown keys rejected).
func parseConfiguration() error {
	cfg, err := loadConfiguration(Microservice.MicroserviceConfigurationRaw)
	if err != nil {
		return err
	}
	Configuration = cfg
	return nil
}

func loadConfiguration(raw []byte) (*config.AutomationConfiguration, error) {
	cfg := &config.AutomationConfiguration{}
	if err := core.LoadConfiguration(raw, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// rdbSpec is the area's relational store, ONE value for the serving pods and the migration Job, so
// the Job migrates exactly the chain and applies exactly the manifest the pods verify.
//
// 🔴 THE SERVING PODS ARE VERIFY-ONLY, AND THAT IS SAID HERE, IN THE BUILD. They sign in as the
// area's own login (config.ApplyAreaDatabaseLogin, applied as the document loads), which owns
// nothing and may only read and write the rows schema.RuntimeGrants names; they issue no DDL and
// wait, bounded, for the migration Job to have applied this build's chain and grants. No
// configuration can switch an area back to migrating itself.
func rdbSpec(ms *core.Microservice, cfg *config.AutomationConfiguration) *service.RdbSpec {
	return &service.RdbSpec{
		Migrations:    schema.Migrations,
		Instance:      ms.InstanceConfiguration.Persistence.Rdb,
		Config:        cfg.RdbConfiguration,
		Mode:          rdb.ModeVerifyOnly,
		RuntimeGrants: schema.RuntimeGrants,
	}
}

// migrateSubcommand is the one argument the binary accepts.
const migrateSubcommand = "migrate"

// runSubcommand runs the subcommand named by args (the process arguments, program name first), if
// there is one. handled is false for a plain start, which is every serving pod. Any other argument
// is refused: the chart passes none to a serving pod, so one that arrives is a mis-rendered pod,
// and starting it as a server would hide that.
func runSubcommand(args []string, migrate func(context.Context) error) (handled bool, code int) {
	if len(args) < 2 {
		return false, 0
	}
	if len(args) != 2 || args[1] != migrateSubcommand {
		fmt.Fprintf(os.Stderr, "automation: unexpected arguments %q; the only subcommand is %q\n",
			args[1:], migrateSubcommand)
		return true, 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := migrate(ctx); err != nil {
		log.Error().Err(err).Msg("The automation migration Job failed; nothing was rolled. It re-applies only what is not applied yet, so run the install or upgrade again once the cause is fixed.")
		return true, 1
	}
	log.Info().Msg("The automation migration Job applied the chain and the runtime grants.")
	return true, 0
}

// runMigrateJob is the migration Job in production: the mounted documents, at the chart's paths.
func runMigrateJob(ctx context.Context) error {
	ms := core.NewMicroservice(core.NewNoOpLifecycleCallbacks())
	// NewMicroservice installs the serving shutdown on SIGINT/SIGTERM, which drains a readiness
	// gate and tears down a lifecycle the Job never started. The Job's own answer to a signal is to
	// cancel the migration (runSubcommand's context), so the serving handler is withdrawn first.
	signal.Reset(syscall.SIGINT, syscall.SIGTERM)
	return migrate(ctx, ms, core.InstanceConfigPath, core.MicroserviceConfigDir)
}

// migrate is the migration Job's whole body: it refuses to run as any other area, loads the
// instance document for the migrate purpose (the instance's own login, which owns the schema) and
// the area's configuration, then migrates the chain and applies RuntimeGrants (service.RunMigrate).
// Nothing in it builds a peer, a broker connection or a listener.
func migrate(ctx context.Context, ms *core.Microservice, instancePath, microserviceDir string) error {
	// The Job has 540 s including startup, backoff and one retry.
	ctx = rdb.WithMigrationLockBudget(ctx, 240*time.Second)
	if ms.FunctionalArea != area {
		return fmt.Errorf("automation migrate: deployed as functional area %q; this binary migrates only %q",
			ms.FunctionalArea, area)
	}
	if err := ms.PrepareMigrateFrom(instancePath, microserviceDir); err != nil {
		return fmt.Errorf("automation migrate: %w", err)
	}
	cfg, err := loadConfiguration(ms.MicroserviceConfigurationRaw)
	if err != nil {
		return fmt.Errorf("automation migrate: %w", err)
	}
	return service.RunMigrate(ctx, ms, rdbSpec(ms, cfg))
}

// buildPeers is the one place this area names itself to svcclient. It refuses, before any client
// exists, a deployment whose functional area is not this one: a pod started under another name
// would otherwise hold this area's credential and present it for that name.
func buildPeers(infra mscfg.InfrastructureConfiguration, functionalArea string) (*svcclient.Peers, error) {
	if functionalArea != area {
		return nil, fmt.Errorf("automation: deployed as functional area %q; this binary serves only %q", functionalArea, area)
	}
	return svcclient.NewPeers(infra, "automation"), nil
}

// wiring is what wirePeers builds.
type wiring struct {
	lifecycle *graphql.Lifecycle
	device    *svcclient.Seam
	promotion model.PromotionStanding
}

// readiness is the condition the pod registers: the area's own condition AND a successful wiring.
// wirePeers captures its gates once at startup, so a credential repaired after a failed start would
// turn the probe ready while every request is still refused; holding the pod unready until a
// restart keeps "ready" meaning "can serve".
func (w *wiring) readiness(ready func() error) func() error {
	return func() error {
		if err := ready(); err != nil {
			return err
		}
		if w.lifecycle == nil || w.promotion == nil {
			return errors.New("wiring failed at startup; restart required")
		}
		return nil
	}
}

// wirePeers builds the area's read-only peers and its readiness condition, each token carrying only
// what its own peer needs:
//   - tenant:read, to user-management, for tenant lifecycle and reviewer standing;
//   - device:read, to device-management, for the intent observation seam publish asks.
//
// ready is the readiness condition; nil selects peers.Ready (the area's own mounted credential and
// a configured user-management). The pod is not ready without them, but it never depends on a live
// mint to be ready: a user-management that cannot mint yet leaves the pod serving refusals.
func wirePeers(ms *core.Microservice, peers *svcclient.Peers, deviceManagement mscfg.ServiceEndpoint,
	gates *governance.SafetyGates, ready func() error) *wiring {
	if ready == nil {
		ready = peers.Ready
	}
	w := &wiring{}
	ms.AddReadinessCondition("area-bound mint credential", w.readiness(ready))

	deleted, strict := governance.NewTenantLifecycleGatesFor(peers, gates)
	if strict != nil {
		w.lifecycle = &graphql.Lifecycle{Strict: strict, Deleted: deleted}
	} else {
		log.Error().Msg("the tenant lifecycle gate could not be built (the area-bound credential is missing or unusable); " +
			"the pod stays unready and a restart is needed once the credential is fixed, because the wiring is captured at startup.")
	}
	if seam, err := peers.With(deviceManagementQuery).Seam(deviceManagement, auth.DeviceRead); err != nil {
		log.Warn().Err(err).Msg("device-management is not reachable with an area-bound token; every intent publish and rollback is refused DEPENDENCY_UNAVAILABLE until a restart with the credential fixed.")
	} else {
		w.device = &seam
	}
	if seam, err := peers.UserManagement(auth.TenantRead); err == nil {
		w.promotion = seamclient.NewPromotionStanding(seam)
	}
	return w
}

// deviceManagementQueryTimeout bounds each query the area sends to device-management's intent
// observation seam.
//
// 🔴 IT MUST OUTWAIT THE SEAM'S OWN BUDGET. The seam bounds its slowest operation at 30 s
// (intentseam.PreviewTimeout) after up to 2 s queued for a place (intentseam.BusyWait): 32 s in all,
// after which it answers with what happened. The client's default 10 s would cut it off first and
// turn the seam's typed answer into a transport error. Pinned by
// TestTheDeviceManagementSeamOutwaitsItsBudget.
const deviceManagementQueryTimeout = 35 * time.Second

// deviceManagementQuery is the device-management seam client's query timeout, as an option. The
// seam is built as peers.With(deviceManagementQuery).Seam(...) in wirePeers, inline, because the
// mint-site guard in core/test follows With chains and not helper functions.
var deviceManagementQuery = svcclient.WithQueryTimeout(deviceManagementQueryTimeout)

// intentStore is the intent resource this area serves: the relational manager, and
// device-management's observation seam over the client wirePeers built. It is the ONE place the
// Api is built for serving, and TestTheServedIntentStoreAsksDeviceManagement drives it over HTTP.
func intentStore(r *rdb.RdbManager, w *wiring) *model.Api {
	api := model.NewApi(r, seamOf(w.device))
	api.PromotionStanding = w.promotion
	if w.device != nil && w.device.Client != nil {
		api.Execution = seamclient.New(*w.device)
	}
	return api
}

// seamOf is the publish seam over device-management's client, or none.
//
// 🔴 NO CLIENT IS AN UNTYPED NIL. A (*seamclient.Client)(nil) in the interface is not nil, so
// PhaseA would call it instead of refusing; with nil it refuses DEPENDENCY_UNAVAILABLE.
func seamOf(device *svcclient.Seam) model.Seam {
	if device == nil || device.Client == nil {
		return nil
	}
	return seamclient.New(*device)
}

// newResolver is the plane's root resolver: the wiring's lifecycle gate, the intent store, and the
// boundary's Held as the gate on every mutation that could lead an intent to act.
func newResolver(w *wiring, b *boundary, store *model.Api) *graphql.SchemaResolver {
	return &graphql.SchemaResolver{Lifecycle: w.lifecycle, IntentStore: store, BoundaryHeld: b.Held, FeedCursors: areaFeedCursors}
}

func areaFeedCursors() (*model.FeedCursors, error) {
	raw, err := os.ReadFile("/etc/dci-intent-events/intent-event-keys")
	if err != nil {
		return nil, err
	}
	return model.NewFeedCursors(string(raw))
}

// A re-enabled area gets a new mint credential. Bind opt-in to that incarnation so retained
// rows from its prior deployment cannot enable promotion. A credential rotation also requires
// renewed opt-in. The domain-separated fingerprint is never served or logged.
func promotionInstallation() (string, error) {
	raw, err := os.ReadFile(auth.AreaMintCredentialFile(auth.AreaMintCredentialDir, area))
	if err != nil {
		return "", err
	}
	credential := strings.TrimSpace(string(raw))
	if len(credential) < auth.MinAreaCredentialLen {
		return "", errors.New("missing automation mint credential")
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("devicechain:automation:promotion-installation:v1\x00"+credential))), nil
}

// afterMicroserviceInitialized builds the service: the relational manager verifies the area's
// chain, the GraphQL plane serves automationInfo and the intent resource behind the strict
// lifecycle gate, and the SHADOW reconciler is built over the same store (reconcile.go).
func afterMicroserviceInitialized(ctx context.Context) error {
	if err := parseConfiguration(); err != nil {
		return err
	}
	preview, err := outcome.PreviewEnabled()
	if err != nil {
		return err
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	peers, err := buildPeers(infra, Microservice.FunctionalArea)
	if err != nil {
		return err
	}
	// The broker boundary is checked before anything is built: a broker that admits an anonymous
	// client is a refusal to start. The probe presents no credential; nothing in nats.auth is read.
	probe, err := brokerprobe.New(infra.Nats)
	if err != nil {
		return fmt.Errorf("automation: the broker boundary cannot be probed: %w", err)
	}
	if Boundary, err = newBoundary(ctx, Microservice, probe); err != nil {
		if errors.Is(err, errBrokerOpenAtStart) {
			// Refused, but only after the admission has been served for a scrape: the routes are
			// registered here, once, and the start step serves them for the hold (boundary.go).
			openBrokerRefusal.prepare(Microservice)
			brokerOpenAtStart = true
			return nil
		}
		return err
	}

	var resolver *graphql.SchemaResolver
	Svc = service.New(Microservice, service.Spec{
		GovernanceRefreshes: true,
		Rdb:                 rdbSpec(Microservice, Configuration),
		AfterRdb: func(ctx context.Context, m *service.Managers) error {
			w := wirePeers(Microservice, peers, infra.DeviceManagement.Endpoint(), Svc.SafetyGates(), nil)
			DeviceManagement = w.device
			store := intentStore(m.Rdb, w)
			store.OutcomePreview = preview
			store.PromotionInstallation = promotionInstallation
			// Agent proposals are decided by user-management UNDER THE CALLER'S OWN TOKEN, never one
			// this area mints. Without its address every proposal and approval is refused.
			if um := infra.UserManagement; um.Hostname != "" && um.Port != 0 {
				store.AgentDecider = actiongate.NewCallerDecider(um.Endpoint().GraphQLURL())
			}
			resolver = newResolver(w, Boundary, store)
			// The SHADOW reconciler evaluates the same store the plane serves, behind the same
			// boundary. With no device-management client it still runs, and every evaluation
			// completes as a dependency failure.
			r, err := newIntentReconciler(Microservice, store, w.device, Boundary.Held)
			if err != nil {
				return err
			}
			Reconciler = r
			// The plan prune bounds what the reconciler records, over the same store.
			pr, err := newIntentPruner(Microservice, store)
			if err != nil {
				return err
			}
			Pruner = pr
			if err := wireConfigurationCountRefresh(Microservice, store, w); err != nil {
				return err
			}
			Microservice.StartInstanceAuthGate(ctx)
			return nil
		},
		GraphQL: &service.GraphQLSpec{
			Schema:    graphql.SchemaContent,
			Resolver:  func() interface{} { return resolver },
			Providers: func() map[gqlcore.ContextKey]interface{} { return map[gqlcore.ContextKey]interface{}{} },
		},
	})
	return Svc.Initialize(ctx)
}
