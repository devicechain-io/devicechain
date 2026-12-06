// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

type fakeFenceLedger struct {
	raise   func(context.Context, map[string]int64, rolloutfence.Observe) error
	inspect func(context.Context, []string, rolloutfence.Observe) (rolloutfence.Inspection, error)
}

func (f fakeFenceLedger) Raise(ctx context.Context, levels map[string]int64, observe rolloutfence.Observe) error {
	return f.raise(ctx, levels, observe)
}

func (f fakeFenceLedger) Inspect(ctx context.Context, areas []string, observe rolloutfence.Observe) (rolloutfence.Inspection, error) {
	return f.inspect(ctx, areas, observe)
}

const (
	fenceTestInstance = "lab"
	fenceTestArea     = "event-management"
)

func fenceTestRollout() (*appsv1.Deployment, *appsv1.ReplicaSet, *appsv1.ReplicaSet) {
	ns := InstanceNamespace(fenceTestInstance)
	labels := map[string]string{"app": fenceTestArea}
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: fenceTestArea, Namespace: ns, UID: "deployment", Generation: 2,
			Annotations: map[string]string{revisionAnnotation: "2"},
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: fenceTestArea, Image: "event:new"}}},
			},
		},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1},
	}
	rs := func(revision string) *appsv1.ReplicaSet {
		return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
			Name: "rs-" + revision, Namespace: ns, UID: types.UID("rs-" + revision),
			Annotations: map[string]string{revisionAnnotation: revision},
			Labels:      map[string]string{"app": fenceTestArea, appsv1.DefaultDeploymentUniqueLabelKey: revision},
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(d, appsv1.SchemeGroupVersion.WithKind("Deployment")),
			},
		}}
	}
	return d, rs("1"), rs("2")
}

func fenceTestPod(rs *appsv1.ReplicaSet, name string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: rs.Namespace, UID: types.UID(name + "-uid"), Labels: rs.Labels,
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(rs, appsv1.SchemeGroupVersion.WithKind("ReplicaSet")),
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "sidecar", ContainerID: "containerd://sidecar", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{
					Name: fenceTestArea, ContainerID: "containerd://" + name,
					ImageID: "docker-pullable://example/event@sha256:" + strings.Repeat("a", 64),
					State:   corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
			},
		},
	}
}

func TestRolloutFenceRaiseIncludesEveryRevisionAndTerminatingPods(t *testing.T) {
	for _, test := range []struct {
		name, pod, replicaSet string
		reason                rolloutfence.Reason
	}{
		{"old revision", "old", "rs-1", rolloutfence.MissingAdvertisement},
		{"terminating", "current", "rs-2", rolloutfence.ProcessNotRunning},
		{"separate credential holder", "worker", "", rolloutfence.UnrecognizedOwner},
		{"compatible", "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, oldRS, currentRS := fenceTestRollout()
			current := fenceTestPod(currentRS, "current")
			objects := []runtime.Object{d, oldRS, currentRS, current}
			// A Pod with the current hash and a different controller is unrelated.
			strayRS := currentRS.DeepCopy()
			strayRS.UID = "foreign-rs"
			objects = append(objects, fenceTestPod(strayRS, "unrelated"))
			if test.pod == "old" {
				old := fenceTestPod(oldRS, "old")
				old.Labels = map[string]string{"app": "old-selector"}
				objects = append(objects, old)
			} else if test.pod == "current" {
				now := metav1.Now()
				current.DeletionTimestamp = &now
			} else if test.pod == "worker" {
				worker := fenceTestPod(strayRS, "worker")
				worker.OwnerReferences = nil
				worker.Spec.Containers = []corev1.Container{{
					Name: fenceTestArea,
					EnvFrom: []corev1.EnvFromSource{{
						SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{
							Name: areaDatabaseSecretName(fenceTestInstance, fenceTestArea),
						}},
					}},
				}}
				objects = append(objects, worker)
			}
			kube := fake.NewSimpleClientset(objects...)
			require.Equal(t, d.Generation, d.Status.ObservedGeneration)
			require.EqualValues(t, 1, d.Status.UpdatedReplicas)
			require.Equal(t, d.Status.UpdatedReplicas, d.Status.Replicas)
			currentRevision, ok := currentRevisionPods(t.Context(), kube, d)
			require.True(t, ok)
			for _, pod := range currentRevision {
				require.NotEqual(t, "old", pod.Name)
			}
			checks := 0
			inventory := &fenceInventory{kube: kube, checkHeld: func(context.Context) error {
				checks++
				return nil
			}}
			ledger := fakeFenceLedger{raise: func(ctx context.Context, levels map[string]int64, observe rolloutfence.Observe) error {
				require.Equal(t, map[string]int64{fenceTestArea: 2}, levels)
				processes, err := observe(ctx, fenceTestInstance, []string{fenceTestArea}, nil)
				require.NoError(t, err)
				require.NotEmpty(t, processes)
				for _, p := range processes {
					require.NotEqual(t, "unrelated-uid", p.PodUID)
					require.Equal(t, "sha256:"+strings.Repeat("a", 64), p.ImageDigest)
					require.Equal(t, "containerd://"+strings.TrimSuffix(p.PodUID, "-uid"), p.Incarnation)
					if p.PodUID == "old-uid" || p.PodUID == "worker-uid" || p.State == rolloutfence.Terminating {
						return &rolloutfence.BlockedError{Blockers: []rolloutfence.Blocker{{
							Area: p.Area, PodUID: p.PodUID, Incarnation: p.Incarnation, Reason: test.reason,
						}}}
					}
				}
				return nil
			}}
			result, err := raiseRolloutFence(t.Context(), fenceTestInstance, fenceTestArea, 2, ledger, inventory)
			require.Equal(t, 1, checks)
			if test.reason == "" {
				require.NoError(t, err)
				require.Equal(t, "committed", result.Outcome)
				return
			}
			require.ErrorIs(t, err, rolloutfence.ErrBlocked)
			require.Equal(t, "blocked", result.Outcome)
			require.Equal(t, []RolloutFenceBlocker{{
				Pod: test.pod, PodUID: test.pod + "-uid", ReplicaSet: test.replicaSet,
				Incarnation: "containerd://" + test.pod, Reason: test.reason, Message: test.reason.Message(),
			}}, result.Blockers)
		})
	}
}

func TestRolloutFenceStatusReportsStaleHeartbeatAndRecordedDrain(t *testing.T) {
	d, _, rs := fenceTestRollout()
	pod := fenceTestPod(rs, "current")
	kube := fake.NewSimpleClientset(d, rs, pod)
	inventory := &fenceInventory{kube: kube}
	ledger := fakeFenceLedger{inspect: func(ctx context.Context, areas []string, observe rolloutfence.Observe) (rolloutfence.Inspection, error) {
		require.Equal(t, []string{fenceTestArea}, areas)
		processes, err := observe(ctx, fenceTestInstance, areas, nil)
		require.NoError(t, err)
		require.Len(t, processes, 1)
		p := processes[0]
		return rolloutfence.Inspection{
			Status: rolloutfence.Status{
				Floors: map[string]int64{fenceTestArea: 1, "automation": 0},
				Blockers: []rolloutfence.Blocker{
					{Area: fenceTestArea, PodUID: p.PodUID, Incarnation: p.Incarnation, Reason: rolloutfence.StaleAdvertisement},
				},
			},
			NextLevels: map[string]int64{fenceTestArea: 2, "automation": 1},
			Evidence: []rolloutfence.Evidence{
				{Area: fenceTestArea, PodUID: "retired", Incarnation: "stopped", Drained: true},
				{Area: fenceTestArea, PodUID: p.PodUID, Incarnation: p.Incarnation, Level: 2, LastSeenMillis: 1234, ImageDigest: p.ImageDigest},
			},
		}, nil
	}}
	report, err := inspectRolloutFence(t.Context(), fenceTestInstance, []string{fenceTestArea}, ledger, inventory)
	require.NoError(t, err)
	require.Len(t, report.Areas, 2)
	require.Equal(t, "automation", report.Areas[0].Area)
	require.NotNil(t, report.Areas[0].Blockers)
	require.NotNil(t, report.Areas[0].Processes)
	area := report.Areas[1]
	require.EqualValues(t, 1, area.Floor)
	require.EqualValues(t, 2, *area.NextLevel)
	require.Len(t, area.Processes, 2)
	require.Equal(t, "current", area.Processes[0].Pod)
	require.Equal(t, "running", area.Processes[0].State)
	require.EqualValues(t, 2, *area.Processes[0].ProtocolLevel)
	require.Equal(t, time.UnixMilli(1234).UTC(), *area.Processes[0].LastHeartbeat)
	require.False(t, area.Processes[0].DrainRecorded)
	require.Equal(t, "unobserved", area.Processes[1].State)
	require.True(t, area.Processes[1].DrainRecorded)
	require.Nil(t, area.Processes[1].LastHeartbeat)
	require.Equal(t, []RolloutFenceBlocker{{
		Pod: pod.Name, PodUID: string(pod.UID), ReplicaSet: rs.Name, Incarnation: "containerd://current",
		Reason: rolloutfence.StaleAdvertisement, Message: rolloutfence.StaleAdvertisement.Message(),
	}}, area.Blockers)
	for _, action := range kube.Actions() {
		require.Equal(t, "list", action.GetVerb())
	}
}

func TestRolloutFenceRaisePreservesTheOwnerRefusalToLower(t *testing.T) {
	ledger := fakeFenceLedger{raise: func(_ context.Context, levels map[string]int64, _ rolloutfence.Observe) error {
		require.Equal(t, map[string]int64{fenceTestArea: 1}, levels)
		return rolloutfence.ErrLowerFloor
	}}
	result, err := raiseRolloutFence(t.Context(), fenceTestInstance, fenceTestArea, 1, ledger, &fenceInventory{})
	require.ErrorIs(t, err, rolloutfence.ErrLowerFloor)
	require.Equal(t, "lower_floor", result.Outcome)
}

func TestRolloutFenceInventoryFindsLabeledOrphanAndSkipsFinishedJobs(t *testing.T) {
	d, _, rs := fenceTestRollout()
	current := fenceTestPod(rs, "current")
	orphanRS := rs.DeepCopy()
	orphanRS.UID = "orphaned-replicaset"
	orphan := fenceTestPod(orphanRS, "orphan")
	orphan.Labels = map[string]string{"devicechain.io/area": fenceTestArea}
	objects := []runtime.Object{d, rs, current, orphan}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "migrate", UID: "job"}}
	for _, phase := range []corev1.PodPhase{corev1.PodSucceeded, corev1.PodFailed} {
		p := fenceTestPod(rs, "migrate-"+string(phase))
		p.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))}
		p.Labels = map[string]string{"devicechain.io/area": fenceTestArea, "devicechain.io/component": "area-migrate"}
		p.Status.Phase = phase
		p.Status.ContainerStatuses = nil
		objects = append(objects, p)
	}
	pods, err := listFencePods(t.Context(), fake.NewSimpleClientset(objects...), fenceTestInstance, []string{fenceTestArea})
	require.NoError(t, err)
	require.Len(t, pods, 2)
	require.Equal(t, "orphan", pods[1].name)
	require.Equal(t, rolloutfence.UnknownController, pods[1].State)
}

func TestRolloutFenceInventoryRecoversAfterOOMRestart(t *testing.T) {
	d, _, rs := fenceTestRollout()
	pod := fenceTestPod(rs, "restarted")
	container := &pod.Status.ContainerStatuses[1]
	old := rolloutfence.Evidence{Area: fenceTestArea, PodUID: string(pod.UID), PodName: pod.Name, Incarnation: container.ContainerID}
	container.ContainerID = "containerd://replacement"
	container.RestartCount = 1
	kube := fake.NewSimpleClientset(d, rs, pod)
	api := kube.CoreV1().Pods(pod.Namespace)
	inventory := &fenceInventory{kube: kube}
	observe := func() []rolloutfence.Process {
		t.Helper()
		processes, err := inventory.observe(t.Context(), fenceTestInstance, []string{fenceTestArea}, []rolloutfence.Evidence{old})
		require.NoError(t, err)
		return processes
	}
	// Another ID and a restart count cannot prove exactly which process exited.
	current := observe()
	require.Len(t, current, 1)
	require.Equal(t, container.ContainerID, current[0].Incarnation)
	container.LastTerminationState.Terminated = &corev1.ContainerStateTerminated{
		ContainerID: "containerd://different-old-container", Reason: "OOMKilled", ExitCode: 137,
	}
	_, err := api.UpdateStatus(t.Context(), pod, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, current, observe())
	container.LastTerminationState.Terminated.ContainerID = old.Incarnation
	_, err = api.UpdateStatus(t.Context(), pod, metav1.UpdateOptions{})
	require.NoError(t, err)
	processes := observe()
	require.Equal(t, append(current, rolloutfence.Process{
		Area: old.Area, PodUID: old.PodUID, PodName: old.PodName, Incarnation: old.Incarnation,
		State: rolloutfence.ContainerExited,
	}), processes)

	// Contradictory status that still shows that identity running is unsafe.
	pod.Status.ContainerStatuses[0].ContainerID = old.Incarnation
	_, err = api.UpdateStatus(t.Context(), pod, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, current, observe())
}

func TestRolloutFenceInventoryRecoversWithTerminalPodsStillPresent(t *testing.T) {
	for _, phase := range []corev1.PodPhase{corev1.PodFailed, corev1.PodSucceeded} {
		t.Run(string(phase), func(t *testing.T) {
			d, _, rs := fenceTestRollout()
			old := fenceTestPod(rs, "evicted")
			old.Status.Phase = phase
			if phase == corev1.PodFailed {
				old.Status.Reason = "Evicted"
			}
			current := fenceTestPod(rs, "replacement")
			kube := fake.NewSimpleClientset(d, rs, current, old)
			inventory := &fenceInventory{kube: kube}
			recorded := []rolloutfence.Evidence{{
				Area: fenceTestArea, PodName: old.Name, PodUID: string(old.UID), Incarnation: "containerd://evicted",
			}}
			observe := func() []rolloutfence.Process {
				t.Helper()
				processes, err := inventory.observe(t.Context(), fenceTestInstance, []string{fenceTestArea}, recorded)
				require.NoError(t, err)
				return processes
			}
			// A phase update that still reports a running container must block.
			require.Contains(t, observe(), rolloutfence.Process{
				Area: fenceTestArea, PodName: old.Name, PodUID: string(old.UID), Incarnation: recorded[0].Incarnation,
				State: rolloutfence.Pending, ImageDigest: "sha256:" + strings.Repeat("a", 64),
			})
			for i := range old.Status.ContainerStatuses {
				status := &old.Status.ContainerStatuses[i]
				status.State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: status.ContainerID}}
			}
			_, err := kube.CoreV1().Pods(old.Namespace).UpdateStatus(t.Context(), old, metav1.UpdateOptions{})
			require.NoError(t, err)
			processes := observe()
			require.Len(t, processes, 2)
			require.Equal(t, rolloutfence.Running, processes[0].State)
			require.Equal(t, string(current.UID), processes[0].PodUID)
			require.Equal(t, rolloutfence.Departed, processes[1].State)
			require.Equal(t, recorded[0].Incarnation, processes[1].Incarnation)

			if phase == corev1.PodFailed {
				old.Status.Reason = "NodeLost"
				_, err = kube.CoreV1().Pods(old.Namespace).UpdateStatus(t.Context(), old, metav1.UpdateOptions{})
				require.NoError(t, err)
				for _, p := range observe() {
					require.NotEqual(t, rolloutfence.Departed, p.State)
				}
			}
		})
	}
}

func TestRolloutFenceVerifiesDeparturesByNameAndUID(t *testing.T) {
	d, _, rs := fenceTestRollout()
	current := fenceTestPod(rs, "replacement")
	retained := fenceTestPod(rs, "retained")
	retained.OwnerReferences = nil
	retained.Labels = nil
	kube := fake.NewSimpleClientset(d, rs, current, retained)
	record := func(name, uid string) rolloutfence.Evidence {
		return rolloutfence.Evidence{Area: fenceTestArea, PodName: name, PodUID: uid, Incarnation: "old-container"}
	}
	inventory := &fenceInventory{kube: kube}
	processes, err := inventory.observe(t.Context(), fenceTestInstance, []string{fenceTestArea}, []rolloutfence.Evidence{
		record(current.Name, "previous-uid"),
		record("vanished", "vanished-uid"),
		record(retained.Name, string(retained.UID)),
	})
	require.NoError(t, err)
	require.Len(t, processes, 3)
	require.Equal(t, string(current.UID), processes[0].PodUID)
	for _, p := range processes[1:] {
		require.Equal(t, rolloutfence.Departed, p.State)
	}
	require.Equal(t, "previous-uid", processes[1].PodUID)
	require.Equal(t, "vanished-uid", processes[2].PodUID)
}

func TestRolloutFenceInventoriesUnattributedSharedLoginHolder(t *testing.T) {
	d, _, rs := fenceTestRollout()
	current := fenceTestPod(rs, "current")
	worker := fenceTestPod(rs, "worker")
	worker.OwnerReferences = nil
	worker.Spec.Containers = []corev1.Container{{
		Name: fenceTestArea,
		EnvFrom: []corev1.EnvFromSource{{
			SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{
				Name: instanceRdbSecretName(fenceTestInstance),
			}},
		}},
	}}
	pods, err := listFencePods(t.Context(), fake.NewSimpleClientset(d, rs, current, worker),
		fenceTestInstance, []string{fenceTestArea, "device-management", "event-processing"})
	require.NoError(t, err)
	require.Len(t, pods, 3)
	for _, p := range pods[1:] {
		require.Equal(t, "worker", p.PodName)
		require.Equal(t, rolloutfence.UnknownController, p.State)
	}
	require.Equal(t, "device-management", pods[1].Area)
	require.Equal(t, "event-processing", pods[2].Area)
}

func TestRolloutFenceLeaseHasItsOwnDeadline(t *testing.T) {
	d, _, rs := fenceTestRollout()
	pod := fenceTestPod(rs, "current")
	leaseErr := fmt.Errorf("lease lost")
	inventory := &fenceInventory{
		kube: fake.NewSimpleClientset(d, rs, pod),
		checkHeld: func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			require.WithinDuration(t, time.Now().Add(10*time.Second), deadline, time.Second)
			return leaseErr
		},
	}
	_, err := inventory.observe(t.Context(), fenceTestInstance, []string{fenceTestArea}, nil)
	require.ErrorIs(t, err, leaseErr)
}
