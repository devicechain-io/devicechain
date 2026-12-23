// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/config"
	"github.com/devicechain-io/dc-device-state/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var parityClock = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

// The digest freezes the legacy transcript of the aeef56b36 factory (four
// writers, batches of 64, 10 ms linger). Comparing two live runs alone would let
// a change shared by both paths silently rewrite the baseline. It was re-recorded
// once, for the replay-idempotence fix, which changed only the heartbeat upsert's
// last_activity_time and updated_at guards; bindings, acks, outcomes and rows are
// unchanged. It was re-recorded a second time when the control-claim-heads stream was
// added: the broker's stream list gained that one stream, and with it left out the
// transcript reproduces the previous digest. It was re-recorded a third time when the
// projection moved to the inactivity_alarm_time_v2 column: the folded insert and upsert
// name that column in place of inactivity_alarm_time, and nothing else in the transcript
// moved. It was re-recorded a fourth time when an ownership fact that precedes a device's
// first report moved to a table of its own: the transaction that creates a device's row reads
// that table once for it, which adds that one SELECT to the statements; bindings, acks,
// outcomes, parents and children are byte-identical. It was re-recorded a fifth time when the
// max-deliveries recorder gained its retry consumer: the broker's consumer list gained that one
// durable, and with it left out the transcript reproduces the previous digest.
func TestDeviceAffinityOffParity(t *testing.T) {
	var baseline []byte
	t.Run("legacy", func(t *testing.T) {
		baseline = replayProjection(t, `{}`, newParitySQLite, legacyProjectionComponents)
	})
	const legacyDigest = "d4362ca6c74d65218d01ad2f8c425d06043222404ec4d83b4568444c33445ee1"
	require.Equal(t, legacyDigest, fmt.Sprintf("%x", sha256.Sum256(baseline)), "legacy transcript changed")
	assertProjectionOffParity(t, baseline, newParitySQLite)
}

func legacyProjectionComponents() projectionFactory { return createNatsComponents }

func assertProjectionOffParity(t *testing.T, baseline []byte, open func(*testing.T) *gorm.DB) {
	t.Helper()
	for _, tc := range []struct{ name, document string }{
		{"omitted", `{}`},
		{"off", `{"projection":{"deviceAffinity":"off"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual := replayProjection(t, tc.document, open, func() projectionFactory {
				mode := Configuration.Projection.DeviceAffinity
				require.Equal(t, config.DeviceAffinityOff, mode)
				create, err := selectProjectionComponents(mode, probeAffinityProjection)
				require.NoError(t, err)
				return create
			})
			require.Equal(t, string(baseline), string(actual))
		})
	}
}

// The planted switch fault selects this constructor under off. The existing
// broker catalog rejects its first reader before it can issue further calls.
func probeAffinityProjection() (projectionFactory, error) {
	return func(mgr *messaging.NatsManager) error {
		const suffix = "state-projection-v1-b00"
		_, err := mgr.NewReader(suffix)
		return fmt.Errorf("unexpected affinity reader %q returned %v", suffix, err)
	}, nil
}

func newParitySQLite(t *testing.T) *gorm.DB {
	db := sqlitetest.OpenMemory(t, &gorm.Config{NowFunc: func() time.Time { return parityClock }})
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &model.DeviceState{}, &model.PendingOwnership{}, &model.LatestMeasurement{},
		&model.LatestMeasurementText{}, &model.LatestLocation{}, &model.DroppedMeasurement{}))
	return db
}

type parityStatement struct {
	SQL  string
	Args string
}

type paritySQL struct {
	logger.Interface
	mu         sync.Mutex
	statements []parityStatement
}

// Invoke GORM's trace callback to capture SQL and its arguments before the
// dialect interpolates them. No timing or connection IDs enter the trace.
func (p *paritySQL) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	sql()
}

func (p *paritySQL) ParamsFilter(_ context.Context, sql string, args ...any) (string, []any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	encoded, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	p.statements = append(p.statements, parityStatement{SQL: sql, Args: string(encoded)})
	return sql, args
}

func replayProjection(t *testing.T, document string, open func(*testing.T) *gorm.DB, selectComponents func() projectionFactory) []byte {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	savedMS, savedConfig, savedSvc, savedRdb, savedApi := Microservice, Configuration, Svc, RdbManager, Api
	savedState, savedSweep, savedDropped := StateMetrics, InactivitySweepMetrics, DroppedEvicted
	savedProcessors, savedOwners, savedDeletion, savedOrphans := StateProcessors, OwnershipProcessor, DeletionProcessor, OrphanTask
	savedNats, savedWriter, savedOwnerReader, savedStop := NatsManager, InboundEventsWriter, OwnershipReader, stopStreamSharding
	t.Cleanup(func() {
		Microservice, Configuration, Svc, RdbManager, Api = savedMS, savedConfig, savedSvc, savedRdb, savedApi
		StateMetrics, InactivitySweepMetrics, DroppedEvicted = savedState, savedSweep, savedDropped
		StateProcessors, OwnershipProcessor, DeletionProcessor, OrphanTask = savedProcessors, savedOwners, savedDeletion, savedOrphans
		NatsManager, InboundEventsWriter, OwnershipReader, stopStreamSharding = savedNats, savedWriter, savedOwnerReader, savedStop
	})

	host, port := startEmbeddedNats(t)
	Microservice = &core.Microservice{InstanceId: "parity", FunctionalArea: "device-state", Readiness: core.NewReadinessGate()}
	Microservice.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: host, Port: port}
	Microservice.MicroserviceConfigurationRaw = []byte(document)
	registry := prometheus.NewRegistry()
	Microservice.UseMetricsRegistry(registry)
	require.NoError(t, parseConfiguration())
	buildMetrics()
	OrphanTask = nil

	db := open(t)
	trace := &paritySQL{Interface: logger.Discard}
	RdbManager = &rdb.RdbManager{Database: db.Session(&gorm.Session{Logger: trace})}
	Api = model.NewApi(RdbManager)
	NatsManager = messaging.NewNatsManager(Microservice, core.NewNoOpLifecycleCallbacks(), selectComponents())
	NatsManager.RecordMaxDeliveries(func(*messaging.NatsManager) (messaging.MaxDeliveryFunc, error) {
		return func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
			return messaging.MaxDeliveryLettered, nil
		}, nil
	})
	require.NoError(t, NatsManager.Initialize(ctx))
	t.Cleanup(func() {
		if c := NatsManager.Conn(); c != nil {
			c.Close()
		}
	})
	Svc = service.FromManagers(Microservice, service.Managers{Nats: NatsManager})
	require.NoError(t, afterMicroserviceStarted(ctx))
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			require.NoError(t, beforeMicroserviceStopped(context.Background()))
		}
	})
	Microservice.Readiness.MarkReadyWithoutAuthSurface()
	require.Len(t, StateProcessors, 1)
	sp := StateProcessors[0]
	require.Equal(t, 4, sp.Writers())
	require.Equal(t, 64, sp.MaxBatch())
	require.Equal(t, 10*time.Millisecond, sp.Linger())

	js, err := NatsManager.Conn().JetStream()
	require.NoError(t, err)
	type binding struct {
		Stream   string
		Subjects []string
		Readers  map[string][]string
	}
	var bindings []binding
	for name := range js.StreamNames() {
		info, err := js.StreamInfo(name)
		require.NoError(t, err)
		b := binding{Stream: name, Subjects: info.Config.Subjects, Readers: map[string][]string{}}
		sort.Strings(b.Subjects)
		for durable := range js.ConsumerNames(name) {
			consumer, err := js.ConsumerInfo(name, durable)
			require.NoError(t, err)
			filters := consumer.Config.FilterSubjects
			if consumer.Config.FilterSubject != "" {
				filters = append(filters, consumer.Config.FilterSubject)
			}
			sort.Strings(filters)
			b.Readers[durable] = filters
		}
		bindings = append(bindings, b)
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Stream < bindings[j].Stream })

	// Wait for each exact broker acknowledgement before publishing the next
	// message so scheduling across the four workers cannot change batch boundaries.
	var acks []uint64
	for _, body := range [][]byte{parityMeasurement(t, "21.5"), []byte{0xff}, parityMeasurement(t, "22.5")} {
		pub, err := js.Publish("parity.tenant-a.resolved-events", body)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			info, err := js.ConsumerInfo(pub.Stream, "parity_device-state_resolved-events")
			return err == nil && info.AckFloor.Stream == pub.Sequence && info.Delivered.Consumer == pub.Sequence
		}, 5*time.Second, 10*time.Millisecond, "resolved event %d was not acknowledged once", pub.Sequence)
		acks = append(acks, pub.Sequence)
	}
	// Cancel the service context before draining, as in production. The fixture
	// ends at the last acknowledgement even if a side consumer is slow to stop.
	cancel()
	require.NoError(t, beforeMicroserviceStopped(context.Background()))
	stopped = true

	metrics, err := registry.Gather()
	require.NoError(t, err)
	outcomes := map[string]float64{}
	for _, family := range metrics {
		if family.GetName() != "devicechain_devicestate_state_messages_total" {
			continue
		}
		for _, metric := range family.Metric {
			for _, label := range metric.Label {
				if label.GetName() == "result" {
					outcomes[label.GetValue()] = metric.GetCounter().GetValue()
				}
			}
		}
	}
	require.EqualValues(t, 2, outcomes[core.ResultOK])
	require.EqualValues(t, 1, outcomes[core.ResultInvalid])

	tenant := core.WithTenant(context.Background(), "tenant-a")
	var parents []model.DeviceState
	var children []model.LatestMeasurement
	require.NoError(t, db.WithContext(tenant).Order("id").Find(&parents).Error)
	require.NoError(t, db.WithContext(tenant).Order("id").Find(&children).Error)
	require.Len(t, parents, 1)
	require.Len(t, children, 1)
	require.NotEmpty(t, trace.statements)
	transcript, err := json.Marshal(struct {
		Bindings   []binding
		Acks       []uint64
		Outcomes   map[string]float64
		Parents    []model.DeviceState
		Children   []model.LatestMeasurement
		Statements []parityStatement
	}{bindings, acks, outcomes, parents, children, trace.statements})
	require.NoError(t, err)
	return transcript
}

func parityMeasurement(t *testing.T, value string) []byte {
	t.Helper()
	body, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		Source: "affinity-parity", SourceDeviceToken: "sensor", EventType: eventtype.Measurement,
		OccurredTime: parityClock, ProcessedTime: parityClock,
		Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
			OccurredTime: parityClock,
			Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "temperature", Value: value}},
		}}},
	})
	require.NoError(t, err)
	return body
}
