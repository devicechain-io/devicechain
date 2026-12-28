// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	dcapi "github.com/devicechain-io/dc-k8s/api/v1beta1"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

const runnerRelease = "v2.1.0"

func runnerObject(t *testing.T, v any) *unstructured.Unstructured {
	t.Helper()
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(v)
	if err != nil {
		t.Fatal(err)
	}
	return &unstructured.Unstructured{Object: raw}
}

func acceptedOperation() *dcapi.InstanceOperation {
	return &dcapi.InstanceOperation{
		TypeMeta:   metav1.TypeMeta{APIVersion: "core.devicechain.io/v1beta1", Kind: "InstanceOperation"},
		ObjectMeta: metav1.ObjectMeta{Name: "dcop-1", UID: "op-1"},
		Spec:       dcapi.InstanceOperationSpec{Instance: "prod", InstanceUID: "uid-1", EnrollmentUID: "enrollment", Action: dcapi.ActionUpgrade, Release: runnerRelease, ProtocolVersion: 2},
		Status:     dcapi.InstanceOperationStatus{Phase: dcapi.OperationPending, Reason: dcapi.OperationReasonAccepted},
	}
}

func runnerEnrollment() *dcapi.ExecutorEnrollment {
	d := "sha256:" + strings.Repeat("a", 64)
	return &dcapi.ExecutorEnrollment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "core.devicechain.io/v1beta1", Kind: "ExecutorEnrollment"},
		ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: "enrollment"},
		Spec: dcapi.ExecutorEnrollmentSpec{Owner: "ops", ProtocolVersion: 2,
			ApprovedReleases: []dcapi.ApprovedRelease{{Release: runnerRelease, ChartDigest: d, Images: []dcapi.ApprovedImage{{Name: "operator", Digest: d}}}},
			ManagedInstances: []dcapi.ManagedInstance{{Name: "prod", InstanceUID: "uid-1"}}},
	}
}

func runnerInstance(annotations map[string]string) *dcapi.Instance {
	return &dcapi.Instance{TypeMeta: metav1.TypeMeta{APIVersion: "core.devicechain.io/v1", Kind: "Instance"},
		ObjectMeta: metav1.ObjectMeta{Name: "prod", UID: "uid-1", Annotations: annotations}}
}

type upgradeCall struct {
	opts UpgradeOptions
	op   string
}

// runnerHarness is a runner over fakes whose upgrade is do; do runs with the real run's calls.
type runnerHarness struct {
	*executorRunner
	calls []upgradeCall
}

func newRunnerHarness(t *testing.T, op *dcapi.InstanceOperation, enrollment *dcapi.ExecutorEnrollment, instance *dcapi.Instance, do func(h *runnerHarness, opts UpgradeOptions) error) *runnerHarness {
	t.Helper()
	dyn := executorTestDynamic(runnerObject(t, op), runnerObject(t, enrollment), runnerObject(t, instance))
	h := &runnerHarness{}
	h.executorRunner = &executorRunner{id: "runner-a", dyn: dyn, typed: kubefake.NewClientset(), claimNS: "dc-k8s-system", out: &bytes.Buffer{},
		opts: ExecutorRunOptions{KubeContext: "ctx", DcctlVersion: strings.TrimPrefix(runnerRelease, "v"), Once: true}, release: runnerRelease, now: time.Now,
		sleep: func(context.Context, time.Duration) error { return nil },
		upgrade: func(ctx context.Context, _ Provider, opts UpgradeOptions) error {
			h.calls = append(h.calls, upgradeCall{opts, executingOperation(ctx)})
			if do == nil {
				return nil
			}
			return do(h, opts)
		}}
	return h
}

func (h *runnerHarness) status(t *testing.T) dcapi.InstanceOperationStatus {
	t.Helper()
	object, err := h.dyn.Resource(operationGVR).Get(t.Context(), "dcop-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var op dcapi.InstanceOperation
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &op); err != nil {
		t.Fatal(err)
	}
	return op.Status
}

// declare writes the instance as a run that began for op-1 leaves it.
func (h *runnerHarness) declare(t *testing.T, phase string) {
	t.Helper()
	o := runnerObject(t, runnerInstance(map[string]string{dcapi.AnnotationLastOperation: "op-1", dcapi.AnnotationPhase: phase}))
	if _, err := h.dyn.Resource(instanceGVR).Update(t.Context(), o, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestTheRunnerRehearsesThenRuns(t *testing.T) {
	h := newRunnerHarness(t, acceptedOperation(), runnerEnrollment(), runnerInstance(nil), nil)
	if err := h.loop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(h.calls) != 2 || !h.calls[0].opts.DryRun || h.calls[1].opts.DryRun || !h.calls[1].opts.AssumeYes {
		t.Fatalf("calls %+v", h.calls)
	}
	for _, c := range h.calls {
		if c.op != "op-1" || c.opts.Instance != "prod" || c.opts.ImageVersion != runnerRelease || c.opts.KubeContext != "ctx" || c.opts.DcctlVersion != strings.TrimPrefix(runnerRelease, "v") ||
			c.opts.AcceptMajorPause || c.opts.AllowSkippedMinor || c.opts.AllowEnvelopeDowngrade {
			t.Fatalf("call %+v", c)
		}
	}
	got := h.status(t)
	if got.Phase != dcapi.OperationSucceeded || got.Reason != "Completed" || got.Runner != "runner-a" || got.StartedAt == nil || got.FinishedAt == nil {
		t.Fatalf("status %+v", got)
	}
}

func TestTheRunnerChangesAreas(t *testing.T) {
	for name, change := range map[string]dcapi.AreaChangeInput{
		"enable":  {Enable: []dcapi.AreaName{"mcp"}},
		"disable": {Disable: "automation"},
	} {
		t.Run(name, func(t *testing.T) {
			op, enrollment := acceptedOperation(), runnerEnrollment()
			op.Spec.Action, op.Spec.AreaChange = dcapi.ActionAreaChange, &change
			images := &enrollment.Spec.ApprovedReleases[0].Images
			*images = append(*images, dcapi.ApprovedImage{Name: "mcp", Digest: (*images)[0].Digest})
			h := newRunnerHarness(t, op, enrollment, runnerInstance(nil), nil)
			if err := h.loop(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := h.status(t)
			if got.Phase != dcapi.OperationSucceeded || len(h.calls) != 2 || !h.calls[0].opts.DryRun {
				t.Fatalf("calls %+v status %+v", h.calls, got)
			}
			for _, c := range h.calls {
				if c.opts.ImageVersion != "" || c.opts.DisableArea != string(change.Disable) || len(c.opts.EnableAreas) != len(change.Enable) {
					t.Fatalf("call %+v", c)
				}
			}
		})
	}
}

func TestHowARunEnds(t *testing.T) {
	refused := errors.New("held by ada@workstation/4242: reading /home/ada/.devicechain/prod-rootkey.escrow")
	for _, tc := range []struct {
		name   string
		edit   func(*dcapi.InstanceOperation, *dcapi.ExecutorEnrollment)
		do     func(*testing.T) func(*runnerHarness, UpgradeOptions) error
		calls  int
		reason string
		nothin bool
	}{
		{"rehearsal refuses", nil, func(*testing.T) func(*runnerHarness, UpgradeOptions) error {
			return func(*runnerHarness, UpgradeOptions) error { return refused }
		}, 1, "PreflightFailed", true},
		{"refused before the declaration", nil, func(*testing.T) func(*runnerHarness, UpgradeOptions) error {
			return func(_ *runnerHarness, o UpgradeOptions) error {
				if o.DryRun {
					return nil
				}
				return refused
			}
		}, 2, "RefusedBeforeChange", true},
		{"failed part way", nil, func(t *testing.T) func(*runnerHarness, UpgradeOptions) error {
			return func(h *runnerHarness, o UpgradeOptions) error {
				if o.DryRun {
					return nil
				}
				h.declare(t, dcapi.PhaseFailed)
				doing("waiting for the services to roll over")
				return refused
			}
		}, 2, "RunFailed", false},
		{"withdrawn during the rehearsal", nil, func(t *testing.T) func(*runnerHarness, UpgradeOptions) error {
			return func(h *runnerHarness, _ UpgradeOptions) error {
				e := runnerEnrollment()
				e.Spec.ManagedInstances = nil
				_, err := h.dyn.Resource(enrollmentGVR).Update(t.Context(), runnerObject(t, e), metav1.UpdateOptions{})
				return err
			}
		}, 1, "NotAllowed", true},
		{"withdrawn after acceptance", func(_ *dcapi.InstanceOperation, e *dcapi.ExecutorEnrollment) { e.Spec.ManagedInstances = nil }, nil, 0, "NotAllowed", true},
		{"another release", func(op *dcapi.InstanceOperation, e *dcapi.ExecutorEnrollment) {
			op.Spec.Release = "v2.2.0"
			more := e.Spec.ApprovedReleases[0]
			more.Release = "v2.2.0"
			e.Spec.ApprovedReleases = append(e.Spec.ApprovedReleases, more)
		}, nil, 0, "NotAllowed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op, enrollment := acceptedOperation(), runnerEnrollment()
			if tc.edit != nil {
				tc.edit(op, enrollment)
			}
			var do func(*runnerHarness, UpgradeOptions) error
			if tc.do != nil {
				do = tc.do(t)
			}
			h := newRunnerHarness(t, op, enrollment, runnerInstance(nil), do)
			if err := h.loop(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := h.status(t)
			if len(h.calls) != tc.calls || got.Phase != dcapi.OperationFailed || got.Reason != tc.reason || strings.HasPrefix(got.Message, "Nothing was changed.") != tc.nothin {
				t.Fatalf("calls %d status %+v", len(h.calls), got)
			}
			// The provider reads the message; the cause stays on the owner's terminal.
			if strings.Contains(got.Message, "ada") {
				t.Fatalf("message %q", got.Message)
			}
			if ran := h.out.(*bytes.Buffer).String(); tc.do != nil && tc.reason != "NotAllowed" && !strings.Contains(ran, refused.Error()) {
				t.Fatalf("the owner cannot read the cause: %q", ran)
			}
			if tc.reason == "RunFailed" && !strings.Contains(got.Message, "waiting for the services to roll over") {
				t.Fatalf("the failed step is missing: %q", got.Message)
			}
		})
	}
}

func TestTheRunnerLeavesOtherRequestsAlone(t *testing.T) {
	for name, edit := range map[string]func(*dcapi.InstanceOperation){
		"undecided":          func(op *dcapi.InstanceOperation) { op.Status = dcapi.InstanceOperationStatus{} },
		"refused":            func(op *dcapi.InstanceOperation) { op.Status.Phase = dcapi.OperationRefused },
		"pending, not ready": func(op *dcapi.InstanceOperation) { op.Status.Reason = "" },
		"later protocol":     func(op *dcapi.InstanceOperation) { op.Spec.ProtocolVersion = 3 },
	} {
		t.Run(name, func(t *testing.T) {
			op := acceptedOperation()
			edit(op)
			h := newRunnerHarness(t, op, runnerEnrollment(), runnerInstance(nil), nil)
			if err := h.loop(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := h.status(t); len(h.calls) != 0 || got.Phase != op.Status.Phase || got.Runner != "" {
				t.Fatalf("calls %d status %+v", len(h.calls), got)
			}
		})
	}
}

func claimLease(instance string, renewed time.Time) *coordinationv1.Lease {
	holder, seconds, at := "someone", int32(60), metav1.NewMicroTime(renewed)
	return &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: claimLeaseName, Namespace: "dc-k8s-system", Annotations: map[string]string{annotationClaimInstance: instance}},
		Spec: coordinationv1.LeaseSpec{HolderIdentity: &holder, LeaseDurationSeconds: &seconds, RenewTime: &at}}
}

// What a dead runner left is settled from the instance's own record, never guessed.
func TestASuccessorSettlesFromTheInstance(t *testing.T) {
	began := func(phase string) map[string]string {
		return map[string]string{dcapi.AnnotationLastOperation: "op-1", dcapi.AnnotationPhase: phase}
	}
	stale, live := time.Now().Add(-time.Hour), time.Now()
	for _, tc := range []struct {
		name        string
		annotations map[string]string
		uid         string
		lease       *coordinationv1.Lease
		phase       dcapi.OperationPhase
		reason      string
	}{
		{"before the declaration", map[string]string{dcapi.AnnotationPhase: dcapi.PhaseReady}, "", nil, dcapi.OperationFailed, "InterruptedBeforeChange"},
		{"an earlier request's ready", map[string]string{dcapi.AnnotationLastOperation: "op-0", dcapi.AnnotationPhase: dcapi.PhaseReady}, "", nil, dcapi.OperationFailed, "InterruptedBeforeChange"},
		{"finished, unreported", began(dcapi.PhaseReady), "", nil, dcapi.OperationSucceeded, "Completed"},
		{"failed, unreported", began(dcapi.PhaseFailed), "", nil, dcapi.OperationFailed, "RunFailed"},
		{"killed part way", began(dcapi.PhaseUpgrading), "", claimLease("prod", stale), dcapi.OperationFailed, "Interrupted"},
		{"killed part way, lock gone", began(dcapi.PhaseUpgrading), "", nil, dcapi.OperationFailed, "Interrupted"},
		{"still running", began(dcapi.PhaseUpgrading), "", claimLease("prod", live), dcapi.OperationRunning, "Executing"},
		{"another instance is being worked on", began(dcapi.PhaseUpgrading), "", claimLease("other", live), dcapi.OperationFailed, "Interrupted"},
		{"instance replaced", began(dcapi.PhaseReady), "uid-2", nil, dcapi.OperationFailed, "InstanceNotFound"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := acceptedOperation()
			op.Status = dcapi.InstanceOperationStatus{Phase: dcapi.OperationRunning, Reason: "Executing", Runner: "runner-dead"}
			instance := runnerInstance(tc.annotations)
			if tc.uid != "" {
				instance.UID = "uid-2"
			}
			h := newRunnerHarness(t, op, runnerEnrollment(), instance, nil)
			if tc.lease != nil {
				if _, err := h.typed.CoordinationV1().Leases("dc-k8s-system").Create(t.Context(), tc.lease, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.loop(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := h.status(t); len(h.calls) != 0 || got.Phase != tc.phase || got.Reason != tc.reason {
				t.Fatalf("calls %d status %+v, want %s/%s", len(h.calls), got, tc.phase, tc.reason)
			}
		})
	}
}

// A runner whose last write was lost settles its own request on its next pass.
func TestARunnerSettlesWhatItCouldNotReport(t *testing.T) {
	op := acceptedOperation()
	op.Status = dcapi.InstanceOperationStatus{Phase: dcapi.OperationRunning, Reason: "Executing", Runner: "runner-a"}
	h := newRunnerHarness(t, op, runnerEnrollment(), runnerInstance(map[string]string{
		dcapi.AnnotationLastOperation: "op-1", dcapi.AnnotationPhase: dcapi.PhaseReady}), nil)
	if err := h.loop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := h.status(t); len(h.calls) != 0 || got.Phase != dcapi.OperationSucceeded {
		t.Fatalf("calls %d status %+v", len(h.calls), got)
	}
}

// A run that was stopped still records how it ended.
func TestAStoppedRunRecordsItsEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	h := newRunnerHarness(t, acceptedOperation(), runnerEnrollment(), runnerInstance(nil), func(*runnerHarness, UpgradeOptions) error {
		cancel()
		return context.Canceled
	})
	if err := h.loop(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.status(t); len(h.calls) != 1 || got.Phase != dcapi.OperationFailed || got.Reason != "RunnerStopped" {
		t.Fatalf("calls %d status %+v", len(h.calls), got)
	}
}

func TestOnlyTheRunItselfPassesItsOwnRequest(t *testing.T) {
	own := acceptedOperation()
	own.Status.Phase = dcapi.OperationRunning
	ctx := withExecutingOperation(t.Context(), "op-1")
	alone := executorTestDynamic(runnerObject(t, own))
	if err := RefuseForPendingOperation(ctx, alone, "prod", "an upgrade"); err != nil {
		t.Fatalf("the run refused itself: %v", err)
	}
	if err := RefuseForPendingOperation(t.Context(), alone, "prod", "an upgrade"); err == nil {
		t.Fatal("an ordinary run passed a request in progress")
	}
	second := acceptedOperation()
	second.Name, second.UID = "dcop-2", "op-2"
	if err := RefuseForPendingOperation(ctx, executorTestDynamic(runnerObject(t, own), runnerObject(t, second)), "prod", "an upgrade"); err == nil || !strings.Contains(err.Error(), "dcop-2") {
		t.Fatalf("another request was passed: %v", err)
	}
}

func TestTheDeclarationNamesTheRequest(t *testing.T) {
	a := map[string]string{}
	if err := setUpgradeAnnotations(a, &State{OperationUID: "op-1"}); err != nil || a[dcapi.AnnotationLastOperation] != "op-1" {
		t.Fatalf("annotations %v, %v", a, err)
	}
	if err := setUpgradeAnnotations(a, &State{}); err != nil || a[dcapi.AnnotationLastOperation] != "op-1" {
		t.Fatalf("a run by hand changed it: %v, %v", a, err)
	}
}

func TestTheRunnerLease(t *testing.T) {
	client := kubefake.NewClientset()
	noSleep := func(context.Context, time.Duration) error { return nil }
	read := func() *coordinationv1.Lease {
		l, err := client.CoordinationV1().Leases(executorNamespace).Get(t.Context(), dcapi.ExecutorRunnerLease, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	first, err := takeRunnerLease(t.Context(), client, "runner-a", runnerRelease, noSleep, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if l := read(); ptrString(l.Spec.HolderIdentity) != "runner-a" || l.Annotations[dcapi.ExecutorRunnerReleaseAnnotation] != runnerRelease {
		t.Fatalf("lease %+v", l)
	}
	if _, err := takeRunnerLease(t.Context(), client, "runner-b", runnerRelease, noSleep, &bytes.Buffer{}); err == nil {
		t.Fatal("two runners at once")
	}
	first.release()
	if holder := ptrString(read().Spec.HolderIdentity); holder != "" {
		t.Fatalf("released lease still names %q", holder)
	}
	// A runner that died: its lease is expired and nobody touches it while we watch.
	dead := read()
	holder, old := "runner-dead", metav1.NewMicroTime(time.Now().Add(-time.Hour))
	dead.Spec.HolderIdentity, dead.Spec.RenewTime = &holder, &old
	if _, err := client.CoordinationV1().Leases(executorNamespace).Update(t.Context(), dead, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	var watched time.Duration
	third, err := takeRunnerLease(t.Context(), client, "runner-c", runnerRelease, func(_ context.Context, d time.Duration) error { watched = d; return nil }, &bytes.Buffer{})
	if err != nil || watched != runnerLeaseDuration {
		t.Fatalf("take over: %v after %s", err, watched)
	}
	third.release()
}

// A released dcctl reports its version without the "v" its release is tagged with, so the release a
// runner deploys comes from its manifest and never from that version.
func TestRunnerReleaseIsTheManifestsRelease(t *testing.T) {
	stampPinTestManifest(t, pinTestManifest(runnerRelease, "operator"))
	if got, err := runnerReleaseOf(StampedReleaseManifest()); err != nil || got != runnerRelease {
		t.Fatalf("release %q, %v", got, err)
	}
	setPinTestStamp(t, "dev", "")
	if _, err := runnerReleaseOf(StampedReleaseManifest()); err == nil || !strings.Contains(err.Error(), "not a release build") {
		t.Fatalf("a build without a manifest: %v", err)
	}
	if err := RunExecutor(context.Background(), ExecutorRunOptions{DcctlVersion: "v2.1.0"}, nil); err == nil || !strings.Contains(err.Error(), "not a release build") {
		t.Fatalf("a version alone is not a release: %v", err)
	}
}
