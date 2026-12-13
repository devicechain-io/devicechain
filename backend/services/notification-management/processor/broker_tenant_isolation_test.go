// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dmproto "github.com/devicechain-io/dc-device-management/proto"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-notification-management/model"
)

// isolationDelivery is one adapter call as the channel saw it.
type isolationDelivery struct {
	ctxTenant  string
	from       string
	recipients []string
	alarmKey   string
}

// isolationAdapter records every delivery and refuses the ones whose context names failTenant.
type isolationAdapter struct {
	failTenant string

	mu    sync.Mutex
	calls []isolationDelivery
}

func (a *isolationAdapter) Deliver(ctx context.Context, ch *model.NotificationChannel, _ string,
	recipients []string, msg *RenderedNotification) error {
	tenant, _ := core.TenantFromContext(ctx)
	var cfg struct {
		From string `json:"from"`
	}
	if ch.Config != nil {
		_ = json.Unmarshal(*ch.Config, &cfg)
	}
	a.mu.Lock()
	a.calls = append(a.calls, isolationDelivery{ctxTenant: tenant, from: cfg.From,
		recipients: append([]string(nil), recipients...), alarmKey: msg.Alarm.AlarmKey})
	a.mu.Unlock()
	if tenant == a.failTenant {
		return errors.New("refused by the test")
	}
	return nil
}

func (a *isolationAdapter) snapshot() []isolationDelivery {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]isolationDelivery(nil), a.calls...)
}

// seedIsolationTenant stores, for one tenant, the SAME channel token ("smtp-1") and policy
// token ("p1") every tenant uses, but with a destination and recipient of its own.
func seedIsolationTenant(t *testing.T, api *model.Api, tenant string) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), tenant)
	_, err := api.CreateNotificationChannel(ctx, &model.NotificationChannelCreateRequest{
		Token: "smtp-1", ChannelType: model.ChannelTypeSMTP, Enabled: true,
		Config: strPointer(fmt.Sprintf(`{"host":"smtp.example.com","from":"alarms@%s.example.com"}`, tenant)),
	})
	require.NoError(t, err)
	_, err = api.CreateNotificationPolicy(ctx, &model.NotificationPolicyCreateRequest{
		Token: "p1", Enabled: true,
		Rules: []*model.NotificationRuleCreateRequest{{
			Severity: model.SeverityAny, ChannelToken: "smtp-1",
			Recipients: strPointer(fmt.Sprintf(`["ops@%s.example.com"]`, tenant)),
		}},
	})
	require.NoError(t, err)
}

// Two tenants publish interleaved alarms with IDENTICAL alarm, policy and channel tokens
// through the service's real consumer: an embedded JetStream, a capacity reader, the real
// NotificationProcessor and its worker pool, the real PolicyNotifier over a real tenant-scoped
// store, and the real ledger. The only tenant authority is the broker subject, so this is the
// assertion that the tenant it names survives the worker pool, policy load, channel
// resolution, delivery and the asynchronous ledger write — for every message, not just one.
//
// Every delivery must carry its own tenant's payload to its own tenant's destination, and a
// failure injected into one tenant must leave the other's ledger untouched.
func TestBrokerDispatchIsolatesIdenticalTokensAcrossTenants(t *testing.T) {
	const perTenant = 20
	tenants := []string{"acme", "globex"}

	api := fencedApi(t)
	sqlDB, err := stateDB(api).DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1) // every worker and the ledger must see the one :memory: database
	for _, tenant := range tenants {
		seedIsolationTenant(t, api, tenant)
	}

	adapter := &isolationAdapter{failTenant: "globex"}
	n := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: adapter})
	n.api, n.store, n.attempts = api, &fakeSecretStore{}, 1
	n.quiet = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "quiet_hours_total"}, []string{"outcome"})
	n.Ledger = NewAttemptLedger(api, ledgerCounter())

	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second), "embedded nats server not ready")
	t.Cleanup(srv.Shutdown)
	u, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)

	ms := &core.Microservice{InstanceId: fmt.Sprintf("isolation-%d", time.Now().UnixNano()),
		FunctionalArea: "notification-management"}
	ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: u.Hostname(), Port: uint32(port)}
	var reader messaging.MessageReader
	nmgr := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(m *messaging.NatsManager) error {
		// The reader main wires (newAlarmEventsReader).
		r, err := m.NewReader(streams.AlarmEvents, messaging.ReaderWithDeliverNew(),
			messaging.ReaderWithCapacity(WORKER_COUNT))
		reader = r
		return err
	})
	// Long enough that a refused tenant-B message is not redelivered inside the test: the
	// assertions are about where each FIRST delivery went.
	nmgr.RecordMaxDeliveries(deadletter.MaxDeliveryRecorder(deadletter.NewProducer(ms)))
	nmgr.SetAckWaitForTesting(t, time.Minute)
	require.NoError(t, nmgr.Initialize(context.Background()))
	require.NoError(t, nmgr.Start(context.Background()))
	t.Cleanup(func() {
		if c := nmgr.Conn(); c != nil && !c.IsClosed() {
			c.Close()
		}
	})

	np := NewNotificationProcessor(ms, reader, core.NewNoOpLifecycleCallbacks(), n, nil, NewNotifyMetrics(ms))
	require.NoError(t, np.Initialize(context.Background()))
	require.NoError(t, np.Start(context.Background()))
	t.Cleanup(func() { _ = np.Stop(context.Background()) })

	writer, err := nmgr.NewWriter(streams.AlarmEvents)
	require.NoError(t, err)
	at := time.Now().UTC()
	for i := 0; i < perTenant; i++ {
		for _, tenant := range tenants { // interleaved: acme, globex, acme, globex, ...
			body, err := dmproto.MarshalAlarmStateChangeEvent(&dmcontract.AlarmStateChangeEvent{
				EventType: dmcontract.AlarmEventRaised, AlarmToken: fmt.Sprintf("a-%02d", i),
				AlarmKey: "key-" + tenant, OriginatorType: "device", OriginatorId: 1,
				State: "ACTIVE", Severity: "CRITICAL", OccurredTime: at, RaisedTime: at,
			})
			require.NoError(t, err)
			require.NoError(t, writer.WriteMessages(core.WithTenant(context.Background(), tenant),
				messaging.Message{Value: body}))
		}
	}

	deadline := time.Now().Add(30 * time.Second)
	for len(adapter.snapshot()) < perTenant*len(tenants) {
		require.True(t, time.Now().Before(deadline), "only %d of %d deliveries arrived",
			len(adapter.snapshot()), perTenant*len(tenants))
		time.Sleep(25 * time.Millisecond)
	}
	// The adapter records a call before the worker that made it has queued its ledger row or
	// written its state: drain the workers first, so both are settled before they are judged.
	// Waiting on the ledger while a worker can still record is also a data race on its
	// WaitGroup (Add concurrent with Wait), which -race reports.
	require.NoError(t, np.Stop(context.Background()))
	n.Ledger.Wait(context.Background())

	perCtxTenant := map[string]int{}
	for _, d := range adapter.snapshot() {
		perCtxTenant[d.ctxTenant]++
		require.Equal(t, "alarms@"+d.ctxTenant+".example.com", d.from,
			"a %s delivery used another tenant's channel", d.ctxTenant)
		require.Equal(t, []string{"ops@" + d.ctxTenant + ".example.com"}, d.recipients,
			"a %s delivery went to another tenant's recipients", d.ctxTenant)
		require.Equal(t, "key-"+d.ctxTenant, d.alarmKey,
			"a %s delivery carried another tenant's alarm", d.ctxTenant)
	}
	require.Equal(t, map[string]int{"acme": perTenant, "globex": perTenant}, perCtxTenant)

	for _, tenant := range tenants {
		ctx := core.WithTenant(context.Background(), tenant)
		found, err := api.NotificationAttempts(ctx, model.NotificationAttemptSearchCriteria{
			Pagination: rdb.Pagination{PageNumber: 1, PageSize: 100}})
		require.NoError(t, err)
		require.Len(t, found.Results, perTenant, "tenant %s ledger", tenant)
		want := model.AttemptStatusSent
		if tenant == adapter.failTenant {
			want = model.AttemptStatusFailed
		}
		for _, row := range found.Results {
			require.Equal(t, tenant, row.TenantId)
			require.Equal(t, want, row.Status, "tenant %s owns a ledger row from the other tenant's outcome", tenant)
		}
		states, err := api.OpenNotificationStates(ctx)
		require.NoError(t, err)
		if tenant == adapter.failTenant {
			require.Empty(t, states, "a refused tenant must not have notification state recorded as sent")
		} else {
			require.Len(t, states, perTenant)
			for _, s := range states {
				require.Equal(t, tenant, s.TenantId)
				require.Equal(t, "key-"+tenant, s.AlarmKey)
			}
		}
	}
}
