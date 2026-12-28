// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"testing"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestInstallDecidesWithoutInstance(t *testing.T) {
	for _, target := range []*api.Instance{nil, {ObjectMeta: metav1.ObjectMeta{UID: "unrelated"}}} {
		in := input()
		in.Operation.Spec.Action = api.ActionInstall
		in.Operation.Spec.Instance, in.Operation.Spec.InstanceUID = "", ""
		in.Instance = target
		if got := Decide(in); !got.Write || got.Reason != "NotExecutableInThisBuild" {
			t.Errorf("cluster Install: %+v", got)
		}
	}
}

type noInstanceReads struct {
	client.Client
	reads int
}

func (c *noInstanceReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*api.Instance); ok {
		c.reads++
		return fmtError("Instance lookup must not affect Install")
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func TestOperationTerminalConditionAndInstallLookup(t *testing.T) {
	for _, action := range []api.OperationAction{api.ActionInstall, api.ActionUpgrade, api.ActionBootstrap} {
		t.Run(string(action), func(t *testing.T) {
			in := input()
			in.Enrollment.Name, in.Operation.Name = "cluster", "request"
			in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
			in.Operation.Spec.Action = action
			in.Operation.Generation = 3
			if action == api.ActionBootstrap {
				in.Operation.Spec.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base"}
			}
			if action == api.ActionInstall {
				in.Operation.Spec.Instance, in.Operation.Spec.InstanceUID = "", ""
			}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
			scheme := runtime.NewScheme()
			_ = api.AddToScheme(scheme)
			_ = corev1.AddToScheme(scheme)
			_ = coordinationv1.AddToScheme(scheme)
			objects := []client.Object{in.Operation, in.Enrollment, pod}
			if action == api.ActionUpgrade {
				objects = append(objects, in.Instance)
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).WithObjects(objects...).Build()
			// Install must read no Instance through either client: the target is read past the
			// cache, through Reader.
			var used, reader client.Client = c, c
			guard := &noInstanceReads{Client: c}
			if action == api.ActionInstall {
				used, reader = guard, guard
			}
			r := &OperationReconciler{Client: used, Reader: reader, Self: SelfIdentity{"self", "executor"}}
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}}); err != nil {
				t.Fatal(err)
			}
			if guard.reads != 0 {
				t.Errorf("Install read Instance %d times", guard.reads)
			}
			var got api.InstanceOperation
			if err := c.Get(t.Context(), client.ObjectKey{Name: "request"}, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Reason != "NotExecutableInThisBuild" {
				t.Fatalf("verdict: %+v", got.Status)
			}
			// Only a Bootstrap carries a block; its digest is recorded beside the verdict.
			if want := ""; action == api.ActionBootstrap {
				if got.Status.InputDigest != in.Operation.Spec.Bootstrap.Digest() {
					t.Fatalf("inputDigest = %q", got.Status.InputDigest)
				}
			} else if got.Status.InputDigest != want {
				t.Fatalf("inputDigest on %s: %q", action, got.Status.InputDigest)
			}
			raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&got)
			if err != nil {
				t.Fatal(err)
			}
			conditions, _, _ := unstructured.NestedSlice(raw, "status", "conditions")
			if len(conditions) != 1 {
				t.Fatalf("wanted one Decided condition: %+v", raw["status"])
			}
			condition := conditions[0].(map[string]interface{})
			if condition["type"] != "Decided" || condition["status"] != "True" || condition["reason"] != got.Status.Reason || condition["observedGeneration"] != got.Generation || condition["lastTransitionTime"] == "" {
				t.Errorf("condition: %+v", condition)
			}
		})
	}
}

// An approval written just before a request is not lost to a stale cache: the enrollment is
// read past the cache, so its generation, moved ahead by the approval, holds the request until
// the enrollment is re-verified, instead of the request being refused terminally against the
// approvals the cached copy still had.
func TestARequestRightAfterAnApprovalIsHeldNotRefused(t *testing.T) {
	in := input()
	in.Enrollment.Name, in.Operation.Name = "cluster", "request"
	in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
	in.Operation.Spec.Release = "v1.17.0"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	// The cache: the enrollment as verified, before v1.17.0 was approved.
	cache := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).
		WithObjects(in.Operation, in.Enrollment.DeepCopy(), in.Instance, pod.DeepCopy()).Build()
	// The API server: the approval is stored and the enrollment not yet re-verified.
	approved := in.Enrollment.DeepCopy()
	approved.Generation = in.Enrollment.Generation + 1
	approved.Spec.ApprovedReleases = append(approved.Spec.ApprovedReleases, approval("v1.17.0"))
	server := fake.NewClientBuilder().WithScheme(scheme).WithObjects(approved, pod).Build()

	r := &OperationReconciler{Client: cache, Reader: server, Self: SelfIdentity{"self", "executor"}}
	result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}})
	if err != nil {
		t.Fatal(err)
	}
	var got api.InstanceOperation
	if err := cache.Get(t.Context(), client.ObjectKey{Name: "request"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "" || result.RequeueAfter <= 0 {
		t.Fatalf("decided against a stale enrollment: %+v (requeue %v)", got.Status, result.RequeueAfter)
	}
}

// A Bootstrap that recorded its input digest while accepted keeps it when a later verdict replaces
// its status, here the target Instance appearing: the definition refuses a status that drops it,
// so a writer that forgot it would strand the request.
func TestALaterVerdictKeepsTheRecordedInputDigest(t *testing.T) {
	in := input()
	in.Enrollment.Name, in.Operation.Name = "cluster", "request"
	in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
	in.Operation.Spec.Action, in.Operation.Spec.InstanceUID = api.ActionBootstrap, ""
	in.Operation.Spec.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base"}
	recorded := in.Operation.Spec.Bootstrap.Digest()
	in.Operation.Status = api.InstanceOperationStatus{Phase: api.OperationPending, Reason: "Accepted", InputDigest: recorded}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).WithObjects(in.Operation, in.Enrollment, pod, in.Instance).Build()
	r := &OperationReconciler{Client: c, Reader: c, Self: SelfIdentity{"self", "executor"}}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}}); err != nil {
		t.Fatal(err)
	}
	var got api.InstanceOperation
	if err := c.Get(t.Context(), client.ObjectKey{Name: "request"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Reason != "InstanceExists" || got.Status.InputDigest != recorded {
		t.Fatalf("status: %+v", got.Status)
	}
}
