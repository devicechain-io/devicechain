// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

type retryRemover struct {
	api      *model.Api
	attempts []time.Time
	failed   chan struct{}
	resume   chan struct{}
}

func (r *retryRemover) DeleteSharesOfEntity(ctx context.Context, kind, token string, at time.Time) (int64, error) {
	r.attempts = append(r.attempts, time.Now())
	if len(r.attempts) == 1 {
		close(r.failed)
		select {
		case <-r.resume:
			return 0, errors.New("temporary database outage")
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return r.api.DeleteSharesOfEntity(ctx, kind, token, at)
}

func TestShareReconcilerRedeliveryRecoversAfterTransientFailure(t *testing.T) {
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(10*time.Second))
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "dashboard-management", Readiness: core.NewReadinessGate()}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	cfg := &ms.InstanceConfiguration.Infrastructure.Nats
	cfg.Hostname, cfg.Port = "127.0.0.1", uint32(srv.Addr().(*net.TCPAddr).Port)

	api, db := sharesApi(t)
	at := time.Now().UTC().Truncate(time.Second)
	share(t, db, "t1", 1, "customer", "acme", at.Add(-time.Hour))
	share(t, db, "t2", 1, "customer", "acme", at.Add(-time.Hour))
	remover := &retryRemover{api: api, failed: make(chan struct{}), resume: make(chan struct{})}
	producer := deadletter.NewProducer(ms)
	var writer messaging.MessageWriter
	ctx := t.Context()
	var reader messaging.MessageReader
	manager := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(n *messaging.NatsManager) error {
		var err error
		reader, err = n.NewReader(streams.EntityDeleted)
		if err != nil {
			return err
		}
		writer, err = n.NewWriter(streams.DeadLetters)
		return err
	})
	const wait = time.Second
	manager.SetAckWaitForTesting(t, wait)
	manager.RecordMaxDeliveries(deadletter.MaxDeliveryRecorder(producer))
	require.NoError(t, manager.Initialize(ctx))
	require.NoError(t, manager.Start(ctx))
	defer manager.Stop(ctx)
	r := NewShareReconciler(ms, reader, remover, core.NewNoOpLifecycleCallbacks())
	r.Dead = producer.NewSink(writer)
	require.NoError(t, r.Initialize(ctx))
	require.NoError(t, r.Start(ctx))
	defer func() {
		if r.procCtx.Err() == nil {
			_ = r.Stop(ctx)
		}
	}()
	ms.Readiness.MarkReadyWithoutAuthSurface()

	js, err := manager.Conn().JetStream()
	require.NoError(t, err)
	msg := deleted(t, "test.t1.entity-deleted", entity.TypeCustomer, "acme", at, 1, &stubAck{})
	ack, err := js.Publish(msg.Subject, msg.Value)
	require.NoError(t, err)
	select {
	case <-remover.failed:
	case <-time.After(10 * time.Second):
		t.Fatal("cleanup never attempted")
	}
	share(t, db, "t1", 2, "customer", "acme", at.Add(time.Second))
	close(remover.resume)

	durable := messaging.ReaderDurableName(ms.InstanceId, ms.FunctionalArea, streams.EntityDeleted)
	require.Eventually(t, func() bool {
		info, err := js.ConsumerInfo(ack.Stream, durable)
		return err == nil && info.AckFloor.Stream == ack.Sequence && info.NumAckPending == 0 && info.Delivered.Consumer == 2
	}, 10*time.Second, 25*time.Millisecond)
	time.Sleep(wait + 100*time.Millisecond)
	require.NoError(t, r.Stop(ctx))
	require.Len(t, remover.attempts, 2)
	require.GreaterOrEqual(t, remover.attempts[1].Sub(remover.attempts[0]), wait/2)
	letters, err := js.StreamInfo(messaging.StreamName(ms.InstanceId, streams.DeadLetters))
	require.NoError(t, err)
	require.Zero(t, letters.State.Msgs)
	var rows []model.DashboardShare
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).Order("tenant_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, "t1", rows[0].TenantId)
	require.EqualValues(t, 2, rows[0].DashboardID)
	require.Equal(t, "t2", rows[1].TenantId)
	require.EqualValues(t, 1, rows[1].DashboardID)
}
