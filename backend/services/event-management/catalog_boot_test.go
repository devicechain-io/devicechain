// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// 🔴 THE REAL WIRING UNDER THE REAL CATALOG. Every other test here builds a Microservice with
// Deployed=false, which the NATS manager does not hold to core/streams and core/kv. This one is
// Deployed, as core.NewMicroservice makes it in production, so a stream, reader mode or durable
// this service opens that its area does not declare fails here rather than crash-looping a pod.
//
// The database half (the Timescale policies, the backfill worker, the anchor sweep) needs a
// real Postgres and opens nothing on the broker, so it is left out; the NATS half is the
// service's own createNatsComponents and afterMicroserviceStarted.
func TestStartsUnderItsDeclaredCatalog(t *testing.T) {
	instance := fmt.Sprintf("catalog-boot-%d", time.Now().UnixNano())
	// The broker holds the area's login to exactly the permissions natsauth generates for it, so this
	// is also the area's permission test: the real wiring runs against it and the broker's log of
	// refusals is asserted empty at the end.
	broker := permtest.Start(t, instance)

	savedMs, savedCfg, savedApi := Microservice, Configuration, Api
	savedMetrics, savedBackfillMetrics := PersistMetrics, BackfillMetrics
	savedProc, savedRec, savedNats, savedSvc := EventPersistenceProcessor, EntityAnchorReconciler, NatsManager, Svc
	savedSweep, savedWorker := AnchorSweep, BackfillWorker
	savedRevents, savedFailed, savedDentity := ResolvedEventsReader, FailedEventsWriter, EntityDeletedReader
	savedFevReader, savedFevIndexer, savedFevMetrics := FailedEventsReader, FailedEventsIndexer, FailedEventMetrics
	savedRoster, savedHolders := DeviceRosterReader, DeviceTokenHolders
	t.Cleanup(func() {
		Microservice, Configuration, Api = savedMs, savedCfg, savedApi
		PersistMetrics, BackfillMetrics = savedMetrics, savedBackfillMetrics
		EventPersistenceProcessor, EntityAnchorReconciler, NatsManager, Svc = savedProc, savedRec, savedNats, savedSvc
		AnchorSweep, BackfillWorker = savedSweep, savedWorker
		ResolvedEventsReader, FailedEventsWriter, EntityDeletedReader = savedRevents, savedFailed, savedDentity
		FailedEventsReader, FailedEventsIndexer, FailedEventMetrics = savedFevReader, savedFevIndexer, savedFevMetrics
		DeviceRosterReader, DeviceTokenHolders = savedRoster, savedHolders
	})

	Microservice = &core.Microservice{
		InstanceId:     instance,
		FunctionalArea: "event-management",
		Deployed:       true,
		Readiness:      core.NewReadinessGate(),
	}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	Microservice.InstanceConfiguration.Infrastructure.Nats = broker.NatsConfiguration("event-management")
	Microservice.MicroserviceConfigurationRaw = []byte(`{}`)
	require.NoError(t, parseConfiguration())
	buildMetrics()
	AnchorSweep, BackfillWorker = nil, nil

	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.ReplayCutoff{}, &model.ReplayReceipt{}))
	Api = model.NewApi(&rdb.RdbManager{Database: db})

	// The real dead-letter recorder core/service installs is kept: it is catalog-checked too.
	Svc = service.New(Microservice, service.Spec{Nats: &service.NatsSpec{OnCreate: createNatsComponents}})
	ctx := context.Background()
	require.NoError(t, Svc.Initialize(ctx), "initialize under the catalog (main.go createNatsComponents: resolved-events reader, failed-events writer, entity-deleted reader)")
	dctest.UseEphemeralTCPPort(t, &service.ProbesPort)
	dctest.UseEphemeralTCPPort(t, &shareReaderPort)
	NatsManager = Svc.Nats
	t.Cleanup(func() {
		// A refused start leaves no processors to stop; do not let a nil deref mask the refusal.
		if EventPersistenceProcessor != nil && EntityAnchorReconciler != nil && FailedEventsIndexer != nil {
			if err := beforeMicroserviceStopped(context.Background()); err != nil {
				t.Logf("stopping the service: %v", err)
			}
		}
		if c := NatsManager.Conn(); c != nil && !c.IsClosed() {
			c.Close()
		}
	})
	require.NoError(t, afterMicroserviceStarted(ctx), "start under the catalog (persistence processor, entity-anchor reconciler)")
	Microservice.Readiness.MarkReadyWithoutAuthSurface()

	require.NotNil(t, ResolvedEventsReader, "resolved-events reader")
	require.NotNil(t, FailedEventsWriter, "failed-events writer")
	require.NotNil(t, EntityDeletedReader, "entity-deleted reader")
	require.NotNil(t, FailedEventsReader, "failed-events reader (the index consumer's durable, declared in streams.All)")
	require.NotNil(t, FailedEventsIndexer, "failed-events index consumer")
	// The device-roster durable is created, and read, under the grant core/streams declares for
	// this area (a missing grant fails the Initialize above as a broker violation).
	require.NotNil(t, DeviceRosterReader, "device-roster reader (event-management's durable, declared in streams.All)")
	require.NotNil(t, DeviceTokenHolders, "device-token holder consumer")

	// Opened lazily, per subscriber, after start: graphql/subscriptions_events.go:49 feeds the
	// events subscription from the tenant's resolved-events stream as a live (non-durable) feed.
	live, err := NatsManager.SubscribeLive(ctx, "acme", streams.ResolvedEvents)
	require.NoError(t, err, "live subscription on resolved-events (subscriptions_events.go:49)")
	require.NotNil(t, live)
	broker.RequireNoViolations(t)
}
