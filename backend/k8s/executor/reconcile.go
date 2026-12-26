// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"os"
	"time"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/prometheus/client_golang/prometheus"
	equality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const reverifyInterval = 60 * time.Second

var (
	decisions    = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "dc_executor_decisions_total", Help: "Executor decisions by verdict and reason."}, []string{"verdict", "reason"})
	skipped      = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "dc_executor_operations_skipped_total", Help: "Operations left to a newer executor."}, []string{"reason"})
	statusWrites = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "dc_executor_status_writes_total", Help: "Status update attempts by kind and result."}, []string{"kind", "result"})
)

func init() { metrics.Registry.MustRegister(decisions, skipped, statusWrites) }

type Options struct{ Self SelfIdentity }
type EnrollmentReconciler struct {
	client.Client
	Reader client.Reader
	Self   SelfIdentity
}
type OperationReconciler struct {
	client.Client
	Reader client.Reader
	Self   SelfIdentity
}

func updateStatus(ctx context.Context, c client.Client, obj client.Object) (ctrl.Result, error) {
	result, _, err := writeStatus(ctx, c, obj)
	return result, err
}

// writeStatus is updateStatus that also reports whether the status was written.
func writeStatus(ctx context.Context, c client.Client, obj client.Object) (ctrl.Result, bool, error) {
	err := c.Status().Update(ctx, obj)
	result := "success"
	if apierrors.IsConflict(err) {
		result = "conflict"
	} else if err != nil {
		result = "error"
	}
	kind := "InstanceOperation"
	if _, ok := obj.(*api.ExecutorEnrollment); ok {
		kind = "ExecutorEnrollment"
	}
	statusWrites.WithLabelValues(kind, result).Inc()
	if apierrors.IsConflict(err) {
		return ctrl.Result{Requeue: true}, false, nil
	}
	return ctrl.Result{}, err == nil, client.IgnoreNotFound(err)
}

func (r *EnrollmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var enrollment api.ExecutorEnrollment
	if err := r.Get(ctx, req.NamespacedName, &enrollment); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	verification := VerifySelf(ctx, r.Reader, &enrollment, r.Self)
	before := enrollment.Status.DeepCopy()
	enrollment.Status.ObservedGeneration = enrollment.Generation
	enrollment.Status.ObservedImage = verification.ObservedImage
	enrollment.Status.ObservedImageID = verification.ObservedImageID
	enrollment.Status.Capability = verification.Capability
	condition := metav1.Condition{Type: api.ExecutorConditionReady, Status: metav1.ConditionFalse, Reason: verification.Reason, Message: verification.Message, ObservedGeneration: enrollment.Generation}
	if verification.Ready {
		condition.Status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&enrollment.Status.Conditions, condition)
	if !equality.Semantic.DeepEqual(*before, enrollment.Status) {
		result, err := updateStatus(ctx, r.Client, &enrollment)
		if err != nil || result.Requeue {
			return result, err
		}
	}
	return ctrl.Result{RequeueAfter: reverifyInterval}, nil
}

func (r *OperationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var operation api.InstanceOperation
	if err := r.Get(ctx, req.NamespacedName, &operation); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if Terminal(operation.Status.Phase) || operation.Status.Phase == api.OperationRunning {
		return ctrl.Result{}, nil
	}
	// Decide rejects future requests before any enrollment or target can influence them.
	early := Decide(DecideInput{Operation: &operation})
	if early.SkippedReason != "" {
		skipped.WithLabelValues(early.SkippedReason).Inc()
		return ctrl.Result{}, nil
	}
	// Read past the cache: an approval just written moves the enrollment's generation ahead of
	// its observed one, which holds the request below until the enrollment is re-verified. A
	// cached copy from before the approval would show neither, and the request would be
	// refused, terminally, against the approvals it no longer has.
	var enrollment api.ExecutorEnrollment
	if err := r.Reader.Get(ctx, client.ObjectKey{Name: "cluster"}, &enrollment); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{RequeueAfter: reverifyInterval}, nil
		}
		return ctrl.Result{}, err
	}
	verification := VerifySelf(ctx, r.Reader, &enrollment, r.Self)
	// An unread lease is not a missing runner: retry, rather than refuse the request for good.
	if verification.RunnerErr != nil {
		return ctrl.Result{}, verification.RunnerErr
	}
	var instance *api.Instance
	if operation.Spec.Action != api.ActionInstall && verification.Ready && enrollment.Status.ObservedGeneration == enrollment.Generation {
		instance = &api.Instance{}
		if err := r.Reader.Get(ctx, client.ObjectKey{Name: operation.Spec.Instance}, instance); err != nil {
			if !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
			instance = nil
		}
	}
	verdict := Decide(DecideInput{Enrollment: &enrollment, Verification: verification, Operation: &operation, Instance: instance, Registry: verification.Registry})
	if !verdict.Write {
		return ctrl.Result{RequeueAfter: reverifyInterval}, nil
	}
	// The request above came from the cache, which can still show the request pending after a
	// decision has been written (the next reconcile is queued by that very write, or by an
	// enrollment event). Deciding again would attempt a second status write that can only
	// conflict, counted and logged as a refusal that happened twice. Confirm against the API
	// server that the request is still undecided before deciding it.
	var live api.InstanceOperation
	if err := r.Reader.Get(ctx, req.NamespacedName, &live); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if Terminal(live.Status.Phase) || live.Status.Phase == api.OperationRunning {
		return ctrl.Result{}, nil
	}
	now := metav1.Now()
	// A recorded input digest is kept whatever this verdict computed: the definition refuses a
	// status that drops or changes it, and the spec it was computed from cannot change.
	digest := verdict.InputDigest
	if operation.Status.InputDigest != "" {
		digest = operation.Status.InputDigest
	}
	operation.Status = api.InstanceOperationStatus{Phase: verdict.Phase, Reason: verdict.Reason, Message: verdict.Message, DecidedAt: &now, ObservedGeneration: operation.Generation, ExecutorProtocolVersion: CompiledProtocolVersion, InputDigest: digest}
	if Terminal(verdict.Phase) {
		meta.SetStatusCondition(&operation.Status.Conditions, metav1.Condition{
			Type: api.OperationConditionDecided, Status: metav1.ConditionTrue,
			Reason: verdict.Reason, Message: verdict.Message,
			ObservedGeneration: operation.Generation, LastTransitionTime: now,
		})
	}
	// A decision is counted once it is written: a write that conflicts or fails is retried and
	// counted then, so the counter is the verdicts the requests actually carry.
	result, written, err := writeStatus(ctx, r.Client, &operation)
	if written {
		decisions.WithLabelValues(string(verdict.Phase), verdict.Reason).Inc()
	}
	// An accepted request is looked at again until a runner takes it: an approval withdrawn, or a
	// runner gone, in between turns it into a refusal rather than leaving it to wait forever.
	if err == nil && !result.Requeue && !Terminal(verdict.Phase) {
		result.RequeueAfter = reverifyInterval
	}
	return result, err
}

func (r *OperationReconciler) enrollmentOperations(ctx context.Context, _ client.Object) []reconcile.Request {
	var operations api.InstanceOperationList
	if err := r.List(ctx, &operations); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "listing pending operations")
		return nil
	}
	requests := make([]reconcile.Request, 0, len(operations.Items))
	for _, op := range operations.Items {
		if !Terminal(op.Status.Phase) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKey{Name: op.Name}})
		}
	}
	return requests
}

func SetupExecutor(mgr ctrl.Manager, opts Options) error {
	if opts.Self.PodName == "" {
		opts.Self.PodName = os.Getenv("POD_NAME")
	}
	if opts.Self.PodNamespace == "" {
		opts.Self.PodNamespace = os.Getenv("POD_NAMESPACE")
	}
	enrollment := &EnrollmentReconciler{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Self: opts.Self}
	if err := ctrl.NewControllerManagedBy(mgr).Named("executor-enrollment").For(&api.ExecutorEnrollment{}).Complete(enrollment); err != nil {
		return err
	}
	operation := &OperationReconciler{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Self: opts.Self}
	return ctrl.NewControllerManagedBy(mgr).Named("executor-operation").For(&api.InstanceOperation{}).
		Watches(&api.ExecutorEnrollment{}, handler.EnqueueRequestsFromMapFunc(operation.enrollmentOperations)).Complete(operation)
}
