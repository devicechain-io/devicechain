// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"testing"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	dto "github.com/prometheus/client_model/go"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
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
