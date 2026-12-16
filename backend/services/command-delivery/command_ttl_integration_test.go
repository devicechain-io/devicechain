// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/config"
	"github.com/devicechain-io/dc-command-delivery/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestCommandTTLAfterDatabaseInitialization(t *testing.T) {
	ms, cfg, peers, svc, api := Microservice, Configuration, servicePeers, Svc, Api
	db, nats, gql, scheduler, reaper := RdbManager, NatsManager, GraphQLManager, CampaignScheduler, AgentProposalReaper
	delivery, writeback, letters, floor, gates := DeliveryMetrics, WritebackMetrics, DeadLetters, DispatchFloorMetrics, safetyGates
	t.Cleanup(func() {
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
			Microservice = &core.Microservice{InstanceId: instance, FunctionalArea: "command-delivery", Readiness: core.NewReadinessGate()}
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
		})
	}
}
