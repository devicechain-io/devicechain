// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// functionCalls reports whether fn's body in path calls selector, by AST: a mention in a comment or a
// string does not count, and neither does a call that was commented out.
func functionCalls(t *testing.T, path, fn, selector string) bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	require.NoError(t, err)
	found := false
	for _, decl := range file.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok || f.Name.Name != fn || f.Body == nil {
			continue
		}
		ast.Inspect(f.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name+"."+sel.Sel.Name == selector {
					found = true
				}
			}
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == selector {
				found = true
			}
			return true
		})
	}
	return found
}

// The lapsed-claim sweep is scheduled: the service initializes, starts, stops and terminates the
// task, and the task's pass is the store's all-tenant sweep. The store shipped the sweep a slice
// before anything called it; a task that is declared and never started would leave it so.
func TestControlClaimSweepServiceLifecycle(t *testing.T) {
	require.Equal(t, time.Minute, controlClaimSweepInterval)
	for _, call := range []string{"initControlClaimSweep", "ControlClaimSweep.Start", "ControlClaimSweep.Stop", "ControlClaimSweep.Terminate"} {
		require.True(t, anyFunctionCalls(t, "main.go", call), "main.go never calls %s", call)
	}
	source, err := os.ReadFile("control_claim_sweep.go")
	require.NoError(t, err)
	require.True(t, functionMentions(t, "control_claim_sweep.go", "initControlClaimSweep", "api.SweepAllExpiredControlClaims"),
		"initControlClaimSweep must hand the store's all-tenant sweep to the task's pass")
	require.True(t, functionCalls(t, "control_claim_sweep.go", "initControlClaimSweep", "controlClaimSweepPass"),
		"the task's pass must be built by controlClaimSweepPass")
	require.Contains(t, string(source), "core.WithImmediateFirstPass()")
	sweep, err := os.ReadFile("model/api_control_claims_sweep.go")
	require.NoError(t, err)
	require.Contains(t, string(sweep), "api.runSingletonPass(ctx, controlClaimSweepLockName, pass)")
	require.True(t, functionCalls(t, "model/api_control_claims_sweep.go", "SweepAllExpiredControlClaims", "api.SweepExpiredControlClaims"),
		"the scheduled pass must call the store's sweep")
}

// functionMentions reports whether fn's body in path names selector (a method value counts), by AST.
func functionMentions(t *testing.T, path, fn, selector string) bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	require.NoError(t, err)
	found := false
	for _, decl := range file.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok || f.Name.Name != fn || f.Body == nil {
			continue
		}
		ast.Inspect(f.Body, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name+"."+sel.Sel.Name == selector {
					found = true
				}
			}
			return true
		})
	}
	return found
}

// The scheduled pass runs the store's sweep AND the publish read-back on every pass, and reports
// both failures; a pass that calls nothing would leave lapsed claims and unproven publishes alone.
func TestControlClaimSweepPassRunsBothSweeps(t *testing.T) {
	var sweeps, recoveries int
	errSweep, errRecover := errors.New("sweep failed"), errors.New("recovery failed")
	pass := controlClaimSweepPass(
		func(context.Context) error { sweeps++; return errSweep },
		func(context.Context) error { recoveries++; return errRecover })
	err := pass(t.Context())
	require.Equal(t, 1, sweeps, "the store's all-tenant sweep must run in every pass")
	require.Equal(t, 1, recoveries, "the publish read-back must run in every pass, even when the sweep failed")
	require.ErrorIs(t, err, errSweep)
	require.ErrorIs(t, err, errRecover)
	require.NoError(t, controlClaimSweepPass(func(context.Context) error { return nil }, func(context.Context) error { return nil })(t.Context()))
}

// anyFunctionCalls reports whether any function in path makes the call, by AST.
func anyFunctionCalls(t *testing.T, path, selector string) bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	require.NoError(t, err)
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			found = found || fun.Name == selector
		case *ast.SelectorExpr:
			if x, ok := fun.X.(*ast.Ident); ok {
				found = found || x.Name+"."+fun.Sel.Name == selector
			}
		}
		return true
	})
	return found
}

// Scheduling the sweep must not reach anything that could refuse an effect: the task's files
// call no admission and no effect path.
func TestControlClaimSweepEnforcesNothing(t *testing.T) {
	for _, path := range []string{"control_claim_sweep.go", "model/api_control_claims_sweep.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
					for _, banned := range []string{"Admit", "Effective", "PlaceControlHold", "DriveFleetOperation"} {
						require.NotEqual(t, banned, selector.Sel.Name, "%s: the sweep only marks lapsed claims", path)
					}
				}
			}
			return true
		})
	}
	require.False(t, control.Enforced)
}

// The real task, on its interval, runs the real store sweep: a claim whose lease has run out is
// marked EXPIRED without anybody calling the store, a live one is left, and a claim that lapses
// later is marked by a later pass. After Stop nothing more is marked.
func TestControlClaimSweepTaskMarksLapsedClaims(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.ControlClaim{}, &model.ControlClaimHead{}))
	// The store keeps its hold requests in a table of its own, which a build that
	// enforces reads on every pass.
	require.NoError(t, db.Table("control_hold_intents").AutoMigrate(&struct {
		TenantId                       string `gorm:"primaryKey"`
		RequestID                      string `gorm:"primaryKey"`
		Phase                          string
		StartedAt                      time.Time
		Request, Seal, Drain, Decision []byte
		Blockers                       *int64
		Reopened                       bool
	}{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "acme")
	seed := func(token string, lease time.Time) {
		require.NoError(t, db.WithContext(ctx).Create(&model.ControlClaim{
			Token: token, HolderKind: model.ControlHolderPrincipal, HolderRef: "principal:tester",
			Purpose: string(control.PurposeHold), Class: string(control.ClassManual),
			ScopeKind: string(model.ControlScopeDevice), ScopeRef: "1", Points: datatypes.JSON(`[{"kind":"ALL"}]`),
			Reason: "seeded", AcquiredAt: lease.Add(-time.Hour), LeaseUntil: lease, MaxUntil: lease.Add(time.Hour),
			AcquiredGeneration: 1, CreatedBy: "tester",
		}).Error)
	}
	reason := func(token string) string {
		var claim model.ControlClaim
		require.NoError(t, db.WithContext(ctx).Where("token = ?", token).First(&claim).Error)
		return claim.ReleaseReason.String
	}
	seed("lapsed", time.Now().UTC().Add(-time.Minute))
	seed("live", time.Now().UTC().Add(time.Hour))

	ms := &core.Microservice{FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	task := newControlClaimSweep(ms, 20*time.Millisecond, api.SweepAllExpiredControlClaims)
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			_ = task.Stop(context.Background())
		}
	})
	require.Eventually(t, func() bool { return reason("lapsed") == model.ControlReleaseExpired }, 2*time.Second, 5*time.Millisecond)
	seed("next-interval", time.Now().UTC().Add(-time.Second))
	require.Eventually(t, func() bool { return reason("next-interval") == model.ControlReleaseExpired }, 2*time.Second, 5*time.Millisecond)
	require.Empty(t, reason("live"), "a live claim was marked")

	require.NoError(t, task.Stop(context.Background()))
	stopped = true
	seed("after-stop", time.Now().UTC().Add(-time.Second))
	time.Sleep(80 * time.Millisecond)
	require.Empty(t, reason("after-stop"), "the sweep ran after shutdown")
	require.NoError(t, task.Terminate(context.Background()))
}

// The first pass runs at startup, not one interval later.
func TestControlClaimSweepRunsImmediately(t *testing.T) {
	ms := &core.Microservice{FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ran := make(chan struct{}, 1)
	task := newControlClaimSweep(ms, time.Hour, func(context.Context) error {
		ran <- struct{}{}
		return nil
	})
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	t.Cleanup(func() { _ = task.Stop(context.Background()) })
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep must also run at startup")
	}
}

// The metric names are what dashboards and alerts are written against.
func TestControlClaimSweepMetricName(t *testing.T) {
	ms := &core.Microservice{FunctionalArea: "device-management"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	task := newControlClaimSweep(ms, time.Hour, func(context.Context) error { return nil })
	require.NoError(t, task.Initialize(context.Background()))
	families, err := reg.Gather()
	require.NoError(t, err)
	var names []string
	for _, family := range families {
		names = append(names, family.GetName())
	}
	require.Contains(t, strings.Join(names, " "), "devicechain_devicemanagement_control_claim_sweep_passes_total")
}
