// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"testing"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// A stale Ready condition is deliberately insufficient without a fresh Pod read.
func TestOperationReconcileNeverTrustsCachedReady(t *testing.T) {
	in := input()
	in.Enrollment.Name = "cluster"
	in.Operation.Name = "request"
	in.Enrollment.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}, &api.ExecutorEnrollment{}).WithObjects(in.Operation, in.Enrollment, in.Instance).Build()
	r := &OperationReconciler{Client: c, Reader: c, Self: SelfIdentity{}}
	result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKey{Name: in.Operation.Name}})
	if err != nil {
		t.Fatal(err)
	}
	var op api.InstanceOperation
	if err := c.Get(context.Background(), client.ObjectKey{Name: in.Operation.Name}, &op); err != nil {
		t.Fatal(err)
	}
	if op.Status.Phase != "" {
		t.Fatalf("unverified write: %+v", op.Status)
	}
	if result.RequeueAfter <= 0 {
		t.Fatal("pending request never reverified")
	}
}
func TestTerminalOperationNeverRequeues(t *testing.T) {
	in := input()
	in.Operation.Name = "terminal"
	in.Operation.Status.Phase = api.OperationRefused
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).WithObjects(in.Operation).Build()
	r := &OperationReconciler{Client: c}
	result, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "terminal"}})
	if err != nil || result.RequeueAfter != 0 || result.Requeue {
		t.Fatalf("terminal retry: %+v %v", result, err)
	}
}

// A decision already written is not decided again from a cache that has not seen it yet: the
// reconcile queued by the write itself, or by an enrollment event, reads the request as still
// pending, and a second status write could only conflict, counted as a second refusal.
func TestADecisionAlreadyWrittenIsNotDecidedAgainFromAStaleCache(t *testing.T) {
	in := input()
	in.Enrollment.Name, in.Operation.Name = "cluster", "request"
	in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	decided := in.Operation.DeepCopy()
	decided.Status = api.InstanceOperationStatus{Phase: api.OperationRefused, Reason: "NotExecutableInThisBuild"}
	// The cache still holds the request as first created; the API server holds the decision.
	cache := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).
		WithObjects(in.Operation, in.Enrollment.DeepCopy(), pod.DeepCopy(), in.Instance).Build()
	server := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).
		WithObjects(decided, in.Enrollment.DeepCopy(), pod.DeepCopy(), in.Instance).Build()

	attempts := func() float64 {
		var n float64
		for _, result := range []string{"success", "conflict", "error"} {
			var m dto.Metric
			if err := statusWrites.WithLabelValues("InstanceOperation", result).Write(&m); err != nil {
				t.Fatal(err)
			}
			n += m.GetCounter().GetValue()
		}
		return n
	}
	before := attempts()
	r := &OperationReconciler{Client: cache, Reader: server, Self: SelfIdentity{"self", "executor"}}
	for range 2 {
		result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}})
		if err != nil || result.Requeue || result.RequeueAfter != 0 {
			t.Fatalf("reconcile: %+v %v", result, err)
		}
	}
	if got := attempts() - before; got != 0 {
		t.Fatalf("a decided request was written again %v time(s)", got)
	}
}

// The target Instance is read past the cache too: a cache that still holds an Instance deleted
// and re-created under the same name, or that has not yet seen one just created, would decide
// the request against an Instance that is no longer, or not yet, the one the API server holds.
func TestTheTargetInstanceIsReadFromTheAPIServer(t *testing.T) {
	for _, tc := range []struct {
		name         string
		action       api.OperationAction
		cached, live *api.Instance
		reason       string
	}{
		{"replaced under the same name", api.ActionUpgrade,
			&api.Instance{ObjectMeta: metav1.ObjectMeta{Name: "prod", UID: "target"}},
			&api.Instance{ObjectMeta: metav1.ObjectMeta{Name: "prod", UID: "replacement"}}, "StaleTarget"},
		{"created after the cache last synced", api.ActionBootstrap, nil,
			&api.Instance{ObjectMeta: metav1.ObjectMeta{Name: "prod", UID: "new"}}, "InstanceExists"},
		{"deleted after the cache last synced", api.ActionUpgrade,
			&api.Instance{ObjectMeta: metav1.ObjectMeta{Name: "prod", UID: "target"}}, nil, "InstanceNotFound"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := input()
			in.Enrollment.Name, in.Operation.Name = "cluster", "request"
			in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
			in.Operation.Spec.Action = tc.action
			if tc.action == api.ActionBootstrap {
				in.Operation.Spec.InstanceUID = ""
				in.Operation.Spec.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base"}
			}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
			scheme := runtime.NewScheme()
			_ = api.AddToScheme(scheme)
			_ = corev1.AddToScheme(scheme)
			_ = coordinationv1.AddToScheme(scheme)
			cachedObjs := []client.Object{in.Operation, in.Enrollment.DeepCopy(), pod.DeepCopy()}
			if tc.cached != nil {
				cachedObjs = append(cachedObjs, tc.cached)
			}
			liveObjs := []client.Object{in.Operation.DeepCopy(), in.Enrollment.DeepCopy(), pod.DeepCopy()}
			if tc.live != nil {
				liveObjs = append(liveObjs, tc.live)
			}
			cache := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).WithObjects(cachedObjs...).Build()
			server := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).WithObjects(liveObjs...).Build()
			r := &OperationReconciler{Client: cache, Reader: server, Self: SelfIdentity{"self", "executor"}}
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}}); err != nil {
				t.Fatal(err)
			}
			var got api.InstanceOperation
			if err := cache.Get(t.Context(), client.ObjectKey{Name: "request"}, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Phase != api.OperationRefused || got.Status.Reason != tc.reason {
				t.Fatalf("decided against the cached Instance: %+v, want Refused %s", got.Status, tc.reason)
			}
		})
	}
}

// A read error on the target Instance is not an absence. Only NotFound is a verdict
// about the Instance; Forbidden (or any other failure) must surface and leave the request
// undecided to be retried, not become a terminal "no such Instance" refusal.
func TestATargetInstanceReadErrorIsNotAnAbsenceVerdict(t *testing.T) {
	in := input()
	in.Enrollment.Name, in.Operation.Name = "cluster", "request"
	in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
	in.Operation.Spec.Action = api.ActionUpgrade
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	instance := &api.Instance{ObjectMeta: metav1.ObjectMeta{Name: "prod", UID: "target"}}
	cache := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).WithObjects(in.Operation, in.Enrollment.DeepCopy(), pod.DeepCopy()).Build()
	server := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).
		WithObjects(in.Operation.DeepCopy(), in.Enrollment.DeepCopy(), pod.DeepCopy(), instance).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*api.Instance); ok {
				return apierrors.NewForbidden(schema.GroupResource{Group: "devicechain.io", Resource: "instances"}, key.Name, nil)
			}
			return c.Get(ctx, key, obj, opts...)
		}}).Build()
	r := &OperationReconciler{Client: cache, Reader: server, Self: SelfIdentity{"self", "executor"}}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}}); !apierrors.IsForbidden(err) {
		t.Fatalf("a Forbidden read of the target was %v, want it returned", err)
	}
	var got api.InstanceOperation
	if err := cache.Get(t.Context(), client.ObjectKey{Name: "request"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "" {
		t.Fatalf("a failed read decided the request: %+v", got.Status)
	}
}

// A decision is counted when it is written, not when it is computed: a status write that
// conflicts is retried, and counting before the write would count the one verdict twice.
func TestADecisionIsCountedOnlyWhenWritten(t *testing.T) {
	in := input()
	in.Enrollment.Name, in.Operation.Name = "cluster", "request"
	in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	total := func() float64 {
		ch := make(chan prometheus.Metric, 64)
		decisions.Collect(ch)
		close(ch)
		var n float64
		for m := range ch {
			var d dto.Metric
			if err := m.Write(&d); err != nil {
				t.Fatal(err)
			}
			n += d.GetCounter().GetValue()
		}
		return n
	}
	conflicting := true
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).
		WithObjects(in.Operation, in.Enrollment.DeepCopy(), pod.DeepCopy(), in.Instance).
		WithInterceptorFuncs(interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if conflicting {
				return apierrors.NewConflict(schema.GroupResource{Group: "devicechain.io", Resource: "instanceoperations"}, obj.GetName(), nil)
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}}).Build()
	r := &OperationReconciler{Client: c, Reader: c, Self: SelfIdentity{"self", "executor"}}
	before := total()
	result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}})
	if err != nil || !result.Requeue {
		t.Fatalf("a conflicting write is retried: %+v %v", result, err)
	}
	if got := total() - before; got != 0 {
		t.Fatalf("a decision whose write conflicted was counted %v time(s)", got)
	}
	conflicting = false
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}}); err != nil {
		t.Fatal(err)
	}
	if got := total() - before; got != 1 {
		t.Fatalf("the written decision was counted %v time(s), want 1", got)
	}
}
