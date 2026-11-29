// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The automation area (Preview): the home of the intent layer. In this release it is a skeleton on
// core/service with a relational store and a GraphQL plane and no broker connection. It serves
// automationInfo, and it holds the two area-bound service tokens its later slices read with.
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-automation/config"
	"github.com/devicechain-io/dc-automation/graphql"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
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

	// DeviceManagement is the device:read seam the intent resource and the reconciler read through
	// in later slices. Nothing in this release calls it; it is built here so the area's mint sites,
	// and the ceiling entry they are checked against, land together.
	DeviceManagement *svcclient.Seam
)

func main() {
	callbacks := core.LifecycleCallbacks{
		Initializer: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceInitialized,
		},
		Starter: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: func(ctx context.Context) error { return Svc.Start(ctx) },
		},
		Stopper: core.LifecycleCallback{
			Preprocess:  func(ctx context.Context) error { return Svc.Stop(ctx) },
			Postprocess: func(ctx context.Context) error { return Svc.StopRefreshes(ctx) },
		},
		Terminator: core.LifecycleCallback{
			Preprocess:  func(ctx context.Context) error { return Svc.Terminate(ctx) },
			Postprocess: func(context.Context) error { return nil },
		},
	}
	Microservice = core.NewMicroservice(callbacks)
	Microservice.Run()
}

// parseConfiguration parses the typed configuration from raw bytes (unknown keys rejected).
func parseConfiguration() error {
	cfg := &config.AutomationConfiguration{}
	if err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, cfg); err != nil {
		return err
	}
	Configuration = cfg
	return nil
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
		if w.lifecycle == nil {
			return errors.New("wiring failed at startup; restart required")
		}
		return nil
	}
}

// wirePeers builds the area's two mint sites and its readiness condition, each token carrying only
// what its own peer needs:
//   - tenant:read, to user-management, behind the STRICT lifecycle gate automationInfo passes;
//   - device:read, to device-management, held for the later slices.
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
		log.Warn().Err(err).Msg("device-management is not reachable with an area-bound token; nothing in this release reads it.")
	} else {
		w.device = &seam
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

// afterMicroserviceInitialized builds the service: the relational manager runs the area's chain,
// and the GraphQL plane serves automationInfo behind the strict lifecycle gate.
func afterMicroserviceInitialized(ctx context.Context) error {
	if err := parseConfiguration(); err != nil {
		return err
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	peers, err := buildPeers(infra, Microservice.FunctionalArea)
	if err != nil {
		return err
	}

	var resolver *graphql.SchemaResolver
	Svc = service.New(Microservice, service.Spec{
		GovernanceRefreshes: true,
		Rdb: &service.RdbSpec{
			Migrations: schema.Migrations,
			Instance:   Microservice.InstanceConfiguration.Persistence.Rdb,
			Config:     Configuration.RdbConfiguration,
		},
		AfterRdb: func(ctx context.Context, m *service.Managers) error {
			w := wirePeers(Microservice, peers, infra.DeviceManagement.Endpoint(), Svc.SafetyGates(), nil)
			DeviceManagement = w.device
			resolver = &graphql.SchemaResolver{Lifecycle: w.lifecycle}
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
