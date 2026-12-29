// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// This file runs the SHADOW reconciler on a serving pod: the periodic task that calls
// model.Reconciler.Pass, the order it starts and stops in, and the counter every evaluation it
// started is filed under.
//
// 🔴 NOTHING HERE IS CONFIGURED. The interval, the worker count and the lifetimes are constants of
// the build (model.ReconcileInterval and its neighbours), so a rolling upgrade needs no new key in
// the area's configuration and a pod of the earlier build starts on the document the new one wrote.
// The task connects to nothing new either: it reads the area's own database and the two peers the
// area already calls, and holds no broker subscription.

// reconcilerTask is the task's lifecycle name: the component is "automation-intent-reconciler".
// Its pass metrics are named by the literal "intent_reconciler" where the task is built
// (devicechain_automation_intent_reconciler_passes_total and its neighbours), which is also the
// task label the generic PeriodicTaskStalled alert reports it under. It is a literal there because
// hack/check-dashboards.sh resolves an alert's series to the registration by reading one.
const reconcilerTask = "intent-reconciler"

// permitTask is the pass that confirms each acting intent's approval, by the same naming rule.
const permitTask = "intent-permits"

// The outcome label of intent_evaluations_total: how one evaluation a pass started ended.
const (
	// evalRecorded, evalUnchanged, evalDiscarded and evalDependencyFailure are the four ways an
	// evaluation completes (intent.Outcome).
	evalRecorded          = "recorded"
	evalUnchanged         = "unchanged"
	evalDiscarded         = "discarded"
	evalDependencyFailure = "dependency_failure"
	// evalParked: the intent was no longer one the reconciler evaluates; only the park was written.
	evalParked = "parked"
	// evalEpochMoved: the intent changed under the evaluation; nothing it found was written.
	evalEpochMoved = "epoch_moved"
	// evalClaimLost: the claim was taken over, or could not be renewed for a whole lease, before
	// the evaluation completed. Nothing was written.
	evalClaimLost = "claim_lost"
	// evalCancelled: the pod was stopping. Nothing was written and the claim expires.
	evalCancelled = "cancelled"
	// evalError: the evaluation could not be completed for any other reason (the database refused
	// the read or the completion). The claim expires and the next holder evaluates again.
	evalError = "error"
)

const (
	// codeNone is the code label of an evaluation that names no sentinel.
	codeNone = "none"
	// codeOther is the code label of a sentinel this build's vocabulary does not hold. It exists
	// so the label stays closed; TestEverySentinelIsAMetricLabel keeps it at zero in practice.
	codeOther = "other"
)

// evaluationOutcomes is the outcome vocabulary, fixed.
var evaluationOutcomes = []string{evalRecorded, evalUnchanged, evalDiscarded, evalDependencyFailure,
	evalParked, evalEpochMoved, evalClaimLost, evalCancelled, evalError}

// codedOutcomes is the two outcomes that carry a sentinel, each with the sentinels it may carry.
// Every other outcome is filed under codeNone.
func codedOutcomes() map[string][]string {
	return map[string][]string{
		evalDependencyFailure: model.FailureCodes(),
		evalDiscarded:         model.DiscardCodes(),
	}
}

// evaluationMetrics is devicechain_automation_intent_evaluations_total{outcome, code}.
//
// 🔴 EVERY SERIES EXISTS AT ZERO FROM START. A counter vector exports nothing for a label pair
// until it is first incremented, and increase() over a series that appears already at 1 reads no
// increase at all: the first lost claim, or the first failed evaluation of a pod, would be
// invisible to the alerts that read this. So every (outcome, code) pair the build can file is
// created here, and observe never creates one: a code outside the vocabulary is filed as "other".
//
// No label is a tenant, an intent or a device, and none is free text.
type evaluationMetrics struct {
	evaluations *prometheus.CounterVec
	known       map[string]map[string]bool
}

func newEvaluationMetrics(ms *core.Microservice) *evaluationMetrics {
	m := &evaluationMetrics{
		evaluations: ms.NewCounterVec("intent_evaluations_total",
			"Evaluations the SHADOW intent reconciler started, by how each ended and the sentinel naming a failure or a discard.",
			[]string{"outcome", "code"}),
		known: map[string]map[string]bool{},
	}
	coded := codedOutcomes()
	for _, outcome := range evaluationOutcomes {
		codes := []string{codeNone}
		if c, ok := coded[outcome]; ok {
			codes = append(append([]string{}, c...), codeOther)
		}
		m.known[outcome] = map[string]bool{}
		for _, code := range codes {
			m.known[outcome][code] = true
			m.evaluations.WithLabelValues(outcome, code)
		}
	}
	return m
}

// classify names one ended evaluation by its outcome and code labels. It reads the error's
// identity and never its text.
func classify(ev model.Evaluation, err error) (outcome, code string) {
	switch {
	case errors.Is(err, model.ErrClaimLost):
		return evalClaimLost, codeNone
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return evalCancelled, codeNone
	case err != nil:
		return evalError, codeNone
	case ev.Result.Parked:
		return evalParked, codeNone
	case ev.Result.EpochMoved:
		return evalEpochMoved, codeNone
	}
	switch ev.Outcome {
	case intent.OutcomeRecorded:
		return evalRecorded, codeNone
	case intent.OutcomeUnchanged:
		return evalUnchanged, codeNone
	case intent.OutcomeDiscarded:
		return evalDiscarded, ev.Code
	case intent.OutcomeDependencyFailure:
		return evalDependencyFailure, ev.Code
	}
	// An outcome this build does not know, with no error: it is not counted as work done.
	return evalError, codeNone
}

// observe files one ended evaluation. It is the reconciler's Report, called from the worker's
// goroutine.
func (m *evaluationMetrics) observe(cand model.TickCandidate, ev model.Evaluation, err error) {
	outcome, code := classify(ev, err)
	if !m.known[outcome][code] {
		code = codeOther
	}
	m.evaluations.WithLabelValues(outcome, code).Inc()
	if outcome == evalError {
		log.Warn().Err(err).Str("tenant", cand.TenantID).Int64("intent", cand.IntentID).
			Msg("An intent evaluation could not be completed; its claim expires and it is evaluated again.")
	}
}

// Reconciler is the SHADOW reconciler on this pod.
var Reconciler *intentReconciler

// intentReconciler is the reconciler, the periodic task that runs its passes, and the counter its
// evaluations are filed under.
type intentReconciler struct {
	reconciler *model.Reconciler
	task       *core.PeriodicTask
	// permits confirms, once a minute, the approval behind every permit to act.
	permits *core.PeriodicTask
	metrics *evaluationMetrics
}

// observerOf is the evaluation's view of device-management over its client, or none.
//
// 🔴 NO CLIENT IS AN UNTYPED NIL, for the reason seamOf gives: a (*seamclient.Client)(nil) in the
// interface is not nil, and an evaluation would call through it instead of completing as a
// dependency failure (NO_SEAM).
func observerOf(device *svcclient.Seam) model.Observer {
	if device == nil || device.Client == nil {
		return nil
	}
	return seamclient.New(*device)
}

// newIntentReconciler builds the reconciler over the served intent store and initializes its task,
// at the build's interval. held is the broker precondition, the boundary's Held; a pass begins
// there and a pod that does not hold the boundary evaluates nothing.
func newIntentReconciler(ms *core.Microservice, store *model.Api, device *svcclient.Seam, held func() bool) (*intentReconciler, error) {
	return buildIntentReconciler(ms, store, device, held, model.ReconcileInterval)
}

// buildIntentReconciler is newIntentReconciler at a given interval, which only a test chooses.
//
// The task is initialized under its own context, not the caller's, so only stop ends it: an
// evaluation in flight is cancelled by the stop, in the order stop gives, and by nothing earlier.
func buildIntentReconciler(ms *core.Microservice, store *model.Api, device *svcclient.Seam, held func() bool,
	interval time.Duration) (*intentReconciler, error) {
	if store == nil {
		return nil, errors.New("automation: the intent reconciler needs the intent store")
	}
	if held == nil {
		return nil, errors.New("automation: the intent reconciler needs the broker boundary")
	}
	reconciler, err := model.NewReconciler(store, model.NewEvaluator(store, observerOf(device)), held)
	if err != nil {
		return nil, fmt.Errorf("automation: building the intent reconciler: %w", err)
	}
	metrics := newEvaluationMetrics(ms)
	reconciler.Report = metrics.observe
	backlog := ms.NewGauge("intent_due_backlog", "Number of due intents in the bounded pending-work sample.")
	oldest := ms.NewGauge("intent_oldest_due_seconds", "Seconds since the oldest pending intent became due.")
	reconciler.Backlog = func(stats model.DueBacklog) {
		backlog.Set(float64(stats.Count))
		oldest.Set(stats.OldestAge.Seconds())
	}
	r := &intentReconciler{reconciler: reconciler, metrics: metrics}
	r.task = core.NewPeriodicTask(area, reconcilerTask, interval, reconciler.Pass,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("intent_reconciler"))
	if err := r.task.Initialize(context.Background()); err != nil {
		return nil, fmt.Errorf("automation: initializing the intent reconciler: %w", err)
	}
	r.permits = core.NewPeriodicTask(area, permitTask, model.PermitInterval, func(ctx context.Context) error {
		if !held() {
			return core.ErrPassSkipped
		}
		return store.ConfirmPermits(ctx)
	}, core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("intent_permits"))
	if err := r.permits.Initialize(context.Background()); err != nil {
		return nil, fmt.Errorf("automation: initializing the permit pass: %w", err)
	}
	return r, nil
}

// errNoReconciler refuses to start a pod whose initialization built no reconciler. Such a pod
// would serve intents and never evaluate one, which nothing else would show.
var errNoReconciler = errors.New("automation: the intent reconciler was not built; the area does not serve without it")

// Start begins the passes. It runs after the managers have started, so the first pass finds the
// database serving. A nil reconciler is an error, never a pod that serves without evaluating.
func (r *intentReconciler) Start(ctx context.Context) error {
	if r == nil {
		return errNoReconciler
	}
	return errors.Join(r.task.Start(ctx), r.permits.Start(ctx))
}

// Stop ends the passes and then waits for the evaluations they started.
//
// 🔴 IN THAT ORDER, AND BEFORE THE MANAGERS STOP. Stopping the task cancels the context every
// evaluation runs under, so each abandons its work and writes nothing; Wait then returns once the
// last has let go of the database. Without the wait, the relational manager would be stopped
// under an evaluation still in its completion transaction. The wait is bounded by ctx (the
// teardown budget): an evaluation that does not return is reported, not waited on forever.
//
// Stopping a nil reconciler is a no-op.
func (r *intentReconciler) Stop(ctx context.Context) error {
	if r == nil {
		return nil
	}
	err := errors.Join(r.task.Stop(ctx), r.permits.Stop(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.reconciler.Wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
		err = errors.Join(err, fmt.Errorf("automation: intent evaluations were still running when the stop budget ended: %w", ctx.Err()))
	}
	return err
}

// terminate releases the task.
func (r *intentReconciler) terminate(ctx context.Context) error {
	if r == nil {
		return nil
	}
	return errors.Join(r.task.Terminate(ctx), r.permits.Terminate(ctx))
}
