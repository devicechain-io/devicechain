// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/config"
	"github.com/devicechain-io/dc-command-delivery/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCommandTTLAfterDatabaseInitialization(t *testing.T) {
	oldProcess := ownerProcess
	ms, cfg, peers, svc, api := Microservice, Configuration, servicePeers, Svc, Api
	db, nats, gql, scheduler, reaper := RdbManager, NatsManager, GraphQLManager, CampaignScheduler, AgentProposalReaper
	delivery, writeback, letters, floor, gates := DeliveryMetrics, WritebackMetrics, DeadLetters, DispatchFloorMetrics, safetyGates
	t.Cleanup(func() {
		ownerProcess = oldProcess
		Microservice, Configuration, servicePeers, Svc, Api = ms, cfg, peers, svc, api
		RdbManager, NatsManager, GraphQLManager, CampaignScheduler, AgentProposalReaper = db, nats, gql, scheduler, reaper
		DeliveryMetrics, WritebackMetrics, DeadLetters, DispatchFloorMetrics, safetyGates = delivery, writeback, letters, floor, gates
	})
	value := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	host := value("DC_IT_PGHOST", "127.0.0.1")
	port, err := strconv.Atoi(value("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	user, pass := value("DC_IT_PGUSER", "postgres"), value("DC_IT_PGPASSWORD", "postgres")
	// The chart gives every pod its UID. An enforcing build ends a boot's sends by it, so
	// without one a failed start keeps its registration.
	t.Setenv("DC_POD_UID", "command-ttl-pod")
	const instance = "dccommandttl"
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, user, pass, instance, ""))
	for _, tc := range []struct {
		name, raw string
		seconds   int
	}{
		{"default", `{}`, config.DefaultCommandTTLSeconds},
		{"configured", `{"defaultCommandTtlSeconds":137}`, 137},
	} {
		t.Run(tc.name, func(t *testing.T) {
			natsHost, natsPort := startEmbeddedNats(t)
			Microservice = &core.Microservice{StartTime: time.Now(), InstanceId: instance, FunctionalArea: "command-delivery", Readiness: core.NewReadinessGate()}
			Microservice.UseMetricsRegistry(prometheus.NewRegistry())
			Microservice.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: natsHost, Port: natsPort}
			Microservice.InstanceConfiguration.Persistence.Rdb = mscfg.DatastoreConfiguration{
				Type: "postgres95",
				Configuration: map[string]interface{}{
					"hostname": host, "port": port, "username": user, "password": pass,
				},
			}
			Microservice.MicroserviceConfigurationRaw = []byte(tc.raw)
			require.NoError(t, afterMicroserviceInitialized(t.Context()))
			defer NatsManager.Conn().Close()
			pool, err := RdbManager.Database.DB()
			require.NoError(t, err)
			defer pool.Close()
			defer Api.ControlJournal.Close(context.Background())
			id := ownerProcess.KeyID()
			require.Equal(t, "command-delivery/"+id, NatsManager.Conn().Opts.Name)
			registered := func(id string) (rows int) {
				require.NoError(t, pool.QueryRow("SELECT count(*) FROM command_shadow_boots WHERE boot_id = $1 AND process_key_id = $1", id).Scan(&rows))
				return rows
			}
			require.Zero(t, registered(id), "nothing can claim before start, so a process that fails here must leave no row")
			ctx := core.WithTenant(t.Context(), "ttl")
			ttl := time.Duration(tc.seconds) * time.Second
			req := &model.CommandCreateRequest{Token: "ttl-" + strconv.FormatInt(time.Now().UnixNano(), 10), DeviceToken: "pump", Name: "reboot"}
			before := time.Now()
			cmd, err := Api.CreateCommand(ctx, req)
			after := time.Now()
			require.NoError(t, err)
			var saved model.Command
			require.NoError(t, RdbManager.DB(ctx).Where("id = ?", cmd.ID).Take(&saved).Error)
			require.True(t, saved.ExpiresAt.Valid)
			require.WithinRange(t, saved.ExpiresAt.Time, before.Add(ttl-time.Microsecond), after.Add(ttl+time.Microsecond))
			processorBefore := CommandDeliveryProcessor
			CommandDeliveryProcessor = nil
			defer func() { CommandDeliveryProcessor = processorBefore }()
			t.Run("failed boot insert", func(t *testing.T) {
				// Same database and broker, with only the new insert refused.
				require.NoError(t, RdbManager.Database.Exec("ALTER TABLE command_shadow_boots ADD CONSTRAINT reject_test_boot CHECK (false) NOT VALID").Error)
				defer func() {
					require.NoError(t, RdbManager.Database.Exec("ALTER TABLE command_shadow_boots DROP CONSTRAINT reject_test_boot").Error)
				}()
				require.ErrorContains(t, afterMicroserviceStarted(t.Context()), "register command boot")
				require.Nil(t, CommandDeliveryProcessor, "no consumer or processor may be built")
				require.Nil(t, GraphQLManager.Server, "no request may be accepted")
				require.False(t, Microservice.Readiness.Ready())
				_, _, err := Api.EnterShadowSend(ctx)
				require.Error(t, err)
			})
			t.Run("failed start", func(t *testing.T) {
				// The same process recovers once the insert is accepted, and then a later step fails.
				inserted := 0
				var once sync.Once
				starting, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				require.NoError(t, RdbManager.Database.Callback().Create().After("gorm:create").Register("test:boot", func(tx *gorm.DB) {
					if tx.Statement.Table == "command_shadow_boots" && tx.Error == nil {
						inserted++
						// The countdown starts once the insert is seen; cancelling here would not
						// let it commit, so the timer fires after this callback returns.
						once.Do(func() { time.AfterFunc(time.Second, cancel) })
					}
				}))
				NatsManager.Conn().Close()
				// Starting the broker retries until its context ends, which must not stop the cleanup.
				require.Error(t, afterMicroserviceStarted(starting))
				require.Equal(t, 1, inserted)
				require.Zero(t, registered(id))
				// This start never returns to core, so a shutdown that waits for it spends its budget.
				Microservice.InstanceConfiguration.Infrastructure.Shutdown.TerminationGracePeriodSeconds = 1
				exited := make(chan struct{})
				go func() {
					Microservice.ShutDownNow()
					close(exited)
				}()
				select {
				case <-exited:
					t.Error("a shutdown during startup would exit before this cleanup")
				case <-time.After(200 * time.Millisecond):
					<-exited
				}
			})
		})
	}
}
