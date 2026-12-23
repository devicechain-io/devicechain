// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/test/restarttest"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const mergeRestartInstance = "mergerestart"

var mergeRestartAt = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
var errMergeOutage = errors.New("injected merge outage")

type failedMerges struct {
	*model.Api
	down         atomic.Bool
	singles      atomic.Int32
	batches      atomic.Int32
	repairFailed atomic.Bool
}

func (f *failedMerges) MergeProjectionBatch(ctx context.Context, updates []model.ProjectionUpdate) error {
	if !f.down.Load() {
		return f.Api.MergeProjectionBatch(ctx, updates)
	}
	f.batches.Add(1)
	return errMergeOutage
}

func (f *failedMerges) MergeProjectionEvent(ctx context.Context, update model.ProjectionUpdate) error {
	if f.down.Load() {
		f.singles.Add(1)
		return errMergeOutage
	}
	if f.repairFailed.CompareAndSwap(false, true) {
		return errMergeOutage
	}
	return f.Api.MergeProjectionEvent(ctx, update)
}

// Leave the pull that emits the max-delivery advisory to the replacement pod.
type fiveDeliveryReader struct {
	messaging.MessageReader
	remaining int
	resume    <-chan struct{}
}

func (r *fiveDeliveryReader) ReadMessage(ctx context.Context) (messaging.Message, error) {
	if r.remaining == 0 {
		select {
		case <-r.resume:
			return r.MessageReader.ReadMessage(ctx)
		case <-ctx.Done():
			return messaging.Message{}, ctx.Err()
		}
	}
	msg, err := r.MessageReader.ReadMessage(ctx)
	if err == nil {
		r.remaining--
	}
	return msg, err
}

func openMergeRestartDB(t *testing.T, dir string) *gorm.DB {
	t.Helper()
	db := sqlitetest.OpenDSN(t, filepath.Join(dir, "projection.db"), nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	return db
}

func TestFinalMergeSurvivesRestart(t *testing.T) {
	stream := messaging.StreamName(mergeRestartInstance, streams.ResolvedEvents)
	durable := messaging.DurableName(mergeRestartInstance, "device-state", streams.ResolvedEvents)
	subject := messaging.ScopedSubject(mergeRestartInstance, "acme", streams.ResolvedEvents)
	capture := messaging.StreamName(mergeRestartInstance, streams.MaxDeliveries)
	recorder := messaging.DurableName(mergeRestartInstance, "device-state", streams.MaxDeliveries)
	var js nats.JetStreamContext
	var committedAt time.Time

	restarttest.Run(t, restarttest.Operation{
		Setup: func(t *testing.T, dir string) {
			db := openMergeRestartDB(t, dir)
			require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &model.DeviceState{}, &model.PendingOwnership{},
				&model.LatestMeasurement{}, &model.LatestMeasurementText{}, &model.DroppedMeasurement{}, &model.LatestLocation{}))
			srv := dctest.StartJetStream(t)
			t.Setenv("DC_MERGE_RESTART_NATS", srv.ClientURL())
			nc, err := nats.Connect(srv.ClientURL())
			require.NoError(t, err)
			t.Cleanup(nc.Close)
			js, err = nc.JetStream()
			require.NoError(t, err)
		},
		Work: func(t *testing.T, dir string, checkpoint func(string)) {
			ctx := t.Context()
			db := openMergeRestartDB(t, dir)
			tenantDB := db.WithContext(core.WithTenant(ctx, "acme"))
			api := model.NewApi(&rdb.RdbManager{Database: db})
			fault := &failedMerges{Api: api}
			nc, err := nats.Connect(os.Getenv("DC_MERGE_RESTART_NATS"))
			require.NoError(t, err)
			defer nc.Close()
			js, err := nc.JetStream()
			require.NoError(t, err)
			info, err := js.ConsumerInfo(stream, durable)
			first := errors.Is(err, nats.ErrStreamNotFound) || errors.Is(err, nats.ErrConsumerNotFound)
			if !first {
				require.NoError(t, err)
				require.EqualValues(t, messaging.MaxDeliver, info.Delivered.Consumer)
			}
			ms := &core.Microservice{InstanceId: mergeRestartInstance, FunctionalArea: "device-state", Readiness: core.NewReadinessGate()}
			registry := prometheus.NewRegistry()
			ms.UseMetricsRegistry(registry)
			host, portText, err := net.SplitHostPort(nc.ConnectedAddr())
			require.NoError(t, err)
			port, err := strconv.ParseUint(portText, 10, 16)
			require.NoError(t, err)
			ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{
				Hostname: host, Port: uint32(port),
			}
			Microservice = ms
			Api = api
			ms.MicroserviceConfigurationRaw = []byte(`{"projection":{"writers":1}}`)
			require.NoError(t, parseConfiguration())
			buildMetrics()

			resume := make(chan struct{})
			fault.down.Store(first)
			api.OnProjectionParentWrites = func(int64) {
				checkpoint("after-commit")
				checkpoint("before-ack")
			}
			spec := serviceSpec(func(n *messaging.NatsManager) error {
				if err := createNatsComponents(n); err != nil {
					return err
				}
				sp := StateProcessors[0]
				sp.Api = fault
				if first {
					sp.ResolvedEventsReader = &fiveDeliveryReader{MessageReader: sp.ResolvedEventsReader,
						remaining: messaging.MaxDeliver, resume: resume}
				}
				return nil
			})
			spec.Rdb, spec.AfterRdb, spec.GraphQL = nil, nil, nil
			svc := service.New(ms, spec)
			require.NoError(t, svc.Initialize(ctx))
			svc.Nats.SetAckWaitForTesting(t, 250*time.Millisecond)
			require.NoError(t, svc.Nats.Start(ctx))
			defer func() { require.NoError(t, svc.Nats.Stop(context.Background())) }()
			ms.Readiness.MarkReadyWithoutAuthSurface()

			if first {
				require.NoError(t, api.MergeLatestMeasurements(core.WithTenant(ctx, "acme"), "quiet", []model.LatestMeasurementInput{{
					Name: "humidity", Value: sql.NullFloat64{Float64: 40, Valid: true}, OccurredTime: mergeRestartAt.Add(time.Minute),
				}}))
				body, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
					SourceDeviceToken: "quiet", EventType: eventtype.Measurement,
					OccurredTime: mergeRestartAt, ProcessedTime: mergeRestartAt,
					Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
						OccurredTime: mergeRestartAt, Entries: []resolvedevent.ResolvedMeasurementEntry{
							{Name: "temperature", Value: "21.5"}, {Name: "humidity", Value: "30"}},
					}}},
				})
				require.NoError(t, err)
				body, err = eventenvelope.Encode(eventenvelope.Header{Kind: eventenvelope.KindResolved, Tenant: "acme", SourceSeq: 1, Round: 1},
					[]eventenvelope.Event{{Bytes: body}})
				require.NoError(t, err)
				_, err = js.PublishMsg(&nats.Msg{Subject: subject, Data: body, Header: nats.Header{eventenvelope.HeaderName: {eventenvelope.HeaderValue}}})
				require.NoError(t, err)
			}
			require.NoError(t, StateProcessors.Start(ctx))
			defer func() { require.NoError(t, StateProcessors.Stop(context.Background())) }()
			if first {
				require.Eventually(t, func() bool {
					name := prometheus.BuildFQName(core.METRICS_NAMESPACE, ms.MetricsSubsystem(), "state_messages_total")
					return restartCounter(registry, name, "", "") == messaging.MaxDeliver
				}, 15*time.Second, 10*time.Millisecond, "the original pod must dispose of all five failed deliveries")
				require.EqualValues(t, messaging.MaxDeliver, fault.singles.Load())
				require.EqualValues(t, messaging.MaxDeliver, fault.batches.Load())
				require.NoError(t, svc.Nats.Conn().Flush())
				checkpoint("before-accept")
				fault.down.Store(false)
				close(resume)
			}
			require.Eventually(t, func() bool {
				var row model.LatestMeasurement
				return tenantDB.Where("name = ?", "temperature").Limit(1).Find(&row).Error == nil && row.Value.Valid && row.Value.Float64 == 21.5
			}, 8*time.Second, 20*time.Millisecond, "repair did not retry and project the quiet device's last reading")
			require.Eventually(t, func() bool {
				info, err := js.ConsumerInfo(capture, recorder+"_retry")
				return err == nil && info.Delivered.Consumer >= 2 && info.NumAckPending == 0 && info.NumPending == 0
			}, 8*time.Second, 20*time.Millisecond, "the failed repair was not redelivered and settled")
			if !first {
				// The durable notice may outlive its retained source. Inject that notice
				// into the real recorder with a sequence the source no longer holds. It is a new
				// sequence because the retry copy of a repeated one is absorbed by its dedup id.
				require.NoError(t, js.DeleteMsg(stream, 1))
				body := fmt.Appendf(nil, `{"type":"io.nats.jetstream.advisory.v1.max_deliver","stream":%q,"consumer":%q,"stream_seq":2,"deliveries":5,"timestamp":%q}`, stream, durable, time.Now().UTC().Format(time.RFC3339Nano))
				_, err := js.Publish(messaging.AdvisorySubject(stream, durable), body)
				require.NoError(t, err)
				name := prometheus.BuildFQName(core.METRICS_NAMESPACE, ms.MetricsSubsystem(), "max_delivery_records_total")
				require.Eventually(t, func() bool {
					info, err := js.StreamInfo(capture)
					return err == nil && info.State.Msgs == 0 && restartCounter(registry, name, "outcome", "gone") == 1
				}, 8*time.Second, 20*time.Millisecond, "a gone source must be counted and its advisory acknowledged")
			}
		},
		Check: func(t *testing.T, dir, point string) {
			info, err := js.ConsumerInfo(stream, durable)
			require.NoError(t, err)
			t.Logf("source durable after %q: %d deliveries, ack floor %d", point, info.Delivered.Consumer, info.AckFloor.Stream)
			tenantDB := openMergeRestartDB(t, dir).WithContext(core.WithTenant(t.Context(), "acme"))
			var newer model.LatestMeasurement
			require.NoError(t, tenantDB.First(&newer, "name = ?", "humidity").Error)
			require.Equal(t, float64(40), newer.Value.Float64)
			db := tenantDB.Where("name = ?", "temperature")
			var count int64
			require.NoError(t, db.Model(&model.LatestMeasurement{}).Count(&count).Error)
			if point == "before-accept" {
				require.Zero(t, info.AckFloor.Stream)
				require.Zero(t, count)
			} else {
				require.EqualValues(t, 1, count)
				var row model.LatestMeasurement
				require.NoError(t, db.First(&row).Error)
				if point == "" && !committedAt.IsZero() {
					require.Equal(t, committedAt, row.UpdatedAt, "repeating repair rewrote the reading")
				}
				committedAt = row.UpdatedAt
			}
		},
	})
}

// Sum all series of a counter or select a single label value.
func restartCounter(registry *prometheus.Registry, name, label, value string) float64 {
	families, _ := registry.Gather()
	var total float64
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			if label == "" {
				total += metric.GetCounter().GetValue()
			}
			for _, pair := range metric.GetLabel() {
				if pair.GetName() == label && pair.GetValue() == value {
					total += metric.GetCounter().GetValue()
				}
			}
		}
	}
	return total
}
