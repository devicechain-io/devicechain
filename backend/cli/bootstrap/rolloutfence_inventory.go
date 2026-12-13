// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

type fencePod struct {
	rolloutfence.Process
	name, replicaSet, container string
	// replicaSetUID is the controlling ReplicaSet of a Deployment Pod, empty for any
	// other Pod. ready is the Pod's Ready condition. The replay preflight judges both.
	replicaSetUID types.UID
	ready         bool
}

type fenceInventory struct {
	kube      kubernetes.Interface
	checkHeld func(context.Context) error
	// confirmHeld asks the API server and fails on any answer short of "still ours", a
	// transient failure included (Claim.ConfirmHeld). A judgment a command reports as its
	// verdict is confirmed with it; checkHeld is the step fence.
	confirmHeld func(context.Context) error
	pods        []fencePod
}

const (
	fenceInventoryTimeout  = 30 * time.Second
	fenceLeaseCheckTimeout = 10 * time.Second
	// fenceWriteWindow bounds one fence write after its lease check: the ledger's bounded
	// retry of a busy prepare, commit or abort (three attempts inside three seconds), with
	// room to spare. A check before a write must leave at least this much of the lease.
	fenceWriteWindow = 15 * time.Second
)

func (i *fenceInventory) observe(ctx context.Context, instance string, areas []string, recorded []rolloutfence.Evidence) ([]rolloutfence.Process, error) {
	inventoryCtx, cancel := context.WithTimeout(ctx, fenceInventoryTimeout)
	defer cancel()
	pods, err := listFencePods(inventoryCtx, i.kube, instance, areas)
	if err != nil {
		return nil, err
	}
	departed, err := verifyFenceDepartures(inventoryCtx, i.kube, instance, pods, recorded)
	if err != nil {
		return nil, err
	}
	if i.checkHeld != nil {
		leaseCtx, cancel := context.WithTimeout(ctx, fenceLeaseCheckTimeout)
		defer cancel()
		if err := i.checkHeld(leaseCtx); err != nil {
			return nil, err
		}
	}
	i.pods = append(pods, departed...)
	processes := make([]rolloutfence.Process, 0, len(i.pods))
	for _, pod := range i.pods {
		processes = append(processes, pod.Process)
	}
	return processes, nil
}

func verifyFenceDepartures(ctx context.Context, kube kubernetes.Interface, instance string,
	pods []fencePod, recorded []rolloutfence.Evidence,
) ([]fencePod, error) {
	live := make(map[string]map[string]bool, len(pods))
	for _, pod := range pods {
		if live[pod.PodUID] == nil {
			live[pod.PodUID] = make(map[string]bool)
		}
		live[pod.PodUID][pod.Incarnation] = true
	}
	api := kube.CoreV1().Pods(InstanceNamespace(instance))
	checkedPods := make(map[string]*corev1.Pod)
	var departed []fencePod
	for _, record := range recorded {
		if record.Drained || record.PodName == "" || live[record.PodUID][record.Incarnation] {
			continue
		}
		pod, checked := checkedPods[record.PodName]
		if !checked {
			var err error
			pod, err = api.Get(ctx, record.PodName, metav1.GetOptions{})
			switch {
			case apierrors.IsNotFound(err):
				pod = nil
			case err != nil:
				return nil, fmt.Errorf("verifying rollout fence departure for Pod %q: %w", record.PodName, err)
			case pod.UID == "":
				return nil, fmt.Errorf("verifying rollout fence departure for Pod %q: missing Pod UID", record.PodName)
			}
			checkedPods[record.PodName] = pod
		}
		var state rolloutfence.ProcessState
		switch {
		case pod == nil || string(pod.UID) != record.PodUID || fenceTerminalPod(pod):
			if live[record.PodUID] != nil {
				continue
			}
			state = rolloutfence.Departed
		case fenceContainerExited(pod, record.Incarnation):
			state = rolloutfence.ContainerExited
		default:
			continue
		}
		departed = append(departed, fencePod{
			Process: rolloutfence.Process{
				Area: record.Area, PodUID: record.PodUID, PodName: record.PodName,
				Incarnation: record.Incarnation, State: state,
			},
			name: record.PodName,
		})
	}
	return departed, nil
}

func fenceTerminalPod(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
		return false
	}
	// The control plane can mark a Pod failed when it has lost the node.
	if pod.Status.Reason == "NodeLost" || slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.DisruptionTarget && c.Status == corev1.ConditionTrue && c.Reason == "DeletionByPodGC"
	}) {
		return false
	}
	return !slices.ContainsFunc(fenceContainerStatuses(pod), func(status corev1.ContainerStatus) bool {
		return status.State.Running != nil
	})
}

func fenceContainerExited(pod *corev1.Pod, incarnation string) bool {
	if incarnation == "" {
		return false
	}
	// A restart count or a different current ID alone cannot identify a dead
	// process, especially when another container shares the Pod credentials.
	exited := false
	for _, status := range fenceContainerStatuses(pod) {
		if status.ContainerID == incarnation && status.State.Terminated == nil {
			return false
		}
		if previous := status.LastTerminationState.Terminated; previous != nil &&
			previous.ContainerID == incarnation && previous.Reason != "ContainerStatusUnknown" {
			exited = true
		}
	}
	return exited
}

func fenceContainerStatuses(pod *corev1.Pod) []corev1.ContainerStatus {
	return slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses)
}

func listFencePods(ctx context.Context, kube kubernetes.Interface, instance string, areas []string) ([]fencePod, error) {
	ns := InstanceNamespace(instance)
	deployments, err := kube.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing rollout fence Deployments in %s: %w", ns, err)
	}
	byUID := make(map[types.UID]*appsv1.Deployment)
	for idx := range deployments.Items {
		d := &deployments.Items[idx]
		if d.UID != "" && functionalarea.Known(functionalarea.FunctionalArea(d.Name)) {
			byUID[d.UID] = d
		}
	}
	replicaSets, err := kube.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing rollout fence ReplicaSets in %s: %w", ns, err)
	}
	type workload struct {
		area, set string
		setUID    types.UID
	}
	byReplicaSet := make(map[types.UID]workload)
	setsByDeployment := rolloutReplicaSetsByDeployment(replicaSets.Items)
	for uid, d := range byUID {
		for _, rs := range setsByDeployment[uid] {
			if rs.UID != "" && fenceWorkloadController(rs, "Deployment") != nil {
				byReplicaSet[rs.UID] = workload{area: d.Name, set: rs.Name, setUID: rs.UID}
			}
		}
	}
	pods, err := kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing rollout fence Pods in %s: %w", ns, err)
	}
	var out []fencePod
	seen := make(map[fenceProcessKey]bool)
	add := func(p fencePod) {
		key := fenceProcessKey{p.Area, p.PodUID, p.Incarnation}
		if !seen[key] {
			out = append(out, p)
			seen[key] = true
		}
	}
	credentials := make(map[string]string, 2*len(areas))
	for _, area := range areas {
		credentials[areaDatabaseSecretName(instance, area)] = area
		credentials[natsLoginSecretName(instance, area)] = area
	}
	shared := instanceRdbSecretName(instance)
	for idx := range pods.Items {
		pod := &pods.Items[idx]
		if fenceTerminalPod(pod) {
			continue
		}
		owner := metav1.GetControllerOf(pod)
		job := owner != nil && owner.Kind == "Job" && owner.APIVersion == batchv1.SchemeGroupVersion.String()
		w := workload{}
		if owner := fenceWorkloadController(pod, "ReplicaSet"); owner != nil {
			w = byReplicaSet[owner.UID]
		}
		addContainer := func(area, container string) {
			if !slices.Contains(areas, area) {
				return
			}
			p := observeFencePod(pod, area, w.set, container)
			p.replicaSetUID = w.setUID
			switch {
			case job:
				p.State = rolloutfence.ActiveJob
			case w.area == "":
				p.State = rolloutfence.UnknownController
			}
			add(p)
		}
		if w.area != "" {
			addContainer(w.area, w.area)
		}
		// Check the area label on the complete Pod list, including Pods whose
		// owners were never recognized or have disappeared.
		labelArea := pod.Labels["devicechain.io/area"]
		if labelArea != "" && labelArea != w.area {
			container := labelArea
			if pod.Labels["devicechain.io/component"] == "area-migrate" {
				container = "migrate"
			}
			addContainer(labelArea, container)
		}
		observeFenceCredentialUsers(pod, func(secret, container string) {
			if area := credentials[secret]; area != "" {
				addContainer(area, container)
			}
			if secret != shared {
				return
			}
			area := w.area
			if area == "" && functionalarea.Known(functionalarea.FunctionalArea(labelArea)) {
				area = labelArea
			}
			if area != "" {
				addContainer(area, container)
				return
			}
			// A shared login holder with no attributable area can write to any
			// of the instance's relational areas under evaluation.
			for _, area := range areas {
				if relationalAreas[functionalarea.FunctionalArea(area)] {
					addContainer(area, container)
				}
			}
		})
	}
	return out, nil
}

// A separate worker using a named area login also belongs in the inventory.
func observeFenceCredentialUsers(pod *corev1.Pod, use func(secret, container string)) {
	volumes := make(map[string][]string)
	for _, v := range pod.Spec.Volumes {
		if v.Secret != nil {
			volumes[v.Name] = append(volumes[v.Name], v.Secret.SecretName)
		}
		if v.Projected != nil {
			for _, source := range v.Projected.Sources {
				if source.Secret != nil {
					volumes[v.Name] = append(volumes[v.Name], source.Secret.Name)
				}
			}
		}
	}
	observe := func(name string, mounts []corev1.VolumeMount, env []corev1.EnvVar, envFrom []corev1.EnvFromSource) {
		for _, mount := range mounts {
			for _, secret := range volumes[mount.Name] {
				use(secret, name)
			}
		}
		for _, v := range env {
			if v.ValueFrom != nil && v.ValueFrom.SecretKeyRef != nil {
				use(v.ValueFrom.SecretKeyRef.Name, name)
			}
		}
		for _, source := range envFrom {
			if source.SecretRef != nil {
				use(source.SecretRef.Name, name)
			}
		}
	}
	for _, containers := range [][]corev1.Container{pod.Spec.Containers, pod.Spec.InitContainers} {
		for _, c := range containers {
			observe(c.Name, c.VolumeMounts, c.Env, c.EnvFrom)
		}
	}
	for _, c := range pod.Spec.EphemeralContainers {
		observe(c.Name, c.VolumeMounts, c.Env, c.EnvFrom)
	}
}

// rolloutReplicaSetsByDeployment groups by controller UID for both image-pull
// diagnosis and fence inventory. The caller selects any revisions it needs.
func rolloutReplicaSetsByDeployment(sets []appsv1.ReplicaSet) map[types.UID][]*appsv1.ReplicaSet {
	grouped := make(map[types.UID][]*appsv1.ReplicaSet)
	for i := range sets {
		if owner := metav1.GetControllerOf(&sets[i]); owner != nil {
			grouped[owner.UID] = append(grouped[owner.UID], &sets[i])
		}
	}
	return grouped
}

func fenceWorkloadController(obj metav1.Object, kind string) *metav1.OwnerReference {
	owner := metav1.GetControllerOf(obj)
	if owner == nil || owner.Kind != kind || owner.APIVersion != appsv1.SchemeGroupVersion.String() {
		return nil
	}
	return owner
}

// runningReady reports a Pod observed running with its Ready condition true. It keeps the fence's
// state vocabulary inside this file for readers, such as the v2 entry gate, that only need the
// answer.
func (p fencePod) runningReady() bool {
	return p.State == rolloutfence.Running && p.ready
}

func observeFencePod(pod *corev1.Pod, area, set, container string) fencePod {
	p := fencePod{
		Process: rolloutfence.Process{Area: area, PodUID: string(pod.UID), PodName: pod.Name, State: rolloutfence.Pending},
		name:    pod.Name, replicaSet: set, container: container,
	}
	for _, status := range fenceContainerStatuses(pod) {
		if status.Name == container {
			p.Incarnation = status.ContainerID
			p.ImageDigest = fenceRunningDigest(status.ImageID)
			if pod.Status.Phase == corev1.PodRunning && status.State.Running != nil {
				p.State = rolloutfence.Running
			}
			break
		}
	}
	if pod.DeletionTimestamp != nil {
		p.State = rolloutfence.Terminating
	}
	p.ready = slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
	return p
}

var fenceDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func fenceRunningDigest(imageID string) string {
	if _, digest, found := strings.Cut(imageID, "@"); found {
		imageID = digest
	} else if _, digest, found := strings.Cut(imageID, "://"); found {
		imageID = digest
	}
	if fenceDigest.MatchString(imageID) {
		return imageID
	}
	return ""
}
