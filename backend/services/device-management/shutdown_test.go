// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-device-management/graphql"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/processor"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/service"
)

// 🔴 WHAT THIS FILE EXISTS FOR, because it was written after the defect it would have
// caught shipped to main.
//
// When this service moved onto core/service, its stopper's three manager stops should have
// collapsed into one Svc.Stop. Only the GraphQL line was replaced; the NATS and Rdb stops
// below it were left behind. Svc.Stop leaves all three Stopped, and the lifecycle state
// machine permits a stop only from Initialized or Started — so the next line returned
// "cannot stop component ... while it is Stopped", every shutdown failed, Terminate was
// skipped (teardown deliberately does not attempt it after a failed Stop), and the process
// exited 1 on what was an orderly SIGTERM.
//
// 🔑 THE SIX OTHER CONVERTED SERVICES COULD NOT HAVE CAUGHT THIS, WHICH IS WHY THE FIX IS A
// NEW SHAPE OF TEST RATHER THAN A COPY OF THEIRS. Their graphql_shutdown_order_test.go
// fixtures leave the Rdb manager UNINITIALIZED on purpose, so that its refusal marks the end
// of the stopper and proves it ran to completion. That makes Svc.Stop fail, so those
// fixtures return at the Svc.Stop line and never reach anything after it. They pin the
// ORDER of the stops; they are structurally blind to an EXTRA one.
//
// So this fixture does the opposite: it gives Svc only the two managers a unit test can
// really stop, so Svc.Stop SUCCEEDS and the stopper runs past it. What comes after is then
// observable, which is the whole point.
//
// go build cannot see this either: a second X.Stop(ctx) is well-typed. The verdict is a
// runtime lifecycle state, so only something that RUNS the stopper can report it.

// startEmbeddedNats runs an in-process NATS server and returns its host and port.
func startEmbeddedNats(t *testing.T) (string, uint32) {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host:              "127.0.0.1",
		Port:              -1, // ephemeral
		JetStream:         true,
		StoreDir:          dctest.JetStreamStoreDir(t),
		JetStreamMaxStore: dctest.JetStreamMaxStore,
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second), "embedded nats server not ready")
	t.Cleanup(srv.Shutdown)

	u, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	return u.Hostname(), uint32(port)
}

// countingStopper returns callbacks that count how many times a component's stop actually
// ran its callbacks, so "stopped twice" is read as a NUMBER rather than inferred from an
// error string.
func countingStopper(n *int) core.LifecycleCallbacks {
	cb := core.NewNoOpLifecycleCallbacks()
	cb.Stopper.Postprocess = func(context.Context) error {
		*n++
		return nil
	}
	return cb
}

// TestTheStopperStopsEachManagerExactlyOnce drives the real beforeMicroserviceStopped.
//
// Two assertions, and they fail for different reasons on purpose. The error says the
// stopper could not run to the end; the counts say no component was stopped more than
// once. A future change that made the extra stop SUCCEED rather than be refused would slip
// past the first and be caught by the second.
func TestTheStopperStopsEachManagerExactlyOnce(t *testing.T) {
	natsStops, graphqlStops, err := runTheStopper(t, nil)

	require.NoError(t, err,
		"beforeMicroserviceStopped did not run to the end. A lifecycle refusal here means it "+
			"stopped something that core/service had already stopped — which in production fails "+
			"Stop, skips Terminate entirely, and exits the process 1 on an orderly SIGTERM")
	require.Equal(t, 1, natsStops, "the broker manager was stopped a number of times that is not once")
	require.Equal(t, 1, graphqlStops, "the GraphQL manager was stopped a number of times that is not once")
}

// runTheStopper builds the fixture the comment at the top of this file describes and runs the
// real beforeMicroserviceStopped over it. whileGraphQLDrains, when given, runs as the GraphQL
// manager begins to stop: it stands for a request still in flight while the server drains,
// the last thing in the service that can commit anything.
func runTheStopper(t *testing.T, whileGraphQLDrains func()) (natsStops, graphqlStops int, err error) {
	t.Helper()
	host, port := startEmbeddedNats(t)

	prevMs, prevGql, prevNats, prevSvc := Microservice, GraphQLManager, NatsManager, Svc
	prevIep, prevRac, prevCallout, prevDrc := InboundEventsProcessor, RaiseAlarmConsumer, CalloutResponder, DeviceReportsConsumer
	prevDrain, prevKickDrain, prevReaper := OwnershipDrain, SessionKickDrain, AgentProposalReaper
	prevDeletion, prevClassifier, prevMarkerHeal := EntityDeletionDrain, AlarmPositionClassifier, CreateEnrollMarkerHeal
	prevEffects, prevKills := AgentEffectsDrain, AgentKillConsumer
	prevAlarmEvents := AlarmEventDrain
	prevCycleMaintenance := AlarmCycleMaintenance
	prevReportMaintenance := ConfigurationReportMaintenance
	prevOrphanSweep := AttributeOrphanSweep
	prevFleetExpirySweep, prevCrlFetchSweep := FleetExpirySweep, CrlFetchSweep
	prevControlClaimSweep := ControlClaimSweep
	prevReplacementRecovery := ReplacementRecovery
	t.Cleanup(func() {
		Microservice, GraphQLManager, NatsManager, Svc = prevMs, prevGql, prevNats, prevSvc
		InboundEventsProcessor, RaiseAlarmConsumer, CalloutResponder, DeviceReportsConsumer = prevIep, prevRac, prevCallout, prevDrc
		OwnershipDrain, SessionKickDrain, AgentProposalReaper = prevDrain, prevKickDrain, prevReaper
		EntityDeletionDrain, AlarmPositionClassifier, CreateEnrollMarkerHeal = prevDeletion, prevClassifier, prevMarkerHeal
		AgentEffectsDrain, AgentKillConsumer = prevEffects, prevKills
		AlarmEventDrain = prevAlarmEvents
		AlarmCycleMaintenance = prevCycleMaintenance
		ConfigurationReportMaintenance = prevReportMaintenance
		AttributeOrphanSweep = prevOrphanSweep
		FleetExpirySweep, CrlFetchSweep = prevFleetExpirySweep, prevCrlFetchSweep
		ControlClaimSweep = prevControlClaimSweep
		ReplacementRecovery = prevReplacementRecovery
	})

	area := fmt.Sprintf("device-management-shutdown-%d", time.Now().UnixNano())
	Microservice = &core.Microservice{
		InstanceId:     area,
		FunctionalArea: area,
		Readiness:      core.NewReadinessGate(),
	}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	Microservice.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{
		Hostname: host,
		Port:     port,
	}

	NatsManager = messaging.NewNatsManager(Microservice, countingStopper(&natsStops),
		func(*messaging.NatsManager) error { return nil })
	require.NoError(t, NatsManager.Initialize(context.Background()))
	require.NoError(t, NatsManager.Start(context.Background()))

	// Initialized but not started: ExecuteStart binds the service's fixed GraphQL port,
	// which a unit test has no business taking, and a stop from Initialized is legal
	// precisely so a half-started service still tears itself down.
	parsed := gqlcore.MustParseSchema(graphql.SchemaContent, &graphql.SchemaResolver{})
	graphqlCallbacks := countingStopper(&graphqlStops)
	if whileGraphQLDrains != nil {
		graphqlCallbacks.Stopper.Preprocess = func(context.Context) error {
			whileGraphQLDrains()
			return nil
		}
	}
	GraphQLManager = gqlcore.NewGraphQLManager(Microservice, graphqlCallbacks,
		parsed, map[gqlcore.ContextKey]interface{}{}, Microservice.Readiness)
	require.NoError(t, GraphQLManager.Initialize(context.Background()))

	// 🔑 NO Rdb MANAGER, DELIBERATELY. Initializing one needs a live Postgres, and an
	// uninitialized one cannot be stopped — which would make Svc.Stop fail and hide
	// everything after it, exactly as it does in the six order fixtures. A Spec may
	// legitimately omit a manager, and core/service skips a nil rather than failing, so
	// this is an ordinary shape rather than a hole cut for the test.
	Svc = service.FromManagers(Microservice, service.Managers{
		Nats: NatsManager, GraphQL: GraphQLManager,
	})

	// Both are stopped unconditionally by the stopper, so they have to be there and be
	// stoppable. Their collaborators are nil: this test never delivers a message.
	InboundEventsProcessor = processor.NewInboundEventsProcessor(Microservice, nil, nil, nil,
		core.NewNoOpLifecycleCallbacks(), nil, "", 0, processor.NewResolveMetrics(Microservice))
	require.NoError(t, InboundEventsProcessor.Initialize(context.Background()))
	RaiseAlarmConsumer = processor.NewRaiseAlarmConsumer(Microservice, nil,
		core.NewNoOpLifecycleCallbacks(), nil, nil, processor.NewRaiseAlarmMetrics(Microservice), 1)
	require.NoError(t, RaiseAlarmConsumer.Initialize(context.Background()))
	DeviceReportsConsumer = processor.NewDeviceReportsConsumer(Microservice, nil,
		core.NewNoOpLifecycleCallbacks(), nil, nil, processor.NewDeviceReportsMetrics(Microservice))
	require.NoError(t, DeviceReportsConsumer.Initialize(context.Background()))
	// The ownership drain is stopped unconditionally too. Initialized, not started: its pass
	// would need the Api this test does not build.
	OwnershipDrain = core.NewPeriodicTask(area, "ownership-drain", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("ownership_drain"))
	require.NoError(t, OwnershipDrain.Initialize(context.Background()))
	AgentEffectsDrain = core.NewPeriodicTask(area, "agent-effects-drain", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("agent_effects_drain"))
	require.NoError(t, AgentEffectsDrain.Initialize(context.Background()))
	EntityDeletionDrain = core.NewPeriodicTask(area, "entity-deletion-drain", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("entity_deletion_drain"))
	require.NoError(t, EntityDeletionDrain.Initialize(context.Background()))
	AlarmEventDrain = core.NewPeriodicTask(area, "alarm-event-drain", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("alarm_event_drain"))
	require.NoError(t, AlarmEventDrain.Initialize(context.Background()))
	AgentKillConsumer = processor.NewAgentKillConsumer(Microservice, nil, nil, model.NewKillFeed(0, nil), nil)
	require.NoError(t, AgentKillConsumer.Initialize(context.Background()))
	SessionKickDrain = core.NewPeriodicTask(area, "session-kick-drain", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("session_kick_drain"))
	require.NoError(t, SessionKickDrain.Initialize(context.Background()))
	AgentProposalReaper = core.NewPeriodicTask(area, "agent-proposal-reaper", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("agent_proposal_reaper"))
	require.NoError(t, AgentProposalReaper.Initialize(context.Background()))
	AlarmPositionClassifier = core.NewPeriodicTask(area, "alarm-position-classifier", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("alarm_position_classifier"))
	require.NoError(t, AlarmPositionClassifier.Initialize(context.Background()))
	CreateEnrollMarkerHeal = core.NewPeriodicTask(area, "create-enroll-marker-heal", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("create_enroll_marker_heal"))
	require.NoError(t, CreateEnrollMarkerHeal.Initialize(context.Background()))
	require.NoError(t, initAlarmCycleMaintenance())
	ConfigurationReportMaintenance = core.NewPeriodicTask(area, "configuration-report-maintenance", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("configuration_report_maintenance"))
	require.NoError(t, ConfigurationReportMaintenance.Initialize(context.Background()))
	AttributeOrphanSweep = core.NewPeriodicTask(area, "device-attribute-orphan-sweep", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("device_attribute_orphan_sweep"))
	require.NoError(t, AttributeOrphanSweep.Initialize(context.Background()))
	require.NoError(t, initFleetExpirySweep())
	require.NoError(t, initReplacementRecovery())
	CrlFetchSweep = core.NewPeriodicTask(area, "crl-fetch-sweep", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("crl_fetch_sweep"))
	require.NoError(t, CrlFetchSweep.Initialize(context.Background()))
	// The control-claims sweep is STARTED, on a short interval, with a pass that only counts: the
	// stopper must stop it, and a sweep still running after shutdown keeps counting.
	var sweepPasses atomic.Int64
	ControlClaimSweep = newControlClaimSweep(Microservice, 5*time.Millisecond, func(context.Context) error {
		sweepPasses.Add(1)
		return nil
	})
	require.NoError(t, ControlClaimSweep.Initialize(context.Background()))
	require.NoError(t, ControlClaimSweep.Start(context.Background()))
	require.Eventually(t, func() bool { return sweepPasses.Load() >= 2 }, 2*time.Second, 5*time.Millisecond,
		"the control-claims sweep is not running on its interval")
	// And the decode accounting, which the stopper stops and then flushes. A fresh one: an earlier test of
	// the package may have left the global stopped.
	prevAccountant, prevAccounting := DecodeAccountant, DecodeAccounting
	t.Cleanup(func() { DecodeAccountant, DecodeAccounting = prevAccountant, prevAccounting })
	DecodeAccountant = processor.NewDecodeAccountant(nil, "test", nil)
	DecodeAccounting = core.NewPeriodicTask(area, "decode-accounting", time.Hour,
		func(context.Context) error { return nil }, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("decode_accounting"))
	require.NoError(t, DecodeAccounting.Initialize(context.Background()))

	// The callout responder is nil-guarded in the stopper; there is nothing to stop.
	CalloutResponder = nil

	mgr := NatsManager
	t.Cleanup(func() {
		if c := mgr.Conn(); c != nil && !c.IsClosed() {
			c.Close()
		}
	})

	err = beforeMicroserviceStopped(context.Background())
	// The stopper stops the control-claims sweep; a sweep still running after shutdown keeps counting.
	stoppedAt := sweepPasses.Load()
	time.Sleep(60 * time.Millisecond)
	require.Equal(t, stoppedAt, sweepPasses.Load(), "the control-claims sweep kept running after shutdown")
	return natsStops, graphqlStops, err
}
