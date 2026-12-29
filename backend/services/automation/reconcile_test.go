// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/graphql"
	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// testInterval is the pass interval of a reconciler a test runs.
const testInterval = 10 * time.Millisecond

// reconcilerRig is a served intent store with one published intent over a fake device-management,
// and what a test needs to build the reconciler over it.
type reconcilerRig struct {
	ms     *core.Microservice
	reg    *prometheus.Registry
	store  *model.Api
	device *svcclient.Seam
	dm     *seamtest.DeviceManagement
}

func newReconcilerRig(t *testing.T) *reconcilerRig {
	t.Helper()
	fleet := &statefulFleet{lamps: []lampState{{1, "40"}, {2, "10"}}}
	dm := seamtest.NewDeviceManagement(t, fleet.respond)
	device := deviceManagementClient(t, dm)

	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
	require.NoError(t, schema.NewIntentReconcileSchema().Migrate(db))
	require.NoError(t, schema.NewIntentStatusEpochSchema().Migrate(db))
	require.NoError(t, schema.NewShadowStorageSchema().Migrate(db))
	require.NoError(t, schema.NewOutcomesSchema().Migrate(db))
	sqldb, err := db.DB()
	require.NoError(t, err)
	// One usable connection, and one held so the shared-cache database outlives a discarded one.
	sqldb.SetMaxOpenConns(2)
	pin, err := sqldb.Conn(context.Background())
	require.NoError(t, err)
	require.NoError(t, pin.PingContext(context.Background()))
	t.Cleanup(func() { _ = pin.Close() })

	store := intentStore(&rdb.RdbManager{Database: db}, &wiring{device: device})
	ctx := seamTenantCtx()
	in, err := store.Create(ctx, model.CreateRequest{Token: "watched", Name: "watched", Spec: seamSpec("quay-lamps", "40")}, seamPerson)
	require.NoError(t, err)
	_, err = store.Publish(ctx, in.Token, in.DraftDigest.String, seamPerson)
	require.NoError(t, err)

	ms := &core.Microservice{FunctionalArea: area}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	return &reconcilerRig{ms: ms, reg: reg, store: store, device: device, dm: dm}
}

// series reads one sample of a family; ok is false when the series does not exist.
func series(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) (value float64, ok bool) {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	next:
		for _, m := range f.GetMetric() {
			if len(m.GetLabel()) != len(labels) {
				continue
			}
			for _, l := range m.GetLabel() {
				if labels[l.GetName()] != l.GetValue() {
					continue next
				}
			}
			if m.GetCounter() != nil {
				return m.GetCounter().GetValue(), true
			}
			return m.GetGauge().GetValue(), true
		}
	}
	return 0, false
}

func (r *reconcilerRig) passes(t *testing.T, outcome string) float64 {
	t.Helper()
	v, ok := series(t, r.reg, "devicechain_automation_intent_reconciler_passes_total", map[string]string{"outcome": outcome})
	require.True(t, ok, "no %s pass series", outcome)
	return v
}

func (r *reconcilerRig) evaluations(t *testing.T, outcome, code string) float64 {
	t.Helper()
	v, ok := series(t, r.reg, "devicechain_automation_intent_evaluations_total", map[string]string{"outcome": outcome, "code": code})
	require.True(t, ok, "no %s/%s evaluation series", outcome, code)
	return v
}

func stopNow(t *testing.T, r *intentReconciler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, r.Stop(ctx))
}

// 🔴 EVERY SERIES EXISTS AT ZERO BEFORE ANYTHING HAS BEEN EVALUATED, and the set is exactly the
// build's vocabulary: every outcome, and for the two outcomes that name a sentinel every sentinel
// plus "other". An alert on increase() reads nothing from a series that first appears at 1.
func TestEveryEvaluationSeriesExistsAtZero(t *testing.T) {
	ms := &core.Microservice{FunctionalArea: area}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	newEvaluationMetrics(ms)

	want := map[string]bool{}
	for _, o := range []string{"recorded", "unchanged", "parked", "epoch_moved", "claim_lost", "cancelled", "error"} {
		want[o+"/none"] = true
	}
	for _, c := range append(model.FailureCodes(), "other") {
		want["dependency_failure/"+c] = true
	}
	for _, c := range append(model.DiscardCodes(), "other") {
		want["discarded/"+c] = true
	}
	require.Len(t, model.FailureCodes(), 10)
	require.Len(t, model.DiscardCodes(), 4)

	families, err := reg.Gather()
	require.NoError(t, err)
	got := map[string]bool{}
	for _, f := range families {
		if f.GetName() != "devicechain_automation_intent_evaluations_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			require.Len(t, labels, 2)
			got[labels["outcome"]+"/"+labels["code"]] = true
			require.Zero(t, m.GetCounter().GetValue())
		}
	}
	require.Equal(t, want, got)
}

func TestDueBacklogMetrics(t *testing.T) {
	rig := newReconcilerRig(t)
	r, err := newIntentReconciler(rig.ms, rig.store, rig.device, func() bool { return true })
	require.NoError(t, err)
	r.reconciler.Backlog(model.DueBacklog{Count: 7, OldestAge: 3 * time.Minute})
	n, ok := series(t, rig.reg, "devicechain_automation_intent_due_backlog", nil)
	require.True(t, ok)
	require.Equal(t, 7.0, n)
	age, ok := series(t, rig.reg, "devicechain_automation_intent_oldest_due_seconds", nil)
	require.True(t, ok)
	require.Equal(t, 180.0, age)
}

// Each way an evaluation ends is filed under its own outcome, by the error's identity and the
// completion's result, and a sentinel outside the vocabulary is "other", never a new series.
func TestAnEndedEvaluationIsFiledByOutcomeAndSentinel(t *testing.T) {
	for _, tc := range []struct {
		name          string
		ev            model.Evaluation
		err           error
		outcome, code string
	}{
		{"recorded", model.Evaluation{Outcome: intent.OutcomeRecorded}, nil, "recorded", "none"},
		{"unchanged", model.Evaluation{Outcome: intent.OutcomeUnchanged}, nil, "unchanged", "none"},
		{"discarded", model.Evaluation{Outcome: intent.OutcomeDiscarded, Code: model.DiscardCountMoved}, nil, "discarded", model.DiscardCountMoved},
		{"dependency failure", model.Evaluation{Outcome: intent.OutcomeDependencyFailure, Code: model.SeamBusy}, nil, "dependency_failure", model.SeamBusy},
		{"no seam", model.Evaluation{Outcome: intent.OutcomeDependencyFailure, Code: model.FailNoSeam}, nil, "dependency_failure", model.FailNoSeam},
		{"a sentinel of a later build", model.Evaluation{Outcome: intent.OutcomeDependencyFailure, Code: "tenant-acme"}, nil, "dependency_failure", "other"},
		{"a discard with no sentinel", model.Evaluation{Outcome: intent.OutcomeDiscarded}, nil, "discarded", "other"},
		{"a discard sentinel on a failure", model.Evaluation{Outcome: intent.OutcomeDependencyFailure, Code: model.DiscardCountMoved}, nil, "dependency_failure", "other"},
		{"parked", model.Evaluation{Outcome: intent.OutcomeUnchanged, Result: model.CompleteResult{Parked: true}}, nil, "parked", "none"},
		{"epoch moved", model.Evaluation{Outcome: intent.OutcomeRecorded, Result: model.CompleteResult{EpochMoved: true}}, nil, "epoch_moved", "none"},
		{"claim lost", model.Evaluation{}, fmt.Errorf("completing: %w", model.ErrClaimLost), "claim_lost", "none"},
		{"cancelled", model.Evaluation{}, context.Canceled, "cancelled", "none"},
		{"stop budget", model.Evaluation{}, fmt.Errorf("reading: %w", context.DeadlineExceeded), "cancelled", "none"},
		{"any other error", model.Evaluation{}, errors.New("the database is gone"), "error", "none"},
		{"an outcome this build does not know", model.Evaluation{Outcome: "LATER"}, nil, "error", "none"},
		{"no outcome and no error", model.Evaluation{}, nil, "error", "none"},
	} {
		ms := &core.Microservice{FunctionalArea: area}
		reg := prometheus.NewRegistry()
		ms.UseMetricsRegistry(reg)
		m := newEvaluationMetrics(ms)
		before, err := reg.Gather()
		require.NoError(t, err)
		m.observe(model.TickCandidate{TenantID: "acme", IntentID: 7}, tc.ev, tc.err)
		v, ok := series(t, reg, "devicechain_automation_intent_evaluations_total", map[string]string{"outcome": tc.outcome, "code": tc.code})
		require.True(t, ok, tc.name)
		require.Equal(t, 1.0, v, tc.name)
		after, err := reg.Gather()
		require.NoError(t, err)
		require.Equal(t, len(before[0].GetMetric()), len(after[0].GetMetric()), "%s: observing created a series", tc.name)
	}
}

// 🔴 THE RECONCILER RUNS ON THE POD, BEHIND THE BOUNDARY. Built as the pod builds it and started,
// it evaluates the published intent through device-management and files the evaluation. While the
// boundary is not held every pass is skipped: nothing is claimed, nothing is asked of
// device-management, and the task's last-success time does not move.
func TestTheReconcilerEvaluatesBehindTheBoundary(t *testing.T) {
	rig := newReconcilerRig(t)
	var held atomic.Bool
	r, err := buildIntentReconciler(rig.ms, rig.store, rig.device, held.Load, testInterval)
	require.NoError(t, err)
	asked := len(rig.dm.Requests())
	require.NoError(t, r.Start(context.Background()))
	t.Cleanup(func() { stopNow(t, r) })

	require.Eventually(t, func() bool { return rig.passes(t, core.PassSkipped) >= 5 }, 10*time.Second, 5*time.Millisecond)
	require.Zero(t, rig.passes(t, core.PassComplete), "a pass that did not hold the boundary is skipped, not a success")
	require.Len(t, rig.dm.Requests(), asked, "nothing is asked of device-management while the boundary is not held")
	for _, o := range evaluationOutcomes {
		code := "none"
		if o == evalDependencyFailure || o == evalDiscarded {
			code = "other"
		}
		require.Zero(t, rig.evaluations(t, o, code))
	}
	last, ok := series(t, rig.reg, "devicechain_automation_intent_reconciler_last_success_timestamp_seconds", nil)
	require.True(t, ok)
	require.True(t, math.IsNaN(last), "no pass has succeeded: the last-success time is still NaN, got %v", last)

	held.Store(true)
	require.Eventually(t, func() bool { return rig.evaluations(t, evalRecorded, codeNone) == 1 }, 20*time.Second, 5*time.Millisecond,
		"the published intent is evaluated once the boundary is held")
	require.Greater(t, len(rig.dm.Requests()), asked)
	require.Eventually(t, func() bool { return rig.passes(t, core.PassComplete) >= 1 }, 10*time.Second, 5*time.Millisecond)
	var plans int64
	require.NoError(t, rig.store.RDB.Database.WithContext(seamTenantCtx()).Model(&model.IntentPlan{}).Count(&plans).Error)
	require.Equal(t, int64(1), plans)
}

// With no device-management client the reconciler still runs, and every evaluation completes as a
// dependency failure named NO_SEAM: the observer is an untyped nil, not a nil client an
// evaluation would call through.
func TestWithNoDeviceManagementClientEveryEvaluationIsADependencyFailure(t *testing.T) {
	require.True(t, observerOf(nil) == nil)
	require.True(t, observerOf(&svcclient.Seam{}) == nil)
	require.NotNil(t, observerOf(&svcclient.Seam{Client: &svcclient.Client{}, URL: "http://dm"}))

	rig := newReconcilerRig(t)
	bare := intentStore(rig.store.RDB, &wiring{})
	r, err := buildIntentReconciler(rig.ms, bare, nil, func() bool { return true }, testInterval)
	require.NoError(t, err)
	asked := len(rig.dm.Requests())
	require.NoError(t, r.Start(context.Background()))
	t.Cleanup(func() { stopNow(t, r) })
	require.Eventually(t, func() bool { return rig.evaluations(t, evalDependencyFailure, model.FailNoSeam) == 1 },
		20*time.Second, 5*time.Millisecond)
	require.Len(t, rig.dm.Requests(), asked)
}

// heldInReport builds and starts a reconciler whose first evaluation is held in its report, which
// runs in the worker before the worker lets go. It returns once that evaluation is being held.
func heldInReport(t *testing.T) (rig *reconcilerRig, r *intentReconciler, release func()) {
	t.Helper()
	rig = newReconcilerRig(t)
	r, err := buildIntentReconciler(rig.ms, rig.store, rig.device, func() bool { return true }, testInterval)
	require.NoError(t, err)
	entered, gate := make(chan struct{}), make(chan struct{})
	var first, released atomic.Bool
	report := r.reconciler.Report
	r.reconciler.Report = func(c model.TickCandidate, ev model.Evaluation, err error) {
		report(c, ev, err)
		if first.CompareAndSwap(false, true) {
			close(entered)
			<-gate
		}
	}
	release = func() {
		if released.CompareAndSwap(false, true) {
			close(gate)
		}
	}
	t.Cleanup(func() { release(); r.reconciler.Wait() })
	require.NoError(t, r.Start(context.Background()))
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("no evaluation ended")
	}
	return rig, r, release
}

// 🔴 A STOP WAITS FOR THE EVALUATIONS THE PASSES STARTED. The task's own stop ends the loop; an
// evaluation started by an earlier pass is still running in its worker, and the relational manager
// must not be stopped under it. stop returns only once the worker has.
func TestStopWaitsForRunningEvaluations(t *testing.T) {
	rig, r, release := heldInReport(t)
	stopped := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stopped <- r.Stop(ctx)
	}()
	select {
	case err := <-stopped:
		t.Fatalf("stop returned while an evaluation was still running (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("stop did not return once the evaluation ended")
	}
	total := func() float64 {
		return rig.passes(t, core.PassComplete) + rig.passes(t, core.PassSkipped) + rig.passes(t, core.PassFailed) +
			rig.passes(t, core.PassPartial) + rig.passes(t, core.PassCancelled)
	}
	passes := total()
	time.Sleep(10 * testInterval)
	require.Equal(t, passes, total(), "no pass runs after the stop")
}

// When the stop budget ends first, stop says an evaluation was still running instead of returning
// as if nothing were.
func TestStopReportsAnEvaluationThatOutlivesTheBudget(t *testing.T) {
	_, r, _ := heldInReport(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := r.Stop(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "still running")
}

// 🔴 THE LIFECYCLE ORDERS THE RECONCILER AGAINST REAL MANAGERS, BOTH WAYS. Driven through the
// pod's own lifecycle callbacks, over a Service holding a real manager whose start and stop are
// observed from inside (its lifecycle callbacks):
//
//   - at start, no pass has run by the time the managers have finished starting. The manager's
//     start is held open for many pass intervals, so a reconciler started first would have run;
//   - at stop, with a real evaluation held mid-flight in its worker, the manager is not stopped
//     while the worker is still running: the Stopper waits. Once the worker exits the manager is
//     stopped, and it saw no worker running when it was.
//
// The witness is the GraphQL manager: the relational manager cannot be initialized without a
// database server, and every manager is stopped by the one Svc.Stop this orders against.
func TestTheLifecycleStopsTheReconcilerBeforeTheManagersAndStartsItAfter(t *testing.T) {
	saved, savedSvc, savedBoundary, savedReconciler, savedPruner := Microservice, Svc, Boundary, Reconciler, Pruner
	t.Cleanup(func() {
		Microservice, Svc, Boundary, Reconciler, Pruner = saved, savedSvc, savedBoundary, savedReconciler, savedPruner
	})
	rig := newReconcilerRig(t)
	rig.ms.InstanceId, rig.ms.Readiness = "automation-lifecycle-order", core.NewReadinessGate()

	r, err := buildIntentReconciler(rig.ms, rig.store, rig.device, func() bool { return true }, testInterval)
	require.NoError(t, err)
	// The first evaluation is held in its report, which runs in the worker before it lets go.
	entered, gate := make(chan struct{}), make(chan struct{})
	var first, released, workerRunning atomic.Bool
	report := r.reconciler.Report
	r.reconciler.Report = func(c model.TickCandidate, ev model.Evaluation, err error) {
		report(c, ev, err)
		if first.CompareAndSwap(false, true) {
			workerRunning.Store(true)
			close(entered)
			<-gate
			workerRunning.Store(false)
		}
	}
	release := func() {
		if released.CompareAndSwap(false, true) {
			close(gate)
		}
	}
	t.Cleanup(func() { release(); r.reconciler.Wait() })

	total := func() float64 {
		return rig.passes(t, core.PassComplete) + rig.passes(t, core.PassSkipped) + rig.passes(t, core.PassFailed) +
			rig.passes(t, core.PassPartial) + rig.passes(t, core.PassCancelled)
	}
	var managerStarted, managerStopped, stoppedUnderAWorker atomic.Bool
	passesWhenStarted := -1.0
	observed := core.NewNoOpLifecycleCallbacks()
	observed.Starter.Postprocess = func(context.Context) error {
		// Still inside the manager's start: long enough for a reconciler already running to pass.
		time.Sleep(30 * testInterval)
		passesWhenStarted = total()
		managerStarted.Store(true)
		return nil
	}
	observed.Stopper.Preprocess = func(context.Context) error {
		stoppedUnderAWorker.Store(workerRunning.Load())
		managerStopped.Store(true)
		return nil
	}
	plane := gqlcore.NewGraphQLManager(rig.ms, observed, gqlcore.MustParseSchema(graphql.SchemaContent, &graphql.SchemaResolver{}),
		map[gqlcore.ContextKey]interface{}{}, rig.ms.Readiness)
	plane.Port = -1 // an unused port from the operating system
	require.NoError(t, plane.Initialize(context.Background()))
	Svc, Reconciler = service.FromManagers(rig.ms, service.Managers{GraphQL: plane}), r
	Pruner = testPruner(t, rig)
	testConfigurationCountRefresh(t, rig)
	cb := lifecycleCallbacks()

	require.NoError(t, cb.Starter.Postprocess(context.Background()))
	require.True(t, managerStarted.Load(), "premise: the Starter started the manager")
	require.Zero(t, passesWhenStarted, "a pass ran before the managers had started")

	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("no evaluation ended")
	}
	stopped := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stopped <- cb.Stopper.Preprocess(ctx)
	}()
	select {
	case err := <-stopped:
		t.Fatalf("the Stopper returned while an evaluation was still running (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.False(t, managerStopped.Load(), "the managers were stopped under a running evaluation")
	release()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("the Stopper did not return once the evaluation ended")
	}
	require.True(t, managerStopped.Load(), "the managers are stopped once the evaluations have ended")
	require.False(t, stoppedUnderAWorker.Load(), "the manager's stop began while a worker was still running")
	require.NoError(t, cb.Terminator.Preprocess(context.Background()))
}

// The serving lifecycle starts the reconciler after the managers and stops it before them, and
// refuses to start a pod whose initialization built none.
func TestTheLifecycleRunsTheReconciler(t *testing.T) {
	saved, savedSvc, savedBoundary, savedReconciler, savedPruner := Microservice, Svc, Boundary, Reconciler, Pruner
	t.Cleanup(func() {
		Microservice, Svc, Boundary, Reconciler, Pruner = saved, savedSvc, savedBoundary, savedReconciler, savedPruner
	})
	cb := lifecycleCallbacks()
	rig := newReconcilerRig(t)
	Svc = service.FromManagers(rig.ms, service.Managers{})

	Reconciler, Pruner = nil, nil
	require.ErrorIs(t, cb.Starter.Postprocess(context.Background()), errNoReconciler)
	require.NoError(t, cb.Stopper.Preprocess(context.Background()), "stopping a pod with no reconciler is a no-op")
	require.NoError(t, cb.Terminator.Preprocess(context.Background()))

	r, err := buildIntentReconciler(rig.ms, rig.store, rig.device, func() bool { return true }, testInterval)
	require.NoError(t, err)
	Reconciler, Pruner = r, testPruner(t, rig)
	testConfigurationCountRefresh(t, rig)
	interval, ok := series(t, rig.reg, "devicechain_automation_intent_reconciler_pass_interval_seconds", nil)
	require.True(t, ok)
	require.True(t, math.IsNaN(interval), "the interval is NaN until the task starts, got %v", interval)
	require.Zero(t, rig.passes(t, core.PassComplete))

	require.NoError(t, cb.Starter.Postprocess(context.Background()))
	require.Eventually(t, func() bool { return rig.evaluations(t, evalRecorded, codeNone) == 1 }, 20*time.Second, 5*time.Millisecond,
		"the Starter runs the reconciler")
	require.NoError(t, cb.Stopper.Preprocess(context.Background()))
	passes := rig.passes(t, core.PassComplete)
	time.Sleep(10 * testInterval)
	require.Equal(t, passes, rig.passes(t, core.PassComplete), "the Stopper stops the reconciler")
	require.NoError(t, cb.Terminator.Preprocess(context.Background()))
}

// The pod's reconciler runs at the build's interval, under the task name the generic stalled-task
// alert reads.
func TestThePodsReconcilerRunsAtTheBuildsInterval(t *testing.T) {
	rig := newReconcilerRig(t)
	r, err := newIntentReconciler(rig.ms, rig.store, rig.device, func() bool { return false })
	require.NoError(t, err)
	require.NoError(t, r.Start(context.Background()))
	t.Cleanup(func() { stopNow(t, r) })
	interval, ok := series(t, rig.reg, "devicechain_automation_intent_reconciler_pass_interval_seconds", nil)
	require.True(t, ok)
	require.Equal(t, 15.0, interval)
	require.Equal(t, 15*time.Second, model.ReconcileInterval)

	_, err = newIntentReconciler(rig.ms, nil, rig.device, func() bool { return true })
	require.Error(t, err, "no store")
	_, err = newIntentReconciler(rig.ms, rig.store, rig.device, nil)
	require.Error(t, err, "no boundary")
}

// 🔴 THE POD BUILDS THE RECONCILER OVER THE STORE IT SERVES AND THE BOUNDARY IT WATCHES, and keeps
// it. Read from the source, since the serving path needs a mounted area credential: in
// afterMicroserviceInitialized the reconciler is newIntentReconciler(Microservice, store, w.device,
// Boundary.Held), store is the intentStore the resolver is given, and the result is assigned to
// Reconciler. A reconciler handed a boundary of its own making would evaluate on a pod that
// refuses every intent change.
func TestMainBuildsTheReconcilerOverTheServedStoreAndTheBoundary(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)
	text := func(n ast.Node) string {
		var b strings.Builder
		require.NoError(t, printer.Fprint(&b, fset, n))
		return b.String()
	}
	var built, resolved, stores, kept []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
					switch text(n.Lhs[0]) {
					case "Reconciler":
						kept = append(kept, fn.Name.Name+": "+text(n.Rhs[0]))
					case "store":
						stores = append(stores, fn.Name.Name+": "+text(n.Rhs[0]))
					}
				}
				if len(n.Lhs) == 2 && len(n.Rhs) == 1 && strings.HasPrefix(text(n.Rhs[0]), "newIntentReconciler(") {
					built = append(built, fn.Name.Name+": "+text(n.Lhs[0])+" = "+text(n.Rhs[0]))
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "newResolver" {
					resolved = append(resolved, fn.Name.Name+": "+text(n))
				}
			}
			return true
		})
	}
	sort.Strings(kept)
	require.Equal(t, []string{"afterMicroserviceInitialized: r = newIntentReconciler(Microservice, store, w.device, Boundary.Held)"}, built)
	require.Equal(t, []string{"afterMicroserviceInitialized: r"}, kept)
	require.Equal(t, []string{"afterMicroserviceInitialized: intentStore(m.Rdb, w)"}, stores)
	require.Equal(t, []string{"afterMicroserviceInitialized: newResolver(w, Boundary, store)"}, resolved)
}
