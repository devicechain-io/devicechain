// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"github.com/devicechain-io/dc-microservice/service"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gateReading builds the safety-gate gauge the way the service does (once, on a registry) and
// returns the handle with a reader for one gate's value. present=false is a different answer
// from 0: an absent series is a gate nobody reported, which no alert can see.
func gateReading(t *testing.T, area string) (*governance.SafetyGates, func(gate string) (float64, bool)) {
	t.Helper()
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: area}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	gates := service.FromManagers(ms, service.Managers{}).SafetyGates()
	return gates, func(gate string) (float64, bool) {
		families, err := reg.Gather()
		require.NoError(t, err)
		for _, f := range families {
			for _, m := range f.GetMetric() {
				for _, l := range m.GetLabel() {
					if l.GetName() == "gate" && l.GetValue() == gate {
						return m.GetGauge().GetValue(), true
					}
				}
			}
		}
		return 0, false
	}
}

func fullInfra() mscfg.InfrastructureConfiguration {
	var infra mscfg.InfrastructureConfiguration
	infra.ServiceAuth.Secret = "s3cret"
	infra.UserManagement.Hostname, infra.UserManagement.Port = "user-management", 8080
	infra.UserManagement.InternalPort = 8080
	infra.DeviceState.Hostname, infra.DeviceState.Port = "device-state", 8080
	infra.EventProcessing.Hostname, infra.EventProcessing.Port = "event-processing", 8080
	return infra
}

// The ingest tenant gate is nil with tenant_lifecycle at 0 when user-management is unconfigured, and a
// real gate at 1 when it is configured; nothing is recorded on the other gates.
func TestIngestTenantGateRecordsItsDecision(t *testing.T) {
	infra := fullInfra()
	infra.UserManagement.Hostname = ""
	gates, read := gateReading(t, "event-sources")
	g, _, _ := ingestTenantGates(svcclient.NewPeers(infra, "event-sources"), gates)
	assert.Nil(t, g)
	v, ok := read(governance.GateTenantLifecycle)
	assert.True(t, ok, "an OFF gate must be a present series")
	assert.Equal(t, 0.0, v)

	gates, read = gateReading(t, "event-sources")
	g, _, _ = ingestTenantGates(svcclient.NewPeers(fullInfra(), "event-sources"), gates)
	assert.NotNil(t, g)
	v, ok = read(governance.GateTenantLifecycle)
	assert.True(t, ok)
	assert.Equal(t, 1.0, v)
	_, other := read(governance.GatePresence)
	assert.False(t, other)
}

// The gate decisions this service makes, by function name.
var decisions = []string{"ingestTenantGates"}

// This source-level check complements the catalog boot test, which drives the real
// initializer with optional gates disabled. It parses main.go and pins all gate decisions: the service gates are obtained exactly once, in
// afterMicroserviceInitialized, into safetyGates; every call to a gate decision passes exactly
// safetyGates (a nil, or a handle built somewhere else, would leave the series absent and the
// SafetyGateDisabled alert blind); and each decision is called at least once (so a renamed or
// removed call site cannot pass vacuously).
func TestEveryGateDecisionIsCalledWithTheServiceGates(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)

	calls := map[string]int{}
	built := 0
	ast.Inspect(file, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			return true
		}
		ast.Inspect(fn.Body, func(m ast.Node) bool {
			call, ok := m.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch f := call.Fun.(type) {
			case *ast.Ident:
				name = f.Name
			case *ast.SelectorExpr:
				name = f.Sel.Name
			}
			if name == "SafetyGates" {
				sel, ok := call.Fun.(*ast.SelectorExpr)
				require.True(t, ok)
				id, ok := sel.X.(*ast.Ident)
				assert.True(t, ok && id.Name == "Svc", "gates must come from Svc")
				built++
				assert.Equal(t, "afterMicroserviceInitialized", fn.Name.Name,
					"the gauge must be built on the initialize path, once")
			}
			for _, want := range decisions {
				if name != want {
					continue
				}
				calls[name]++
				last := call.Args[len(call.Args)-1]
				id, isIdent := last.(*ast.Ident)
				assert.Truef(t, isIdent && id.Name == "safetyGates",
					"%s is called with %T %v as its gates; it must be safetyGates", name, last, last)
			}
			return true
		})
		return false
	})
	assert.Equal(t, 1, built, "Svc.SafetyGates must be called exactly once")
	for _, want := range decisions {
		assert.GreaterOrEqualf(t, calls[want], 1, "no call to %s found: renamed, or no longer wired", want)
	}
}

// The envelope walks ask the STRICT reading of the lifecycle: for a tenant nothing has answered
// for (user-management unreachable here) the admission gate reads active and the walk's reading
// reads gone, so an evicted round is not stepped past on a guess.
func TestIngestTenantGatesGiveTheWalksAFailClosedReading(t *testing.T) {
	infra := fullInfra() // user-management at a host nothing answers
	gate, strict, erased := ingestTenantGates(svcclient.NewPeers(infra, "event-sources"), nil)
	require.NotNil(t, gate)
	require.NotNil(t, strict)
	require.NotNil(t, erased)
	assert.False(t, gate("cold-tenant"), "premise: the admission gate fails open on a cold tenant")
	assert.True(t, strict("cold-tenant"), "the walk's reading must fail closed on a cold tenant")
	assert.False(t, erased("cold-tenant"), "a cold tenant is unverified")

	infra.UserManagement.Hostname = ""
	gate, strict, erased = ingestTenantGates(svcclient.NewPeers(infra, "event-sources"), nil)
	assert.Nil(t, gate)
	assert.Nil(t, strict, "no lifecycle authority: nothing to ask")
	assert.Nil(t, erased)
}
