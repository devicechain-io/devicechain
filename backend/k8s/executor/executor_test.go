// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// approval is a well-formed approval of release.
func approval(release string) api.ApprovedRelease {
	d := "sha256:" + strings.Repeat("a", 64)
	return api.ApprovedRelease{Release: release, ChartDigest: d, Images: []api.ApprovedImage{{Name: "operator", Digest: d}, {Name: "user-management", Digest: d}}}
}

// malformed returns input's v1.16.0 approval changed by edit.
func malformed(edit func(*api.ApprovedRelease)) func(*DecideInput) {
	return func(i *DecideInput) { edit(&i.Enrollment.Spec.ApprovedReleases[1]) }
}

func input() DecideInput {
	return DecideInput{
		Enrollment: &api.ExecutorEnrollment{ObjectMeta: metav1.ObjectMeta{UID: "enrollment", Generation: 2},
			Spec:   api.ExecutorEnrollmentSpec{ApprovedReleases: []api.ApprovedRelease{approval("v1.15.0"), approval("v1.16.0")}},
			Status: api.ExecutorEnrollmentStatus{ObservedGeneration: 2}},
		Verification: Verification{Ready: true},
		Operation:    &api.InstanceOperation{Spec: api.InstanceOperationSpec{Instance: "prod", InstanceUID: "target", EnrollmentUID: "enrollment", Action: api.ActionUpgrade, ProtocolVersion: 2, Release: "v1.16.0"}},
		Instance:     &api.Instance{ObjectMeta: metav1.ObjectMeta{Name: "prod", UID: "target"}},
		Registry:     Registry{},
	}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		name         string
		change       func(*DecideInput)
		phase        api.OperationPhase
		reason, skip string
	}{
		{"preview", func(*DecideInput) {}, api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"new protocol", func(i *DecideInput) { i.Operation.Spec.ProtocolVersion = 3 }, "", "", "protocol"},
		{"protocol 1 operation", func(i *DecideInput) { i.Operation.Spec.ProtocolVersion = 1 }, api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"no release", func(i *DecideInput) { i.Operation.Spec.Release = "" }, api.OperationRefused, "ReleaseNotAllowed", ""},
		{"protocol 1 operation without release", func(i *DecideInput) { i.Operation.Spec.ProtocolVersion = 1; i.Operation.Spec.Release = "" },
			api.OperationRefused, "ReleaseNotAllowed", ""},
		{"unapproved release", func(i *DecideInput) { i.Operation.Spec.Release = "v1.17.0" }, api.OperationRefused, "ReleaseNotAllowed", ""},
		{"no approvals", func(i *DecideInput) { i.Enrollment.Spec.ApprovedReleases = nil }, api.OperationRefused, "ReleaseNotAllowed", ""},
		{"approval without chart digest", malformed(func(a *api.ApprovedRelease) { a.ChartDigest = "" }), api.OperationRefused, "ReleaseNotAllowed", ""},
		{"approval with chart by tag", malformed(func(a *api.ApprovedRelease) { a.ChartDigest = "1.16.0" }), api.OperationRefused, "ReleaseNotAllowed", ""},
		{"approval with upper-case digest", malformed(func(a *api.ApprovedRelease) { a.ChartDigest = "sha256:" + strings.Repeat("A", 64) }), api.OperationRefused, "ReleaseNotAllowed", ""},
		{"approval without images", malformed(func(a *api.ApprovedRelease) { a.Images = nil }), api.OperationRefused, "ReleaseNotAllowed", ""},
		{"approval with image by tag", malformed(func(a *api.ApprovedRelease) { a.Images[1].Digest = "v1.16.0" }), api.OperationRefused, "ReleaseNotAllowed", ""},
		{"approval with unnamed image", malformed(func(a *api.ApprovedRelease) { a.Images[0].Name = "" }), api.OperationRefused, "ReleaseNotAllowed", ""},
		{"approval naming an image twice", malformed(func(a *api.ApprovedRelease) { a.Images[1].Name = a.Images[0].Name }), api.OperationRefused, "ReleaseNotAllowed", ""},
		{"another release's approval malformed", func(i *DecideInput) { i.Enrollment.Spec.ApprovedReleases[0].ChartDigest = "" }, api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"imageVersion names another release", func(i *DecideInput) { i.Operation.Spec.ImageVersion = "v1.15.0" }, api.OperationRefused, "ReleaseNotAllowed", ""},
		{"imageVersion names the release", func(i *DecideInput) { i.Operation.Spec.ImageVersion = "v1.16.0" }, api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"bootstrap unapproved", func(i *DecideInput) {
			i.Operation.Spec.Action = api.ActionBootstrap
			i.Instance = nil
			i.Operation.Spec.Release = "v1.17.0"
		}, api.OperationRefused, "ReleaseNotAllowed", ""},
		{"stale target before release", func(i *DecideInput) { i.Operation.Spec.InstanceUID = "old"; i.Operation.Spec.Release = "" },
			api.OperationRefused, "StaleTarget", ""},
		{"runner unapproved", func(i *DecideInput) {
			i.Registry = Registry{api.ActionUpgrade: func(context.Context, *api.InstanceOperation) error { return nil }}
			i.Operation.Spec.Release = "v1.17.0"
		}, api.OperationRefused, "ReleaseNotAllowed", ""},
		{"unknown action", func(i *DecideInput) { i.Operation.Spec.Action = "Future" }, "", "", "action"},
		{"no enrollment", func(i *DecideInput) { i.Enrollment = nil }, "", "", ""},
		{"unverified", func(i *DecideInput) { i.Verification.Ready = false }, "", "", ""},
		{"old observation", func(i *DecideInput) { i.Enrollment.Status.ObservedGeneration = 1 }, "", "", ""},
		{"stale enrollment", func(i *DecideInput) { i.Operation.Spec.EnrollmentUID = "old" }, api.OperationRefused, "StaleEnrollment", ""},
		{"missing target", func(i *DecideInput) { i.Instance = nil }, api.OperationRefused, "InstanceNotFound", ""},
		{"stale target", func(i *DecideInput) { i.Operation.Spec.InstanceUID = "old" }, api.OperationRefused, "StaleTarget", ""},
		{"bootstrap exists", func(i *DecideInput) { i.Operation.Spec.Action = api.ActionBootstrap }, api.OperationRefused, "InstanceExists", ""},
		{"bootstrap absent", func(i *DecideInput) { i.Operation.Spec.Action = api.ActionBootstrap; i.Instance = nil }, api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"runner", func(i *DecideInput) {
			i.Registry = Registry{api.ActionUpgrade: func(context.Context, *api.InstanceOperation) error { return nil }}
		}, api.OperationRunning, "Executable", ""},
	}
	for _, terminal := range []api.OperationPhase{api.OperationRefused, api.OperationSucceeded, api.OperationFailed} {
		phase := terminal
		cases = append(cases, struct {
			name         string
			change       func(*DecideInput)
			phase        api.OperationPhase
			reason, skip string
		}{"terminal " + string(phase), func(i *DecideInput) { i.Operation.Status.Phase = phase }, "", "", ""})
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			in := input()
			tt.change(&in)
			before := in.Operation.DeepCopy()
			got := Decide(in)
			if got.Phase != tt.phase || got.Reason != tt.reason || got.SkippedReason != tt.skip || got.Write != (tt.phase != "") {
				t.Fatalf("verdict=%+v", got)
			}
			if !reflect.DeepEqual(before, in.Operation) {
				t.Fatal("Decide mutated input")
			}
			if got.Reason == "NotExecutableInThisBuild" && (!strings.Contains(got.Message, "Preview") || !strings.Contains(got.Message, "release notes")) {
				t.Fatal(got.Message)
			}
		})
	}
	// Every recognised verb reaches the inert registry, including Install and Teardown.
	for _, action := range []api.OperationAction{api.ActionInstall, api.ActionBootstrap, api.ActionUpgrade, api.ActionTeardown} {
		in := input()
		in.Operation.Spec.Action = action
		if action == api.ActionBootstrap {
			in.Instance = nil
		}
		if got := Decide(in); got.Reason != "NotExecutableInThisBuild" {
			t.Fatalf("%s: %+v", action, got)
		}
		// Only Bootstrap and Upgrade deploy a release; Install and Teardown are not gated on one.
		in.Operation.Spec.Release = ""
		want := "NotExecutableInThisBuild"
		if action == api.ActionBootstrap || action == api.ActionUpgrade {
			want = "ReleaseNotAllowed"
		}
		if got := Decide(in); got.Reason != want {
			t.Fatalf("%s without a release: %+v", action, got)
		}
	}
	// A missing release is refused as missing, not as an unapproved empty release.
	in := input()
	in.Operation.Spec.Release = ""
	if got := Decide(in); !strings.Contains(got.Message, "spec.release") {
		t.Fatalf("missing-release message: %q", got.Message)
	}
	// The refusal names the remedy.
	in = input()
	in.Operation.Spec.Release = "v1.17.0"
	if got := Decide(in); !strings.Contains(got.Message, "v1.17.0") || !strings.Contains(got.Message, "dcctl executor releases allow") {
		t.Fatalf("refusal message: %q", got.Message)
	}
}

func TestVerifySelf(t *testing.T) {
	image := "registry/operator@sha256:" + strings.Repeat("a", 64)
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "self", Namespace: "executor"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "manager", Image: image}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "manager", ImageID: "containerd://different-platform-digest"}}}}
	cases := []struct {
		name     string
		image    string
		protocol int32
		identity SelfIdentity
		missing  bool
		reason   string
	}{
		{"spec match", image, 2, SelfIdentity{"self", "executor"}, false, "Enrolled"},
		{"protocol 1 enrollment", image, 1, SelfIdentity{"self", "executor"}, false, "Enrolled"},
		{"spec mismatch", image + "b", 2, SelfIdentity{"self", "executor"}, false, "ImageMismatch"},
		{"future protocol", image, 3, SelfIdentity{"self", "executor"}, false, "ProtocolUnsupported"},
		{"missing env", image, 1, SelfIdentity{}, false, "NotObserved"},
		{"missing pod", image, 1, SelfIdentity{"self", "executor"}, true, "NotObserved"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(scheme)
			if !tt.missing {
				b = b.WithObjects(pod)
			}
			enrollment := &api.ExecutorEnrollment{Spec: api.ExecutorEnrollmentSpec{ExecutorImage: tt.image, ProtocolVersion: tt.protocol}, Status: api.ExecutorEnrollmentStatus{Capability: &api.ExecutorCapability{ProtocolVersion: 1, ExecutableActions: []api.OperationAction{api.ActionUpgrade}}}}
			got := VerifySelf(context.Background(), b.Build(), enrollment, tt.identity)
			if got.Reason != tt.reason || got.Ready != (tt.reason == "Enrolled") {
				t.Fatalf("%+v", got)
			}
			if !got.Ready && got.Capability != nil {
				t.Fatal("capability not cleared")
			}
			if got.Ready && (got.ObservedImage != image || got.ObservedImageID != pod.Status.ContainerStatuses[0].ImageID || got.Capability == nil || got.Capability.ProtocolVersion != 2 || got.Capability.ExecutableActions == nil || len(got.Capability.ExecutableActions) != 0) {
				t.Fatalf("%+v", got)
			}
		})
	}
	empty := pod.DeepCopy()
	empty.Status.ContainerStatuses = nil
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(empty).Build()
	if got := VerifySelf(context.Background(), c, &api.ExecutorEnrollment{Spec: api.ExecutorEnrollmentSpec{ExecutorImage: image, ProtocolVersion: 1}}, SelfIdentity{"self", "executor"}); got.Reason != "NotObserved" {
		t.Fatalf("empty runtime status: %+v", got)
	}
}

func TestExecutableActionsNeedARolledFoundation(t *testing.T) {
	if len(executable) == 0 {
		if got := ExecutableActions(); got == nil || len(got) != 0 {
			t.Fatalf("empty registry capability=%v", got)
		}
		return
	}
	if err := requireRolledFoundation(executable, os.Getenv("DC_BASELINE_TAG"), os.Getenv("DC_UPGRADE_TAG"), gitOutput); err != nil {
		t.Fatal(err)
	}
}

func TestRolledFoundationResolutionFailures(t *testing.T) {
	registry := Registry{api.ActionUpgrade: nil}
	for _, baseline := range []string{"", "v1.8.2"} {
		if err := requireRolledFoundation(registry, baseline, "v1.9.0", func(...string) ([]byte, error) { return nil, fmtError("no git") }); err == nil {
			t.Fatal("accepted unavailable baseline")
		}
	}
	if err := requireRolledFoundation(registry, "", "v1.0.0", func(...string) ([]byte, error) { return []byte("v1.0.0\nv1.1.0\nv0.9.0-rc.1"), nil }); err == nil {
		t.Fatal("accepted missing earlier stable tag")
	}
	if err := requireRolledFoundation(Registry{}, "", "", func(...string) ([]byte, error) { t.Fatal("empty registry consulted git"); return nil, nil }); err != nil {
		t.Fatal(err)
	}
}

type fmtError string

func (e fmtError) Error() string { return string(e) }
