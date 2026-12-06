// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// The replay preflight against a real API server. Every object is created through the API and
// every Deployment and Pod status is written through its status subresource, so the
// preflight reads exactly what a cluster would show it, ownership UIDs included.
//
// 🔴 THE DESIRED STATE NEVER CHANGES ACROSS THE BAD FIXTURES. Each one starts from the same
// Deployments, with the same pod templates and the same approved image, and breaks exactly one
// thing that only the live inventory shows: an old Pod still running, a Pod pending, unready or
// held terminating, a running digest, a protocol advertisement, a controller that has not seen
// the generation. A judge that reads Deployment specs therefore passes every one of them, and
// the last subtest proves it does: templateOnlyReplayJudge is run over the same matrix and must
// be FOOLED by each live-state fixture, which is what makes the matrix able to tell a real
// preflight from a template check.

const (
	replayFixtureLevel = int64(1)
	replayFixtureAsOf  = int64(10_000_000)
)

var (
	replayApproved = "sha256:" + strings.Repeat("a", 64)
	replayOther    = "sha256:" + strings.Repeat("b", 64)
)

type replayFixture struct {
	t        *testing.T
	kube     kubernetes.Interface
	instance string
	ns       string
	areas    []string
	evidence []rolloutfence.Evidence
	deploy   map[string]*appsv1.Deployment
	sets     map[string]*appsv1.ReplicaSet
}

type replayPodSpec struct {
	area, name string
	set        *appsv1.ReplicaSet // nil: the area's current ReplicaSet
	phase      corev1.PodPhase
	ready      bool
	running    bool
	imageID    string
	finalizer  bool
	noEvidence bool
	evidence   func(*rolloutfence.Evidence)
	// previous is an earlier, terminated incarnation of the container (a restart).
	previous string
}

func replayImage(area string) string {
	return "registry.invalid/devicechain/" + area + "@" + replayApproved
}

func newReplayFixture(t *testing.T, kube kubernetes.Interface, instance string, areas []string) *replayFixture {
	t.Helper()
	fx := &replayFixture{t: t, kube: kube, instance: instance, ns: InstanceNamespace(instance), areas: areas,
		deploy: map[string]*appsv1.Deployment{}, sets: map[string]*appsv1.ReplicaSet{}}
	if _, err := kube.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: fx.ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("creating namespace %s: %v", fx.ns, err)
	}
	return fx
}

func replayTemplate(area string) corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": area, "devicechain.io/area": area}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: area, Image: replayImage(area)}}},
	}
}

// deployment creates the area's Deployment and its current ReplicaSet, and writes a fully
// rolled-out status for one replica.
func (fx *replayFixture) deployment(area string) {
	t := fx.t
	one := int32(1)
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: area, Namespace: fx.ns},
		Spec: appsv1.DeploymentSpec{
			Replicas: &one,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": area}},
			Template: replayTemplate(area),
		},
	}
	d, err := fx.kube.AppsV1().Deployments(fx.ns).Create(t.Context(), d, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("creating Deployment %s: %v", area, err)
	}
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
	if d, err = fx.kube.AppsV1().Deployments(fx.ns).UpdateStatus(t.Context(), d, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("writing Deployment %s status: %v", area, err)
	}
	fx.deploy[area] = d
	fx.sets[area] = fx.replicaSet(area, "current", d.Spec.Template, d.Name, d.UID)
}

// replicaSet creates a ReplicaSet controlled by the named owner, with the given pod template.
func (fx *replayFixture) replicaSet(area, hash string, template corev1.PodTemplateSpec, ownerName string, ownerUID types.UID) *appsv1.ReplicaSet {
	t := fx.t
	tpl := *template.DeepCopy()
	tpl.Labels[appsv1.DefaultDeploymentUniqueLabelKey] = hash
	one, yes := int32(1), true
	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: area + "-" + hash, Namespace: fx.ns,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: ownerName, UID: ownerUID, Controller: &yes}},
		},
		Spec: appsv1.ReplicaSetSpec{
			Replicas: &one,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": area, appsv1.DefaultDeploymentUniqueLabelKey: hash}},
			Template: tpl,
		},
	}
	rs, err := fx.kube.AppsV1().ReplicaSets(fx.ns).Create(t.Context(), rs, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("creating ReplicaSet %s: %v", rs.Name, err)
	}
	return rs
}

// oldReplicaSet is the previous revision of an area: its template carries an earlier image.
func (fx *replayFixture) oldReplicaSet(area string) *appsv1.ReplicaSet {
	tpl := replayTemplate(area)
	tpl.Spec.Containers[0].Image = "registry.invalid/devicechain/" + area + "@" + replayOther
	d := fx.deploy[area]
	return fx.replicaSet(area, "previous", tpl, d.Name, d.UID)
}

func (fx *replayFixture) pod(spec replayPodSpec) *corev1.Pod {
	t := fx.t
	set := spec.set
	if set == nil {
		set = fx.sets[spec.area]
	}
	yes := true
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: spec.name, Namespace: fx.ns, Labels: set.Spec.Template.Labels,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: set.Name, UID: set.UID, Controller: &yes}},
		},
		Spec: *set.Spec.Template.Spec.DeepCopy(),
	}
	if spec.finalizer {
		pod.Finalizers = []string{"devicechain.io/test-hold"}
	}
	pod, err := fx.kube.CoreV1().Pods(fx.ns).Create(t.Context(), pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("creating Pod %s: %v", spec.name, err)
	}
	incarnation := "containerd://" + spec.name
	pod.Status = corev1.PodStatus{Phase: spec.phase}
	if spec.phase == corev1.PodRunning {
		readyStatus := corev1.ConditionFalse
		if spec.ready {
			readyStatus = corev1.ConditionTrue
		}
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: readyStatus}}
		state := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
		if spec.running {
			state = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}}
		}
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name: spec.area, Image: pod.Spec.Containers[0].Image, ImageID: spec.imageID,
			ContainerID: incarnation, Ready: spec.ready, State: state,
		}}
		if spec.previous != "" {
			pod.Status.ContainerStatuses[0].RestartCount = 1
			pod.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 1, Reason: "Error", ContainerID: spec.previous,
			}}
		}
	}
	if pod, err = fx.kube.CoreV1().Pods(fx.ns).UpdateStatus(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("writing Pod %s status: %v", spec.name, err)
	}
	if !spec.noEvidence {
		digest := spec.imageID
		if _, d, ok := strings.Cut(digest, "@"); ok {
			digest = d
		}
		ev := rolloutfence.Evidence{
			Area: spec.area, PodUID: string(pod.UID), PodName: pod.Name, Incarnation: incarnation,
			ImageDigest: digest, Level: replayFixtureLevel, LastSeenMillis: replayFixtureAsOf - 1000,
		}
		if spec.evidence != nil {
			spec.evidence(&ev)
		}
		fx.evidence = append(fx.evidence, ev)
	}
	return pod
}

// healthyPod is a Pod of the area's current revision, running and ready on the approved image,
// with fresh evidence at the required level.
func healthyPod(area, name string) replayPodSpec {
	return replayPodSpec{area: area, name: name, phase: corev1.PodRunning, ready: true, running: true,
		imageID: "docker-pullable://registry.invalid/devicechain/" + area + "@" + replayApproved}
}

func (fx *replayFixture) input() replayPreflightInput {
	approved := rolloutfence.Manifest{}
	levels := map[string]int64{}
	for _, area := range append(slices.Clone(replayWriterAreas), replayLivePublisherAreas...) {
		approved[area] = map[string]int64{replayApproved: replayFixtureLevel}
		levels[area] = replayFixtureLevel
	}
	return replayPreflightInput{
		Instance: fx.instance, Areas: fx.areas, Approved: approved, Levels: levels,
		Evidence: fx.evidence, AsOfMillis: replayFixtureAsOf, Lifetime: rolloutfence.DefaultHeartbeatLifetime,
	}
}

// replayCase is one fixture and what the preflight must say about it. want is the blocker that
// names the defect; isolated says every other blocker (if any) is on the same Pod or area.
type replayCase struct {
	name string
	// live says the defect is in live state only, so a template-only judge must miss it.
	live  bool
	build func(fx *replayFixture)
	want  ReplayPreflightBlocker // Pod is a name; Area and Reason must match
}

var replayEnabled = []string{"user-management", "device-management", "event-sources", "event-management"}

// baseline is every required workload healthy: the starting point of every case.
func (fx *replayFixture) baseline(skip ...string) {
	for _, area := range replayRequiredAreas(fx.areas) {
		if slices.Contains(skip, area) {
			continue
		}
		fx.deployment(area)
		fx.pod(healthyPod(area, area+"-0"))
	}
}

func replayCases() []replayCase {
	return []replayCase{
		{name: "an old running Pod behind an updated event-management", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			old := healthyPod("event-management", "event-management-old")
			old.set = fx.oldReplicaSet("event-management")
			fx.pod(old)
		}, want: ReplayPreflightBlocker{Area: "event-management", Pod: "event-management-old", Reason: ReplayPodNotCurrent}},
		{name: "an old running Pod behind an updated device-management", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			old := healthyPod("device-management", "device-management-old")
			old.set = fx.oldReplicaSet("device-management")
			fx.pod(old)
		}, want: ReplayPreflightBlocker{Area: "device-management", Pod: "device-management-old", Reason: ReplayPodNotCurrent}},
		{name: "a Pod under an impostor ReplicaSet that names the Deployment with another UID", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			spec := healthyPod("device-management", "device-management-impostor")
			spec.set = fx.replicaSet("device-management", "impostor", replayTemplate("device-management"), "device-management", "00000000-0000-0000-0000-000000000000")
			fx.pod(spec)
		}, want: ReplayPreflightBlocker{Area: "device-management", Pod: "device-management-impostor", Reason: ReplayPodNotCurrent}},
		{name: "a pending device-management Pod", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			fx.pod(replayPodSpec{area: "device-management", name: "device-management-pending", phase: corev1.PodPending, noEvidence: true})
		}, want: ReplayPreflightBlocker{Area: "device-management", Pod: "device-management-pending", Reason: ReplayPodNotReady}},
		{name: "an unready device-management Pod", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			spec := healthyPod("device-management", "device-management-unready")
			spec.ready = false
			fx.pod(spec)
		}, want: ReplayPreflightBlocker{Area: "device-management", Pod: "device-management-unready", Reason: ReplayPodNotReady}},
		{name: "a device-management Pod held terminating by a finalizer", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			spec := healthyPod("device-management", "device-management-terminating")
			spec.finalizer = true
			pod := fx.pod(spec)
			if err := fx.kube.CoreV1().Pods(fx.ns).Delete(fx.t.Context(), pod.Name, metav1.DeleteOptions{}); err != nil {
				fx.t.Fatalf("deleting Pod %s: %v", pod.Name, err)
			}
			got, err := fx.kube.CoreV1().Pods(fx.ns).Get(fx.t.Context(), pod.Name, metav1.GetOptions{})
			if err != nil || got.DeletionTimestamp == nil {
				fx.t.Fatalf("the finalizer did not hold Pod %s terminating: %v", pod.Name, err)
			}
		}, want: ReplayPreflightBlocker{Area: "device-management", Pod: "device-management-terminating", Reason: ReplayPodTerminating}},
		{name: "a missing event-management Deployment", build: func(fx *replayFixture) {
			fx.baseline("event-management")
		}, want: ReplayPreflightBlocker{Area: "event-management", Reason: ReplayWorkloadMissing}},
		{name: "a missing device-management Deployment", build: func(fx *replayFixture) {
			fx.baseline("device-management")
		}, want: ReplayPreflightBlocker{Area: "device-management", Reason: ReplayWorkloadMissing}},
		{name: "an enabled live publisher with no Deployment", build: func(fx *replayFixture) {
			fx.areas = append(slices.Clone(fx.areas), "lwm2m-ingest")
			fx.baseline("lwm2m-ingest")
		}, want: ReplayPreflightBlocker{Area: "lwm2m-ingest", Reason: ReplayWorkloadMissing}},
		{name: "a blank running digest", live: true, build: func(fx *replayFixture) {
			fx.baseline("event-sources")
			fx.deployment("event-sources")
			spec := healthyPod("event-sources", "event-sources-0")
			spec.imageID = ""
			spec.evidence = func(e *rolloutfence.Evidence) { e.ImageDigest = replayApproved }
			fx.pod(spec)
		}, want: ReplayPreflightBlocker{Area: "event-sources", Pod: "event-sources-0", Reason: ReplayUnapprovedImage}},
		{name: "a replaced running digest", live: true, build: func(fx *replayFixture) {
			fx.baseline("event-management")
			fx.deployment("event-management")
			spec := healthyPod("event-management", "event-management-0")
			spec.imageID = "docker-pullable://registry.invalid/devicechain/event-management@" + replayOther
			fx.pod(spec) // its evidence honestly advertises the replaced digest
		}, want: ReplayPreflightBlocker{Area: "event-management", Pod: "event-management-0", Reason: ReplayUnapprovedImage}},
		{name: "a stale protocol advertisement", live: true, build: func(fx *replayFixture) {
			fx.baseline("device-management")
			fx.deployment("device-management")
			spec := healthyPod("device-management", "device-management-0")
			spec.evidence = func(e *rolloutfence.Evidence) {
				e.LastSeenMillis = replayFixtureAsOf - 2*rolloutfence.DefaultHeartbeatLifetime.Milliseconds()
			}
			fx.pod(spec)
		}, want: ReplayPreflightBlocker{Area: "device-management", Pod: "device-management-0", Reason: "EVIDENCE_" + ReplayPreflightReason(rolloutfence.StaleAdvertisement)}},
		{name: "no protocol advertisement for the running incarnation", live: true, build: func(fx *replayFixture) {
			fx.baseline("event-management")
			fx.deployment("event-management")
			spec := healthyPod("event-management", "event-management-0")
			spec.evidence = func(e *rolloutfence.Evidence) { e.Incarnation = "containerd://a-previous-incarnation" }
			fx.pod(spec)
		}, want: ReplayPreflightBlocker{Area: "event-management", Pod: "event-management-0", Reason: "EVIDENCE_" + ReplayPreflightReason(rolloutfence.MissingAdvertisement)}},
		{name: "a protocol level below the replay requirement", live: true, build: func(fx *replayFixture) {
			fx.baseline("event-sources")
			fx.deployment("event-sources")
			spec := healthyPod("event-sources", "event-sources-0")
			spec.evidence = func(e *rolloutfence.Evidence) { e.Level = replayFixtureLevel - 1 }
			fx.pod(spec)
		}, want: ReplayPreflightBlocker{Area: "event-sources", Pod: "event-sources-0", Reason: "EVIDENCE_" + ReplayPreflightReason(rolloutfence.ProtocolTooLow)}},
		{name: "observedGeneration behind with green replica counts", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			d := fx.deploy["device-management"]
			d.Status.ObservedGeneration = d.Generation - 1
			if _, err := fx.kube.AppsV1().Deployments(fx.ns).UpdateStatus(fx.t.Context(), d, metav1.UpdateOptions{}); err != nil {
				fx.t.Fatalf("writing Deployment status: %v", err)
			}
		}, want: ReplayPreflightBlocker{Area: "device-management", Reason: ReplayRolloutIncomplete}},
		{name: "evidence for a departed Pod with a fresh heartbeat", live: true, build: func(fx *replayFixture) {
			fx.baseline()
			// Force-deleted from a lost node: the Pod object is gone, its last heartbeat is not old.
			fx.evidence = append(fx.evidence, rolloutfence.Evidence{
				Area: "event-management", PodUID: "0e4c6a52-0000-4000-8000-00000000dead", PodName: "event-management-gone",
				Incarnation: "containerd://event-management-gone", ImageDigest: replayApproved,
				Level: replayFixtureLevel, LastSeenMillis: replayFixtureAsOf - 1000,
			})
		}, want: ReplayPreflightBlocker{Area: "event-management", Pod: "event-management-gone", Reason: "EVIDENCE_" + ReplayPreflightReason(rolloutfence.UnexpiredDeparture)}},
		{name: "evidence for an earlier incarnation of a restarted device-management container", live: true, build: func(fx *replayFixture) {
			fx.baseline("device-management")
			fx.deployment("device-management")
			spec := healthyPod("device-management", "device-management-0")
			spec.previous = "containerd://device-management-0-before-restart"
			pod := fx.pod(spec)
			fx.evidence = append(fx.evidence, rolloutfence.Evidence{
				Area: "device-management", PodUID: string(pod.UID), PodName: pod.Name, Incarnation: spec.previous,
				ImageDigest: replayApproved, Level: replayFixtureLevel, LastSeenMillis: replayFixtureAsOf - 1000,
			})
		}, want: ReplayPreflightBlocker{Area: "device-management", Pod: "device-management-0", Reason: "EVIDENCE_" + ReplayPreflightReason(rolloutfence.UnexpiredDeparture)}},
		{name: "a rolled-out event-sources whose Pods are all gone", live: true, build: func(fx *replayFixture) {
			fx.baseline("event-sources")
			fx.deployment("event-sources")
		}, want: ReplayPreflightBlocker{Area: "event-sources", Reason: ReplayNoServingProcess}},
		{name: "every Pod of an area on the previous revision", live: true, build: func(fx *replayFixture) {
			fx.baseline("event-management")
			fx.deployment("event-management")
			if err := fx.kube.AppsV1().ReplicaSets(fx.ns).Delete(fx.t.Context(), fx.sets["event-management"].Name, metav1.DeleteOptions{}); err != nil {
				fx.t.Fatal(err)
			}
			spec := healthyPod("event-management", "event-management-0")
			spec.set = fx.oldReplicaSet("event-management")
			fx.pod(spec)
		}, want: ReplayPreflightBlocker{Area: "event-management", Reason: ReplayNoCurrentRevision}},
	}
}

func startReplayAPIServer(t *testing.T) kubernetes.Interface {
	t.Helper()
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting the replay preflight test API server: %v; install envtest with: %s", err, envtestVersionHint)
	}
	t.Cleanup(func() { _ = env.Stop() })
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return kube
}

// judge is the suite's verdict on one fixture: nil when the blockers name the defect and say
// nothing about a process or workload the fixture left healthy.
func (c replayCase) judge(blockers []ReplayPreflightBlocker) error {
	if !slices.ContainsFunc(blockers, func(b ReplayPreflightBlocker) bool {
		return b.Area == c.want.Area && b.Pod == c.want.Pod && b.Reason == c.want.Reason
	}) {
		return fmt.Errorf("no %s blocker for %s %q: %+v", c.want.Reason, c.want.Area, c.want.Pod, blockers)
	}
	for _, b := range blockers {
		if b.Area != c.want.Area || (c.want.Pod != "" && b.Pod != "" && b.Pod != c.want.Pod) {
			return fmt.Errorf("a blocker outside the defect %s %q: %+v", c.want.Area, c.want.Pod, b)
		}
	}
	return nil
}

func TestReplayPreflightAgainstAnAPIServer(t *testing.T) {
	t.Parallel()
	kube := startReplayAPIServer(t)

	t.Run("every required workload healthy passes", func(t *testing.T) {
		fx := newReplayFixture(t, kube, "rpfok", replayEnabled)
		fx.baseline()
		// A publisher the profile does not enable is not required, and its absence blocks nothing.
		report, err := replayPreflight(t.Context(), kube, fx.input())
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Blockers) != 0 {
			t.Fatalf("a healthy instance is blocked: %+v", report.Blockers)
		}
		if want := []string{"device-management", "event-management", "event-sources"}; !slices.Equal(report.Required, want) {
			t.Fatalf("required workloads %v, want %v", report.Required, want)
		}
		if !slices.Equal(report.Rollout.Recreate, []string{"event-management"}) {
			t.Fatalf("with no watermark the requested rollout is %+v, want Recreate for event-management alone", report.Rollout)
		}
		in := fx.input()
		in.WatermarkSealed = true
		if report, err = replayPreflight(t.Context(), kube, in); err != nil || len(report.Rollout.Recreate) != 0 || len(report.Blockers) != 0 {
			t.Fatalf("with a sealed watermark: %+v, %v; want no recreate and no blockers", report, err)
		}
	})

	// The counterweight to the departure cases below: a departed process whose drain is
	// recorded, and one whose heartbeat is past twice the lifetime (a raise records its drain),
	// block nothing — so the check is the raise's rule, not "any extra evidence blocks".
	t.Run("departures the raise would accept pass", func(t *testing.T) {
		fx := newReplayFixture(t, kube, "rpfdrained", replayEnabled)
		fx.baseline()
		fx.evidence = append(fx.evidence,
			rolloutfence.Evidence{Area: "event-management", PodUID: "0e4c6a52-0000-4000-8000-00000000d001", PodName: "event-management-drained",
				Incarnation: "containerd://drained", ImageDigest: replayApproved, Level: replayFixtureLevel, LastSeenMillis: replayFixtureAsOf - 1000, Drained: true},
			rolloutfence.Evidence{Area: "device-management", PodUID: "0e4c6a52-0000-4000-8000-00000000d002", PodName: "device-management-long-gone",
				Incarnation: "containerd://long-gone", ImageDigest: replayApproved, Level: replayFixtureLevel,
				LastSeenMillis: replayFixtureAsOf - 3*rolloutfence.DefaultHeartbeatLifetime.Milliseconds()})
		report, err := replayPreflight(t.Context(), kube, fx.input())
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Blockers) != 0 {
			t.Fatalf("departures a raise accepts are blocked: %+v", report.Blockers)
		}
	})

	t.Run("a lease lost after the inventory refuses", func(t *testing.T) {
		fx := newReplayFixture(t, kube, "rpflease", replayEnabled)
		fx.baseline()
		in := fx.input()
		lost := errors.New("the instance operation lease is held by another dcctl")
		in.CheckHeld = func(context.Context) error { return lost }
		if _, err := replayPreflight(t.Context(), kube, in); !errors.Is(err, lost) {
			t.Fatalf("the preflight returned %v with its lease lost, want the lease error", err)
		}
	})

	cases := replayCases()
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := newReplayFixture(t, kube, fmt.Sprintf("rpf%d", i), replayEnabled)
			c.build(fx)
			report, err := replayPreflight(t.Context(), kube, fx.input())
			if err != nil {
				t.Fatal(err)
			}
			if err := c.judge(report.Blockers); err != nil {
				t.Fatal(err)
			}
			// 🔴 The counterweight: the same live state judged from the Deployments alone. For
			// every live-state case it must PASS the instance, i.e. this suite's own verdict
			// must reject it — otherwise the fixture changed a template, and a template-only
			// preflight could pass the suite.
			if c.live {
				only, err := templateOnlyReplayJudge(t.Context(), kube, fx.input())
				if err != nil {
					t.Fatal(err)
				}
				if c.judge(only) == nil {
					t.Fatalf("a template-only judge found this defect (%+v): the fixture changed desired state", only)
				}
			}
		})
	}
}

// templateOnlyReplayJudge is the preflight this suite exists to refuse: it reads each required
// Deployment and its pod template's image, and nothing that is running.
func templateOnlyReplayJudge(ctx context.Context, kube kubernetes.Interface, in replayPreflightInput) ([]ReplayPreflightBlocker, error) {
	var blockers []ReplayPreflightBlocker
	for _, area := range replayRequiredAreas(in.Areas) {
		d, err := kube.AppsV1().Deployments(InstanceNamespace(in.Instance)).Get(ctx, area, metav1.GetOptions{})
		if err != nil {
			blockers = append(blockers, ReplayPreflightBlocker{Area: area, Reason: ReplayWorkloadMissing})
			continue
		}
		for _, c := range d.Spec.Template.Spec.Containers {
			if _, digest, _ := strings.Cut(c.Image, "@"); in.Approved[area][digest] == 0 {
				blockers = append(blockers, ReplayPreflightBlocker{Area: area, Reason: ReplayUnapprovedImage})
			}
		}
	}
	return blockers, nil
}
