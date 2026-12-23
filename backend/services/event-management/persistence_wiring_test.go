// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/processor"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

// The persistence settings in the service's configuration document reach the writers the
// processor starts, and so do the defaults when the document sets none. Nothing else runs
// this wiring: a processor test builds the processor itself, so a service that stopped
// passing its configuration would run the defaults while every other test stayed green.
// Each row states the settings as literals, never through config.PersistenceConfiguration,
// so a default changed in one place cannot agree with itself.
func TestConfiguredPersistenceReachesTheWriters(t *testing.T) {
	for _, tc := range []struct {
		name, doc   string
		wantWriters int
		want        processor.WriterSettings
	}{
		{"configured", `{"persistence":{"writers":3,"maxBatch":4,"lingerMillis":9}}`, 3,
			processor.WriterSettings{MaxBatch: 4, Linger: 9 * time.Millisecond}},
		{"defaults", `{}`, 10, processor.WriterSettings{MaxBatch: 64, Linger: 10 * time.Millisecond}},
		{"linger turned off", `{"persistence":{"lingerMillis":0}}`, 10, processor.WriterSettings{MaxBatch: 64, Linger: 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			savedMs, savedCfg, savedMetrics := Microservice, Configuration, PersistMetrics
			t.Cleanup(func() { Microservice, Configuration, PersistMetrics = savedMs, savedCfg, savedMetrics })

			Microservice = &core.Microservice{InstanceId: "test", FunctionalArea: "event-management"}
			Microservice.UseMetricsRegistry(prometheus.NewRegistry())
			Microservice.MicroserviceConfigurationRaw = []byte(tc.doc)
			require.NoError(t, parseConfiguration())
			buildMetrics()

			proc := newEventPersistenceProcessor(nil, nil)
			require.NoError(t, proc.Initialize(context.Background()))
			t.Cleanup(func() { _ = proc.ExecuteStop(context.Background()) })

			writers := proc.Writers()
			require.Len(t, writers, tc.wantWriters, "writers started")
			for i, w := range writers {
				require.Equal(t, tc.want, w, "writer %d", i)
			}
		})
	}
}

// wiringWriter records what the processor publishes.
type wiringWriter struct{ msgs []messaging.Message }

func (w *wiringWriter) WriteMessages(_ context.Context, msgs ...messaging.Message) error {
	w.msgs = append(w.msgs, msgs...)
	return nil
}
func (w *wiringWriter) WriteToDevice(context.Context, string, ...messaging.Message) error { return nil }
func (w *wiringWriter) HandleResponse(error)                                              {}

// The processor the service builds reads the erasure fence, on the service's own database,
// before it reports an unreadable message. A processor without the read keeps no payload, so
// the unerased tenant's report keeping its bytes is what shows the read is wired; the read
// itself answers ErrTenantPurged for the erased one.
func TestTheUnreadableEventFenceReadIsWired(t *testing.T) {
	savedMs, savedCfg, savedMetrics, savedRdb := Microservice, Configuration, PersistMetrics, RdbManager
	t.Cleanup(func() {
		Microservice, Configuration, PersistMetrics, RdbManager = savedMs, savedCfg, savedMetrics, savedRdb
	})
	Microservice = &core.Microservice{InstanceId: "test", FunctionalArea: "event-management"}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	Microservice.MicroserviceConfigurationRaw = []byte(`{}`)
	require.NoError(t, parseConfiguration())
	buildMetrics()

	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	now := time.Now().UTC()
	require.NoError(t, db.Create(&rdb.PurgedTenant{Token: "erased", Epoch: now, PlantedAt: now}).Error)
	RdbManager = &rdb.RdbManager{Database: db}

	ctx := context.Background()
	require.ErrorIs(t, invalidEventFence(core.WithTenant(ctx, "erased"), "erased"), rdb.ErrTenantPurged)
	require.NoError(t, invalidEventFence(core.WithTenant(ctx, "acme"), "acme"))

	writer := &wiringWriter{}
	proc := newEventPersistenceProcessor(nil, writer)
	require.NoError(t, proc.Initialize(ctx))
	t.Cleanup(func() { _ = proc.ExecuteStop(ctx) })
	proc.OnInvalidEvent(errors.New("unreadable"), messaging.Message{Subject: "test.acme.resolved-events", Value: []byte("bytes")}, func(error) {})
	proc.ProcessFailedEvent(ctx)
	require.Len(t, writer.msgs, 1)
	var pf resolvedevent.PFailedEvent
	require.NoError(t, proto.Unmarshal(writer.msgs[0].Value, &pf))
	require.Equal(t, []byte("bytes"), pf.Payload, "the fence read is not wired: the report kept no payload")
}

// The tenant lifecycle read after a fence refusal is what tells an erased tenant from a live one;
// without it every refusal is held. The service must hand its peer to the processor.
func TestThePersistenceTenantPeerReachesTheProcessor(t *testing.T) {
	saved := persistenceTenantPeer
	t.Cleanup(func() { persistenceTenantPeer = saved })
	savedMs, savedCfg := Microservice, Configuration
	t.Cleanup(func() { Microservice, Configuration = savedMs, savedCfg })
	Microservice = &core.Microservice{InstanceId: "test", FunctionalArea: "event-management"}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	Microservice.MicroserviceConfigurationRaw = []byte(`{}`)
	require.NoError(t, parseConfiguration())

	persistenceTenantPeer = svcclient.Seam{}
	require.False(t, newEventPersistenceProcessor(nil, nil).TenantLookupConfigured())
	persistenceTenantPeer = svcclient.Seam{Client: &svcclient.Client{}}
	require.True(t, newEventPersistenceProcessor(nil, nil).TenantLookupConfigured())
}
