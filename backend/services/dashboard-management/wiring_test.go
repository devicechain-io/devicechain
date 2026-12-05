// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/base64"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-dashboard-management/graphql"
	"github.com/devicechain-io/dc-dashboard-management/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/glebarez/sqlite"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestShareBudgetUsesConfiguredTrustedProxy(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMS, prevAPI })
	Microservice = &core.Microservice{FunctionalArea: "dashboard-management"}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Exec(`CREATE TABLE dashboard_share_budgets (
		bucket text PRIMARY KEY, window_minute bigint NOT NULL, spent bigint NOT NULL,
		admitted bigint NOT NULL, throttled bigint NOT NULL, allowed boolean NOT NULL)`).Error)
	Api = model.NewApi(&rdb.RdbManager{Database: db})
	infra := mscfg.InfrastructureConfiguration{}
	infra.UserManagement.Hostname, infra.UserManagement.Port = "user-management", 8080
	infra.DeviceManagement.Hostname, infra.DeviceManagement.Port = "device-management", 8080
	infra.ServiceAuth.Secret = "test-secret"
	infra.Http.TrustedProxies = []string{"10.0.0.0/8"}
	t.Setenv("DC_DASHBOARD_SHARE_LINK_EVENT_URL", "http://event-management:8082/internal/share-measurements")
	t.Setenv("DC_DASHBOARD_SHARE_LINK_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv(core.ShareLinkTenantsEnv, "acme")
	require.NoError(t, wireShareLinks(infra))

	status := func(forwarded string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/public/graphql", strings.NewReader("invalid"))
		req.RemoteAddr = "10.1.2.3:41234"
		req.Header.Set("X-Forwarded-For", forwarded)
		Microservice.Mux().ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusBadRequest, status("198.51.100.7"))
	require.NoError(t, db.Exec("UPDATE dashboard_share_budgets SET spent = 120, window_minute = window_minute + 1 WHERE bucket LIKE 'ip:%'").Error)
	require.Equal(t, http.StatusTooManyRequests, status("203.0.113.1, 198.51.100.7"))
	require.Equal(t, http.StatusBadRequest, status("198.51.100.8"))
}

func TestPublicShareRouteRequiresOptInAndRejectsGet(t *testing.T) {
	prevMs, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMs, prevAPI })
	Microservice = &core.Microservice{FunctionalArea: "dashboard-management", Readiness: core.NewReadinessGate()}
	Api = model.NewApi(nil)
	infra := mscfg.InfrastructureConfiguration{}
	infra.UserManagement.Hostname, infra.UserManagement.Port = "user-management", 8080
	infra.DeviceManagement.Hostname, infra.DeviceManagement.Port = "device-management", 8080
	infra.ServiceAuth.Secret = "test-secret"
	t.Setenv("DC_DASHBOARD_SHARE_LINK_EVENT_URL", "http://event-management:8082/internal/share-measurements")
	t.Setenv("DC_DASHBOARD_SHARE_LINK_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv(core.ShareLinkTenantsEnv, "")
	require.NoError(t, wireShareLinks(infra))

	status := func() int {
		rec := httptest.NewRecorder()
		Microservice.Mux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/public/graphql", nil))
		return rec.Code
	}
	require.Equal(t, http.StatusNotFound, status())
	t.Setenv(core.ShareLinkTenantsEnv, "acme")
	require.NoError(t, wireShareLinks(infra))
	require.Equal(t, http.StatusMethodNotAllowed, status())
}

func TestShareLinksRequireDeviceManagement(t *testing.T) {
	prev := Microservice
	t.Cleanup(func() { Microservice = prev })
	Microservice = &core.Microservice{FunctionalArea: "dashboard-management"}
	infra := mscfg.InfrastructureConfiguration{
		UserManagement: mscfg.UserManagementConfiguration{Hostname: "user-management", Port: 8080},
		ServiceAuth:    mscfg.ServiceAuthConfiguration{Secret: "test-secret"},
	}
	t.Setenv("DC_DASHBOARD_SHARE_LINK_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv(core.ShareLinkTenantsEnv, "")
	require.NoError(t, wireShareLinks(infra))

	t.Setenv(core.ShareLinkTenantsEnv, "acme")
	err := wireShareLinks(infra)
	require.ErrorIs(t, err, svcclient.ErrPeerNotConfigured)
	require.ErrorContains(t, err, "dashboard share links require device-management")
	require.ErrorContains(t, err, "infrastructure.deviceManagement")
}

// callsIn returns the calls made inside the named top-level function of main.go, spelled as
// the selector they are written with ("Svc.Start", "service.New").
//
// Nothing else exercises the lifecycle callbacks: they need a whole service to run, and a
// call dropped from one compiles and passes every other test. This reads what main.go
// actually does.
func callsIn(t *testing.T, fn string) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)
	out := map[string]bool{}
	found := false
	for _, d := range file.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != fn {
			continue
		}
		found = true
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				switch f := call.Fun.(type) {
				case *ast.Ident:
					out[f.Name] = true
				case *ast.SelectorExpr:
					if x, ok := f.X.(*ast.Ident); ok {
						out[x.Name+"."+f.Sel.Name] = true
					}
				}
			}
			return true
		})
	}
	require.True(t, found, "main.go has no function %s", fn)
	return out
}

// TestMainAssemblesItsManagersThroughCoreService pins that this service drives its managers
// through core/service rather than constructing and sequencing them itself, which is how
// lifecycle order drifts between services.
func TestMainAssemblesItsManagersThroughCoreService(t *testing.T) {
	init := callsIn(t, "afterMicroserviceInitialized")
	require.True(t, init["service.New"] && init["Svc.Initialize"], "initialize no longer assembles through core/service")
	for _, hand := range []string{"rdb.NewRdbManager", "gqlcore.NewGraphQLManager", "messaging.NewNatsManager"} {
		require.False(t, init[hand], "main.go constructs a manager by hand (%s)", hand)
	}
	require.True(t, callsIn(t, "afterMicroserviceStarted")["Svc.Start"])
	require.True(t, callsIn(t, "beforeMicroserviceStopped")["Svc.Stop"])
	require.True(t, callsIn(t, "beforeMicroserviceTerminated")["Svc.Terminate"])
	require.True(t, callsIn(t, "afterRdb")["Microservice.StartInstanceAuthGate"],
		"the auth gate is no longer started before the GraphQL manager is built")
}

// TestTheGraphQLServerIsStoppedBeforeTheDatabase drives beforeMicroserviceStopped over the
// real core/service sequence. The relational manager is built but never initialized (that
// needs a live Postgres), so its stop is refused: that refusal is the end marker proving
// the stopper reached the database AFTER the GraphQL manager, whose stop is recorded.
func TestTheGraphQLServerIsStoppedBeforeTheDatabase(t *testing.T) {
	prevMs, prevSvc := Microservice, Svc
	t.Cleanup(func() { Microservice, Svc = prevMs, prevSvc })
	Microservice = &core.Microservice{
		InstanceId:     "dashboard-shutdown",
		FunctionalArea: "dashboard-shutdown",
		Readiness:      core.NewReadinessGate(),
	}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())

	graphqlStopped := false
	cb := core.NewNoOpLifecycleCallbacks()
	cb.Stopper.Postprocess = func(context.Context) error { graphqlStopped = true; return nil }
	parsed := gqlcore.MustParseSchema(graphql.SchemaContent, &graphql.SchemaResolver{})
	gql := gqlcore.NewGraphQLManager(Microservice, cb, parsed,
		map[gqlcore.ContextKey]interface{}{}, Microservice.Readiness)
	require.NoError(t, gql.Initialize(context.Background()))
	db := rdb.NewRdbManager(Microservice, core.NewNoOpLifecycleCallbacks(), nil,
		Microservice.InstanceConfiguration.Persistence.Rdb, mscfg.MicroserviceDatastoreConfiguration{})
	Svc = service.FromManagers(Microservice, service.Managers{Rdb: db, GraphQL: gql})

	err := beforeMicroserviceStopped(context.Background())

	require.True(t, graphqlStopped, "the GraphQL manager was never stopped (the database was stopped first)")
	require.ErrorContains(t, err, "relational database manager",
		"beforeMicroserviceStopped did not reach the database after the GraphQL stop")
}

// TestAnInitializeFailureIsReturnedFromTheCallback pins that a manager refusing to initialize
// fails the service's initialize callback, which is what makes the process exit non-zero
// rather than run on with no database. No relational database type is configured, so the
// relational manager refuses at once without dialling anything.
func TestAnInitializeFailureIsReturnedFromTheCallback(t *testing.T) {
	prevMs, prevSvc, prevCfg := Microservice, Svc, Configuration
	t.Cleanup(func() { Microservice, Svc, Configuration = prevMs, prevSvc, prevCfg })
	Microservice = &core.Microservice{
		InstanceId:                   "dashboard-initfail",
		FunctionalArea:               "dashboard-initfail",
		Readiness:                    core.NewReadinessGate(),
		MicroserviceConfigurationRaw: []byte(`{}`),
	}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())

	err := afterMicroserviceInitialized(context.Background())

	require.ErrorContains(t, err, "not currently supported",
		"a relational manager that refused to initialize did not fail the initialize callback")
}

// The share reconciler (ADR-081) is the one thing this service reads from the broker, and
// nothing else exercises its wiring: a dropped Start leaves shares naming deleted customers
// in place forever, and every other test stays green. It is built on the entity-deleted
// reader, started after the managers and stopped before them.
func TestTheShareReconcilerIsWired(t *testing.T) {
	require.True(t, callsIn(t, "createNatsComponents")["nmgr.NewReader"])
	require.True(t, callsIn(t, "createNatsComponents")["processor.NewShareReconciler"])
	require.True(t, callsIn(t, "afterMicroserviceStarted")["ShareReconciler.Start"])
	require.True(t, callsIn(t, "beforeMicroserviceStopped")["ShareReconciler.Stop"])
	require.True(t, callsIn(t, "afterRdb")["wireShareChecker"])
}
