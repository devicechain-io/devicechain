// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/config"
	"github.com/devicechain-io/dc-automation/graphql"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// The area names itself once, as the literal, and refuses to start under any other functional
// area — a near miss, another area's name, or nothing — before any client exists.
func TestBuildPeersRefusesAnyOtherFunctionalArea(t *testing.T) {
	for _, deployed := range []string{"Automation", "AUTOMATION", " automation", "automation ", "device-management", ""} {
		peers, err := buildPeers(mscfg.InfrastructureConfiguration{}, deployed)
		require.Errorf(t, err, "deployed as %q", deployed)
		require.Nil(t, peers)
	}
	peers, err := buildPeers(mscfg.InfrastructureConfiguration{}, "automation")
	require.NoError(t, err)
	require.Equal(t, "automation", peers.Area())
	require.Equal(t, area, peers.Area())
}

// probedService is a Microservice with its probes registered behind an OPEN readiness gate, so a
// 503 from /readyz is a readiness condition's doing and nothing else.
func probedService(t *testing.T) (*core.Microservice, func() (int, string)) {
	t.Helper()
	ms := &core.Microservice{FunctionalArea: area}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	gate := core.NewReadinessGate()
	gate.MarkReadyWithoutAuthSurface()
	ms.RegisterProbes(gate)
	return ms, func() (int, string) {
		rec := httptest.NewRecorder()
		ms.OpsMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		return rec.Code, rec.Body.String()
	}
}

// The readiness condition wirePeers registers holds the pod out of its Service endpoints while it
// fails, and the reason stays out of the probe body. Flipping that same condition makes the
// registered probe ready, with the independent lifecycle check satisfied throughout.
func TestWirePeersRegistersTheReadinessCondition(t *testing.T) {
	peers, err := buildPeers(mscfg.InfrastructureConfiguration{}, area)
	require.NoError(t, err)

	ms, readyz := probedService(t)
	readinessErr := errors.New("/var/run/devicechain/mint/automation/credential: peer not configured")
	calls := 0
	w := wirePeers(ms, peers, mscfg.ServiceEndpoint{}, nil, func() error {
		calls++
		return readinessErr
	})
	// The registered closure captures w, so satisfy the lifecycle check without a mounted
	// credential or a production injection seam before exercising the real probe.
	w.lifecycle = &graphql.Lifecycle{}
	code, body := readyz()
	require.Equal(t, http.StatusServiceUnavailable, code)
	require.Equal(t, 1, calls, "the registered probe must evaluate the readiness callback")
	require.False(t, strings.Contains(body, "credential"), "the probe body leaks the condition's reason: %q", body)

	// The credential recovers after lifecycle succeeded but reviewer wiring failed.
	require.Nil(t, w.promotion)
	readinessErr = nil
	code, _ = readyz()
	require.Equal(t, http.StatusServiceUnavailable, code, "reviewer wiring still needs a restart")

	w.promotion = &seamclient.PromotionStanding{}
	code, _ = readyz()
	require.Equal(t, http.StatusOK, code, "the same probe must become ready when the callback passes")
	require.Equal(t, 3, calls, "the registered probe must reevaluate the readiness callback")
}

// A credential that is unusable at startup leaves the gates unbuilt; the condition may later pass
// (the Secret is repaired and re-projected) but the wiring is captured once, so the pod must stay
// unready until it restarts rather than report ready while refusing everything.
func TestWirePeersStaysUnreadyWhenWiringFailed(t *testing.T) {
	peers, err := buildPeers(mscfg.InfrastructureConfiguration{}, area)
	require.NoError(t, err)

	ms, readyz := probedService(t)
	w := wirePeers(ms, peers, mscfg.ServiceEndpoint{}, nil, func() error { return nil })
	require.Nil(t, w.lifecycle, "premise: wiring failed (no credential mounted)")
	code, _ := readyz()
	require.Equal(t, http.StatusServiceUnavailable, code, "the condition passes but the wiring did not")
}

// With nothing injected the condition is the area's own: no credential is mounted here and no
// user-management is configured. Satisfying the independent lifecycle check must still leave
// the pod unready because peers.Ready fails.
func TestWirePeersDefaultsToTheAreasOwnReadiness(t *testing.T) {
	peers, err := buildPeers(mscfg.InfrastructureConfiguration{}, area)
	require.NoError(t, err)
	require.Error(t, peers.Ready(), "premise: no credential is mounted in the test environment")

	ms, readyz := probedService(t)
	w := wirePeers(ms, peers, mscfg.ServiceEndpoint{}, nil, nil)
	require.Nil(t, w.lifecycle, "premise: no user-management means no lifecycle gate")
	w.lifecycle = &graphql.Lifecycle{}
	code, _ := readyz()
	require.Equal(t, http.StatusServiceUnavailable, code, "the area's own readiness must fail even with a lifecycle gate")
	require.Nil(t, w.device, "no credential: no device-management seam")
}

// 🔴 THE DEVICE-MANAGEMENT SEAM CLIENT OUTWAITS THE SEAM'S OWN BUDGET: its slowest operation is
// bounded at 30 s after up to 2 s queued for a place, so a client that gives up first turns the
// seam's typed answer into a transport error. The control is the client without the option, on the
// 10 s default, which would.
func TestTheDeviceManagementSeamOutwaitsItsBudget(t *testing.T) {
	const seamBudget = 30*time.Second + 2*time.Second // intentseam.PreviewTimeout + intentseam.BusyWait
	peers, err := buildPeers(mscfg.InfrastructureConfiguration{}, area)
	require.NoError(t, err)

	got := peers.With(deviceManagementQuery).Client(auth.DeviceRead).QueryTimeout()
	require.Equal(t, 35*time.Second, got)
	require.Greater(t, got, seamBudget)

	// The seam wirePeers builds is the one with the option. The scan reads the call site, since
	// a seam can only be built here with a mounted area credential.
	src, err := os.ReadFile("main.go")
	require.NoError(t, err)
	require.Contains(t, string(src), "peers.With(deviceManagementQuery).Seam(deviceManagement, auth.DeviceRead)")

	require.LessOrEqual(t, peers.Client(auth.DeviceRead).QueryTimeout(), seamBudget,
		"control: the default bound would cut the seam off")
}

// A plain start is not a subcommand; `migrate` alone is, and runs the migration and nothing else;
// anything else is refused without running it, since the chart passes a serving pod no argument.
func TestMainDispatchesMigrateAndNothingElse(t *testing.T) {
	calls := 0
	ok := func(context.Context) error { calls++; return nil }
	failing := func(context.Context) error { calls++; return errors.New("the chain could not be applied") }

	handled, _ := runSubcommand([]string{"automation"}, ok)
	require.False(t, handled, "a plain start is a serving pod")
	require.Zero(t, calls)

	handled, code := runSubcommand([]string{"automation", "migrate"}, ok)
	require.True(t, handled)
	require.Zero(t, code)
	require.Equal(t, 1, calls)

	handled, code = runSubcommand([]string{"automation", "migrate"}, failing)
	require.True(t, handled)
	require.Equal(t, 1, code, "a failed migration fails the Job")
	require.Equal(t, 2, calls)

	for _, args := range [][]string{{"automation", "serve"}, {"automation", "migrate", "--now"}, {"automation", "Migrate"}} {
		handled, code = runSubcommand(args, ok)
		require.Truef(t, handled, "%v", args)
		require.Equalf(t, 2, code, "%v", args)
	}
	require.Equal(t, 2, calls, "a refused argument runs nothing")
}

// 🔴 main DECIDES THE SUBCOMMAND BEFORE IT BUILDS THE MICROSERVICE: its first statement is the
// dispatch, so a migration Job never reaches Microservice.Run and starts no server. Read from the
// source, since main itself cannot be called in a test.
func TestMainDispatchesBeforeTheMicroserviceIsBuilt(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	require.NoError(t, err)
	var body []ast.Stmt
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "main" {
			body = fn.Body.List
		}
	}
	require.NotEmpty(t, body, "premise: main was found")
	first, ok := body[0].(*ast.IfStmt)
	require.True(t, ok, "main's first statement is not the subcommand dispatch")
	init, ok := first.Init.(*ast.AssignStmt)
	require.True(t, ok)
	call, ok := init.Rhs[0].(*ast.CallExpr)
	require.True(t, ok)
	require.Equal(t, "runSubcommand", call.Fun.(*ast.Ident).Name)
	require.Equal(t, "runMigrateJob", call.Args[1].(*ast.Ident).Name)
}

// 🔴 THE SERVING PODS AND THE MIGRATION JOB SHARE ONE STORE SPECIFICATION: verify-only, with the
// area's manifest and chain. A serving spec that migrated itself would issue DDL as a login that
// owns nothing; one whose manifest differed from the Job's would refuse what the Job granted.
func TestTheAreaServesVerifyOnlyOnTheJobsManifest(t *testing.T) {
	ms := &core.Microservice{FunctionalArea: area}
	ms.InstanceConfiguration.Persistence.Rdb = mscfg.DatastoreConfiguration{Type: "postgres",
		Configuration: map[string]interface{}{"hostname": "dc-postgresql"}}
	spec := rdbSpec(ms, &config.AutomationConfiguration{})
	require.Equal(t, rdb.ModeVerifyOnly, spec.Mode)
	require.Equal(t, schema.RuntimeGrants, spec.RuntimeGrants)
	require.Equal(t, schema.Migrations, spec.Migrations)
	require.Equal(t, ms.InstanceConfiguration.Persistence.Rdb, spec.Instance)
	require.True(t, mscfg.NeedsAreaDatabaseLogin(area),
		"a verify-only area's pods must be given a login of their own; without one they would sign in as the instance")
}

// The Job refuses to run as any other area before it reads a document: the area's runtime role is
// named after the area, so a Job deployed under another name would grant that area's login.
func TestTheMigrationJobRunsOnlyAsAutomation(t *testing.T) {
	for _, deployed := range []string{"", "Automation", "device-management"} {
		err := migrate(context.Background(), &core.Microservice{InstanceId: "acme", FunctionalArea: deployed},
			"/nonexistent/instance", "/nonexistent")
		require.Error(t, err)
		require.Contains(t, err.Error(), "deployed as functional area")
	}
	// The control: as automation it gets past the area check, to the (missing) documents.
	err := migrate(context.Background(), &core.Microservice{InstanceId: "acme", FunctionalArea: area},
		"/nonexistent/instance", "/nonexistent")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "deployed as functional area")
}
