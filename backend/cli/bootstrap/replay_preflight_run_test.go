// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/devicechain-io/dcctl/replaymanifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

// The production replay preflight (runReplayPreflight) over a fake API server and a fake fence
// ledger. The live-inventory judgments themselves are proven against a real API server in
// replay_preflight_apiserver_test.go; these cases prove what the production caller feeds them:
// the VERIFIED manifest of the instance's own release, its required levels, the ledger's
// evidence judged at the ledger's DATABASE clock, the lease, and the probes. Every refusal
// leaves the cluster unwritten (assertReadOnly).

const (
	replayRunInstance = "replay-run"
	replayRunRelease  = "v1.15.0"
	// replayRunAsOf is the database clock the fake ledger reports: decades away from the test's
	// own wall clock, so a preflight that judged freshness by time.Now() could not pass.
	replayRunAsOf = int64(1_000_000_000)
)

// replayRunAreas are the areas the telemetry profile requires: both writers and event-sources.
var replayRunAreas = []string{"device-management", "event-management", "event-sources"}

var replayRunDigest = "sha256:" + strings.Repeat("c", 64)

func replayRunInstanceCR(version string) *dcv1beta1.Instance {
	inst := &dcv1beta1.Instance{ObjectMeta: metav1.ObjectMeta{Name: replayRunInstance, UID: "instance-uid"}}
	inst.Spec.Profile = "telemetry"
	inst.Spec.ImageVersion = version
	return inst
}

// replayRunWorkload is one area rolled out: its Deployment, current ReplicaSet and one running,
// ready Pod on digest, with UIDs set (the fake API server assigns none).
func replayRunWorkload(area, digest string) []runtime.Object {
	ns := InstanceNamespace(replayRunInstance)
	labels := map[string]string{"app": area, "devicechain.io/area": area}
	one, yes := int32(1), true
	template := corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{instanceSecretChecksumAnnotation: replayRunConfigSum()}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: area, Image: "registry.invalid/devicechain/" + area + "@" + digest,
			VolumeMounts: []corev1.VolumeMount{{Name: "instance-config", MountPath: instanceConfigDir, ReadOnly: true}}}},
			// The chart's own projection: the canonical instance config Secret.
			Volumes: []corev1.Volume{instanceConfigVolume(instanceConfigSecretName(replayRunInstance))}},
	}
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: area, Namespace: ns, UID: types.UID(area + "-deployment"), Generation: 1},
		Spec: appsv1.DeploymentSpec{Replicas: &one, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": area}},
			Template: template},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
	setTemplate := *template.DeepCopy()
	setTemplate.Labels = map[string]string{"app": area, "devicechain.io/area": area, appsv1.DefaultDeploymentUniqueLabelKey: "current"}
	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{Name: area + "-current", Namespace: ns, UID: types.UID(area + "-rs"), Labels: setTemplate.Labels,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: area, UID: d.UID, Controller: &yes}}},
		Spec: appsv1.ReplicaSetSpec{Replicas: &one, Template: setTemplate},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: area + "-0", Namespace: ns, UID: types.UID(area + "-pod"), Labels: setTemplate.Labels,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: rs.Name, UID: rs.UID, Controller: &yes}}},
		Spec: *setTemplate.Spec.DeepCopy(),
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: area, Image: template.Spec.Containers[0].Image, ImageID: "docker-pullable://registry.invalid/devicechain/" + area + "@" + digest,
				ContainerID: "containerd://" + area + "-0", Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	}
	return []runtime.Object{d, rs, pod}
}

// instanceConfigVolume is the instance-config volume as the chart renders it for an area that
// does not use the root key: one entry of name, projected at path instance.
func instanceConfigVolume(name string) corev1.Volume {
	return corev1.Volume{Name: "instance-config", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
		SecretName: name, Items: []corev1.KeyToPath{{Key: instanceRuntimeConfigKey, Path: "instance"}}}}}
}

func replayRunEvidence(area string, lastSeen int64) rolloutfence.Evidence {
	return rolloutfence.Evidence{Area: area, PodUID: area + "-pod", PodName: area + "-0", Incarnation: "containerd://" + area + "-0",
		ImageDigest: replayRunDigest, Level: 1, LastSeenMillis: lastSeen}
}

// replayRunManifest is the verified manifest of release with every replay area approved at
// replayRunDigest, level 1.
func replayRunManifest(release string) replaymanifest.Verified {
	m := rolloutfence.ReplayManifest{Kind: rolloutfence.ReplayManifestKind, Version: rolloutfence.ReplayManifestVersion,
		Release: release, Commit: strings.Repeat("0", 40)}
	for _, area := range rolloutfence.ReplayManifestAreas() {
		m.Areas = append(m.Areas, rolloutfence.ReplayManifestArea{Area: area, Level: 1, RequiredLevel: 1, Index: replayRunDigest,
			Platforms: []rolloutfence.ReplayManifestPlatform{{Platform: "linux/amd64", Digest: replayRunDigest}}})
	}
	return replaymanifest.Verified{Manifest: m, SHA256: "sha256:" + strings.Repeat("d", 64)}
}

type fakeReplayLedger struct {
	activated  bool
	inspection rolloutfence.Inspection
	err        error
	calls      []string
	areas      []string
}

func (f *fakeReplayLedger) Activated(context.Context) (bool, error) {
	f.calls = append(f.calls, "activated")
	return f.activated, nil
}

func (f *fakeReplayLedger) Inspect(ctx context.Context, areas []string, observe rolloutfence.Observe) (rolloutfence.Inspection, error) {
	f.calls = append(f.calls, "inspect")
	f.areas = areas
	if f.err != nil {
		return rolloutfence.Inspection{}, f.err
	}
	if _, err := observe(ctx, replayRunInstance, areas, f.inspection.Evidence); err != nil {
		return rolloutfence.Inspection{}, err
	}
	return f.inspection, nil
}

type replayRunCase struct {
	kube     *fake.Clientset
	ledger   *fakeReplayLedger
	inst     *dcv1beta1.Instance
	manifest func(string) (replaymanifest.Verified, error)
	held     func(context.Context) error
	// confirm is the final, confirming lease check; nil uses held.
	confirm  func(context.Context) error
	released []string // the releases the manifest loader was asked for
	probes   []replayProbe
}

// newReplayRunCase is an instance whose required areas are rolled out on the approved digest
// with fresh evidence, and whose fence is activated: everything but the probes passes.
func newReplayRunCase() *replayRunCase {
	var objects []runtime.Object
	for _, area := range replayRunAreas {
		objects = append(objects, replayRunWorkload(area, replayRunDigest)...)
	}
	config, rootKey := replayRunConfigSecrets()
	objects = append(objects, config, rootKey)
	c := &replayRunCase{
		kube: fake.NewSimpleClientset(objects...),
		inst: replayRunInstanceCR(replayRunRelease),
		ledger: &fakeReplayLedger{activated: true, inspection: rolloutfence.Inspection{
			AsOfMillis: replayRunAsOf,
			Evidence: []rolloutfence.Evidence{
				replayRunEvidence("device-management", replayRunAsOf-1000),
				replayRunEvidence("event-management", replayRunAsOf-1000),
				replayRunEvidence("event-sources", replayRunAsOf-1000),
			},
		}},
		held: func(context.Context) error { return nil },
	}
	c.manifest = func(release string) (replaymanifest.Verified, error) {
		c.released = append(c.released, release)
		return replayRunManifest(release), nil
	}
	return c
}

func (c *replayRunCase) run(t *testing.T) (ReplayPreflightResult, error) {
	t.Helper()
	confirm := c.confirm
	if confirm == nil {
		confirm = c.held
	}
	inventory := &fenceInventory{kube: c.kube, checkHeld: c.held, confirmHeld: confirm}
	return runReplayPreflight(t.Context(), c.inst, replayPreflightDeps{
		kube: c.kube, ledger: c.ledger, inventory: inventory, manifest: c.manifest, probes: c.probes,
	})
}

func (c *replayRunCase) assertReadOnly(t *testing.T) {
	t.Helper()
	for _, a := range c.kube.Actions() {
		if !slices.Contains([]string{"get", "list", "watch"}, a.GetVerb()) {
			t.Fatalf("the replay preflight wrote to the cluster: %s %s", a.GetVerb(), a.GetResource().Resource)
		}
	}
}

func blockerReasons(r ReplayPreflightResult) []ReplayPreflightReason {
	var out []ReplayPreflightReason
	for _, b := range r.Blockers {
		out = append(out, b.Reason)
	}
	return out
}

// The negative control for every case below: with passing probes, a healthy instance is
// READY, and activation is still reported locked, because nothing in this release can unlock it.
func TestReplayPreflightRunHealthyInstanceIsReadyButLocked(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Blockers) != 0 || !got.Ready {
		t.Fatalf("healthy instance not ready: %+v", got.Blockers)
	}
	if got.Release != replayRunRelease || got.ManifestSHA256 != replayRunManifest(replayRunRelease).SHA256 {
		t.Fatalf("report names release %q manifest %q", got.Release, got.ManifestSHA256)
	}
	if got.EvidenceAsOf == nil || !got.EvidenceAsOf.Equal(time.UnixMilli(replayRunAsOf).UTC()) {
		t.Fatalf("evidence instant %v, want the ledger's database clock", got.EvidenceAsOf)
	}
	if got.Activation != ReplayActivationLocked || got.ActivationDetail == "" {
		t.Fatalf("activation %q (%q), want locked with its reason", got.Activation, got.ActivationDetail)
	}
	if !slices.Equal(c.released, []string{replayRunRelease}) {
		t.Fatalf("manifest loaded for %v, want the instance's own release only", c.released)
	}
	if !slices.Equal(c.ledger.areas, replayRunAreas) {
		t.Fatalf("inspected areas %v, want the required areas", c.ledger.areas)
	}
	c.assertReadOnly(t)
}

// The probes this build cannot run are blockers, never passes: readiness is unprovable without
// them, so the production probe set reports each one, by name.
func TestReplayPreflightRunUnimplementedProbesBlock(t *testing.T) {
	c := newReplayRunCase()
	c.probes = replayProbes()
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ready {
		t.Fatal("ready without a single probe having run")
	}
	var probes []string
	for _, b := range got.Blockers {
		if b.Reason == ReplayProbeUnavailable {
			probes = append(probes, b.Probe)
		}
	}
	if want := []string{"archive", "broker", "quota", "registry", "resolver"}; !slices.Equal(probes, want) {
		t.Fatalf("unavailable probes %v, want %v", probes, want)
	}
	c.assertReadOnly(t)
}

func TestReplayPreflightRunFailingProbeBlocks(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.probes[1].run = func(context.Context) error { return errors.New("round trip refused") }
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ready || !slices.Equal(blockerReasons(got), []ReplayPreflightReason{ReplayProbeFailed}) ||
		got.Blockers[0].Probe != c.probes[1].name || !strings.Contains(got.Blockers[0].Detail, "round trip refused") {
		t.Fatalf("blockers %+v, want the failed %s probe", got.Blockers, c.probes[1].name)
	}
}

// Every manifest refusal ends the preflight before it reads the fence or the cluster.
func TestReplayPreflightRunManifestRefusals(t *testing.T) {
	refused := func(string) (replaymanifest.Verified, error) {
		return replaymanifest.Verified{}, errors.New("replay manifest refused: approval: signature missing")
	}
	for name, mutate := range map[string]func(*replayRunCase){
		"verification refused": func(c *replayRunCase) { c.manifest = refused },
		"a manifest for another release": func(c *replayRunCase) {
			c.manifest = func(string) (replaymanifest.Verified, error) { return replayRunManifest("v1.15.1"), nil }
		},
		"a missing required level": func(c *replayRunCase) {
			c.manifest = func(release string) (replaymanifest.Verified, error) {
				v := replayRunManifest(release)
				v.Manifest.Areas = slices.DeleteFunc(v.Manifest.Areas, func(a rolloutfence.ReplayManifestArea) bool {
					return a.Area == "event-management"
				})
				return v, nil
			}
		},
		"a zero required level": func(c *replayRunCase) {
			c.manifest = func(release string) (replaymanifest.Verified, error) {
				v := replayRunManifest(release)
				v.Manifest.Areas[0].RequiredLevel = 0
				return v, nil
			}
		},
		"an instance not at a release": func(c *replayRunCase) { c.inst = replayRunInstanceCR("main-abc123") },
		"an instance with no version":  func(c *replayRunCase) { c.inst = replayRunInstanceCR("") },
	} {
		t.Run(name, func(t *testing.T) {
			c := newReplayRunCase()
			c.probes = passingReplayProbes()
			mutate(c)
			got, err := c.run(t)
			if !errors.Is(err, ErrReplayManifestRefused) {
				t.Fatalf("err = %v, want a manifest refusal", err)
			}
			if name == "verification refused" && !strings.Contains(err.Error(), "approval: signature missing") {
				t.Fatalf("err = %v, want the verifier's own reason", err)
			}
			if got.Ready || len(c.ledger.calls) != 0 || len(c.kube.Actions()) != 0 {
				t.Fatalf("a refused manifest still read the fence %v or the cluster %v", c.ledger.calls, c.kube.Actions())
			}
		})
	}
}

// Freshness is judged at the database clock the inspection reports, in both directions: a
// heartbeat fresh by the database is fresh whatever the CLI's clock says, and one stale by
// the database is stale even when the CLI's clock would call it fresh.
func TestReplayPreflightRunJudgesFreshnessAtTheDatabaseClock(t *testing.T) {
	t.Run("fresh by the database, decades old by the CLI", func(t *testing.T) {
		c := newReplayRunCase()
		c.probes = passingReplayProbes()
		got, err := c.run(t)
		if err != nil || len(got.Blockers) != 0 {
			t.Fatalf("blockers %+v err %v", got.Blockers, err)
		}
	})
	t.Run("stale by the database, fresh by the CLI", func(t *testing.T) {
		c := newReplayRunCase()
		c.probes = passingReplayProbes()
		now := time.Now().UnixMilli()
		c.ledger.inspection.AsOfMillis = now + 10*rolloutfence.DefaultHeartbeatLifetime.Milliseconds()
		for i := range c.ledger.inspection.Evidence {
			c.ledger.inspection.Evidence[i].LastSeenMillis = now - 1000
		}
		got, err := c.run(t)
		if err != nil {
			t.Fatal(err)
		}
		want := ReplayPreflightReason(replayEvidenceReasonPrefix + string(rolloutfence.StaleAdvertisement))
		if n := len(slices.DeleteFunc(blockerReasons(got), func(r ReplayPreflightReason) bool { return r != want })); n != len(replayRunAreas) || got.Ready {
			t.Fatalf("blockers %+v, want every required process stale", got.Blockers)
		}
	})
	t.Run("an inspection with no database clock", func(t *testing.T) {
		c := newReplayRunCase()
		c.probes = passingReplayProbes()
		c.ledger.inspection.AsOfMillis = 0
		if _, err := c.run(t); err == nil || !strings.Contains(err.Error(), "database clock") {
			t.Fatalf("err = %v, want a refusal of the clockless inspection", err)
		}
	})
}

// A predecessor's heartbeat does not vouch for a restarted container: evidence is matched to
// the exact incarnation, not the Pod UID.
func TestReplayPreflightRunRestartedContainerCarriesNoEvidence(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.ledger.inspection.Evidence[1].Incarnation = "containerd://event-management-previous"
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ready || !slices.Contains(blockerReasons(got), ReplayPreflightReason(replayEvidenceReasonPrefix+string(rolloutfence.MissingAdvertisement))) {
		t.Fatalf("blockers %+v, want the restarted container's missing advertisement", got.Blockers)
	}
}

// The running digest is judged against the manifest, not the template or the tag.
func TestReplayPreflightRunUnapprovedRunningDigest(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.manifest = func(release string) (replaymanifest.Verified, error) {
		v := replayRunManifest(release)
		other := "sha256:" + strings.Repeat("e", 64)
		for i := range v.Manifest.Areas {
			if v.Manifest.Areas[i].Area == "device-management" {
				v.Manifest.Areas[i].Index, v.Manifest.Areas[i].Platforms[0].Digest = other, other
			}
		}
		return v, nil
	}
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ready || !slices.Contains(blockerReasons(got), ReplayUnapprovedImage) {
		t.Fatalf("blockers %+v, want the unapproved device-management image", got.Blockers)
	}
}

// The required level comes from the manifest: evidence below it blocks.
func TestReplayPreflightRunLevelBelowTheManifestRequirement(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.manifest = func(release string) (replaymanifest.Verified, error) {
		v := replayRunManifest(release)
		for i := range v.Manifest.Areas {
			v.Manifest.Areas[i].Level, v.Manifest.Areas[i].RequiredLevel = 2, 2
		}
		return v, nil
	}
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	want := ReplayPreflightReason(replayEvidenceReasonPrefix + string(rolloutfence.ProtocolTooLow))
	if got.Ready || !slices.Contains(blockerReasons(got), want) {
		t.Fatalf("blockers %+v, want %s", got.Blockers, want)
	}
}

// Before the first fence raise there is no evidence to read: the preflight says so as a
// blocker and still judges the live inventory, and never calls Inspect (whose routines do not
// exist yet).
func TestReplayPreflightRunFenceNotActivated(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.ledger.activated = false
	got, err := c.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(c.ledger.calls, "inspect") {
		t.Fatal("inspected a fence that is not activated")
	}
	if got.Ready || !slices.Contains(blockerReasons(got), ReplayFenceNotActivated) || got.EvidenceAsOf != nil {
		t.Fatalf("blockers %+v asOf %v, want the fence-not-activated blocker and no evidence instant", got.Blockers, got.EvidenceAsOf)
	}
}

// The lease is rechecked AFTER every judgment, so a report never outlives the lease it was
// computed under: losing it at the end fails the preflight rather than reporting.
func TestReplayPreflightRunRechecksTheLeaseLast(t *testing.T) {
	c := newReplayRunCase()
	lost := errors.New("instance operation lease lost")
	var probed bool
	c.probes = passingReplayProbes()
	c.probes[len(c.probes)-1].run = func(context.Context) error { probed = true; return nil }
	checks := 0
	c.held = func(context.Context) error {
		checks++
		if probed {
			return lost
		}
		return nil
	}
	got, err := c.run(t)
	if !errors.Is(err, lost) {
		t.Fatalf("err = %v, want the lost lease", err)
	}
	if got.Ready || len(got.Blockers) != 0 {
		t.Fatalf("a report survived the lost lease: %+v", got)
	}
	if checks < 2 {
		t.Fatalf("lease checked %d times, want during the inventory and again last", checks)
	}
}

// The last lease check CONFIRMS: an API server that does not answer it fails the preflight,
// even while the step fence (which falls back to the renewal loop) would carry on.
func TestReplayPreflightRunUnconfirmedLeaseIsNoVerdict(t *testing.T) {
	c := newReplayRunCase()
	unanswered := errors.New("confirming this run still holds the cluster lock: 500")
	c.confirm = func(context.Context) error { return unanswered }
	got, err := c.run(t)
	if !errors.Is(err, unanswered) {
		t.Fatalf("err = %v, want the unconfirmed lease", err)
	}
	if len(got.Blockers) != 0 || got.Release != "" {
		t.Fatalf("a verdict survived the unconfirmed lease: %+v", got)
	}

	// A preflight under the lease that was wired with no confirming check refuses too.
	c = newReplayRunCase()
	c.probes = passingReplayProbes()
	got, err = runReplayPreflight(t.Context(), c.inst, replayPreflightDeps{
		kube: c.kube, ledger: c.ledger, inventory: &fenceInventory{kube: c.kube, checkHeld: c.held},
		manifest: c.manifest, probes: c.probes,
	})
	if err == nil || got.Ready {
		t.Fatalf("err = %v ready = %v, want a lease nobody confirmed refused", err, got.Ready)
	}
}

// An asset the operator's copy cannot read is an operational failure, not a refusal of the
// release's manifest: the exit code must not say the release was refused.
func TestReplayPreflightRunUnreadableAssetsAreNotARefusal(t *testing.T) {
	c := newReplayRunCase()
	c.manifest = func(string) (replaymanifest.Verified, error) {
		return replaymanifest.Verified{}, fmt.Errorf("%w: replay-manifest.json: permission denied", replaymanifest.ErrAssetUnreadable)
	}
	_, err := c.run(t)
	if err == nil || errors.Is(err, ErrReplayManifestRefused) {
		t.Fatalf("err = %v, want an operational failure that is not a manifest refusal", err)
	}
}

// A ledger read failure is an error, never an empty-evidence report.
func TestReplayPreflightRunInspectFailure(t *testing.T) {
	c := newReplayRunCase()
	c.probes = passingReplayProbes()
	c.ledger.err = errors.New("permission denied for function read_evidence")
	if _, err := c.run(t); err == nil || !strings.Contains(err.Error(), "read_evidence") {
		t.Fatalf("err = %v, want the inspection failure", err)
	}
}

func passingReplayProbes() []replayProbe {
	probes := replayProbes()
	for i := range probes {
		probes[i].run = func(context.Context) error { return nil }
	}
	return probes
}
