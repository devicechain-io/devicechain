// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func withRunner(edit func(*DecideInput)) DecideInput {
	in := input()
	runner := &Runner{Release: "v1.16.0"}
	in.Registry = Registry{api.ActionUpgrade: runner, api.ActionAreaChange: runner}
	if edit != nil {
		edit(&in)
	}
	return in
}

func areaChange(c api.AreaChangeInput) func(*DecideInput) {
	return func(i *DecideInput) {
		i.Operation.Spec.Action, i.Operation.Spec.AreaChange = api.ActionAreaChange, &c
	}
}

func TestDecideWithARunner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edit   func(*DecideInput)
		phase  api.OperationPhase
		reason string
	}{
		{"accepted", nil, api.OperationPending, "Accepted"},
		{"not managed", func(i *DecideInput) { i.Enrollment.Spec.ManagedInstances = nil }, api.OperationRefused, "NotManaged"},
		{"another instance managed", func(i *DecideInput) { i.Enrollment.Spec.ManagedInstances[0].Name = "other" }, api.OperationRefused, "NotManaged"},
		{"an earlier instance of the name managed", func(i *DecideInput) { i.Enrollment.Spec.ManagedInstances[0].InstanceUID = "old" }, api.OperationRefused, "NotManaged"},
		{"runner of another release", func(i *DecideInput) { i.Registry[api.ActionUpgrade] = &Runner{Release: "v1.15.0"} }, api.OperationRefused, "RunnerReleaseMismatch"},
		{"no runner", func(i *DecideInput) { i.Registry = registryOf(nil) }, api.OperationRefused, "NotExecutableInThisBuild"},
		{"already accepted", func(i *DecideInput) {
			i.Operation.Status = api.InstanceOperationStatus{Phase: api.OperationPending, Reason: "Accepted"}
		}, "", ""},
		{"accepted, then withdrawn", func(i *DecideInput) {
			i.Operation.Status = api.InstanceOperationStatus{Phase: api.OperationPending, Reason: "Accepted"}
			i.Enrollment.Spec.ManagedInstances = nil
		}, api.OperationRefused, "NotManaged"},
		{"running, then withdrawn", func(i *DecideInput) {
			i.Operation.Status.Phase = api.OperationRunning
			i.Enrollment.Spec.ManagedInstances = nil
		}, "", ""},
		{"area enabled", areaChange(api.AreaChangeInput{Enable: []api.AreaName{"mcp"}}), api.OperationPending, "Accepted"},
		{"area disabled", areaChange(api.AreaChangeInput{Disable: "mcp"}), api.OperationPending, "Accepted"},
		{"area change without its block", func(i *DecideInput) { i.Operation.Spec.Action = api.ActionAreaChange }, api.OperationRefused, "AreaChangeInvalid"},
		{"area block on an upgrade", func(i *DecideInput) {
			i.Operation.Spec.AreaChange = &api.AreaChangeInput{Disable: "mcp"}
		}, api.OperationRefused, "AreaChangeInvalid"},
		{"both directions", areaChange(api.AreaChangeInput{Enable: []api.AreaName{"mcp"}, Disable: "automation"}), api.OperationRefused, "AreaChangeInvalid"},
		{"neither direction", areaChange(api.AreaChangeInput{}), api.OperationRefused, "AreaChangeInvalid"},
		{"unknown area", areaChange(api.AreaChangeInput{Enable: []api.AreaName{"teleport"}}), api.OperationRefused, "AreaChangeInvalid"},
		{"unknown area disabled", areaChange(api.AreaChangeInput{Disable: "teleport"}), api.OperationRefused, "AreaChangeInvalid"},
		{"area named twice", areaChange(api.AreaChangeInput{Enable: []api.AreaName{"mcp", "mcp"}}), api.OperationRefused, "AreaChangeInvalid"},
		{"area without an approved image", func(i *DecideInput) {
			withoutImage("mcp")(i)
			areaChange(api.AreaChangeInput{Enable: []api.AreaName{"mcp"}})(i)
		}, api.OperationRefused, "AreaChangeInvalid"},
		{"area change without a release", func(i *DecideInput) {
			areaChange(api.AreaChangeInput{Disable: "mcp"})(i)
			i.Operation.Spec.Release = ""
		}, api.OperationRefused, "ReleaseNotAllowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Decide(withRunner(tc.edit))
			if got.Phase != tc.phase || got.Reason != tc.reason || got.Write != (tc.phase != "") {
				t.Fatalf("got %+v, want %s/%s", got, tc.phase, tc.reason)
			}
		})
	}
}

func runnerLease(edit func(*coordinationv1.Lease)) *coordinationv1.Lease {
	holder, seconds, now := "machine", int32(180), metav1.NowMicro()
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: api.ExecutorRunnerLease, Namespace: "executor", Annotations: map[string]string{api.ExecutorRunnerReleaseAnnotation: "v1.16.0"}},
		Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder, LeaseDurationSeconds: &seconds, RenewTime: &now},
	}
	if edit != nil {
		edit(lease)
	}
	return lease
}

func TestOnlyALiveRunnerIsAdvertised(t *testing.T) {
	image := "registry/operator@sha256:pin"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: image}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
	enrollment := &api.ExecutorEnrollment{Spec: api.ExecutorEnrollmentSpec{ExecutorImage: image, ProtocolVersion: 2}}
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	empty := ""
	for _, tc := range []struct {
		name  string
		lease *coordinationv1.Lease
		want  []api.OperationAction
	}{
		{"none", nil, []api.OperationAction{}},
		{"live", runnerLease(nil), []api.OperationAction{api.ActionAreaChange, api.ActionUpgrade}},
		{"expired", runnerLease(func(l *coordinationv1.Lease) {
			old := metav1.NewMicroTime(time.Now().Add(-181 * time.Second))
			l.Spec.RenewTime = &old
		}), []api.OperationAction{}},
		{"released", runnerLease(func(l *coordinationv1.Lease) { l.Spec.HolderIdentity = &empty }), []api.OperationAction{}},
		{"names no release", runnerLease(func(l *coordinationv1.Lease) { l.Annotations = nil }), []api.OperationAction{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects := []client.Object{pod.DeepCopy()}
			if tc.lease != nil {
				objects = append(objects, tc.lease)
			}
			got := VerifySelf(t.Context(), fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build(), enrollment, SelfIdentity{"self", "executor"})
			if !got.Ready || got.RunnerErr != nil || !reflect.DeepEqual(got.Capability.ExecutableActions, tc.want) {
				t.Fatalf("got %+v capability %+v, want %v", got, got.Capability, tc.want)
			}
		})
	}
}

// A lease that could not be read must not become a terminal refusal.
func TestAnUnreadRunnerLeaseRefusesNothing(t *testing.T) {
	in := input()
	in.Enrollment.Name, in.Operation.Name = "cluster", "request"
	in.Enrollment.Spec.ExecutorImage = "registry/operator@sha256:pin"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: in.Enrollment.Spec.ExecutorImage}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "runtime"}}}}
	scheme := runtime.NewScheme()
	_ = api.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	refused := errors.New("lease read failed")
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.InstanceOperation{}).WithObjects(in.Operation, in.Enrollment, in.Instance, pod).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*coordinationv1.Lease); ok {
				return refused
			}
			return c.Get(ctx, key, obj, opts...)
		}}).Build()
	r := &OperationReconciler{Client: c, Reader: c, Self: SelfIdentity{"self", "executor"}}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Name: "request"}}); !errors.Is(err, refused) {
		t.Fatalf("err = %v", err)
	}
	var got api.InstanceOperation
	if err := c.Get(t.Context(), client.ObjectKey{Name: "request"}, &got); err != nil || got.Status.Phase != "" {
		t.Fatalf("decided: %+v %v", got.Status, err)
	}
}
