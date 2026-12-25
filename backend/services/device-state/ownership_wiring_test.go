// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dmproto "github.com/devicechain-io/dc-device-management/proto"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-device-state/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/storehold/holdtest"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 🔑 THE WIRING, THROUGH THE BROKER. A device ownership-changed fact published on
// device-management's stream reaches the projection through the consumer createNatsComponents
// builds and afterMicroserviceStarted starts: nothing else runs those two lines, and a service
// that built the consumer on the wrong stream, or never started it, would leave every
// processor test green while no device ever left its old owner's view.
//
// 🔴 It therefore drives the service's OWN start and stop hooks, not a copy of them: an
// earlier shape of this test called OwnershipProcessor.Start itself, and stayed green with
// the Start line deleted from afterMicroserviceStarted — a consumer built and never
// started, which is precisely the wiring fault it exists to catch.
func TestAnOwnershipFactOnTheBrokerRestampsTheLiveView(t *testing.T) {
	startOwnershipService(t, nil)
	checkBrokerOwnership(t)
}

func startOwnershipService(t *testing.T, configure func(context.Context)) {
	t.Helper()
	host, port := startEmbeddedNats(t)

	savedMs, savedCfg, savedApi := Microservice, Configuration, Api
	savedState, savedSweep := StateMetrics, InactivitySweepMetrics
	savedProc, savedOwners, savedNats, savedSvc := StateProcessors, OwnershipProcessor, NatsManager, Svc
	savedDeletion, savedOrphan := DeletionProcessor, OrphanTask
	OrphanTask = nil
	savedWriter := InboundEventsWriter
	t.Cleanup(func() {
		Microservice, Configuration, Api = savedMs, savedCfg, savedApi
		StateMetrics, InactivitySweepMetrics = savedState, savedSweep
		StateProcessors, OwnershipProcessor, NatsManager, Svc = savedProc, savedOwners, savedNats, savedSvc
		DeletionProcessor, OrphanTask = savedDeletion, savedOrphan
		InboundEventsWriter = savedWriter
	})

	area := fmt.Sprintf("device-state-owners-%d", time.Now().UnixNano())
	Microservice = &core.Microservice{InstanceId: area, FunctionalArea: area, Readiness: core.NewReadinessGate()}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	Microservice.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: host, Port: port}
	Microservice.MicroserviceConfigurationRaw = []byte(`{}`)
	require.NoError(t, parseConfiguration())
	buildMetrics()

	// A shared-cache database: the consumer writes from its own goroutine, on a connection
	// of its own, and a bare ":memory:" would give that connection an empty database.
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.PendingOwnership{}))
	Api = model.NewApi(&rdb.RdbManager{Database: db})
	tenant := core.WithTenant(context.Background(), "acme-tenant")
	t0 := time.Date(2026, 10, 16, 9, 0, 0, 0, time.UTC)
	_, err := Api.MergeDeviceState(tenant, "pump-1", t0, nil,
		model.DeviceIdentity{Owners: model.Owners{Anchors: []string{"customer:acme"}, At: t0}})
	require.NoError(t, err)

	NatsManager = messaging.NewNatsManager(Microservice, core.NewNoOpLifecycleCallbacks(), createNatsComponents)
	// core/service installs the dead-letter recorder in production; nothing here runs out of
	// deliveries, so one that records nothing stands in for it.
	NatsManager.RecordMaxDeliveries(func(*messaging.NatsManager) (messaging.MaxDeliveryFunc, error) {
		return func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
			return messaging.MaxDeliveryLettered, nil
		}, nil
	})
	require.NoError(t, NatsManager.Initialize(context.Background()))
	// The NATS manager is started by afterMicroserviceStarted through core/service, as in
	// production (no Rdb or GraphQL manager here: a nil entry is skipped, not refused), and
	// stopped by beforeMicroserviceStopped, which stops both consumers first.
	Svc = service.FromManagers(Microservice, service.Managers{Nats: NatsManager})
	if configure != nil {
		configure(tenant)
		require.NoError(t, initializeOrphanSweep(t.Context()))
	}
	t.Cleanup(func() {
		if err := beforeMicroserviceStopped(context.Background()); err != nil {
			t.Logf("stopping the service: %v", err)
		}
		if c := NatsManager.Conn(); c != nil && !c.IsClosed() {
			c.Close()
		}
	})
	require.NoError(t, afterMicroserviceStarted(context.Background()))
	require.NotNil(t, OwnershipProcessor, "createNatsComponents built no ownership consumer")
	// Readers fetch only once the service is ready, as in production after the auth gate opens.
	Microservice.Readiness.MarkReadyWithoutAuthSurface()
}

// The SQLite broker fixture supplies its own managers. Also check that
// the real manager initialization hook schedules this same repair.
func TestServiceInitializesOrphanSweep(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	require.NoError(t, err)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "afterMicroserviceInitialized" {
			continue
		}
		for call := range ast.Preorder(fn.Body) {
			if expr, ok := call.(*ast.CallExpr); ok {
				if name, ok := expr.Fun.(*ast.Ident); ok && name.Name == "initializeOrphanSweep" {
					return
				}
			}
		}
	}
	t.Fatal("service initialization omitted initializeOrphanSweep")
}

func TestStartupRepairsLegacyAcknowledgedOwnership(t *testing.T) {
	var lists, identities, ownership atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Query     string
			Variables struct{ Tokens []string }
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		tenant := r.Header.Get(auth.ServiceTenantHeader)
		switch {
		case in.Query == "":
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "sweep-token", ExpiresAt: 1 << 40})
		case strings.Contains(in.Query, "tenantTokens") && tenant == Microservice.InstanceId:
			lists.Add(1)
			_, _ = w.Write([]byte(`{"data":{"tenantTokens":["acme-tenant"]}}`))
		case tenant != "acme-tenant" || len(in.Variables.Tokens) != 1 || in.Variables.Tokens[0] != "pump-1":
			http.Error(w, "wrong tenant or page", 400)
		case strings.Contains(in.Query, "deviceScopeAnchors"):
			ownership.Add(1)
			_, _ = w.Write([]byte(`{"data":{"deviceScopeAnchors":[{"deviceToken":"pump-1","anchors":["customer:new"]}]}}`))
		case strings.Contains(in.Query, "devicesByToken"):
			identities.Add(1)
			_, _ = w.Write([]byte(`{"data":{"devicesByToken":[{"token":"pump-1","id":"23","createdAt":"2026-01-01T00:00:00Z"}]}}`))
		default:
			http.Error(w, "unexpected operation", 400)
		}
	}))
	t.Cleanup(server.Close)
	var ctx context.Context
	startOwnershipService(t, func(tenant context.Context) {
		ctx = tenant
		infra := &Microservice.InstanceConfiguration.Infrastructure
		port := uint32(server.Listener.Addr().(*net.TCPAddr).Port)
		infra.ServiceAuth.Secret = "secret"
		infra.UserManagement.Hostname, infra.UserManagement.Port, infra.UserManagement.InternalPort = "127.0.0.1", port, port
		infra.DeviceManagement.Hostname, infra.DeviceManagement.Port = "127.0.0.1", port
		require.NoError(t, Api.RDB.DB(ctx).Model(&model.DeviceState{}).Where("device_token = ?", "pump-1").UpdateColumn("incarnation", 23).Error)
		// SQLite has no PostgreSQL advisory lock. Use the owner queue's
		// transaction path here. The singleton test covers ordinary pods.
		Api.SetAffinityMutation(func(c context.Context, _ string, run func(*gorm.DB) error) error {
			return Api.RDB.DB(c).Transaction(run)
		})
	})
	require.Eventually(t, func() bool {
		var row model.DeviceState
		return Api.RDB.DB(ctx).First(&row).Error == nil && len(row.ScopeAnchors) == 1 && row.ScopeAnchors[0] == "customer:new"
	}, 5*time.Second, 20*time.Millisecond, "quiet device still visible to former owner")
	require.EqualValues(t, 1, lists.Load())
	require.EqualValues(t, 2, identities.Load())
	require.EqualValues(t, 1, ownership.Load())
}

func checkBrokerOwnership(t *testing.T) {
	t.Helper()
	tenant := core.WithTenant(context.Background(), "acme-tenant")
	t0 := time.Date(2026, 10, 16, 9, 0, 0, 0, time.UTC)

	// Published exactly as device-management publishes it: its own writer, on the tenant's
	// subject, carrying the device's whole current set.
	writer, err := NatsManager.NewWriter(streams.DeviceOwnership)
	require.NoError(t, err)
	fact, err := dmproto.MarshalDeviceOwnershipChangedEvent(&dmcontract.DeviceOwnershipChangedEvent{
		DeviceToken: "pump-1", Anchors: []string{"customer:globex"}, ChangedTime: t0.Add(time.Minute)})
	require.NoError(t, err)
	require.NoError(t, writer.WriteMessages(tenant, messaging.Message{Key: []byte("pump-1"), Value: fact}))

	require.Eventually(t, func() bool {
		var row model.DeviceState
		if err := Api.RDB.DB(tenant).Where("device_token = ?", "pump-1").First(&row).Error; err != nil {
			return false
		}
		return len(row.ScopeAnchors) == 1 && row.ScopeAnchors[0] == "customer:globex"
	}, 15*time.Second, 50*time.Millisecond, "the fact never restamped the device's live view")
}

type ownershipStore struct {
	holdtest.Store
	api         *model.Api
	calls       atomic.Int32
	transient   atomic.Int32
	beforeApply func(context.Context) context.Context
}

func (s *ownershipStore) ApplyDeviceOwnership(ctx context.Context, token string, anchors []string, at time.Time, id uint64) (bool, error) {
	if s.transient.Add(-1) >= 0 {
		return false, holdtest.ConnLost
	}
	if s.Down.Load() {
		return false, holdtest.DiskFull
	}
	if s.beforeApply != nil {
		ctx = s.beforeApply(ctx)
	}
	s.calls.Add(1)
	return s.api.ApplyDeviceOwnership(ctx, token, anchors, at, id)
}

func TestHeldFinalOwnershipDeliverySurvivesPodReplacement(t *testing.T) {
	for _, scenario := range []string{"held original", "legacy ACK", "final advisory restart", "unrelated advisory"} {
		t.Run(scenario, func(t *testing.T) { testOwnershipReplacement(t, scenario) })
	}
}

func TestHungOwnershipRepairPreservesLaterAdvisoryDelivery(t *testing.T) {
	testOwnershipReplacement(t, "hung advisory")
}

const ownershipTestAckWait = 500 * time.Millisecond

type currentOwnership struct{ at time.Time }

func (currentOwnership) Tenants(context.Context) ([]string, error) { return []string{"acme"}, nil }

func (s currentOwnership) Devices(_ context.Context, tenant string, tokens []string) (map[string]processor.LiveDevice, error) {
	if tenant != "acme" || len(tokens) != 1 || tokens[0] != "pump" {
		return nil, fmt.Errorf("unexpected request for %q %v", tenant, tokens)
	}
	return map[string]processor.LiveDevice{"pump": {
		Token: "pump", ID: 23, CreatedAt: s.at,
		Owners: model.Owners{Anchors: []string{"customer:new"}, At: s.at.Add(time.Hour)},
	}}, nil
}

func testOwnershipReplacement(t *testing.T, scenario string) {
	host, port := startEmbeddedNats(t)
	savedMs, savedCfg, savedOwners := Microservice, Configuration, OwnershipProcessor
	t.Cleanup(func() { Microservice, Configuration, OwnershipProcessor = savedMs, savedCfg, savedOwners })
	ctx := context.Background()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}, &model.PendingOwnership{}, &model.LatestMeasurement{}, &model.LatestMeasurementText{}))
	store := &ownershipStore{api: model.NewApi(&rdb.RdbManager{Database: db})}
	tenant := core.WithTenant(ctx, "acme")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	_, err := store.api.MergeDeviceState(tenant, "pump", at, nil, model.DeviceIdentity{
		Incarnation: 23, Owners: model.Owners{Anchors: []string{"customer:old"}, At: at},
	})
	require.NoError(t, err)

	// Keep the service's recorder and the production durable. Each pod has its
	// own connection and processor. The deletion reader shares the recorder.
	var other messaging.MessageReader
	pod := func() (*messaging.NatsManager, *processor.OwnershipProcessor) {
		ms := &core.Microservice{InstanceId: "ownership", FunctionalArea: "device-state", Readiness: core.NewReadinessGate()}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: host, Port: port}
		ms.MicroserviceConfigurationRaw = []byte(`{}`)
		Microservice = ms
		require.NoError(t, parseConfiguration())
		spec := serviceSpec(func(n *messaging.NatsManager) error {
			var err error
			other, err = n.NewReader(streams.EntityDeleted)
			if err != nil {
				return err
			}
			reader, err := n.NewReader(streams.DeviceOwnership)
			if err != nil {
				return err
			}
			OwnershipProcessor = processor.NewOwnershipProcessor(ms, reader, store, core.NewNoOpLifecycleCallbacks())
			OwnershipProcessor.Hold = &storehold.Holder{Probe: store.Probe, Tune: holdtest.FastTuning()}
			return OwnershipProcessor.Initialize(ctx)
		})
		spec.Rdb, spec.AfterRdb, spec.GraphQL = nil, nil, nil
		svc := service.New(ms, spec)
		require.NoError(t, svc.Initialize(ctx))
		svc.Nats.SetAckWaitForTesting(t, ownershipTestAckWait)
		require.NoError(t, svc.Nats.Start(ctx))
		ms.Readiness.MarkReadyWithoutAuthSurface()
		op := OwnershipProcessor
		t.Cleanup(func() {
			_ = op.Stop(ctx)
			_ = svc.Nats.Stop(ctx)
			_ = svc.Nats.Terminate(ctx)
		})
		return svc.Nats, op
	}

	body, err := dmproto.MarshalDeviceOwnershipChangedEvent(&dmcontract.DeviceOwnershipChangedEvent{
		DeviceToken: "pump", DeviceIncarnation: 23, Anchors: []string{"customer:new"}, ChangedTime: at.Add(time.Minute),
	})
	require.NoError(t, err)
	if scenario == "hung advisory" {
		testHungOwnershipRepair(t, pod, store, at, body)
		return
	}
	first, old := pod()
	writer, err := first.NewWriter(streams.DeviceOwnership)
	require.NoError(t, err)
	require.NoError(t, writer.WriteMessages(tenant, messaging.Message{Key: []byte("pump"), Value: body}))
	// Spend the first four deliveries on the broker, then let the real
	// processor enter a store hold on the last one.
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for i := 1; i < messaging.MaxDeliver; i++ {
		msg, err := old.Reader.ReadMessage(readCtx)
		require.NoError(t, err)
		require.Equal(t, i, msg.NumDelivered)
		require.NoError(t, msg.NakWithDelay(10*time.Millisecond))
	}
	repair := func() {
		t.Helper()
		sweep := processor.OrphanSweep{Api: store.api, Source: currentOwnership{at}}
		require.NoError(t, sweep.Sweep(ctx))
		var row model.DeviceState
		require.NoError(t, store.api.RDB.DB(tenant).First(&row).Error)
		require.Equal(t, []string{"customer:new"}, []string(row.ScopeAnchors))
		require.EqualValues(t, 23, row.Incarnation.Int64)
	}
	if scenario == "legacy ACK" {
		// v1.16 handles a connection loss with a healthy probe as
		// Exhausted and ACKs. No advisory will ever reach the new pod.
		msg, err := old.Reader.ReadMessage(readCtx)
		require.NoError(t, err)
		require.Equal(t, messaging.MaxDeliver, msg.NumDelivered)
		err = old.Hold.RunCtx(ctx, tenant, []messaging.Message{msg}, func(context.Context) error { return holdtest.ConnLost })
		require.Equal(t, messaging.Exhausted, messaging.Dispose(msg, err))
		require.NoError(t, msg.Ack())
		require.NoError(t, first.Conn().Flush())
		_, replacement := pod()
		require.NoError(t, replacement.Start(ctx))
		repair()
		return
	}
	store.Down.Store(true)
	require.NoError(t, old.Start(ctx))
	require.Eventually(t, func() bool { return store.Probes.Load() > 0 }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, old.Stop(ctx))
	require.NoError(t, first.Stop(ctx))

	// The replacement must hold the advisory while the outage continues.
	// Keep a second recorder pulling so a missed heartbeat costs a delivery.
	probes := store.Probes.Load()
	if scenario == "final advisory restart" {
		store.Down.Store(false)
		store.transient.Store(messaging.MaxDeliver - 1)
	}
	next, replacement := pod()
	require.NoError(t, replacement.Start(ctx))
	require.Eventually(t, func() bool { return store.Probes.Load() > probes }, 5*time.Second, 10*time.Millisecond,
		"the replacement never held the advisory")
	js, err := next.Conn().JetStream()
	require.NoError(t, err)
	letter, err := js.GetMsg(messaging.StreamName("ownership", streams.DeadLetters), 1)
	require.NoError(t, err, "recovery must preserve the platform dead letter")
	require.Equal(t, messaging.ScopedSubject("ownership", "acme", streams.DeadLetters), letter.Subject)
	capture := messaging.StreamName("ownership", streams.MaxDeliveries)
	durable := messaging.DurableName("ownership", "device-state", streams.MaxDeliveries)
	if scenario == "final advisory restart" {
		require.Eventually(t, func() bool { return store.transient.Load() == 0 }, 8*time.Second, 10*time.Millisecond)
		store.Down.Store(true)
		probes = store.Probes.Load()
		require.Eventually(t, func() bool {
			info, err := js.ConsumerInfo(capture, durable+"_retry")
			return err == nil && info.NumAckPending == 1 && store.Probes.Load() > probes
		}, 5*time.Second, 10*time.Millisecond, "recorder never held the final advisory")
		require.NoError(t, replacement.Stop(ctx))
		require.NoError(t, next.Stop(ctx))
		store.Down.Store(false)
		third, healthy := pod()
		require.NoError(t, healthy.Start(ctx))
		js, err := third.Conn().JetStream()
		require.NoError(t, err)
		// The advisory was held, unfinished, when the pods stopped. The retry consumer has no
		// delivery cap, so the replacement settles it instead of leaving it stranded.
		require.Eventually(t, func() bool {
			info, err := js.ConsumerInfo(capture, durable+"_retry")
			return err == nil && info.NumAckPending == 0 && info.NumPending == 0
		}, 8*time.Second, 25*time.Millisecond, "the unfinished final advisory was not settled after the restart")
		repair()
		return
	}
	if scenario == "unrelated advisory" {
		writer, err := next.NewWriter(streams.EntityDeleted)
		require.NoError(t, err)
		require.NoError(t, writer.WriteMessages(tenant, messaging.Message{Key: []byte("other"), Value: []byte("other")}))
		for i := 1; i <= messaging.MaxDeliver; i++ {
			msg, err := other.ReadMessage(readCtx)
			require.NoError(t, err)
			require.NoError(t, msg.NakWithDelay(10*time.Millisecond))
		}
		// The next pull triggers the second max-delivery advisory.
		pull, stop := context.WithTimeout(ctx, 600*time.Millisecond)
		defer stop()
		_, _ = other.ReadMessage(pull)
		require.Eventually(t, func() bool {
			_, err := js.GetMsg(messaging.StreamName("ownership", streams.DeadLetters), 2)
			return err == nil
		}, 6*time.Second, 20*time.Millisecond, "ownership outage blocked the deletion letter")
		return
	}
	pod()
	time.Sleep(1500 * time.Millisecond) // Three ack windows with another puller.
	// The recorder moves the advisory to its retry consumer, which has no delivery cap: the hold
	// still must not cost it another delivery.
	info, err := js.ConsumerInfo(capture, durable+"_retry")
	require.NoError(t, err)
	require.EqualValues(t, 1, info.Delivered.Consumer, "the hold spent another advisory delivery")
	require.Equal(t, 1, info.NumAckPending)

	store.Down.Store(false)
	require.Eventually(t, func() bool {
		var row model.DeviceState
		return store.api.RDB.DB(tenant).Where("device_token = ?", "pump").First(&row).Error == nil &&
			len(row.ScopeAnchors) == 1 && row.ScopeAnchors[0] == "customer:new" && row.Incarnation.Int64 == 23
	}, 8*time.Second, 25*time.Millisecond, "the quiet device stayed visible to its old owner")
	require.Eventually(t, func() bool {
		info, err := js.StreamInfo(capture)
		return err == nil && info.State.Msgs == 0
	}, 3*time.Second, 25*time.Millisecond, "the recovered advisory was not acknowledged")
	require.Equal(t, int32(1), store.calls.Load())
}

// A real broker exhausts each original. The first repair simulates a commit
// that cannot be interrupted by cancellation.
func testHungOwnershipRepair(t *testing.T, pod func() (*messaging.NatsManager, *processor.OwnershipProcessor),
	store *ownershipStore, at time.Time, body []byte) {
	t.Helper()
	a := core.WithTenant(t.Context(), "acme")
	b := core.WithTenant(t.Context(), "globex")
	_, err := store.api.MergeDeviceState(b, "pump", at, nil, model.DeviceIdentity{
		Incarnation: 23, Owners: model.Owners{Anchors: []string{"customer:old"}, At: at},
	})
	require.NoError(t, err)

	started, blocked := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(blocked) })
	defer release()
	start := sync.OnceFunc(func() { close(started) })
	laterStarted, laterBlocked := make(chan struct{}), make(chan struct{})
	releaseLater := sync.OnceFunc(func() { close(laterBlocked) })
	defer releaseLater()
	observeLater := sync.OnceFunc(func() {
		close(laterStarted)
		<-laterBlocked
	})
	store.beforeApply = func(ctx context.Context) context.Context {
		if tenant, _ := core.TenantFromContext(ctx); tenant == "acme" {
			start()
			<-blocked
			return context.WithoutCancel(ctx)
		}
		observeLater()
		return ctx
	}

	manager, ownership := pod()
	writer, err := manager.NewWriter(streams.DeviceOwnership)
	require.NoError(t, err)
	reader := ownership.Reader
	exhaust := func(tenant context.Context) {
		t.Helper()
		require.NoError(t, writer.WriteMessages(tenant, messaging.Message{Key: []byte("pump"), Value: body}))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for i := 1; i <= messaging.MaxDeliver; i++ {
			msg, err := reader.ReadMessage(ctx)
			require.NoError(t, err)
			require.Equal(t, i, msg.NumDelivered)
			require.NoError(t, msg.NakWithDelay(10*time.Millisecond))
		}
		// The next pull triggers the advisory.
		pull, stop := context.WithTimeout(ctx, 2*ownershipTestAckWait)
		defer stop()
		_, _ = reader.ReadMessage(pull)
	}
	exhaust(a)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first ownership repair did not start")
	}
	exhaust(b)

	js, err := manager.Conn().JetStream()
	require.NoError(t, err)
	capture := messaging.StreamName("ownership", streams.MaxDeliveries)
	durable := messaging.DurableName("ownership", "device-state", streams.MaxDeliveries)
	_, err = js.GetMsg(capture, 2)
	require.NoError(t, err, "the later advisory must already be in the capture stream")
	// sleep-ok: exercise the full retry budget even after the repair's three-second deadline.
	time.Sleep(3*time.Second + (messaging.MaxDeliver+1)*ownershipTestAckWait)
	info, err := js.ConsumerInfo(capture, durable+"_retry")
	require.NoError(t, err)
	assert.EqualValues(t, 1, info.Delivered.Consumer, "a hung repair spent the later advisory's delivery budget")
	assert.EqualValues(t, 1, info.NumPending, "the later advisory must remain available to pull")
	release()
	select {
	case <-laterStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("missing ownership repair for globex")
	}
	// B reached its callback while A was hung. The retry consumer has no delivery cap, so A may be
	// redelivered meanwhile; B must still be in flight on its own delivery.
	require.Eventually(t, func() bool {
		info, err := js.ConsumerInfo(capture, durable+"_retry")
		return err == nil && info.Delivered.Consumer >= 2 && info.NumAckPending >= 1
	}, 2*time.Second, 10*time.Millisecond, "B must be in flight while A is hung")
	releaseLater()

	for _, tenant := range []context.Context{a, b} {
		id, _ := core.TenantFromContext(tenant)
		require.Eventually(t, func() bool {
			var row model.DeviceState
			return store.api.RDB.DB(tenant).Where("device_token = ?", "pump").First(&row).Error == nil &&
				row.Incarnation.Int64 == 23 && len(row.ScopeAnchors) == 1 && row.ScopeAnchors[0] == "customer:new"
		}, 5*time.Second, 25*time.Millisecond, "missing ownership repair for %s", id)
	}
	require.Eventually(t, func() bool {
		info, err := js.StreamInfo(capture)
		return err == nil && info.State.Msgs == 0
	}, 3*time.Second, 25*time.Millisecond, "both advisories must be acknowledged")
}
