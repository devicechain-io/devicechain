// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/service"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// restoreAfter puts one package variable back, so a real start leaves nothing
// behind for the other tests of this package.
func restoreAfter[T any](t *testing.T, vars ...*T) {
	t.Helper()
	for _, v := range vars {
		old := *v
		t.Cleanup(func() { *v = old })
	}
}

// With replacement off, a normal start reads neither replacement table. The
// real start callbacks run against a migrated database while another session
// holds both tables in ACCESS EXCLUSIVE mode, so any read of one blocks. A
// read on the start path then runs into the deadline, and a background read is
// found waiting for the lock.
func TestReplacementOffStartReadsNoReplacementTablePostgres(t *testing.T) {
	restoreAfter(t, &ownerProcess)
	restoreAfter(t, &usageInventory, &AlarmEventDrain, &EntityDeletionDrain, &AgentEffectsDrain, &OwnershipDrain,
		&SessionKickDrain, &AgentProposalReaper, &AlarmPositionClassifier, &CreateEnrollMarkerHeal,
		&ConfigurationReportMaintenance, &DecodeAccounting, &AttributeOrphanSweep, &ControlClaimSweep,
		&FleetDriver, &FleetExpirySweep, &CrlFetchSweep, &FleetMaintenance, &FleetSettlement, &FleetSettlementDeadline,
		&FleetReconcilerLag, &SnapshotScaleCensus, &FleetTargetSnapshotSweep)
	restoreAfter(t, &Microservice)
	restoreAfter(t, &servicePeers)
	restoreAfter(t, &Configuration)
	restoreAfter(t, &Svc)
	restoreAfter(t, &RdbManager)
	restoreAfter(t, &GraphQLManager)
	restoreAfter(t, &NatsManager, &replayBroker)
	restoreAfter(t, &Api)
	restoreAfter(t, &CachedApi)
	restoreAfter(t, &DeviceSecretKey)
	restoreAfter(t, &SessionIndexKey)
	restoreAfter(t, &EnrollmentKeys)
	restoreAfter(t, &SecretTransit)
	restoreAfter(t, &InboundEventsProcessor)
	restoreAfter(t, &RaiseAlarmConsumer)
	restoreAfter(t, &DeviceReportsConsumer)
	restoreAfter(t, &AgentKillConsumer)
	restoreAfter(t, &DecodeAccountant)
	restoreAfter(t, &CalloutResponder)
	restoreAfter(t, &IssuerPin)
	restoreAfter(t, &MqttStoreBackoff)
	restoreAfter(t, &SessionIndexFill)
	restoreAfter(t, &DeadLetters)
	restoreAfter(t, &safetyGates)
	restoreAfter(t, &controlFloorWriter)
	restoreAfter(t, &stopControlFloorRelay)
	restoreAfter(t, &stopStreamSharding)
	restoreAfter(t, &shareReaderServer)
	restoreAfter(t, &ProvisioningTenants)
	restoreAfter(t, &ProvisioningMetrics)
	restoreAfter(t, &ProvisioningUnresolvedAdmissions)
	CalloutResponder, IssuerPin, MqttStoreBackoff, SessionIndexFill = nil, nil, nil, nil
	replayBroker, ProvisioningTenants, stopControlFloorRelay, stopStreamSharding = nil, nil, nil, nil

	host := preflightEnv("DC_IT_PGHOST", "127.0.0.1")
	port, err := strconv.Atoi(preflightEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	user, password := preflightEnv("DC_IT_PGUSER", "postgres"), preflightEnv("DC_IT_PGPASSWORD", "postgres")
	instance := fmt.Sprintf("dcoffstart%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, user, password, instance, ""))
	broker := permtest.Start(t, instance)

	Microservice = &core.Microservice{StartTime: time.Now(), InstanceId: instance, FunctionalArea: "device-management",
		Deployed: true, Readiness: core.NewReadinessGate()}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	Microservice.InstanceConfiguration.Infrastructure.Nats = broker.NatsConfiguration("device-management")
	Microservice.InstanceConfiguration.Infrastructure.Secrets.RootKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	Microservice.InstanceConfiguration.Persistence.Rdb = mscfg.DatastoreConfiguration{Type: "postgres95",
		Configuration: map[string]any{"hostname": host, "port": port, "username": user, "password": password}}
	Microservice.MicroserviceConfigurationRaw = []byte(`{}`)

	// The chain itself creates the tables, so it runs before they are held.
	// This session is also the one that holds them. It has a Microservice of its
	// own, because a manager registers metrics the start registers again.
	holder := rdb.NewRdbManager(&core.Microservice{InstanceId: instance, FunctionalArea: "device-management"}, core.NewNoOpLifecycleCallbacks(), schema.Migrations,
		Microservice.InstanceConfiguration.Persistence.Rdb, mscfg.MicroserviceDatastoreConfiguration{MaxOpenConnections: 2})
	require.NoError(t, holder.ExecuteInitialize(t.Context()))
	pool, err := holder.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	hold, err := pool.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = hold.Rollback() })
	// The service's own session limits would end an idle transaction, and with it
	// the lock, before a blocked start reached its deadline.
	_, err = hold.Exec("SET LOCAL idle_in_transaction_session_timeout = 0")
	require.NoError(t, err)
	_, err = hold.Exec(`LOCK TABLE "device-management".unit_replacements, "device-management".device_replacements IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	dctest.UseEphemeralTCPPort(t, &service.ProbesPort)
	dctest.UseEphemeralTCPPort(t, &shareReaderPort)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	require.NoError(t, afterMicroserviceInitialized(ctx), "initialize with the replacement tables held")
	require.Nil(t, Api.Replacement, "this test is about a build with replacement off")
	require.NoError(t, afterMicroserviceStarted(ctx), "start with the replacement tables held")
	defer func() {
		stopping, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		require.NoError(t, beforeMicroserviceStopped(stopping))
		started, err := RdbManager.Database.DB()
		require.NoError(t, err)
		require.NoError(t, started.Close())
	}()

	// The first pass of every background task is immediate, so a few seconds
	// cover what the start launched.
	waiting := func() (n int) {
		require.NoError(t, pool.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_locks WHERE NOT granted
			AND relation IN ('"device-management".unit_replacements'::regclass, '"device-management".device_replacements'::regclass)`).Scan(&n))
		return n
	}
	_, err = hold.Exec("SELECT 1")
	require.NoError(t, err, "the tables were not held for the whole start")
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		require.Zero(t, waiting(), "something the start launched is reading a replacement table")
	}
}
