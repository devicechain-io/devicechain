// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// approval is a well-formed approval of release that, like a released dcctl's, names an image for
// the operator, the console and every functional area of the full profile.
func approval(release string) api.ApprovedRelease {
	d := "sha256:" + strings.Repeat("a", 64)
	images := []api.ApprovedImage{{Name: "operator", Digest: d}, {Name: "frontend", Digest: d}}
	areas, err := functionalarea.ResolveProfileAreas("full", nil)
	if err != nil {
		panic(err)
	}
	for _, area := range areas {
		images = append(images, api.ApprovedImage{Name: area, Digest: d})
	}
	return api.ApprovedRelease{Release: release, ChartDigest: d, Images: images}
}

// withoutImage removes the named image from input's v1.16.0 approval.
func withoutImage(name string) func(*DecideInput) {
	return func(i *DecideInput) {
		a := &i.Enrollment.Spec.ApprovedReleases[1]
		a.Images = slices.DeleteFunc(a.Images, func(image api.ApprovedImage) bool { return image.Name == name })
	}
}

// bootstrapRunner is a registry that would execute a Bootstrap.
var bootstrapRunner = Registry{api.ActionBootstrap: func(context.Context, *api.InstanceOperation) error { return nil }}

// bootstrapping turns input's request into a Bootstrap of a new instance with a valid block
// (default profile, base size), then applies edit to its spec.
func bootstrapping(edit func(*api.InstanceOperationSpec)) func(*DecideInput) {
	return func(i *DecideInput) {
		i.Operation.Spec.Action = api.ActionBootstrap
		i.Operation.Spec.InstanceUID = ""
		i.Operation.Spec.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base"}
		i.Instance = nil
		if edit != nil {
			edit(&i.Operation.Spec)
		}
	}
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
		{"bootstrap absent", bootstrapping(nil), api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"bootstrap without its block", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap = nil }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap unknown profile", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.Profile = "everything" }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap empty profile", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.Profile = "" }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap unknown size", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.Size = "huge" }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap empty size", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.Size = "" }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap unknown area", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"teleport"} }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap known extra area", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"mcp"} }), api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"bootstrap digest stated", bootstrapping(func(o *api.InstanceOperationSpec) { o.BootstrapDigest = o.Bootstrap.Digest() }), api.OperationRefused, "NotExecutableInThisBuild", ""},
		{"bootstrap digest of other choices", bootstrapping(func(o *api.InstanceOperationSpec) {
			o.BootstrapDigest = api.BootstrapInput{Profile: "full", Size: "base"}.Digest()
		}), api.OperationRefused, "BootstrapDigestMismatch", ""},
		{"bootstrap unapproved and without its block", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap = nil; o.Release = "v1.17.0" }),
			api.OperationRefused, "ReleaseNotAllowed", ""},
		{"bootstrap block refused before the registry", func(i *DecideInput) {
			bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.Size = "huge" })(i)
			i.Registry = Registry{api.ActionBootstrap: func(context.Context, *api.InstanceOperation) error { return nil }}
		}, api.OperationRefused, "BootstrapInputInvalid", ""},
		{"runner", func(i *DecideInput) {
			i.Registry = Registry{api.ActionUpgrade: func(context.Context, *api.InstanceOperation) error { return nil }}
		}, api.OperationRunning, "Executable", ""},
		// A Bootstrap reaches a runner only with a block it accepted, and records its digest.
		{"bootstrap runner", func(i *DecideInput) {
			bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"mcp"} })(i)
			i.Registry = bootstrapRunner
		}, api.OperationRunning, "Executable", ""},
		{"bootstrap digest mismatch before the runner", func(i *DecideInput) {
			bootstrapping(func(o *api.InstanceOperationSpec) {
				o.BootstrapDigest = api.BootstrapInput{Profile: "full", Size: "base"}.Digest()
			})(i)
			i.Registry = bootstrapRunner
		}, api.OperationRefused, "BootstrapDigestMismatch", ""},
		{"bootstrap unmet hard dependency", bootstrapping(func(o *api.InstanceOperationSpec) {
			o.Bootstrap.Profile = "telemetry"
			o.Bootstrap.ExtraAreas = []api.AreaName{"outbound-connectors"}
		}), api.OperationRefused, "BootstrapInputInvalid", ""},
		// The areas a block deploys are the approved release's: an extra area, or one its
		// profile brings, that the release published no image for is refused, also with a runner.
		{"bootstrap extra area the release did not publish", func(i *DecideInput) {
			bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"mcp"} })(i)
			withoutImage("mcp")(i)
			i.Registry = bootstrapRunner
		}, api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap profile area the release did not publish", func(i *DecideInput) {
			bootstrapping(nil)(i)
			withoutImage("device-state")(i)
			i.Registry = bootstrapRunner
		}, api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap area another release published", func(i *DecideInput) {
			bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"mcp"} })(i)
			withoutImage("mcp")(i)
			i.Operation.Spec.Release = "v1.15.0"
		}, api.OperationRefused, "NotExecutableInThisBuild", ""},
		// Extra areas exactly as the definition admits them, whatever the definition in the cluster.
		{"bootstrap empty area", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{""} }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap blank area", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"   "} }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap padded area", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{" mcp "} }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap upper-case area", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"MCP"} }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap area too long", bootstrapping(func(o *api.InstanceOperationSpec) {
			o.Bootstrap.ExtraAreas = []api.AreaName{api.AreaName(strings.Repeat("a", 64))}
		}), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap area twice", bootstrapping(func(o *api.InstanceOperationSpec) { o.Bootstrap.ExtraAreas = []api.AreaName{"mcp", "mcp"} }), api.OperationRefused, "BootstrapInputInvalid", ""},
		{"bootstrap too many areas", bootstrapping(func(o *api.InstanceOperationSpec) {
			for range 33 {
				o.Bootstrap.ExtraAreas = append(o.Bootstrap.ExtraAreas, "mcp")
			}
		}), api.OperationRefused, "BootstrapInputInvalid", ""},
		// A block or its digest on another action is refused rather than ignored.
		{"upgrade with a block", func(i *DecideInput) {
			i.Operation.Spec.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base"}
		},
			api.OperationRefused, "BootstrapInputInvalid", ""},
		{"upgrade with a block digest", func(i *DecideInput) { i.Operation.Spec.BootstrapDigest = "sha256:" + strings.Repeat("a", 64) },
			api.OperationRefused, "BootstrapInputInvalid", ""},
		{"teardown with a block", func(i *DecideInput) {
			i.Operation.Spec.Action = api.ActionTeardown
			i.Operation.Spec.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base"}
		}, api.OperationRefused, "BootstrapInputInvalid", ""},
		{"install with a block", func(i *DecideInput) {
			i.Operation.Spec.Action = api.ActionInstall
			i.Instance = nil
			i.Operation.Spec.Bootstrap = &api.BootstrapInput{Profile: "default", Size: "base"}
		}, api.OperationRefused, "BootstrapInputInvalid", ""},
		{"teardown with a block digest", func(i *DecideInput) {
			i.Operation.Spec.Action = api.ActionTeardown
			i.Operation.Spec.Release = ""
			i.Operation.Spec.BootstrapDigest = "sha256:" + strings.Repeat("a", 64)
			i.Registry = Registry{api.ActionTeardown: func(context.Context, *api.InstanceOperation) error { return nil }}
		}, api.OperationRefused, "BootstrapInputInvalid", ""},
		{"install with a block digest", func(i *DecideInput) {
			i.Operation.Spec.Action = api.ActionInstall
			i.Operation.Spec.Instance, i.Operation.Spec.InstanceUID, i.Operation.Spec.Release = "", "", ""
			i.Instance = nil
			i.Operation.Spec.BootstrapDigest = "sha256:" + strings.Repeat("a", 64)
			i.Registry = Registry{api.ActionInstall: func(context.Context, *api.InstanceOperation) error { return nil }}
		}, api.OperationRefused, "BootstrapInputInvalid", ""},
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
			// The digest is echoed for a Bootstrap whose block was accepted or only mismatched
			// its stated digest, and never otherwise.
			wantDigest := ""
			if b := in.Operation.Spec.Bootstrap; b != nil && in.Operation.Spec.Action == api.ActionBootstrap &&
				(got.Reason == "NotExecutableInThisBuild" || got.Reason == "Executable" || got.Reason == "BootstrapDigestMismatch") {
				wantDigest = b.Digest()
			}
			if got.InputDigest != wantDigest {
				t.Fatalf("inputDigest = %q, want %q", got.InputDigest, wantDigest)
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
			bootstrapping(nil)(&in)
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
	// The extra areas are refused for what is wrong with them, before the catalogue is asked: a
	// name it would trim or does not admit, and a list longer than the definition allows, even
	// one of distinct well-formed names.
	for areas, want := range map[string]string{"MCP": "is not an area name", " mcp ": "is not an area name", "": "is not an area name", strings.Repeat("a", 64): "is not an area name", "mcp,mcp": "twice"} {
		in := input()
		bootstrapping(func(o *api.InstanceOperationSpec) {
			for _, a := range strings.Split(areas, ",") {
				o.Bootstrap.ExtraAreas = append(o.Bootstrap.ExtraAreas, api.AreaName(a))
			}
		})(&in)
		if got := Decide(in); got.Reason != "BootstrapInputInvalid" || !strings.Contains(got.Message, want) {
			t.Fatalf("extraAreas %q: %+v", areas, got)
		}
	}
	in := input()
	bootstrapping(func(o *api.InstanceOperationSpec) {
		for i := range 33 {
			o.Bootstrap.ExtraAreas = append(o.Bootstrap.ExtraAreas, api.AreaName("area-"+strconv.Itoa(i)))
		}
	})(&in)
	if got := Decide(in); got.Reason != "BootstrapInputInvalid" || !strings.Contains(got.Message, "more than 32") {
		t.Fatalf("33 extra areas: %+v", got)
	}
	// A missing release is refused as missing, not as an unapproved empty release.
	in = input()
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
