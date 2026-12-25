// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/kube"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// teardownRig is a whole destroy, driven through Destroy with every cluster seam
// replaced: Helm's in-memory storage, fake typed and dynamic clients, and a recording
// stand-in for `tofu destroy`. What it records is the ORDER the steps ran in.
type teardownRig struct {
	home   string
	store  *storage.Storage
	typed  *fake.Clientset
	calls  []string
	tofuAt []string // the releases still stored when tofu destroy ran
}

// newTeardownRig builds a cluster holding the given releases, namespaces and
// declarations, with a record for instance "acme" whose infrastructure state lists a
// resource (so tofu destroy has work).
func newTeardownRig(t *testing.T, rels []*release.Release, namespaces []string, declared ...string) *teardownRig {
	t.Helper()
	r := &teardownRig{home: fakeHome(t)}
	unreachableKubeContext(t)
	writeRecord(t, InstanceRecord{Instance: "acme", Provider: "local", Cluster: "c", KubeContext: "kind-c", Managed: true})
	writeInstanceRootState(t, r.home, "acme", "instance/terraform.tfstate", stateWithAResource)
	stubLiveInstanceInfrastructure(t, nil)

	cfg, store := inMemoryHelm(t, rels...)
	r.store = store
	restoreHelm := helmActionConfigFor
	t.Cleanup(func() { helmActionConfigFor = restoreHelm })
	helmActionConfigFor = func(string) (*action.Configuration, error) { return cfg, nil }

	objs := []runtime.Object{&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: types.UID("cluster-uid")}}}
	for _, ns := range namespaces {
		objs = append(objs, namespaceNamed(ns))
	}
	r.typed = fake.NewSimpleClientset(objs...)
	previous := destroyClaimClients
	t.Cleanup(func() { destroyClaimClients = previous })
	destroyClaimClients = func(string) (string, kubernetes.Interface, error) {
		return testClaimNS, r.typed, nil
	}
	deleted := map[string]bool{}
	r.typed.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		r.calls = append(r.calls, "read install record")
		return false, nil, nil
	})
	r.typed.PrependReactor("delete", "namespaces", func(a k8stesting.Action) (bool, runtime.Object, error) {
		name := a.(k8stesting.DeleteAction).GetName()
		deleted[name] = true
		r.calls = append(r.calls, "delete namespace "+name)
		return false, nil, nil
	})
	r.typed.PrependReactor("get", "namespaces", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if name := a.(k8stesting.GetAction).GetName(); deleted[name] {
			r.calls = append(r.calls, "wait for namespace "+name)
		}
		return false, nil, nil
	})

	var decls []runtime.Object
	for _, id := range declared {
		decls = append(decls, declaredInstance(t, id, func(i *dcv1beta1.Instance) { setPhase(i, dcv1beta1.PhaseDestroying) }))
	}
	dyn := declarationClient(decls...)
	restoreClients := teardownClients
	t.Cleanup(func() { teardownClients = restoreClients })
	teardownClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, r.typed, nil }

	// The marker write is recorded rather than replaced: what is under test is WHEN it
	// happens relative to the deletions, and the ordering is the whole value of it. The
	// real implementation still runs, so this watches the shipped code.
	restoreMarker := writeDestroyMarker
	t.Cleanup(func() { writeDestroyMarker = restoreMarker })
	writeDestroyMarker = func(instance string) error {
		r.calls = append(r.calls, "mark destroying "+instance)
		return restoreMarker(instance)
	}

	restoreTofu := destroyInstanceInfrastructure
	t.Cleanup(func() { destroyInstanceInfrastructure = restoreTofu })
	destroyInstanceInfrastructure = func(ctx context.Context, kubeContext, instance string, confirm func(context.Context) error) error {
		if err := confirm(ctx); err != nil {
			return err
		}
		r.calls = append(r.calls, fmt.Sprintf("tofu destroy %s %s", kubeContext, instance))
		live, _ := store.ListDeployed()
		for _, rel := range live {
			r.tofuAt = append(r.tofuAt, rel.Name)
		}
		return nil
	}
	return r
}

func (r *teardownRig) destroy(t *testing.T, withoutState bool) (string, error) {
	t.Helper()
	return r.destroyWith(t, context.Background(), withoutState)
}

func (r *teardownRig) destroyWith(t *testing.T, ctx context.Context, withoutState bool) (string, error) {
	t.Helper()
	p := &fakeProvider{name: "local", present: map[string]bool{"c": true}}
	var err error
	out := captureOutput(t, func() {
		err = Destroy(ctx, p, DestroyOptions{Options: Options{Instance: "acme", AssumeYes: true}, WithoutState: withoutState})
	})
	return out, err
}

// interruptingKubeClient cancels the run once Helm's uninstall is under way: Build is
// what the uninstall calls to turn the release's manifest into objects to delete.
type interruptingKubeClient struct {
	*kubefake.PrintingKubeClient
	interrupt context.CancelFunc
}

func (c interruptingKubeClient) Build(r io.Reader, validate bool) (kube.ResourceList, error) {
	c.interrupt()
	return c.PrintingKubeClient.Build(r, validate)
}

// 🔴 A CTRL-C DURING THE CHART UNINSTALL STOPS THE DESTROY RIGHT AFTER IT, AS AN
// INTERRUPT. The uninstall is waited out, so the next step used to be the first to see
// the cancelled context — `tofu init` — and the destroy failed as "tofu init: context
// canceled", which reads as a broken infrastructure root. Nothing after the uninstall may
// run, and the error has to say what happened while still being a cancellation.
func TestADestroyInterruptedDuringTheUninstallStopsAfterItAsAnInterrupt(t *testing.T) {
	r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("acme"), "acme")}, []string{"acme"}, "acme")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg, err := helmActionConfigFor("kind-c")
	if err != nil {
		t.Fatal(err)
	}
	cfg.KubeClient = interruptingKubeClient{PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard}, interrupt: cancel}

	out, err := r.destroyWith(t, ctx, false)
	if ctx.Err() == nil {
		t.Fatal("the uninstall never ran, so the interrupt was never delivered and this test proves nothing")
	}
	if len(r.releases(t)) != 0 {
		t.Fatalf("the uninstall did not finish before the destroy stopped: %v", r.releases(t))
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("an interrupted destroy returned %v, want a cancellation", err)
	}
	if !strings.Contains(err.Error(), "interrupted") || strings.Contains(err.Error(), "tofu") {
		t.Fatalf("the error does not say the destroy was interrupted: %v", err)
	}
	if got := r.teardownCalls(); len(got) != 0 {
		t.Fatalf("steps after the uninstall ran on an interrupted destroy: %v\n%s", got, out)
	}
	if r.stateRemoved() {
		t.Fatal("an interrupted destroy removed the instance's local state")
	}
	// 🔴 AND THE MARKER SURVIVES IT, which is the case the marker exists for: this
	// destroy removed the chart release and stopped, so the cluster holds part of the
	// instance and no longer holds the rest. A re-run resumes; a bootstrap is refused.
	if !markerExists(t, r.home, "acme") {
		t.Fatal("an interrupted destroy left nothing saying a teardown had started")
	}
}

// teardownCalls is what the destroy DID: the recorded steps minus the marker write,
// which is not a step but the record that the steps are about to begin. A test asking
// "did anything run?" means deletions. The marker's own placement is asserted where it
// belongs — in wantTeardownOrder and
// TestTheMarkerIsWrittenBeforeTheFirstDeletionAndWithoutReachingTheCluster — so filtering
// it out here hides nothing.
//
// Also minus the install-record READS made before the marker: destroy reads the record
// before its first change, to settle which event-store archive is the instance's (see
// readArchivePlan), and a read before anything began is not a step that "ran". Only
// reads, and only before the marker — a deletion recorded there is still reported.
func (r *teardownRig) teardownCalls() []string {
	var out []string
	began := false
	for _, c := range r.calls {
		switch {
		case strings.HasPrefix(c, "mark destroying "):
			began = true
		case !began && c == "read install record":
		default:
			out = append(out, c)
		}
	}
	return out
}

func (r *teardownRig) releases(t *testing.T) []string {
	t.Helper()
	live, err := r.store.ListDeployed()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, rel := range live {
		names = append(names, rel.Name)
	}
	slices.Sort(names)
	return names
}

func (r *teardownRig) stateRemoved() bool {
	_, err := os.Stat(filepath.Join(r.home, ".devicechain", "instances", "acme", instanceRecordFile))
	return errors.Is(err, os.ErrNotExist)
}

var wantTeardownOrder = []string{
	// 🔴 FIRST, AND BEFORE THE LOCK AND THE PHASE THAT FOLLOW IT. See beginDestroy: the
	// two steps after this one both return early when the cluster cannot be reached, so a
	// marker written beside the phase would be skipped in the one case it exists for.
	"mark destroying acme",
	"tofu destroy kind-c acme",
	"read install record",
	"delete namespace " + InstanceNamespace("acme"),
	"wait for namespace " + InstanceNamespace("acme"),
}

// inOrder reports whether want appears in calls as a subsequence.
func inOrder(calls, want []string) bool {
	i := 0
	for _, c := range calls {
		if i < len(want) && c == want[i] {
			i++
		}
	}
	return i == len(want)
}

// 🔴 THE SEQUENCE RUNS, NOT JUST THE CALLS EXIST. A source check that uninstallInstance
// names destroyInstanceRoot and waitForNamespaceGone let both a seam that ran nothing
// and a never-taken branch around the wait survive. Driven end to end: the chart release
// is gone before tofu destroy, which runs before the database drop, which runs before
// the namespace delete, which is waited on — and the neighbour is untouched.
func TestUninstallInstanceRunsEveryStepInOrder(t *testing.T) {
	r := newTeardownRig(t,
		[]*release.Release{deviceChainRelease(helmReleaseNameFor("acme"), "acme"), deviceChainRelease(helmReleaseNameFor("b"), "b")},
		[]string{"acme", "b"}, "acme", "b")
	out, err := r.destroy(t, false)
	if err != nil {
		t.Fatalf("destroy failed: %v\n%s", err, out)
	}
	if !inOrder(r.calls, wantTeardownOrder) {
		t.Errorf("steps ran as:\n  %s\nwant, in order:\n  %s", strings.Join(r.calls, "\n  "), strings.Join(wantTeardownOrder, "\n  "))
	}
	if slices.Contains(r.tofuAt, helmReleaseNameFor("acme")) {
		t.Errorf("tofu destroy ran while the chart release was still installed (%q)", r.tofuAt)
	}
	if got := r.releases(t); !slices.Equal(got, []string{helmReleaseNameFor("b")}) {
		t.Errorf("releases left: %q, want only the neighbour's", got)
	}
	if slices.Contains(r.calls, "delete namespace "+InstanceNamespace("b")) {
		t.Error("the neighbour's namespace was deleted")
	}
	if !r.stateRemoved() {
		t.Error("a destroy that finished kept the local state")
	}
}

type missingHookResourceClient struct {
	*kubefake.PrintingKubeClient
	err error
}

func (c missingHookResourceClient) Build(io.Reader, bool) (kube.ResourceList, error) {
	return nil, c.err
}

func TestDestroyStopsWhenHelmCannotBuildAnUninstallHook(t *testing.T) {
	rel := deviceChainRelease(helmReleaseNameFor("acme"), "acme")
	rel.Hooks = []*release.Hook{{Name: "cleanup", Path: "templates/cleanup.yaml", Events: []release.HookEvent{release.HookPreDelete}}}
	r := newTeardownRig(t, []*release.Release{rel}, []string{"acme"}, "acme")
	cfg, err := helmActionConfigFor("kind-c")
	if err != nil {
		t.Fatal(err)
	}
	hookErr := apierrors.NewNotFound(schema.GroupResource{Group: "example.com", Resource: "cleanups"}, "cleanup")
	cfg.KubeClient = missingHookResourceClient{PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard}, err: hookErr}

	out, err := r.destroy(t, false)
	if _, readErr := r.store.Last(rel.Name); readErr != nil {
		t.Fatalf("the failed uninstall should leave the release record: %v", readErr)
	}
	if err == nil || !strings.Contains(err.Error(), hookErr.Error()) {
		t.Errorf("destroy returned %v, want the hook error %v\n%s", err, hookErr, out)
	}
	if got := r.teardownCalls(); len(got) != 0 || r.stateRemoved() {
		t.Errorf("destroy continued after the hook failed: steps %v, local state removed %t", got, r.stateRemoved())
	}
}

type retainingReleaseDriver struct{ driver.Driver }

func (d retainingReleaseDriver) Delete(key string) (*release.Release, error) {
	return d.Get(key)
}

func TestDestroyStopsWhenHelmReportsSuccessButTheReleaseRemains(t *testing.T) {
	rel := deviceChainRelease(helmReleaseNameFor("acme"), "acme")
	r := newTeardownRig(t, []*release.Release{rel}, []string{"acme"}, "acme")
	r.store.Driver = retainingReleaseDriver{r.store.Driver}

	_, err := r.destroy(t, false)
	if err == nil || !strings.Contains(err.Error(), "still exists after uninstall") {
		t.Errorf("destroy returned %v, want failure to verify release removal", err)
	}
	if got := r.teardownCalls(); len(got) != 0 || r.stateRemoved() {
		t.Errorf("destroy continued with the release still present: steps %v, local state removed %t", got, r.stateRemoved())
	}
}

func TestUninstallAcceptsTypedAbsenceWhenTheReleaseDisappears(t *testing.T) {
	rel := deviceChainRelease(helmReleaseNameFor("acme"), "acme")
	cfg, store := inMemoryHelm(t, rel)
	removed, err := uninstallRelease(t.Context(), cfg, "kind-c", rel.Name, "acme", func(context.Context) error {
		_, err := store.Delete(rel.Name, rel.Version)
		return err
	})
	if removed || err != nil {
		t.Fatalf("uninstall returned removed=%t, err=%v for a release that disappeared before Helm ran", removed, err)
	}
}

// 🔴 A DESTROY RESUMED AFTER ITS CHART UNINSTALL, ON A CLUSTER HOLDING ANOTHER INSTANCE.
// The release is gone, so the only DeviceChain release left is the neighbour's — which
// read as the foreign-release refusal, kept the record, and told the operator to
// destroy the neighbour. An instance that still has its own footprint is a resume.
func TestADestroyResumedAfterItsChartUninstallFinishesOnAMultiInstanceCluster(t *testing.T) {
	for name, footprint := range map[string]struct {
		namespaces []string
		declared   []string
	}{
		"declaration reading Destroying and namespace": {[]string{"acme", "b"}, []string{"acme", "b"}},
		"declaration only (namespace already gone)":    {[]string{"b"}, []string{"acme", "b"}},
		"namespace only (built before declarations)":   {[]string{"acme", "b"}, []string{"b"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("b"), "b")},
				footprint.namespaces, footprint.declared...)
			out, err := r.destroy(t, false)
			if err != nil {
				t.Fatalf("the resumed destroy failed: %v\n%s", err, out)
			}
			if strings.Contains(out, "dcctl destroy <provider> b") {
				t.Errorf("the resume told the operator to destroy the neighbour:\n%s", out)
			}
			if !slices.Contains(r.calls, "tofu destroy kind-c acme") {
				t.Errorf("the resume did not run tofu destroy: %q", r.calls)
			}
			if slices.Contains(footprint.namespaces, "acme") && !inOrder(r.calls, wantTeardownOrder) {
				t.Errorf("the resume ran %q", r.calls)
			}
			if got := r.releases(t); !slices.Equal(got, []string{helmReleaseNameFor("b")}) {
				t.Errorf("releases left: %q, want the neighbour's untouched", got)
			}
			if !r.stateRemoved() {
				t.Errorf("the resumed destroy kept the local state:\n%s", out)
			}
			if strings.Contains(out, "was not installed") {
				t.Errorf("a resume was reported as a stale record:\n%s", out)
			}
		})
	}
}

// 🔴 THE NEGATIVE CONTROLS: the resume is for an instance that is HERE. A name with no
// footprint beside another instance is still a stale record, removed without touching
// anything; and a release whose name and values contradict is never resumed over.
func TestOnlyAnInstanceWithAFootprintIsResumed(t *testing.T) {
	t.Run("no footprint is a stale record", func(t *testing.T) {
		r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("b"), "b")}, []string{"b"}, "b")
		out, err := r.destroy(t, false)
		if err != nil {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if !strings.Contains(out, "was not installed") {
			t.Errorf("a name with nothing here was not reported as a stale record:\n%s", out)
		}
		if !r.stateRemoved() {
			t.Fatal("the recorded binding's stale state survived")
		}
		if slices.Contains(r.calls, "tofu destroy kind-c acme") ||
			slices.Contains(r.calls, "delete namespace "+InstanceNamespace("b")) {
			t.Errorf("a stale record ran the teardown: %q", r.calls)
		}
	})
	t.Run("no footprint in a guessed cluster keeps local state", func(t *testing.T) {
		r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("b"), "b")}, []string{"b"}, "b")
		if err := os.Remove(filepath.Join(r.home, ".devicechain", "instances", "acme", instanceRecordFile)); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(r.home, ".devicechain", "instances", "acme", "infra", "instance", "terraform.tfstate")
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.destroy(t, false)
		var foreign *foreignReleaseError
		if !errors.As(err, &foreign) || !foreign.Absent {
			t.Fatalf("want the foreign-release refusal, got %v\n%s", err, out)
		}
		for _, hint := range []string{"--kube-context", "~/.devicechain/instances/acme", "by hand"} {
			if !strings.Contains(err.Error(), hint) {
				t.Errorf("missing recovery hint %q: %v", hint, err)
			}
		}
		if !strings.Contains(out, "no record of where") || !strings.Contains(out, "no proof it is gone") ||
			strings.Contains(out, "has been removed") || strings.Contains(out, "destroyed;") {
			t.Errorf("missing refusal or false success:\n%s", out)
		}
		if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
			t.Fatalf("guessed binding lost state: %q, %v", after, err)
		}
		if got := r.teardownCalls(); len(got) != 0 {
			t.Errorf("a refused destroy ran teardown: %q", got)
		}
		if got := r.releases(t); !slices.Equal(got, []string{helmReleaseNameFor("b")}) {
			t.Errorf("the neighbour's release changed: %q", got)
		}
	})
	t.Run("a contradictory release is refused even with a footprint", func(t *testing.T) {
		r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("acme"), "b")}, []string{"acme"}, "acme")
		out, err := r.destroy(t, false)
		var foreign *foreignReleaseError
		if !errors.As(err, &foreign) || foreign.Absent {
			t.Fatalf("want the contradiction refusal, got %v\n%s", err, out)
		}
		if got := r.teardownCalls(); len(got) != 0 || r.stateRemoved() {
			t.Errorf("a refused destroy went on: calls %q, state removed %v", got, r.stateRemoved())
		}
	})
}

const preSplitState = `{"version":4,"resources":[` +
	`{"module":"module.cnpg_rdb","mode":"managed","type":"helm_release","name":"cluster","instances":[{"attributes":{}}]},` +
	`{"module":"module.cnpg[0]","mode":"managed","type":"helm_release","name":"cnpg","instances":[{"attributes":{}}]},` +
	`{"mode":"managed","type":"terraform_data","name":"cutover_guard","instances":[{"index_key":"rdb"},{"index_key":"tsdb"}]}]}`

// The addresses read from the file are spelled the way the fence's list spells them.
func TestStateFileAddressesAreSpelledLikeStateList(t *testing.T) {
	doc, err := parseStateDocument([]byte(preSplitState))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"module.cnpg_rdb.helm_release.cluster", "module.cnpg[0].helm_release.cnpg",
		`terraform_data.cutover_guard["rdb"]`, `terraform_data.cutover_guard["tsdb"]`}
	if got := doc.addresses(); !slices.Equal(got, want) {
		t.Errorf("addresses %q, want %q", got, want)
	}
}

// 🔴 THE PRE-SPLIT REFUSAL COMES BEFORE ANYTHING CHANGES. It used to fire only inside
// tofu destroy — after the chart was uninstalled — while saying nothing had been removed.
func TestAPreSplitStateIsRefusedBeforeTheChartIsUninstalled(t *testing.T) {
	r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("acme"), "acme")}, []string{"acme"}, "acme")
	writeInstanceRootState(t, r.home, "acme", "terraform.tfstate", preSplitState)
	probed := false
	probeLiveInstanceInfrastructure = func(context.Context, string, string) ([]string, error) {
		probed = true
		return nil, nil
	}
	out, err := r.destroy(t, false)
	if err == nil || !strings.Contains(err.Error(), "--without-state") ||
		!strings.Contains(err.Error(), "module.cnpg_rdb.helm_release.cluster") ||
		!strings.Contains(err.Error(), "Nothing has been removed.") {
		t.Fatalf("want the pre-split refusal, got %v", err)
	}
	if strings.Contains(out, "uninstalling instance release") || len(r.calls) != 0 || probed {
		t.Errorf("the refusal came after work began (calls %q, probed %v):\n%s", r.calls, probed, out)
	}
	if got := r.releases(t); len(got) != 1 {
		t.Errorf("the chart release was uninstalled by a refused destroy: %q", got)
	}
	if r.stateRemoved() {
		t.Error("a refused destroy removed local state")
	}

	// 🔑 ITS REMEDY WORKS: --without-state removes the instance, skips tofu destroy, and
	// says what it left.
	wout, werr := r.destroy(t, true)
	if werr != nil {
		t.Fatalf("--without-state over a pre-split state failed: %v\n%s", werr, wout)
	}
	if slices.Contains(r.calls, "tofu destroy kind-c acme") {
		t.Error("--without-state ran tofu destroy")
	}
	if !strings.Contains(wout, "still holds the cluster prerequisites") || !strings.Contains(wout, "WITHOUT tofu destroy") {
		t.Errorf("--without-state did not say what it left:\n%s", wout)
	}
	if len(r.releases(t)) != 0 || !r.stateRemoved() ||
		!slices.Contains(r.calls, "delete namespace "+InstanceNamespace("acme")) {
		t.Errorf("--without-state did not remove the instance: releases %q, calls %q", r.releases(t), r.calls)
	}
}

// The tofu-side fence stays as a second layer, and says the chart is already gone.
func TestTheTofuSidePreSplitFenceSaysTheChartIsGone(t *testing.T) {
	err := checkDestroyFences(context.Background(), &fakeState{addresses: []string{"module.cnpg_rdb.helm_release.cluster"}}, "acme")
	if err == nil || strings.Contains(err.Error(), "Nothing has been removed.") ||
		!strings.Contains(err.Error(), "already been uninstalled") {
		t.Errorf("the second-layer refusal does not say what has happened: %v", err)
	}
	if err := checkDestroyFences(context.Background(), &fakeState{addresses: []string{"module.nats.helm_release.nats"}}, "acme"); err != nil {
		t.Errorf("a post-split state was refused: %v", err)
	}
}

// A post-split state is not refused by the file check either.
func TestAPostSplitStateFileIsNotPreSplit(t *testing.T) {
	home := fakeHome(t)
	writeInstanceRootState(t, home, "acme", "instance/terraform.tfstate", `{"version":4,"resources":[`+
		`{"module":"module.nats","mode":"managed","type":"helm_release","name":"nats","instances":[{}]},`+
		`{"mode":"managed","type":"terraform_data","name":"cutover_guard","instances":[{"index_key":"tsdb"}]}]}`)
	st, err := readInstanceRootState("acme")
	if err != nil || len(st.PreSplit) != 0 || st.Resources != 1 {
		t.Errorf("state = %+v, err %v; want one resource and nothing pre-split", st, err)
	}
}

// 🔴 --without-state OVER A STATE THAT CANNOT BE READ SAYS SO.
func TestWithoutStateWarnsAboutAnUnreadableState(t *testing.T) {
	r := newTeardownRig(t, nil, []string{"acme"}, "acme")
	writeInstanceRootState(t, r.home, "acme", "instance/terraform.tfstate", "{not json")
	out, err := r.destroy(t, true)
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if !strings.Contains(out, "cannot be read") || !strings.Contains(out, "parsing the state") {
		t.Errorf("no warning about the unreadable state:\n%s", out)
	}
}

// 🔴 A TRANSIENT READ ERROR DURING THE WAIT IS NOT THE ANSWER. It used to abort the wait
// and be reported as a namespace still terminating after the whole timeout, with the
// error dropped.
func TestTheNamespaceWaitRidesOutATransientReadError(t *testing.T) {
	blip := apierrors.NewInternalError(errors.New("etcdserver: leader changed"))
	nsGone := apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "acme")
	terminating := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme", DeletionTimestamp: &deleting, Finalizers: []string{"kubernetes"}},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceTerminating},
	}

	t.Run("a blip then gone is success", func(t *testing.T) {
		c := fake.NewSimpleClientset(terminating.DeepCopy())
		gets := 0
		c.PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
			gets++
			switch {
			case gets < 2:
				return false, nil, nil
			case gets < 5:
				return true, nil, blip
			}
			return true, nil, nsGone
		})
		if err := waitForNamespaceGone(context.Background(), c, "acme", 5*time.Second, time.Millisecond); err != nil {
			t.Errorf("a wait that saw a blip and then the namespace gone failed: %v", err)
		}
	})

	t.Run("still failing at the deadline reports the error", func(t *testing.T) {
		c := fake.NewSimpleClientset(terminating.DeepCopy())
		gets := 0
		c.PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
			gets++
			if gets < 2 {
				return false, nil, nil
			}
			return true, nil, blip
		})
		err := waitForNamespaceGone(context.Background(), c, "acme", 50*time.Millisecond, time.Millisecond)
		if err == nil {
			t.Fatal("a namespace never confirmed gone was reported gone")
		}
		if !apierrors.IsInternalError(err) || !strings.Contains(err.Error(), "leader changed") {
			t.Errorf("the last read error is not reported and wrapped: %v", err)
		}
		if strings.Contains(err.Error(), "50ms:") && !strings.Contains(err.Error(), "latest read failed") {
			t.Errorf("reported as a plain timeout: %v", err)
		}
		if gets < 5 {
			t.Errorf("the wait stopped at the first failed read (%d reads)", gets)
		}
	})

	t.Run("every read failing", func(t *testing.T) {
		c := fake.NewSimpleClientset()
		c.PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, blip
		})
		err := waitForNamespaceGone(context.Background(), c, "acme", 20*time.Millisecond, time.Millisecond)
		if err == nil || !apierrors.IsInternalError(err) || !strings.Contains(err.Error(), "Local state has been kept") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a cancelled context is an interrupt", func(t *testing.T) {
		c := fake.NewSimpleClientset(terminating.DeepCopy())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := waitForNamespaceGone(ctx, c, "acme", time.Minute, time.Millisecond)
		if err == nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "interrupted") {
			t.Errorf("err = %v", err)
		}
	})
}
