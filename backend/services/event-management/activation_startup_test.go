// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestInitializerServesWithReplayDormantAndLeftoverQuotaMount(t *testing.T) {
	const instance = "replay-dormant"
	broker := permtest.Start(t, instance)
	store := stubEventStore(t)
	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "Recreate")
	t.Setenv("DC_READING_QUOTA_LISTEN", "127.0.0.1:0")
	t.Setenv("DC_READING_QUOTA_AUTHORITY_DIR", t.TempDir())
	require.ErrorContains(t, readingquota.RequireReplayActivation(), "live publisher rollout fence")

	savedMS, savedConfig, savedSvc, savedAPI := Microservice, Configuration, Svc, Api
	savedRdb, savedNats, savedGraphQL := RdbManager, NatsManager, GraphQLManager
	savedPersist, savedAnalytics, savedFailed, savedBackfill := PersistMetrics, AnalyticsMetrics, FailedEventMetrics, BackfillMetrics
	savedSweep, savedUsage := EntityDeletionResweep, UsageRollup
	savedTail, savedHour := RollupTail, RollupHour
	savedReplay, savedProbe, savedQuota := failedReplay, replayResolverProbeState, readingQuotaServer
	t.Cleanup(func() {
		if Svc != nil {
			if Svc.Nats != nil && Svc.Nats.Conn() != nil {
				Svc.Nats.Conn().Close()
			}
			if Svc.Rdb != nil && Svc.Rdb.Database != nil {
				db, err := Svc.Rdb.Database.DB()
				if err == nil {
					_ = db.Close()
				}
			}
		}
		Microservice, Configuration, Svc, Api = savedMS, savedConfig, savedSvc, savedAPI
		RdbManager, NatsManager, GraphQLManager = savedRdb, savedNats, savedGraphQL
		PersistMetrics, AnalyticsMetrics, FailedEventMetrics, BackfillMetrics = savedPersist, savedAnalytics, savedFailed, savedBackfill
		EntityDeletionResweep, UsageRollup = savedSweep, savedUsage
		RollupTail, RollupHour = savedTail, savedHour
		failedReplay, replayResolverProbeState, readingQuotaServer = savedReplay, savedProbe, savedQuota
	})
	Svc, failedReplay, readingQuotaServer = nil, nil, nil
	Microservice = &core.Microservice{
		InstanceId:     instance,
		FunctionalArea: "event-management",
		Deployed:       true,
		Readiness:      core.NewReadinessGate(),
	}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	Microservice.InstanceConfiguration.Persistence.Tsdb = store
	Microservice.InstanceConfiguration.Infrastructure.Nats = broker.NatsConfiguration("event-management")
	Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay = true
	Microservice.MicroserviceConfigurationRaw = []byte(`{"anchorSweepIntervalSeconds":0,"calculatedBackfill":{"enabled":false}}`)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, afterMicroserviceInitialized(ctx), "replay activation refusal must leave event-management available")
	_, route := Microservice.Mux().Handler(httptest.NewRequest("POST", "/graphql", nil))
	require.Equal(t, "/graphql", route)
	require.Nil(t, failedReplay, "start must have no replay worker to launch")
	require.Nil(t, readingQuotaServer, "start must have no quota listener to bind")
}

// The service initializer owns its database manager. Stub the wire exchange for
// an already migrated event store so the production initializer can run offline.
func stubEventStore(t *testing.T) mscfg.DatastoreConfiguration {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		var sessions sync.WaitGroup
		defer sessions.Wait()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			sessions.Go(func() {
				defer conn.Close()
				stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
				defer stop()
				serveEventStoreSession(conn)
			})
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = listener.Close()
		<-done
	})
	return mscfg.DatastoreConfiguration{
		Type: "timescaledb",
		Configuration: map[string]interface{}{
			"hostname": "127.0.0.1", "port": listener.Addr().(*net.TCPAddr).Port,
			"username": "event_test", "sslMode": "disable",
		},
	}
}

var postgresParameter = regexp.MustCompile(`\$([1-9][0-9]*)`)

func serveEventStoreSession(conn net.Conn) {
	backend := pgproto3.NewBackend(conn, conn)
	if _, err := backend.ReceiveStartupMessage(); err != nil {
		return
	}
	ready := &pgproto3.ReadyForQuery{TxStatus: 'I'}
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "17.0"})
	backend.Send(ready)
	statements, portals := map[string]eventStoreReply{}, map[string]eventStoreReply{}
	for backend.Flush() == nil {
		message, err := backend.Receive()
		if err != nil {
			return
		}
		switch m := message.(type) {
		case *pgproto3.Query:
			reply := eventStoreResult(m.String)
			if reply.column != "" {
				reply.describe(backend)
			}
			reply.send(backend)
			backend.Send(ready)
		case *pgproto3.Parse:
			reply := eventStoreResult(m.Query)
			for _, match := range postgresParameter.FindAllStringSubmatch(m.Query, -1) {
				index, _ := strconv.Atoi(match[1])
				reply.parameters = max(reply.parameters, index)
			}
			statements[m.Name] = reply
			backend.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Bind:
			reply := statements[m.PreparedStatement]
			if reply.catalogTableCount {
				// Let GORM issue the core tables' CREATE IF missing path and
				// treat the migration bookkeeping table as already present.
				for _, param := range m.Parameters {
					if string(param) == "event_management_migrations" {
						reply.value = "1"
					}
				}
			}
			portals[m.DestinationPortal] = reply
			backend.Send(&pgproto3.BindComplete{})
		case *pgproto3.Describe:
			if m.ObjectType == 'S' {
				reply := statements[m.Name]
				backend.Send(&pgproto3.ParameterDescription{ParameterOIDs: make([]uint32, reply.parameters)})
				reply.describe(backend)
			} else {
				portals[m.Name].describe(backend)
			}
		case *pgproto3.Execute:
			portals[m.Portal].send(backend)
		case *pgproto3.Close:
			backend.Send(&pgproto3.CloseComplete{})
		case *pgproto3.Sync:
			backend.Send(ready)
		case *pgproto3.Terminate:
			return
		}
	}
}

type eventStoreReply struct {
	column, value     string
	parameters        int
	catalogTableCount bool
}

func eventStoreResult(query string) eventStoreReply {
	sql := strings.ToLower(strings.TrimSpace(query))
	switch {
	case strings.Contains(sql, "information_schema.schemata"):
		return eventStoreReply{column: "schema_name", value: "event-management"}
	case strings.HasPrefix(sql, "select current_schema()"):
		return eventStoreReply{column: "current_schema", value: "event-management"}
	case strings.Contains(sql, "information_schema.tables"):
		return eventStoreReply{column: "count", value: "0", catalogTableCount: true}
	case strings.Contains(sql, "event_management_migrations") && strings.HasPrefix(sql, "select count("):
		return eventStoreReply{column: "count", value: "1"}
	case strings.HasPrefix(sql, "select pg_try_advisory_lock("):
		// The migration and reconcile locks are taken by polling; the stub is never contended.
		return eventStoreReply{column: "pg_try_advisory_lock", value: "true"}
	case strings.HasPrefix(sql, "select pg_advisory_unlock("):
		return eventStoreReply{column: "pg_advisory_unlock", value: "true"}
	case strings.HasPrefix(sql, "select generation") && strings.Contains(sql, "analytics_surface_generation"):
		return eventStoreReply{column: "generation", value: strconv.Itoa(model.AnalyticsSurfaceGeneration + 1)}
	case strings.HasPrefix(sql, "select"):
		return eventStoreReply{column: "result"}
	default:
		return eventStoreReply{}
	}
}

func (r eventStoreReply) describe(backend *pgproto3.Backend) {
	if r.column == "" {
		backend.Send(&pgproto3.NoData{})
		return
	}
	backend.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
		{Name: []byte(r.column), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1}, // text
	}})
}

func (r eventStoreReply) send(backend *pgproto3.Backend) {
	tag := "OK"
	if r.column != "" {
		tag = "SELECT 0"
		if r.value != "" {
			backend.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(r.value)}})
			tag = "SELECT 1"
		}
	}
	backend.Send(&pgproto3.CommandComplete{CommandTag: []byte(tag)})
}
