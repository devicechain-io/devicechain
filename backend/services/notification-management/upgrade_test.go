// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/devicechain-io/dc-notification-management/schema"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestNotificationStartupRequiresDrainedRollout(t *testing.T) {
	saved := Microservice
	t.Cleanup(func() { Microservice = saved })
	// Stop a permitted startup at the next step, before it opens any services.
	Microservice = &core.Microservice{Deployed: true, MicroserviceConfigurationRaw: []byte(`{`)}
	parseErr := parseConfiguration()
	require.Error(t, parseErr)
	for _, strategy := range []string{"", "RollingUpdate", "unknown"} {
		t.Setenv("DC_NOTIFICATION_ROLLOUT", strategy)
		require.ErrorContains(t, afterMicroserviceInitialized(t.Context()), "DC_NOTIFICATION_ROLLOUT")
	}
	t.Setenv("DC_NOTIFICATION_ROLLOUT", "Recreate")
	require.EqualError(t, afterMicroserviceInitialized(t.Context()), parseErr.Error())
}

func TestUpgradePreservesNotificationBookkeepingAcrossDDL(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	checkNotificationUpgrade(t, db)
}

// Run the same interleaving against PostgreSQL with -tags integration. SQLite
// checks the ordering and the durable cursor but cannot invalidate a pgx plan.
func checkNotificationUpgrade(t *testing.T, db *gorm.DB) {
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "acme"), 15*time.Second)
	defer cancel()

	host, port := startEmbeddedNats(t)
	start := func() (*messaging.NatsManager, messaging.MessageReader) {
		ms := &core.Microservice{InstanceId: "upgrade", FunctionalArea: "notification-management"}
		ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: host, Port: port}
		var reader messaging.MessageReader
		m := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(m *messaging.NatsManager) error {
			var err error
			reader, err = newAlarmEventsReader(m)
			return err
		})
		m.RecordMaxDeliveries(deadletter.MaxDeliveryRecorder(deadletter.NewProducer(ms)))
		require.NoError(t, m.Initialize(ctx))
		require.NoError(t, m.Start(ctx))
		t.Cleanup(m.Conn().Close)
		return m, reader
	}
	old, reader := start()
	writer, err := old.NewWriter(streams.AlarmEvents)
	require.NoError(t, err)
	require.NoError(t, writer.WriteMessages(ctx, messaging.Message{Value: []byte("first")}))
	msg, err := reader.ReadMessage(ctx)
	require.NoError(t, err)
	require.Equal(t, "first", string(msg.Value))

	require.NoError(t, db.WithContext(ctx).Connection(func(conn *gorm.DB) error {
		db := conn.Session(&gorm.Session{})
		// Only the v1.16 columns needed to reproduce RecordPagedFrom. Pin the
		// physical connection for both executions of its whole-row lock.
		require.NoError(t, db.Exec(`CREATE TEMP TABLE notification_states (
			id integer PRIMARY KEY, tenant_id varchar, alarm_token varchar, deleted_at timestamp,
			paged_targets jsonb, escalation_base_at timestamp, last_notified_at timestamp,
			notify_count integer DEFAULT 0)`).Error)
		require.NoError(t, db.Exec("CREATE TEMP TABLE notification_deferrals (id integer PRIMARY KEY)").Error)
		require.NoError(t, db.Exec("INSERT INTO notification_states (id,tenant_id,alarm_token) VALUES (1,'acme','first')").Error)
		lock := func(tx *gorm.DB) error {
			return tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("tenant_id = ? AND alarm_token = ?", "acme", string(msg.Value)).First(&model.NotificationState{}).Error
		}
		require.NoError(t, db.Transaction(lock))

		migrate := func() error {
			if err := requireDrainedRollout(); err != nil {
				return err
			}
			for _, m := range schema.Migrations {
				if m.ID > "20261210120000" && m.ID <= "20270313120000" {
					if err := m.Migrate(db); err != nil {
						return err
					}
				}
			}
			return nil
		}

		// Stop after the adapter succeeds. A failed drain must leave even
		// the first deferral migration pending. Let the old worker settle.
		dest := &slowCountingNotifier{counts: map[string]int{}}
		require.NoError(t, dest.Notify(ctx, &dmcontract.AlarmStateChangeEvent{AlarmToken: string(msg.Value)}))
		t.Setenv("DC_NOTIFICATION_ROLLOUT", "RollingUpdate")
		drainErr := migrate()
		sent := time.Now().UTC().Truncate(time.Second)
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := lock(tx); err != nil {
				return err
			}
			return tx.Exec(`UPDATE notification_states SET paged_targets = '{"cycle":"","targets":[{"channel":"oncall"}]}',
				escalation_base_at = ?, last_notified_at = ?, notify_count = 1 WHERE id = 1`, sent, sent).Error
		})
		require.NoError(t, err, "v1.16 would acknowledge and lose the record")
		require.ErrorContains(t, drainErr, "DC_NOTIFICATION_ROLLOUT")
		require.False(t, db.Migrator().HasColumn("notification_deferrals", "lease_until"))
		require.NoError(t, msg.Ack())
		js, err := old.Conn().JetStream()
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			info, err := js.ConsumerInfo(messaging.StreamName("upgrade", streams.AlarmEvents),
				messaging.ReaderDurableName("upgrade", "notification-management", streams.AlarmEvents))
			return err == nil && info.NumAckPending == 0 && info.AckFloor.Stream == 1
		}, 5*time.Second, 20*time.Millisecond)
		require.NoError(t, writer.WriteMessages(ctx, messaging.Message{Value: []byte("queued")}))
		old.Conn().Close()

		t.Setenv("DC_NOTIFICATION_ROLLOUT", "Recreate")
		require.NoError(t, migrate())
		var state model.NotificationState
		require.NoError(t, db.First(&state).Error)
		require.True(t, state.PagedTargetSet()["oncall|"])
		require.Equal(t, 1, state.NotifyCount)
		require.True(t, state.EscalationBaseAt.Valid && state.EscalationBaseAt.Time.Equal(sent))
		require.True(t, state.LastNotifiedAt.Valid && state.LastNotifiedAt.Time.Equal(sent))
		var n int
		require.NoError(t, db.Raw("SELECT count(*) FROM notification_states WHERE severity_checked_at IS NULL").Row().Scan(&n))
		require.Equal(t, 1, n)

		_, next := start()
		queued, err := next.ReadMessage(ctx)
		require.NoError(t, err)
		require.Equal(t, "queued", string(queued.Value))
		require.NoError(t, dest.Notify(ctx, &dmcontract.AlarmStateChangeEvent{AlarmToken: string(queued.Value)}))
		require.NoError(t, queued.Ack())
		counts, total := dest.snapshot()
		require.Equal(t, map[string]int{"first": 1, "queued": 1}, counts)
		require.Equal(t, 2, total)
		return nil
	}))
}
